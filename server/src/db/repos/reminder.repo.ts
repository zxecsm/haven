import { stmt } from '../client.js';
import type { DoneReminderCursor, PendingReminderCursor } from '../../modules/reminders/cursor.js';

export interface ReminderRow {
  id: string;
  user_id: string;
  title: string;
  note: string;
  due_at: number | null;
  remind_at: number | null;
  done_at: number | null;
  notified_at: number | null;
  pinned: number;
  created_at: number;
  updated_at: number;
}

export const reminderRepo = {
  /** 未完成分页：置顶 → 截止时间（无时间最后）→ 创建时间倒序 → id */
  listPendingPage(
    userId: string,
    cursor: PendingReminderCursor | null,
    limit: number,
  ): ReminderRow[] {
    const params: Record<string, unknown> = {
      userId,
      limit,
      maxTime: Number.MAX_SAFE_INTEGER,
    };

    let cursorWhere = '';
    if (cursor) {
      params.p = cursor.p;
      params.t = cursor.t;
      params.c = cursor.c;
      params.id = cursor.id;
      cursorWhere = `WHERE pinned < @p
          OR (pinned = @p AND sort_at > @t)
          OR (pinned = @p AND sort_at = @t AND created_at < @c)
          OR (pinned = @p AND sort_at = @t AND created_at = @c AND id > @id)`;
    }

    return stmt<Record<string, unknown>, ReminderRow>(
      `WITH pending AS (
         SELECT *, COALESCE(due_at, remind_at, @maxTime) AS sort_at
         FROM reminder
         WHERE user_id = @userId AND done_at IS NULL
       )
       SELECT * FROM pending
       ${cursorWhere}
       ORDER BY pinned DESC, sort_at ASC, created_at DESC, id ASC
       LIMIT @limit`,
    ).all(params);
  },

  /** 已完成分页：完成时间倒序 → id */
  listDonePage(userId: string, cursor: DoneReminderCursor | null, limit: number): ReminderRow[] {
    const params: Record<string, unknown> = { userId, limit };
    let cursorWhere = '';
    if (cursor) {
      params.d = cursor.d;
      params.id = cursor.id;
      cursorWhere = 'AND (done_at < @d OR (done_at = @d AND id > @id))';
    }

    return stmt<Record<string, unknown>, ReminderRow>(
      `SELECT * FROM reminder
       WHERE user_id = @userId AND done_at IS NOT NULL
       ${cursorWhere}
       ORDER BY done_at DESC, id ASC
       LIMIT @limit`,
    ).all(params);
  },

  counts(userId: string): { pending: number; done: number } {
    const rows = stmt<[string], { done: number; total: number }>(
      `SELECT (done_at IS NOT NULL) AS done, COUNT(*) AS total
       FROM reminder
       WHERE user_id = ?
       GROUP BY done`,
    ).all(userId);

    const pending = rows.find((row) => row.done === 0)?.total ?? 0;
    const done = rows.find((row) => row.done === 1)?.total ?? 0;
    return { pending, done };
  },

  /** 清空全部已完成待办 */
  clearDone(userId: string): number {
    return stmt<[string]>('DELETE FROM reminder WHERE user_id = ? AND done_at IS NOT NULL').run(
      userId,
    ).changes;
  },

  /** 批量设为已完成 */
  completeMany(userId: string, ids: string[], now: number): ReminderRow[] {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => '?').join(',');
    return stmt<unknown[], ReminderRow>(
      `UPDATE reminder SET done_at = ?, updated_at = ?
       WHERE user_id = ? AND done_at IS NULL AND id IN (${placeholders})
       RETURNING *`,
    ).all(now, now, userId, ...ids);
  },

  /** 批量恢复为未完成 */
  uncompleteMany(userId: string, ids: string[], now: number): ReminderRow[] {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => '?').join(',');
    return stmt<unknown[], ReminderRow>(
      `UPDATE reminder SET done_at = NULL, updated_at = ?
       WHERE user_id = ? AND done_at IS NOT NULL AND id IN (${placeholders})
       RETURNING *`,
    ).all(now, userId, ...ids);
  },

  /** 批量置顶 / 取消置顶 */
  pinMany(userId: string, ids: string[], pinned: boolean, now: number): ReminderRow[] {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => '?').join(',');
    return stmt<unknown[], ReminderRow>(
      `UPDATE reminder SET pinned = ?, updated_at = ?
       WHERE user_id = ? AND id IN (${placeholders})
       RETURNING *`,
    ).all(pinned ? 1 : 0, now, userId, ...ids);
  },

  /** 批量删除 */
  removeMany(userId: string, ids: string[]): ReminderRow[] {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => '?').join(',');
    return stmt<unknown[], ReminderRow>(
      `DELETE FROM reminder WHERE user_id = ? AND id IN (${placeholders})
       RETURNING *`,
    ).all(userId, ...ids);
  },

  listDue(now: number, limit: number): ReminderRow[] {
    return stmt<[number, number], ReminderRow>(
      `SELECT * FROM reminder
       WHERE done_at IS NULL
         AND notified_at IS NULL
         AND COALESCE(remind_at, due_at) IS NOT NULL
         AND COALESCE(remind_at, due_at) <= ?
       ORDER BY COALESCE(remind_at, due_at) ASC
       LIMIT ?`,
    ).all(now, limit);
  },

  /** 先抢占再发通知，避免服务重启或并发时重复发送 */
  claimNotification(id: string, now: number): boolean {
    return (
      stmt<[number, string]>(
        `UPDATE reminder SET notified_at = ?
         WHERE id = ? AND notified_at IS NULL AND done_at IS NULL`,
      ).run(now, id).changes > 0
    );
  },

  findOwned(userId: string, id: string): ReminderRow | null {
    return (
      stmt<[string, string], ReminderRow>(
        'SELECT * FROM reminder WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    title: string;
    note: string;
    dueAt: number | null;
    remindAt: number | null;
    pinned: boolean;
    now: number;
  }): ReminderRow {
    const row = stmt<Record<string, unknown>, ReminderRow>(
      `INSERT INTO reminder
         (id, user_id, title, note, due_at, remind_at, pinned, created_at, updated_at)
       VALUES
         (@id, @userId, @title, @note, @dueAt, @remindAt, @pinned, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      title: input.title,
      note: input.note,
      dueAt: input.dueAt,
      remindAt: input.remindAt,
      pinned: input.pinned ? 1 : 0,
      now: input.now,
    });

    if (!row) throw new Error('创建提醒失败');
    return row;
  },

  update(
    id: string,
    patch: {
      title?: string;
      note?: string;
      dueAt?: number | null;
      remindAt?: number | null;
      doneAt?: number | null;
      notifiedAt?: number | null;
      pinned?: boolean;
    },
    now: number,
  ): ReminderRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.title !== undefined) {
      sets.push('title = ?');
      values.push(patch.title);
    }
    if (patch.note !== undefined) {
      sets.push('note = ?');
      values.push(patch.note);
    }
    if (patch.dueAt !== undefined) {
      sets.push('due_at = ?');
      values.push(patch.dueAt);
    }
    if (patch.remindAt !== undefined) {
      sets.push('remind_at = ?');
      values.push(patch.remindAt);
    }
    if (patch.doneAt !== undefined) {
      sets.push('done_at = ?');
      values.push(patch.doneAt);
    }
    if (patch.notifiedAt !== undefined) {
      sets.push('notified_at = ?');
      values.push(patch.notifiedAt);
    }
    if (patch.pinned !== undefined) {
      sets.push('pinned = ?');
      values.push(patch.pinned ? 1 : 0);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], ReminderRow>(
      `UPDATE reminder SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新提醒失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM reminder WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },
};
