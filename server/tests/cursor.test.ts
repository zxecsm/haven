import { describe, expect, it } from 'vitest';

import { decodeCursor, encodeCursor, toCursorPage, type CursorValue } from '../src/utils/cursor.js';
import { AppError } from '../src/utils/errors.js';

describe('游标编码', () => {
  it('字符串、数字、null 都能往返', () => {
    const values: CursorValue[] = ['2026-12-11T00:00:00.000Z', 1_700_000_000_000, null];
    const raw = encodeCursor('images:list', values);
    expect(raw).not.toContain('=');
    expect(decodeCursor(raw, 'images:list')).toEqual(values);
  });

  it('保留中文和特殊字符', () => {
    const values: CursorValue[] = ['笔记/标题?.md', 'a+b&c'];
    const raw = encodeCursor('files:name', values);
    expect(decodeCursor(raw, 'files:name')).toEqual(values);
  });

  it('没有游标时返回 null', () => {
    expect(decodeCursor(undefined, 'images:list')).toBeNull();
    expect(decodeCursor('', 'images:list')).toBeNull();
  });

  it('scope 不匹配时拒绝', () => {
    const raw = encodeCursor('images:list', ['x']);
    expect(() => decodeCursor(raw, 'music:tracks')).toThrowError(AppError);
    try {
      decodeCursor(raw, 'music:tracks');
    } catch (error) {
      expect((error as AppError).code).toBe('CURSOR_INVALID');
    }
  });

  it('篡改或损坏的游标返回 400 错误', () => {
    expect(() => decodeCursor('not-a-cursor', 'images:list')).toThrowError(AppError);
    expect(() =>
      decodeCursor(
        Buffer.from('{"v":2,"s":"images:list","k":["x"]}').toString('base64url'),
        'images:list',
      ),
    ).toThrowError(AppError);
    expect(() =>
      decodeCursor(
        Buffer.from('{"v":1,"s":"images:list","k":[]}').toString('base64url'),
        'images:list',
      ),
    ).toThrowError(AppError);
    expect(() =>
      decodeCursor(
        Buffer.from('{"v":1,"s":"images:list","k":[{"a":1}]}').toString('base64url'),
        'images:list',
      ),
    ).toThrowError(AppError);
  });

  it('超长游标直接拒绝', () => {
    expect(() => decodeCursor('a'.repeat(5000), 'images:list')).toThrowError(AppError);
  });

  it('编码参数不合法时抛错', () => {
    expect(() => encodeCursor('', ['x'])).toThrowError();
    expect(() => encodeCursor('images:list', [])).toThrowError();
    expect(() => encodeCursor('images:list', [Number.NaN])).toThrowError();
  });
});

describe('游标分页切片', () => {
  it('不足一页时没有下一页', () => {
    const page = toCursorPage([1, 2], 5, (last) => encodeCursor('n', [last]));
    expect(page).toEqual({ items: [1, 2], nextCursor: null });
  });

  it('多取一条时切出当前页并生成下一页游标', () => {
    const page = toCursorPage([1, 2, 3, 4], 3, (last) => encodeCursor('n', [last]));
    expect(page.items).toEqual([1, 2, 3]);
    expect(page.nextCursor).not.toBeNull();
    expect(decodeCursor(page.nextCursor, 'n')).toEqual([3]);
  });
});
