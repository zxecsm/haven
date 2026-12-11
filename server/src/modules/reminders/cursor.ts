import { AppError } from '../../utils/errors.js';

export type ReminderScope = 'pending' | 'done';
export type PendingGroup = 'due' | 'plain';

export interface PendingReminderCursor {
  v: 1;
  s: 'pending';
  /** 未完成视图：有期限 / 无期限；旧游标可能没有 */
  g?: PendingGroup;
  /** 置顶标记 */
  p: number;
  /** COALESCE(due_at, remind_at, MAX_SAFE_INTEGER) */
  t: number;
  /** created_at */
  c: number;
  id: string;
}

export interface DoneReminderCursor {
  v: 1;
  s: 'done';
  /** done_at */
  d: number;
  id: string;
}

export type ReminderCursor = PendingReminderCursor | DoneReminderCursor;

export function encodeReminderCursor(cursor: ReminderCursor): string {
  return Buffer.from(JSON.stringify(cursor), 'utf8').toString('base64url');
}

function invalidCursor(): AppError {
  return AppError.badRequest('分页游标无效，请刷新后重试', 'INVALID_CURSOR');
}

export function decodeReminderCursor(raw: string): ReminderCursor {
  let value: Record<string, unknown>;
  try {
    const parsed: unknown = JSON.parse(Buffer.from(raw, 'base64url').toString('utf8'));
    if (!parsed || typeof parsed !== 'object') throw invalidCursor();
    value = parsed as Record<string, unknown>;
  } catch (error) {
    if (error instanceof AppError) throw error;
    throw invalidCursor();
  }

  const id = value.id;
  if (value.v !== 1 || typeof id !== 'string' || id.length === 0 || id.length > 64) {
    throw invalidCursor();
  }

  if (value.s === 'pending') {
    const p = value.p;
    const t = value.t;
    const c = value.c;
    const g = value.g;
    if (
      typeof p !== 'number' ||
      (p !== 0 && p !== 1) ||
      typeof t !== 'number' ||
      !Number.isSafeInteger(t) ||
      t < 0 ||
      typeof c !== 'number' ||
      !Number.isSafeInteger(c) ||
      c < 0 ||
      (g !== undefined && g !== 'due' && g !== 'plain')
    ) {
      throw invalidCursor();
    }
    return { v: 1, s: 'pending', ...(g !== undefined ? { g } : {}), p, t, c, id };
  }

  if (value.s === 'done') {
    const d = value.d;
    if (typeof d !== 'number' || !Number.isSafeInteger(d) || d < 0) throw invalidCursor();
    return { v: 1, s: 'done', d, id };
  }

  throw invalidCursor();
}
