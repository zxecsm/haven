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

export type ReminderBatchAction = 'complete' | 'uncomplete' | 'pin' | 'unpin' | 'delete';

export interface ReminderPage {
  items: Reminder[];
  nextCursor: string | null;
}

export interface ReminderCounts {
  pending: number;
  done: number;
}

export interface ReminderPageOptions {
  limit?: number;
  cursor?: string | null;
}

export const remindersApi = {
  page(scope: ReminderScope, options: ReminderPageOptions = {}): Promise<ReminderPage> {
    const query = new URLSearchParams({ scope });
    if (options.limit !== undefined) query.set('limit', String(options.limit));
    if (options.cursor) query.set('cursor', options.cursor);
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
