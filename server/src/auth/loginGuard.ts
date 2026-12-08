/**
 * 按账号的登录失败保护。
 *
 * IP 限流只能挡住单 IP 的暴力破解；攻击者换 IP 后仍可慢慢试同一个账号。
 * 这里按用户名记录失败次数并递增延迟，但不锁定账号：
 * - 攻击者故意输错无法把受害者账号完全锁死；
 * - 正确密码仍然可以登录成功，只是要等待几秒；
 * - 单个 IP 的批量尝试仍由 loginLimiter 限制。
 */

const RESET_AFTER_MS = 30 * 60_000;
const BASE_DELAY_MS = 250;
const MAX_DELAY_MS = 3000;
const MAX_ENTRIES = 10_000;

interface AttemptEntry {
  failures: number;
  lastFailureAt: number;
}

const attempts = new Map<string, AttemptEntry>();

function keyOf(username: string): string {
  return username.trim().toLowerCase();
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function delayFor(failures: number): number {
  return Math.min(MAX_DELAY_MS, BASE_DELAY_MS * 2 ** Math.max(0, failures - 1));
}

function prune(now: number): void {
  for (const [key, entry] of attempts) {
    if (now - entry.lastFailureAt > RESET_AFTER_MS) attempts.delete(key);
  }

  if (attempts.size <= MAX_ENTRIES) return;

  const entries = [...attempts.entries()].sort((a, b) => a[1].lastFailureAt - b[1].lastFailureAt);
  for (let index = 0; index < entries.length - MAX_ENTRIES; index += 1) {
    attempts.delete(entries[index]![0]);
  }
}

export const loginGuard = {
  /** 登录前调用：有失败记录时先等待递增延迟 */
  async check(username: string): Promise<void> {
    const now = Date.now();
    prune(now);

    const entry = attempts.get(keyOf(username));
    if (!entry || entry.failures <= 0) return;

    await sleep(delayFor(entry.failures));
  },

  /** 记录一次失败（密码错误、账号停用、2FA 验证失败都算） */
  fail(username: string): void {
    const now = Date.now();
    const key = keyOf(username);
    const entry = attempts.get(key) ?? { failures: 0, lastFailureAt: now };

    entry.failures += 1;
    entry.lastFailureAt = now;

    attempts.set(key, entry);
    prune(now);
  },

  /** 成功登录后清除该账号的失败记录 */
  success(username: string): void {
    attempts.delete(keyOf(username));
  },

  /** 测试或管理员手动清除时使用 */
  reset(username?: string): void {
    if (username === undefined) attempts.clear();
    else attempts.delete(keyOf(username));
  },
};
