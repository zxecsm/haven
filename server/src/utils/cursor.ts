import { createHash } from 'node:crypto';

import { AppError } from './errors.js';

/**
 * 游标分页工具。
 *
 * 列表接口统一使用 `limit` + `cursor`：
 * - 服务端按「排序键 + id」做 keyset 查询，不使用 OFFSET；
 * - 游标对前端是不透明字符串，里面带 scope，防止把 A 列表的游标用到 B 列表；
 * - scope 应包含资源、排序方式和过滤条件摘要，排序/筛选变化后旧游标会直接失效。
 */

export type CursorValue = string | number | null;

export interface CursorPage<T> {
  items: T[];
  nextCursor: string | null;
}

interface CursorPayload {
  v: 1;
  s: string;
  k: CursorValue[];
}

const CURSOR_VERSION = 1;
const MAX_CURSOR_LENGTH = 4096;
const MAX_SCOPE_LENGTH = 200;
const MAX_VALUE_LENGTH = 1024;

function invalidCursor(): AppError {
  return AppError.badRequest('分页游标无效，请刷新列表后重试', 'CURSOR_INVALID');
}

function isCursorValue(value: unknown): value is CursorValue {
  if (value === null) return true;
  if (typeof value === 'number') return Number.isFinite(value);
  return typeof value === 'string' && value.length <= MAX_VALUE_LENGTH;
}

/**
 * 规范化 scope：超长 scope（比如很长的搜索关键词）用 SHA256 摘要代替，
 * 编码与解码走同一规则，避免长 scope 直接抛 500。
 */
function normalizeScope(scope: string): string {
  if (!scope) throw new Error('游标 scope 不合法');
  if (scope.length <= MAX_SCOPE_LENGTH) return scope;
  return `sha256:${createHash('sha256').update(scope).digest('hex')}`;
}

/** 把排序键元组编码成不透明游标 */
export function encodeCursor(scope: string, values: CursorValue[]): string {
  const normalized = normalizeScope(scope);
  if (values.length === 0 || !values.every(isCursorValue)) {
    throw new Error('游标值不合法');
  }

  const payload: CursorPayload = { v: CURSOR_VERSION, s: normalized, k: values };
  return Buffer.from(JSON.stringify(payload), 'utf8').toString('base64url');
}

/** 解码游标；没有游标时返回 null，格式/scope 不匹配时抛 400 */
export function decodeCursor(raw: string | null | undefined, scope: string): CursorValue[] | null {
  if (!raw) return null;
  if (raw.length > MAX_CURSOR_LENGTH) throw invalidCursor();

  let payload: unknown;
  try {
    payload = JSON.parse(Buffer.from(raw, 'base64url').toString('utf8'));
  } catch {
    throw invalidCursor();
  }

  if (
    !payload ||
    typeof payload !== 'object' ||
    (payload as CursorPayload).v !== CURSOR_VERSION ||
    typeof (payload as CursorPayload).s !== 'string' ||
    !Array.isArray((payload as CursorPayload).k)
  ) {
    throw invalidCursor();
  }

  const cursor = payload as CursorPayload;
  let expected: string;
  try {
    expected = normalizeScope(scope);
  } catch {
    throw invalidCursor();
  }
  if (cursor.s !== expected) throw invalidCursor();
  if (cursor.k.length === 0 || !cursor.k.every(isCursorValue)) throw invalidCursor();

  return cursor.k;
}

/**
 * 仓储层按 `limit + 1` 取回数据后，用这个函数切出当前页并生成下一页游标。
 * `encode` 负责把最后一条记录转换成游标。
 */
export function toCursorPage<T>(
  rows: T[],
  limit: number,
  encode: (last: T) => string,
): CursorPage<T> {
  const safeLimit = Math.max(1, Math.trunc(limit));
  if (rows.length <= safeLimit) {
    return { items: rows, nextCursor: null };
  }

  const items = rows.slice(0, safeLimit);
  const last = items[items.length - 1];
  if (last === undefined) return { items, nextCursor: null };
  return { items, nextCursor: encode(last) };
}
