import { randomBytes } from 'node:crypto';

/**
 * ULID 生成器（无第三方依赖）。
 *
 * 为什么用 ULID 而不是自增 ID / UUIDv4：
 * - 26 个字符，前 10 位是毫秒时间戳，天然可按创建时间排序，适合做游标分页；
 * - 后 16 位是 80 位随机数，单机并发下不会像自增 ID 那样暴露数据量；
 * - 同一毫秒内做 +1 递增，保证严格单调，主键索引写入更友好；
 * - 比 UUIDv4 的随机串更短，SQLite 索引体积更小。
 *
 * 编码表是 Crockford Base32（去掉 I L O U，避免肉眼混淆）。
 */
const ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

const TIME_CHARS = 10; // 48 位毫秒时间戳 -> 10 个字符
const RANDOM_CHARS = 16; // 80 位随机数 -> 16 个字符
const MAX_RANDOM = (1n << 80n) - 1n;

let lastTime = -1;
let lastRandom = 0n;

function charAt(index: number): string {
  // ALPHABET 一定存在该下标，这里只是满足 noUncheckedIndexedAccess
  return ALPHABET[index] ?? '0';
}

/** 把整数定长编码成 Crockford Base32（高位在左，不足补 0） */
function encodeBase32(value: bigint, chars: number): string {
  const out = new Array<string>(chars);
  let rest = value;
  for (let i = chars - 1; i >= 0; i -= 1) {
    out[i] = charAt(Number(rest & 31n));
    rest >>= 5n;
  }
  return out.join('');
}

function random80(): bigint {
  return BigInt(`0x${randomBytes(10).toString('hex')}`);
}

/**
 * 生成一个按时间有序的 ULID。
 * @param now 毫秒时间戳，测试时可传入固定值
 */
export function ulid(now = Date.now()): string {
  let time = now;

  // 系统时钟回拨（NTP 校正、手动改时间）时不回退时间前缀，
  // 继续沿用上次的时间并递增随机部分，保证新 ID 一定大于旧 ID。
  if (time < lastTime) time = lastTime;

  if (time === lastTime) {
    lastRandom += 1n;
    // 同一毫秒内随机部分溢出（理论上几乎不可能），推进到下一毫秒
    if (lastRandom > MAX_RANDOM) {
      time += 1;
      lastTime = time;
      lastRandom = 0n;
    }
  } else {
    lastTime = time;
    lastRandom = random80();
  }

  return encodeBase32(BigInt(time), TIME_CHARS) + encodeBase32(lastRandom, RANDOM_CHARS);
}

/**
 * 校验字符串是否是我们生成的 ULID（长度 + 字符集 + 首字符范围）。
 *
 * ULID 是 128 bit，按 5 bit 一组编码成 26 个字符共 130 bit，
 * 所以第一个字符最多只能是 7；8 以上都是溢出值，不可能是合法时间戳。
 */
export function isUlid(value: string): boolean {
  return /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/.test(value);
}

/** 10 位 Crockford Base32 毫秒时间戳，格式与 ULID 的时间部分一致 */
export function tokenStamp(now = Date.now()): string {
  return encodeBase32(BigInt(now), TIME_CHARS);
}

export interface TimedToken {
  /** 完整 Token：`<前缀>_<时间戳>_<随机串>`，没有前缀时是 `<时间戳>_<随机串>` */
  token: string;
  /** 展示用短标识：`<前缀>_<随机串前 6 位>`，刻意不含时间戳 */
  hint: string;
}

/**
 * 生成带时间戳前缀的随机 Token / Key。
 *
 * 时间戳负责「能排序、能看出生成时间」，唯一性仍然只靠随机段：
 * 随机段位数不变，所以加了时间戳既不会更不容易重复，也不会更安全。
 */
export function timedToken(prefix = '', bytes = 24): TimedToken {
  const body = randomBytes(bytes).toString('base64url').toUpperCase();
  const head = prefix ? `${prefix}_` : '';
  return {
    token: `${head}${tokenStamp()}_${body}`,
    hint: `${head}${body.slice(0, 6)}`,
  };
}

/** 随机 URL-safe token（带时间戳前缀），用于外部收信接口等不可猜测的凭据 */
export function randomToken(bytes = 24): string {
  return timedToken('', bytes).token;
}

/**
 * 从 ULID 还原出毫秒时间戳，用于调试或"按 ID 显示创建时间"。
 * 传入非法的 ULID 时返回 null。
 */
export function ulidTime(value: string): number | null {
  if (!isUlid(value)) return null;

  let time = 0n;
  for (let i = 0; i < TIME_CHARS; i += 1) {
    const index = ALPHABET.indexOf(value[i] ?? '');
    time = (time << 5n) | BigInt(index);
  }
  return Number(time);
}
