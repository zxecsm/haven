import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export interface FileFavoriteRow {
  id: string;
  user_id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  created_at: number;
}

export interface FileHistoryRow {
  id: string;
  user_id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  opened_at: number;
}

export interface FileShareRow {
  id: string;
  user_id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  token: string;
  expires_at: number | null;
  created_at: number;
  last_access_at: number | null;
  downloads: number;
}

export interface FileDraftRow {
  user_id: string;
  path: string;
  content: string;
  size: number;
  updated_at: number;
}

export interface FileRevisionRow {
  id: string;
  user_id: string;
  path: string;
  name: string;
  content: string;
  size: number;
  created_at: number;
}

export const fileFavoriteRepo = {
  listByUser(userId: string): FileFavoriteRow[] {
    return stmt<[string], FileFavoriteRow>(
      'SELECT * FROM file_favorite WHERE user_id = ? ORDER BY created_at DESC, id DESC',
    ).all(userId);
  },

  findByPath(userId: string, path: string): FileFavoriteRow | null {
    return (
      stmt<[string, string], FileFavoriteRow>(
        'SELECT * FROM file_favorite WHERE user_id = ? AND path = ?',
      ).get(userId, path) ?? null
    );
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM file_favorite WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  insert(input: {
    id: string;
    userId: string;
    path: string;
    name: string;
    kind: 'file' | 'dir';
    now: number;
  }): FileFavoriteRow {
    const row = stmt<Record<string, unknown>, FileFavoriteRow>(
      `INSERT INTO file_favorite (id, user_id, path, name, kind, created_at)
       VALUES (@id, @userId, @path, @name, @kind, @now)
       ON CONFLICT (user_id, path) DO UPDATE SET name = excluded.name, kind = excluded.kind
       RETURNING *`,
    ).get(input);
    if (!row) throw new Error('收藏失败');
    return row;
  },

  remove(userId: string, path: string): number {
    return stmt<[string, string]>('DELETE FROM file_favorite WHERE user_id = ? AND path = ?').run(
      userId,
      path,
    ).changes;
  },

  removeByIds(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    if (unique.length === 0) return 0;
    let changes = 0;
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<string[]>(
        `DELETE FROM file_favorite WHERE user_id = ? AND id IN (${placeholders})`,
      ).run(userId, ...chunk).changes;
    }
    return changes;
  },

  clear(userId: string): number {
    return stmt<[string]>('DELETE FROM file_favorite WHERE user_id = ?').run(userId).changes;
  },
};

export const fileHistoryRepo = {
  listByUser(userId: string, limit = 50): FileHistoryRow[] {
    return stmt<[string, number], FileHistoryRow>(
      'SELECT * FROM file_history WHERE user_id = ? ORDER BY opened_at DESC, id DESC LIMIT ?',
    ).all(userId, limit);
  },

  upsert(input: {
    id: string;
    userId: string;
    path: string;
    name: string;
    kind: 'file' | 'dir';
    now: number;
    limit?: number;
  }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO file_history (id, user_id, path, name, kind, opened_at)
       VALUES (@id, @userId, @path, @name, @kind, @now)
       ON CONFLICT (user_id, path)
       DO UPDATE SET name = excluded.name, kind = excluded.kind, opened_at = excluded.opened_at`,
    ).run(input);

    // 每个用户只保留最近 N 条
    stmt<[string, string, number]>(
      `DELETE FROM file_history
       WHERE user_id = ?
         AND id NOT IN (
           SELECT id FROM file_history WHERE user_id = ? ORDER BY opened_at DESC LIMIT ?
         )`,
    ).run(input.userId, input.userId, Math.max(1, input.limit ?? 100));
  },

  removeByIds(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    if (unique.length === 0) return 0;
    let changes = 0;
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<string[]>(
        `DELETE FROM file_history WHERE user_id = ? AND id IN (${placeholders})`,
      ).run(userId, ...chunk).changes;
    }
    return changes;
  },

  clear(userId: string): number {
    return stmt<[string]>('DELETE FROM file_history WHERE user_id = ?').run(userId).changes;
  },
};

export const fileDraftRepo = {
  find(userId: string, path: string): FileDraftRow | null {
    return (
      stmt<[string, string], FileDraftRow>(
        'SELECT * FROM file_draft WHERE user_id = ? AND path = ?',
      ).get(userId, path) ?? null
    );
  },

  save(input: { userId: string; path: string; content: string; size: number; now: number }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO file_draft (user_id, path, content, size, updated_at)
       VALUES (@userId, @path, @content, @size, @now)
       ON CONFLICT (user_id, path)
       DO UPDATE SET content = excluded.content, size = excluded.size, updated_at = excluded.updated_at`,
    ).run(input);
  },

  remove(userId: string, path: string): number {
    return stmt<[string, string]>('DELETE FROM file_draft WHERE user_id = ? AND path = ?').run(
      userId,
      path,
    ).changes;
  },

  /** 删除某个路径以及它作为目录时下面所有子路径的草稿 */
  removeByPathTree(userId: string, path: string): number {
    return stmt<[string, string, string, string]>(
      `DELETE FROM file_draft
       WHERE user_id = ?
         AND (path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`,
    ).run(userId, path, path, path).changes;
  },
};

export const fileRevisionRepo = {
  insert(input: {
    id: string;
    userId: string;
    path: string;
    name: string;
    content: string;
    size: number;
    now: number;
  }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO file_revision (id, user_id, path, name, content, size, created_at)
       VALUES (@id, @userId, @path, @name, @content, @size, @now)`,
    ).run(input);

    // 每个文件只保留最近 20 版
    stmt<[string, string, string, string, number]>(
      `DELETE FROM file_revision
       WHERE user_id = ?
         AND path = ?
         AND id NOT IN (
           SELECT id FROM file_revision
           WHERE user_id = ? AND path = ?
           ORDER BY created_at DESC LIMIT ?
         )`,
    ).run(input.userId, input.path, input.userId, input.path, 20);
  },

  list(userId: string, path: string) {
    return stmt<[string, string], FileRevisionRow>(
      `SELECT id, user_id, path, name, size, created_at, '' AS content
       FROM file_revision
       WHERE user_id = ? AND path = ?
       ORDER BY created_at DESC`,
    ).all(userId, path);
  },

  findOwned(userId: string, id: string): FileRevisionRow | null {
    return (
      stmt<[string, string], FileRevisionRow>(
        'SELECT * FROM file_revision WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  /** 当前用户有历史记录的所有路径 */
  listPaths(userId: string): string[] {
    return stmt<[string], { path: string }>(
      'SELECT DISTINCT path FROM file_revision WHERE user_id = ?',
    )
      .all(userId)
      .map((row) => row.path);
  },

  removeByPath(userId: string, path: string): number {
    return stmt<[string, string]>('DELETE FROM file_revision WHERE user_id = ? AND path = ?').run(
      userId,
      path,
    ).changes;
  },

  removeAll(userId: string, path: string): number {
    return stmt<[string, string]>('DELETE FROM file_revision WHERE user_id = ? AND path = ?').run(
      userId,
      path,
    ).changes;
  },

  /** 删除某个路径以及它作为目录时下面所有子路径的历史版本 */
  removeByPathTree(userId: string, path: string): number {
    return stmt<[string, string, string, string]>(
      `DELETE FROM file_revision
       WHERE user_id = ?
         AND (path = ? OR substr(path, 1, length(?) + 1) = ? || '/')`,
    ).run(userId, path, path, path).changes;
  },
};
