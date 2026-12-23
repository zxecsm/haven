import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export interface ImageHostRow {
  id: string;
  user_id: string;
  title: string;
  path: string;
  mime: string;
  width: number;
  height: number;
  size: number;
  created_at: number;
  deleted_at: number | null;
}

export interface ImageListCursor {
  createdAt: number;
  id: string;
}

export interface ImageTrashCursor {
  deletedAt: number;
  id: string;
}

export const imageRepo = {
  listPage(
    userId: string,
    limit: number,
    offset: number,
  ): { items: ImageHostRow[]; total: number } {
    const items = stmt<[string, number, number], ImageHostRow>(
      `SELECT * FROM image_host
       WHERE user_id = ? AND deleted_at IS NULL
       ORDER BY created_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
    const total =
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM image_host WHERE user_id = ? AND deleted_at IS NULL',
      ).get(userId)?.total ?? 0;
    return { items, total };
  },

  listAfter(userId: string, cursor: ImageListCursor, limit: number): ImageHostRow[] {
    return stmt<[string, number, number, string, number], ImageHostRow>(
      `SELECT * FROM image_host
       WHERE user_id = ? AND deleted_at IS NULL
         AND (created_at < ? OR (created_at = ? AND id < ?))
       ORDER BY created_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.createdAt, cursor.createdAt, cursor.id, limit);
  },

  listTrashPage(
    userId: string,
    limit: number,
    offset: number,
  ): { items: ImageHostRow[]; total: number } {
    const items = stmt<[string, number, number], ImageHostRow>(
      `SELECT * FROM image_host
       WHERE user_id = ? AND deleted_at IS NOT NULL
       ORDER BY deleted_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
    const total =
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0;
    return { items, total };
  },

  listTrashAfter(userId: string, cursor: ImageTrashCursor, limit: number): ImageHostRow[] {
    return stmt<[string, number, number, string, number], ImageHostRow>(
      `SELECT * FROM image_host
       WHERE user_id = ? AND deleted_at IS NOT NULL
         AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
       ORDER BY deleted_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.deletedAt, cursor.deletedAt, cursor.id, limit);
  },

  countActive(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM image_host WHERE user_id = ? AND deleted_at IS NULL',
      ).get(userId)?.total ?? 0
    );
  },

  countTrash(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0
    );
  },

  /** 配额统计包含回收站，防止通过回收站绕过数量上限 */
  countByOwner(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM image_host WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  listByUser(userId: string): ImageHostRow[] {
    return stmt<[string], ImageHostRow>(
      'SELECT * FROM image_host WHERE user_id = ? AND deleted_at IS NULL ORDER BY created_at DESC, id DESC',
    ).all(userId);
  },

  find(id: string): ImageHostRow | null {
    return (
      stmt<[string], ImageHostRow>(
        'SELECT * FROM image_host WHERE id = ? AND deleted_at IS NULL',
      ).get(id) ?? null
    );
  },

  findAny(id: string): ImageHostRow | null {
    return stmt<[string], ImageHostRow>('SELECT * FROM image_host WHERE id = ?').get(id) ?? null;
  },

  findOwned(userId: string, id: string): ImageHostRow | null {
    return (
      stmt<[string, string], ImageHostRow>(
        'SELECT * FROM image_host WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
      ).get(userId, id) ?? null
    );
  },

  findAnyOwned(userId: string, id: string): ImageHostRow | null {
    return (
      stmt<[string, string], ImageHostRow>(
        'SELECT * FROM image_host WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  findByOwnerAndPath(userId: string, path: string): ImageHostRow | null {
    return (
      stmt<[string, string], ImageHostRow>(
        `SELECT * FROM image_host
         WHERE user_id = ? AND path = ? AND deleted_at IS NULL
         ORDER BY created_at LIMIT 1`,
      ).get(userId, path) ?? null
    );
  },

  /** 包含回收站记录，用于同内容重新上传时恢复旧图片 */
  findAnyByOwnerAndPath(userId: string, path: string): ImageHostRow | null {
    return (
      stmt<[string, string], ImageHostRow>(
        `SELECT * FROM image_host
         WHERE user_id = ? AND path = ?
         ORDER BY created_at DESC, id DESC LIMIT 1`,
      ).get(userId, path) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    title: string;
    path: string;
    mime: string;
    width: number;
    height: number;
    size: number;
    now: number;
  }): ImageHostRow {
    const row = stmt<Record<string, unknown>, ImageHostRow>(
      `INSERT INTO image_host (id, user_id, title, path, mime, width, height, size, created_at)
       VALUES (@id, @userId, @title, @path, @mime, @width, @height, @size, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      title: input.title,
      path: input.path,
      mime: input.mime,
      width: input.width,
      height: input.height,
      size: input.size,
      now: input.now,
    });

    if (!row) throw new Error('保存图片失败');
    return row;
  },

  findOwnedMany(userId: string, ids: string[]): string[] {
    const found: string[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      found.push(
        ...stmt<string[], { id: string }>(
          `SELECT id FROM image_host
           WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
        )
          .all(userId, ...chunk)
          .map((row) => row.id),
      );
    }
    return found;
  },

  findAnyOwnedMany(userId: string, ids: string[]): string[] {
    const found: string[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      found.push(
        ...stmt<string[], { id: string }>(
          `SELECT id FROM image_host WHERE user_id = ? AND id IN (${placeholders})`,
        )
          .all(userId, ...chunk)
          .map((row) => row.id),
      );
    }
    return found;
  },

  softDeleteMany(userId: string, ids: string[], now: number): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE image_host SET deleted_at = ?
         WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
      ).run(now, userId, ...chunk).changes;
    }
    return count;
  },

  restoreMany(userId: string, ids: string[]): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE image_host SET deleted_at = NULL
         WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})`,
      ).run(userId, ...chunk).changes;
    }
    return count;
  },

  purgeMany(userId: string, ids: string[]): ImageHostRow[] {
    const rows: ImageHostRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], ImageHostRow>(
          `DELETE FROM image_host
           WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})
           RETURNING *`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  softDelete(userId: string, id: string, now: number): number {
    return stmt<[number, string, string]>(
      'UPDATE image_host SET deleted_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
    ).run(now, userId, id).changes;
  },

  restore(userId: string, id: string): number {
    return stmt<[string, string]>(
      'UPDATE image_host SET deleted_at = NULL WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL',
    ).run(userId, id).changes;
  },

  /** 恢复回收站图片并更新本次上传的元数据 */
  revive(
    userId: string,
    id: string,
    patch: { title: string; mime: string; width: number; height: number; size: number },
  ): number {
    return stmt<[string, string, number, number, number, string, string]>(
      `UPDATE image_host
       SET deleted_at = NULL, title = ?, mime = ?, width = ?, height = ?, size = ?
       WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL`,
    ).run(patch.title, patch.mime, patch.width, patch.height, patch.size, userId, id).changes;
  },

  purge(userId: string, id: string): ImageHostRow | null {
    return (
      stmt<[string, string], ImageHostRow>(
        `DELETE FROM image_host
         WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL
         RETURNING *`,
      ).get(userId, id) ?? null
    );
  },

  emptyTrash(userId: string): ImageHostRow[] {
    return stmt<[string], ImageHostRow>(
      'DELETE FROM image_host WHERE user_id = ? AND deleted_at IS NOT NULL RETURNING *',
    ).all(userId);
  },
};
