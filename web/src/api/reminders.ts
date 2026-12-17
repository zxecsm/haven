import { del, get, patch as httpPatch, post, rawClient } from './http';
import type { Reminder } from '@/types/api';

export interface ReminderInput {
  title: string;
  note?: string;
  dueAt?: number | null;
  remindAt?: number | null;
  pinned?: boolean;
}

export type ReminderScope = 'pending' | 'done';

/** 未完成待办的两个视图：有截止时间 / 没有截止时间 */
export type PendingGroup = 'due' | 'plain';

export type ReminderBatchAction = 'complete' | 'uncomplete' | 'pin' | 'unpin' | 'delete';

/** 快到期阈值：已到期或剩余不到 2 天，与后端摘要保持一致 */
export const REMINDER_SOON_MS = 2 * 24 * 60 * 60 * 1000;

export interface ReminderPage {
  items: Reminder[];
  nextCursor: string | null;
}

export interface ReminderCounts {
  pending: number;
  done: number;
  pendingDue: number;
  pendingPlain: number;
  /** 已到期或剩余不到 2 天到期的未完成待办 */
  pendingSoon: number;
}

export interface ReminderPageOptions {
  limit?: number;
  cursor?: string | null;
  /** 服务端视图过滤；仅 scope=pending 有效 */
  group?: PendingGroup;
  /** 直接跳到第几页（与 cursor 二选一） */
  page?: number;
}

export const remindersApi = {
  page(scope: ReminderScope, options: ReminderPageOptions = {}): Promise<ReminderPage> {
    const query = new URLSearchParams({ scope });
    if (options.limit !== undefined) query.set('limit', String(options.limit));
    if (options.cursor) query.set('cursor', options.cursor);
    if (options.group) query.set('group', options.group);
    if (options.page !== undefined) query.set('page', String(options.page));
    return get<ReminderPage>(`/reminders?${query.toString()}`);
  },

  summary(): Promise<ReminderCounts> {
    return get<ReminderCounts>('/reminders/summary');
  },

  create(input: ReminderInput): Promise<Reminder> {
    return post<Reminder>('/reminders', input as unknown as Record<string, unknown>);
  },

  update(id: string, input: Partial<ReminderInput>): Promise<Reminder> {
    return httpPatch<Reminder>(`/reminders/${id}`, input as Record<string, unknown>);
  },

  toggle(id: string): Promise<Reminder> {
    return post<Reminder>(`/reminders/${id}/toggle`);
  },

  batch(action: ReminderBatchAction, ids: string[]): Promise<{ affected: number }> {
    return post<{ affected: number }>('/reminders/batch', { action, ids });
  },

  clearCompleted(): Promise<{ removed: number }> {
    return rawClient<{ removed: number }>('/reminders/completed', { method: 'DELETE' });
  },

  remove(id: string): Promise<void> {
    return del(`/reminders/${id}`);
  },
};

/** datetime-local 字符串 -> 毫秒 */
export function toLocalInput(ms: number | null): string {
  if (!ms) return '';
  const date = new Date(ms);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(
    date.getHours(),
  )}:${pad(date.getMinutes())}`;
}

export function fromLocalInput(value: string): number | null {
  if (!value) return null;
  const ms = new Date(value).getTime();
  return Number.isFinite(ms) ? ms : null;
}
