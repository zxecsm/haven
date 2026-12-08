import { describe, expect, it } from 'vitest';

import { isUlid, ulid, ulidTime } from '../src/utils/id.js';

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
