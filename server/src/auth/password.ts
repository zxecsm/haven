import { hash, verify } from '@node-rs/argon2';

/**
 * 一个固定的 Argon2id 哈希（明文是随机字符串），
 * 用于「用户不存在」时也跑一次校验，抹平响应时间差，防止用户名枚举。
 */
const DUMMY_HASH =
  '$argon2id$v=19$m=19456,t=2,p=1$NbChiQk8sS0mCSfAzPP26A$MpaAExDQoApyFkb7PUab+r9cvC+THc1BFqP0BPIHMU0';

/**
 * 使用 @node-rs/argon2 的默认参数：
 * Argon2id / 19 MiB / 2 次迭代 / 1 线程，符合 OWASP 推荐。
 * 返回 PHC 字符串（$argon2id$v=19$m=...），参数自带，后续调整不影响老密码校验。
 */
export function hashPassword(password: string): Promise<string> {
  return hash(password);
}

export function verifyPassword(password: string, storedHash: string): Promise<boolean> {
  return verify(storedHash, password);
}

/** 用户不存在时走一次等价耗时的校验 */
export async function burnPasswordCheck(password: string): Promise<void> {
  try {
    await verify(DUMMY_HASH, password);
  } catch {
    // 忽略：只是为了消耗时间
  }
}
