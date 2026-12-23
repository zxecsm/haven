import { transaction } from '../../db/client.js';
import { reminderRepo, type ReminderRow } from '../../db/repos/reminder.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { assertBulkSize } from '../../utils/batch.js';
import { nowMs } from '../../utils/time.js';
import {
  decodeReminderCursor,
  encodeReminderCursor,
  type DoneReminderCursor,
  type PendingGroup,
  type PendingReminderCursor,
  type ReminderScope,
} from './cursor.js';
import { REMINDER_LIMITS } from './limits.js';

export interface ReminderInput {
  title: string;
  note?: string;
  dueAt?: number | null;
  remindAt?: number | null;
  pinned?: boolean;
}

function toPublic(row: ReminderRow) {
  return {
    id: row.id,
    title: row.title,
    note: row.note,
    dueAt: row.due_at,
    remindAt: row.remind_at,
    doneAt: row.done_at,
    pinned: row.pinned === 1,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function normalizeDue(value: number | null | undefined): number | null {
  if (value === null || value === undefined) return null;
  if (!Number.isFinite(value) || value < 0) throw AppError.badRequest('时间不合法');
  return Math.floor(value);
}

function sortTime(row: ReminderRow): number {
  return row.due_at ?? row.remind_at ?? Number.MAX_SAFE_INTEGER;
}

function publishReminderChange(userId: string, payload: Record<string, unknown>): void {
  publishToUser(userId, 'reminders', {
    ...payload,
    counts: reminderRepo.counts(userId),
  });
}

export const reminderService = {
  page(
    userId: string,
    scope: ReminderScope,
    limit: number,
    options: { cursor?: string; group?: PendingGroup; page?: number } = {},
  ) {
    const size = Math.min(100, Math.max(1, Math.trunc(limit) || 50));
    if (options.cursor && options.page !== undefined) {
      throw AppError.badRequest('cursor 与 page 不能同时使用', 'INVALID_CURSOR');
    }
    const cursor = options.cursor ? decodeReminderCursor(options.cursor) : null;
    const group = scope === 'pending' ? options.group : undefined;

    if (cursor && cursor.s !== scope) {
      throw AppError.badRequest('分页游标与列表不匹配', 'INVALID_CURSOR');
    }
    if (cursor && cursor.s === 'pending' && group && cursor.g && cursor.g !== group) {
      throw AppError.badRequest('分页游标与视图不匹配', 'INVALID_CURSOR');
    }

    // 两种翻页方式：游标用于向下追加，page 用于直接跳到某一页
    const offset = !cursor && options.page ? (Math.max(1, Math.trunc(options.page)) - 1) * size : 0;

    const rows =
      scope === 'pending'
        ? reminderRepo.listPendingPage(
            userId,
            cursor as PendingReminderCursor | null,
            size + 1,
            group,
            offset,
          )
        : reminderRepo.listDonePage(userId, cursor as DoneReminderCursor | null, size + 1, offset);

    const hasMore = rows.length > size;
    const items = hasMore ? rows.slice(0, size) : rows;
    const last = items[items.length - 1];

    let nextCursor: string | null = null;
    if (hasMore && last) {
      nextCursor =
        scope === 'pending'
          ? encodeReminderCursor({
              v: 1,
              s: 'pending',
              ...(group ? { g: group } : {}),
              p: last.pinned,
              t: sortTime(last),
              c: last.created_at,
              id: last.id,
            })
          : encodeReminderCursor({ v: 1, s: 'done', d: last.done_at ?? 0, id: last.id });
    }

    return { items: items.map(toPublic), nextCursor };
  },

  summary(userId: string) {
    return reminderRepo.counts(userId);
  },

  clearDone(userId: string) {
    const removed = reminderRepo.clearDone(userId);
    const counts = reminderRepo.counts(userId);
    publishToUser(userId, 'reminders', { kind: 'reminder-cleared', removed, counts });
    return { removed };
  },

  batch(
    userId: string,
    action: 'complete' | 'uncomplete' | 'pin' | 'unpin' | 'delete',
    ids: string[],
  ): { affected: number } {
    const unique = [...new Set(ids)];
    if (unique.length === 0) return { affected: 0 };
    assertBulkSize(unique.length, '条');

    const now = nowMs();
    const outcome = transaction(() => {
      let rows: ReminderRow[] = [];
      let doneAt: number | null | undefined;
      let pinned: boolean | undefined;

      if (action === 'complete') {
        rows = reminderRepo.completeMany(userId, unique, now);
        doneAt = now;
      } else if (action === 'uncomplete') {
        const restoring = reminderRepo.countDoneOwned(userId, unique);
        const current = reminderRepo.counts(userId);
        if (restoring > 0 && current.pending + restoring > REMINDER_LIMITS.pending) {
          throw AppError.badRequest(
            `未完成待办已达上限（${REMINDER_LIMITS.pending} 条），无法恢复 ${restoring} 条待办`,
          );
        }
        rows = reminderRepo.uncompleteMany(userId, unique, now);
        doneAt = null;
      } else if (action === 'pin') {
        rows = reminderRepo.pinMany(userId, unique, true, now);
        pinned = true;
      } else if (action === 'unpin') {
        rows = reminderRepo.pinMany(userId, unique, false, now);
        pinned = false;
      } else {
        rows = reminderRepo.removeMany(userId, unique);
      }
      return { rows, doneAt, pinned };
    });

    if (outcome.rows.length > 0) {
      publishReminderChange(userId, {
        kind: 'reminder-bulk',
        action,
        ids: outcome.rows.map((row) => row.id),
        ...(outcome.doneAt !== undefined ? { doneAt: outcome.doneAt } : {}),
        ...(outcome.pinned !== undefined ? { pinned: outcome.pinned } : {}),
      });
    }

    return { affected: outcome.rows.length };
  },

  create(userId: string, input: ReminderInput) {
    const title = input.title.trim().slice(0, 200);
    if (!title) throw AppError.badRequest('标题不能为空');

    const current = reminderRepo.counts(userId);
    if (current.pending >= REMINDER_LIMITS.pending) {
      throw AppError.badRequest(
        `未完成待办已达上限（${REMINDER_LIMITS.pending} 条），请先完成或删除部分待办`,
      );
    }
    if (current.pending + current.done >= REMINDER_LIMITS.total) {
      throw AppError.badRequest(
        `待办总数已达上限（${REMINDER_LIMITS.total} 条），请先清空已完成待办`,
      );
    }

    const row = reminderRepo.create({
      id: ulid(),
      userId,
      title,
      note: (input.note ?? '').trim().slice(0, 2000),
      dueAt: normalizeDue(input.dueAt ?? null),
      remindAt: normalizeDue(input.remindAt ?? null),
      pinned: input.pinned ?? false,
      now: nowMs(),
    });

    const created = toPublic(row);
    publishReminderChange(userId, { kind: 'reminder-created', reminder: created });
    return created;
  },

  update(userId: string, id: string, input: Partial<ReminderInput>) {
    const existing = reminderRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('提醒不存在');

    const title =
      input.title !== undefined ? input.title.trim().slice(0, 200) || existing.title : undefined;

    const dueAt = input.dueAt !== undefined ? normalizeDue(input.dueAt) : undefined;
    const remindAt = input.remindAt !== undefined ? normalizeDue(input.remindAt) : undefined;
    // 时间语义统一为 due_at ?? remind_at：只有实际生效时间变化才重置提醒状态
    const previousEffective = existing.due_at ?? existing.remind_at;
    const nextDue = dueAt !== undefined ? dueAt : existing.due_at;
    const nextRemind = remindAt !== undefined ? remindAt : existing.remind_at;
    const timeChanged = previousEffective !== (nextDue ?? nextRemind);

    const row = reminderRepo.update(
      id,
      {
        ...(title !== undefined ? { title } : {}),
        ...(input.note !== undefined ? { note: input.note.trim().slice(0, 2000) } : {}),
        ...(dueAt !== undefined ? { dueAt } : {}),
        ...(remindAt !== undefined ? { remindAt } : {}),
        ...(input.pinned !== undefined ? { pinned: input.pinned } : {}),
        // 改了提醒时间就允许重新提醒
        ...(timeChanged ? { notifiedAt: null } : {}),
      },
      nowMs(),
    );

    const updated = toPublic(row);
    publishReminderChange(userId, { kind: 'reminder-updated', reminder: updated });
    return updated;
  },

  toggle(userId: string, id: string) {
    const existing = reminderRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('提醒不存在');

    const now = nowMs();
    const completing = existing.done_at === null;
    if (!completing) {
      const current = reminderRepo.counts(userId);
      if (current.pending >= REMINDER_LIMITS.pending) {
        throw AppError.badRequest(
          `未完成待办已达上限（${REMINDER_LIMITS.pending} 条），请先完成或删除部分待办`,
        );
      }
    }

    const updated = toPublic(
      reminderRepo.update(
        id,
        {
          doneAt: completing ? now : null,
          // 恢复为未完成时清除已通知标记，让到点提醒按规则重新生效
          ...(completing ? {} : { notifiedAt: null }),
        },
        now,
      ),
    );
    publishReminderChange(userId, { kind: 'reminder-updated', reminder: updated });
    return updated;
  },

  remove(userId: string, id: string): void {
    const existing = reminderRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('提醒不存在');
    reminderRepo.remove(userId, id);
    publishReminderChange(userId, { kind: 'reminder-deleted', ids: [id] });
  },
};
