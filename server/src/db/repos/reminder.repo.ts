import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';
import type {
  DoneReminderCursor,
  PendingGroup,
  PendingReminderCursor,
} from '../../modules/reminders/cursor.js';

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
    group?: PendingGroup,
    offset = 0,
  ): ReminderRow[] {
    const params: Record<string, unknown> = {
      userId,
      limit,
      offset,
    };

    const groupWhere =
      group === 'due'
        ? 'AND (due_at IS NOT NULL OR remind_at IS NOT NULL)'
        : group === 'plain'
          ? 'AND due_at IS NULL AND remind_at IS NULL'
          : '';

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
         SELECT *, COALESCE(due_at, remind_at, 9007199254740991) AS sort_at
         FROM reminder
         WHERE user_id = @userId AND done_at IS NULL
         ${groupWhere}
       )
       SELECT * FROM pending
       ${cursorWhere}
       ORDER BY pinned DESC, sort_at ASC, created_at DESC, id ASC
       LIMIT @limit OFFSET @offset`,
    ).all(params);
  },

  /** 已完成分页：完成时间倒序 → id */
  listDonePage(
    userId: string,
    cursor: DoneReminderCursor | null,
    limit: number,
    offset = 0,
  ): ReminderRow[] {
    const params: Record<string, unknown> = { userId, limit, offset };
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
       LIMIT @limit OFFSET @offset`,
    ).all(params);
  },

  counts(
    userId: string,
    now = Date.now(),
  ): {
    pending: number;
    done: number;
    pendingDue: number;
    pendingPlain: number;
    pendingSoon: number;
  } {
    // 剩余不到 2 天（含已过期）的未完成待办，用于桌面进入时的弹窗提示
    const soonBefore = now + 2 * 24 * 60 * 60 * 1000;
    const row = stmt<
      [number, string],
      {
        pending: number;
        done: number;
        pendingDue: number;
        pendingPlain: number;
        pendingSoon: number;
      }
    >(
      `SELECT
         COALESCE(SUM(CASE WHEN done_at IS NULL THEN 1 ELSE 0 END), 0) AS pending,
         COALESCE(SUM(CASE WHEN done_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS done,
         COALESCE(SUM(CASE WHEN done_at IS NULL
           AND (due_at IS NOT NULL OR remind_at IS NOT NULL) THEN 1 ELSE 0 END), 0) AS pendingDue,
         COALESCE(SUM(CASE WHEN done_at IS NULL
           AND due_at IS NULL AND remind_at IS NULL THEN 1 ELSE 0 END), 0) AS pendingPlain,
         COALESCE(SUM(CASE WHEN done_at IS NULL
           AND COALESCE(due_at, remind_at) < ? THEN 1 ELSE 0 END), 0) AS pendingSoon
       FROM reminder
       WHERE user_id = ?`,
    ).get(soonBefore, userId);

    return {
      pending: row?.pending ?? 0,
      done: row?.done ?? 0,
      pendingDue: row?.pendingDue ?? 0,
      pendingPlain: row?.pendingPlain ?? 0,
      pendingSoon: row?.pendingSoon ?? 0,
    };
  },

  /** 清空全部已完成待办 */
  clearDone(userId: string): number {
    return stmt<[string]>('DELETE FROM reminder WHERE user_id = ? AND done_at IS NOT NULL').run(
      userId,
    ).changes;
  },

  /** 批量设为已完成 */
  completeMany(userId: string, ids: string[], now: number): ReminderRow[] {
    const rows: ReminderRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(',');
      rows.push(
        ...stmt<unknown[], ReminderRow>(
          `UPDATE reminder SET done_at = ?, updated_at = ?
           WHERE user_id = ? AND done_at IS NULL AND id IN (${placeholders})
           RETURNING *`,
        ).all(now, now, userId, ...chunk),
      );
    }
    return rows;
  },

  /** 批量恢复为未完成，同时清除已通知标记以便恢复后按规则重新提醒 */
  uncompleteMany(userId: string, ids: string[], now: number): ReminderRow[] {
    const rows: ReminderRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(',');
      rows.push(
        ...stmt<unknown[], ReminderRow>(
          `UPDATE reminder SET done_at = NULL, notified_at = NULL, updated_at = ?
           WHERE user_id = ? AND done_at IS NOT NULL AND id IN (${placeholders})
           RETURNING *`,
        ).all(now, userId, ...chunk),
      );
    }
    return rows;
  },

  /** 统计给定 id 中属于该用户且已完成的条数 */
  countDoneOwned(userId: string, ids: string[]): number {
    let total = 0;
    for (const chunk of chunkInternal(ids)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(',');
      const row = stmt<unknown[], { count: number }>(
        `SELECT COUNT(*) AS count FROM reminder
         WHERE user_id = ? AND done_at IS NOT NULL AND id IN (${placeholders})`,
      ).get(userId, ...chunk);
      total += row?.count ?? 0;
    }
    return total;
  },

  /** 批量置顶 / 取消置顶 */
  pinMany(userId: string, ids: string[], pinned: boolean, now: number): ReminderRow[] {
    const rows: ReminderRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(',');
      rows.push(
        ...stmt<unknown[], ReminderRow>(
          `UPDATE reminder SET pinned = ?, updated_at = ?
           WHERE user_id = ? AND id IN (${placeholders})
           RETURNING *`,
        ).all(pinned ? 1 : 0, now, userId, ...chunk),
      );
    }
    return rows;
  },

  /** 批量删除 */
  removeMany(userId: string, ids: string[]): ReminderRow[] {
    const rows: ReminderRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(',');
      rows.push(
        ...stmt<unknown[], ReminderRow>(
          `DELETE FROM reminder WHERE user_id = ? AND id IN (${placeholders})
           RETURNING *`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  listDue(now: number, limit: number): ReminderRow[] {
    return stmt<[number, number], ReminderRow>(
      `SELECT * FROM reminder
       WHERE done_at IS NULL
         AND notified_at IS NULL
         AND COALESCE(due_at, remind_at) IS NOT NULL
         AND COALESCE(due_at, remind_at) <= ?
       ORDER BY COALESCE(due_at, remind_at) ASC
       LIMIT ?`,
    ).all(now, limit);
  },

  /** 批量标记过旧提醒为已处理，避免停机积压阻塞新的实时提醒 */
  markStaleNotified(cutoff: number, now: number): number {
    return stmt<[number, number]>(
      `UPDATE reminder SET notified_at = ?
       WHERE done_at IS NULL AND notified_at IS NULL
         AND COALESCE(due_at, remind_at) IS NOT NULL
         AND COALESCE(due_at, remind_at) <= ?`,
    ).run(now, cutoff).changes;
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

  /** 发送通知失败时释放本次抢占，让下一轮调度可以重试 */
  releaseNotification(id: string, claimedAt: number): void {
    stmt<[string, number]>(
      `UPDATE reminder SET notified_at = NULL
       WHERE id = ? AND notified_at = ? AND done_at IS NULL`,
    ).run(id, claimedAt);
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
