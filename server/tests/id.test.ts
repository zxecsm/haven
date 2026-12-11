import { describe, expect, it } from 'vitest';

import { isUlid, randomToken, timedToken, tokenStamp, ulid, ulidTime } from '../src/utils/id.js';

const BASE = 1_700_000_000_000;

describe('ULID 生成', () => {
  it('生成 26 位 Crockford Base32 字符串', () => {
    const id = ulid(BASE);
    expect(id).toHaveLength(26);
    expect(id).toMatch(/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/);
    expect(isUlid(id)).toBe(true);
  });

  it('时间越晚 ID 越大', () => {
    const early = ulid(BASE + 1);
    const late = ulid(BASE + 2);
    expect(late > early).toBe(true);
  });

  it('同一毫秒内严格递增', () => {
    const first = ulid(BASE + 10);
    const second = ulid(BASE + 10);
    const third = ulid(BASE + 10);
    expect(second > first).toBe(true);
    expect(third > second).toBe(true);
  });

  it('时钟回拨时不退回时间前缀', () => {
    const before = ulid(BASE + 1000);
    const afterRollback = ulid(BASE + 500);
    expect(afterRollback > before).toBe(true);
  });

  it('可以从 ID 还原时间戳', () => {
    const now = BASE + 5000;
    expect(ulidTime(ulid(now))).toBe(now);
  });
});

describe('isUlid 校验', () => {
  it('拒绝首字符溢出的值', () => {
    expect(isUlid(`Z${'0'.repeat(25)}`)).toBe(false);
    expect(isUlid(`8${'0'.repeat(25)}`)).toBe(false);
  });

  it('拒绝长度不对或含混淆字符的值', () => {
    expect(isUlid('')).toBe(false);
    expect(isUlid('0'.repeat(25))).toBe(false);
    expect(isUlid('0'.repeat(27))).toBe(false);
    expect(isUlid(`0${'I'.repeat(25)}`)).toBe(false);
    expect(isUlid(`0${'U'.repeat(25)}`)).toBe(false);
  });

  it('非法 ID 无法还原时间', () => {
    expect(ulidTime('not-a-ulid')).toBeNull();
  });
});

describe('带时间戳的 Token', () => {
  it('时间戳是 10 位 Crockford Base32，且随时间递增', () => {
    const early = tokenStamp(BASE);
    const late = tokenStamp(BASE + 1);
    expect(early).toHaveLength(10);
    expect(early).toMatch(/^[0-9A-HJKMNP-TV-Z]{10}$/);
    expect(late > early).toBe(true);
  });

  it('timedToken 生成「前缀 + 时间戳 + 随机串」', () => {
    const { token, hint } = timedToken('hapi', 24);
    expect(token).toMatch(/^hapi_[0-9A-HJKMNP-TV-Z]{10}_[A-Za-z0-9_-]{32}$/);
    expect(hint).toMatch(/^hapi_[A-Za-z0-9_-]{6}$/);
    // 展示用前缀 = 前缀 + 随机段开头，不含 10 位时间戳
    const bodyStart = 'hapi_'.length + 10 + 1;
    expect(token.slice(bodyStart, bodyStart + 6)).toBe(hint.slice('hapi_'.length));
  });

  it('同一毫秒内随机段仍然不同', () => {
    expect(timedToken('hapi', 24).token).not.toBe(timedToken('hapi', 24).token);
  });

  it('randomToken 同样带时间戳前缀', () => {
    expect(randomToken(24)).toMatch(/^[0-9A-HJKMNP-TV-Z]{10}_[A-Za-z0-9_-]{32}$/);
  });
});
