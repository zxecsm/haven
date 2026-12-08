import { describe, expect, it } from 'vitest';

import {
  NUDGE_COOLDOWN_MS,
  resetNudgeGuard,
  takeNudgeSlot,
} from '../src/modules/chat/nudgeGuard.js';

describe('抖一抖频率限制', () => {
  it('同一对好友冷却期内只允许一次', () => {
    resetNudgeGuard();
    const now = 1_000_000;

    expect(takeNudgeSlot('a', 'b', now)).toEqual({ allowed: true, retryAfterMs: 0 });
    expect(takeNudgeSlot('a', 'b', now + 1_000)).toEqual({
      allowed: false,
      retryAfterMs: NUDGE_COOLDOWN_MS - 1_000,
    });
  });

  it('冷却结束后可以再次抖一抖', () => {
    resetNudgeGuard();
    const now = 2_000_000;

    expect(takeNudgeSlot('a', 'b', now).allowed).toBe(true);
    expect(takeNudgeSlot('a', 'b', now + NUDGE_COOLDOWN_MS).allowed).toBe(true);
  });

  it('不同好友之间互不影响', () => {
    resetNudgeGuard();
    const now = 3_000_000;

    expect(takeNudgeSlot('a', 'b', now).allowed).toBe(true);
    expect(takeNudgeSlot('a', 'c', now).allowed).toBe(true);
  });
});
