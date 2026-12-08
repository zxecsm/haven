/** 同一对好友两次「抖一抖」之间的最短间隔 */
export const NUDGE_COOLDOWN_MS = 30_000;

const MAX_ENTRIES = 5000;
const lastNudgeAt = new Map<string, number>();

export interface NudgeSlot {
  allowed: boolean;
  retryAfterMs: number;
}

function keyOf(userId: string, peerId: string): string {
  return `${userId}:${peerId}`;
}

function prune(now: number): void {
  if (lastNudgeAt.size <= MAX_ENTRIES) return;
  const entries = [...lastNudgeAt.entries()].sort((a, b) => a[1] - b[1]);
  const remove = lastNudgeAt.size - MAX_ENTRIES;
  for (let index = 0; index < remove; index += 1) {
    const entry = entries[index];
    if (entry) lastNudgeAt.delete(entry[0]);
  }
  for (const [key, at] of lastNudgeAt) {
    if (now - at >= NUDGE_COOLDOWN_MS) lastNudgeAt.delete(key);
  }
}

/** 尝试占用一次抖一抖名额；同一对好友 30 秒内只能成功一次 */
export function takeNudgeSlot(userId: string, peerId: string, now = Date.now()): NudgeSlot {
  const key = keyOf(userId, peerId);
  const previous = lastNudgeAt.get(key);
  if (previous !== undefined) {
    const remaining = previous + NUDGE_COOLDOWN_MS - now;
    if (remaining > 0) return { allowed: false, retryAfterMs: remaining };
  }

  lastNudgeAt.set(key, now);
  prune(now);
  return { allowed: true, retryAfterMs: 0 };
}

/** 仅供测试重置状态 */
export function resetNudgeGuard(): void {
  lastNudgeAt.clear();
}
