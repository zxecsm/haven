import { createHmac, randomBytes } from 'node:crypto';

/**
 * TOTP（RFC 6238）实现，不引第三方库：
 * - H = HMAC-SHA1(secret, 时间片)
 * - 动态截断取 6 位数字
 * - 校验允许前后各一个时间片，容忍手机与服务器几十秒时差
 */
const BASE32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';

export function base32Encode(buffer: Buffer): string {
  let bits = 0;
  let value = 0;
  let output = '';

  for (const byte of buffer) {
    value = (value << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      output += BASE32[(value >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  if (bits > 0) output += BASE32[(value << (5 - bits)) & 31];
  return output;
}

export function base32Decode(input: string): Buffer {
  let bits = 0;
  let value = 0;
  const output: number[] = [];

  for (const char of input.toUpperCase().replace(/=+$/g, '')) {
    const index = BASE32.indexOf(char);
    if (index === -1) continue;
    value = (value << 5) | index;
    bits += 5;
    if (bits >= 8) {
      output.push((value >>> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  return Buffer.from(output);
}

/** 生成 160 位随机密钥（base32） */
export function generateTotpSecret(): string {
  return base32Encode(randomBytes(20));
}

export function totpCode(secret: string, at = Date.now(), step = 30, digits = 6): string {
  const counter = Math.floor(at / 1000 / step);
  const buffer = Buffer.alloc(8);
  buffer.writeBigUInt64BE(BigInt(counter));

  const digest = createHmac('sha1', base32Decode(secret)).update(buffer).digest();
  const offset = digest[digest.length - 1]! & 0x0f;
  const binary =
    ((digest[offset]! & 0x7f) << 24) |
    ((digest[offset + 1]! & 0xff) << 16) |
    ((digest[offset + 2]! & 0xff) << 8) |
    (digest[offset + 3]! & 0xff);

  return String(binary % 10 ** digits).padStart(digits, '0');
}

/** 允许前后 window 个时间片 */
export function verifyTotp(secret: string, code: string, window = 1): boolean {
  const cleaned = code.replace(/\s+/g, '');
  if (!/^\d{6}$/.test(cleaned)) return false;
  if (!secret) return false;

  const now = Date.now();
  for (let offset = -window; offset <= window; offset += 1) {
    if (totpCode(secret, now + offset * 30_000) === cleaned) return true;
  }
  return false;
}

/**
 * 一次性校验：同一用户、同一用途下，验证码在当前时间窗口内只能使用一次。
 *
 * TOTP 本身是无状态的，同一验证码在 ±1 个时间片内都有效。登录、开启/关闭 2FA、
 * 注销账号、转移超级管理员都必须防止重放，所以这里按 userId + 用途缓存已用验证码。
 * 内存缓存适用于单实例部署；多实例部署需要换成 Redis/数据库共享。
 */
const usedTotpCodes = new Map<string, number>();

export function verifyTotpOnce(
  userId: string,
  secret: string,
  code: string,
  scope = 'login',
  window = 1,
): boolean {
  const cleaned = code.replace(/\s+/g, '');
  if (!verifyTotp(secret, cleaned, window)) return false;

  const now = Date.now();
  for (const [key, expiresAt] of usedTotpCodes) {
    if (expiresAt <= now) usedTotpCodes.delete(key);
  }

  const key = `${userId}:${scope}:${cleaned}`;
  if (usedTotpCodes.has(key)) return false;

  // 验证码在 ±window 个时间片内有效，缓存覆盖整个有效区间
  usedTotpCodes.set(key, now + (window * 2 + 1) * 30_000);
  return true;
}

export function totpAuthUrl(issuer: string, account: string, secret: string): string {
  const label = encodeURIComponent(`${issuer}:${account}`);
  const params = new URLSearchParams({
    secret,
    issuer,
    algorithm: 'SHA1',
    digits: '6',
    period: '30',
  });
  return `otpauth://totp/${label}?${params.toString()}`;
}
