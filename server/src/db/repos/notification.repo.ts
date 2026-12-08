import { stmt } from '../client.js';

export interface NotificationRow {
  id: string;
  user_id: string;
  kind: string;
  title: string;
  body: string;
  app: string;
  payload: string;
  dedupe_key: string;
  ref_type: string;
  ref_id: string;
  read_at: number | null;
  created_at: number;
  updated_at: number;
}

export interface NotificationCursor {
  updatedAt: number;
  id: string;
}

function listUnread(userId: string, limit: number, cursor?: NotificationCursor): NotificationRow[] {
  if (cursor) {
    return stmt<[string, number, number, string, number], NotificationRow>(
      `SELECT * FROM notification
       WHERE user_id = ? AND read_at IS NULL
         AND (updated_at < ? OR (updated_at = ? AND id < ?))
       ORDER BY updated_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.updatedAt, cursor.updatedAt, cursor.id, limit);
  }
  return stmt<[string, number], NotificationRow>(
    `SELECT * FROM notification
     WHERE user_id = ? AND read_at IS NULL
     ORDER BY updated_at DESC, id DESC
     LIMIT ?`,
  ).all(userId, limit);
}

function listRead(userId: string, limit: number, cursor?: NotificationCursor): NotificationRow[] {
  if (cursor) {
    return stmt<[string, number, number, string, number], NotificationRow>(
      `SELECT * FROM notification
       WHERE user_id = ? AND read_at IS NOT NULL
         AND (updated_at < ? OR (updated_at = ? AND id < ?))
       ORDER BY updated_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.updatedAt, cursor.updatedAt, cursor.id, limit);
  }
  return stmt<[string, number], NotificationRow>(
    `SELECT * FROM notification
     WHERE user_id = ? AND read_at IS NOT NULL
     ORDER BY updated_at DESC, id DESC
     LIMIT ?`,
  ).all(userId, limit);
}

export const notificationRepo = {
  listUnread,
  listRead,

  count(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM notification WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  /** 每用户最多保留 keep 条：先删最旧的已读，再删最旧的未读 */
  trim(userId: string, keep: number): number {
    let excess = notificationRepo.count(userId) - keep;
    if (excess <= 0) return 0;

    let removed = 0;
    const removedRead = stmt<[string, number]>(
      `DELETE FROM notification
       WHERE id IN (
         SELECT id FROM notification
         WHERE user_id = ? AND read_at IS NOT NULL
         ORDER BY updated_at ASC, id ASC
         LIMIT ?
       )`,
    ).run(userId, excess).changes;
    removed += removedRead;
    excess -= removedRead;
    if (excess <= 0) return removed;

    removed += stmt<[string, number]>(
      `DELETE FROM notification
         WHERE id IN (
           SELECT id FROM notification
           WHERE user_id = ? AND read_at IS NULL
           ORDER BY updated_at ASC, id ASC
           LIMIT ?
         )`,
    ).run(userId, excess).changes;
    return removed;
  },

  unreadCount(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM notification WHERE user_id = ? AND read_at IS NULL',
      ).get(userId)?.total ?? 0
    );
  },

  findUnreadByDedupe(userId: string, dedupeKey: string): NotificationRow | null {
    if (!dedupeKey) return null;
    return (
      stmt<[string, string], NotificationRow>(
        `SELECT * FROM notification
         WHERE user_id = ? AND dedupe_key = ? AND read_at IS NULL
         ORDER BY updated_at DESC
         LIMIT 1`,
      ).get(userId, dedupeKey) ?? null
    );
  },

  insert(input: {
    id: string;
    userId: string;
    kind: string;
    title: string;
    body: string;
    app: string;
    payload: string;
    dedupeKey: string;
    refType: string;
    refId: string;
    now: number;
  }): NotificationRow {
    const row = stmt<Record<string, unknown>, NotificationRow>(
      `INSERT INTO notification (
         id, user_id, kind, title, body, app, payload, dedupe_key, ref_type, ref_id,
         read_at, created_at, updated_at
       )
       VALUES (
         @id, @userId, @kind, @title, @body, @app, @payload, @dedupeKey, @refType, @refId,
         NULL, @now, @now
       )
       RETURNING *`,
    ).get(input);

    if (!row) throw new Error('创建通知失败');
    return row;
  },

  updateUnread(input: {
    id: string;
    kind: string;
    title: string;
    body: string;
    app: string;
    payload: string;
    refType: string;
    refId: string;
    now: number;
  }): NotificationRow {
    const row = stmt<Record<string, unknown>, NotificationRow>(
      `UPDATE notification
       SET kind = @kind, title = @title, body = @body, app = @app, payload = @payload,
           ref_type = @refType, ref_id = @refId, updated_at = @now
       WHERE id = @id AND read_at IS NULL
       RETURNING *`,
    ).get(input);

    if (!row) throw new Error('更新通知失败');
    return row;
  },

  markRead(id: string, userId: string, now: number): number {
    return stmt<[number, string, string]>(
      'UPDATE notification SET read_at = ? WHERE id = ? AND user_id = ? AND read_at IS NULL',
    ).run(now, id, userId).changes;
  },

  markAll(userId: string, now: number): number {
    return stmt<[number, string]>(
      'UPDATE notification SET read_at = ? WHERE user_id = ? AND read_at IS NULL',
    ).run(now, userId).changes;
  },

  markKind(userId: string, kind: string, now: number): number {
    return stmt<[number, string, string]>(
      'UPDATE notification SET read_at = ? WHERE user_id = ? AND kind = ? AND read_at IS NULL',
    ).run(now, userId, kind).changes;
  },

  markRef(userId: string, kind: string, refId: string, now: number): number {
    return stmt<[number, string, string, string]>(
      `UPDATE notification SET read_at = ?
       WHERE user_id = ? AND kind = ? AND ref_id = ? AND read_at IS NULL`,
    ).run(now, userId, kind, refId).changes;
  },

  remove(id: string, userId: string): number {
    return stmt<[string, string]>('DELETE FROM notification WHERE id = ? AND user_id = ?').run(
      id,
      userId,
    ).changes;
  },

  clear(userId: string): number {
    return stmt<[string]>('DELETE FROM notification WHERE user_id = ?').run(userId).changes;
  },

  /** 只保留最新一条时清理同类历史记录（剪贴板等单槽位提醒） */
  clearKind(userId: string, kind: string): number {
    return stmt<[string, string]>('DELETE FROM notification WHERE user_id = ? AND kind = ?').run(
      userId,
      kind,
    ).changes;
  },
};
