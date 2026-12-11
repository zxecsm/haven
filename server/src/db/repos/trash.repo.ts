import { stmt } from '../client.js';

export interface TrashRow {
  id: string;
  user_id: string;
  original_path: string;
  trash_path: string;
  name: string;
  kind: 'file' | 'dir';
  size: number;
  deleted_at: number;
}

export interface CreateTrashInput {
  id: string;
  userId: string;
  originalPath: string;
  trashPath: string;
  name: string;
  kind: 'file' | 'dir';
  size: number;
  deletedAt: number;
}

export const trashRepo = {
  insert(input: CreateTrashInput): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO file_trash
         (id, user_id, original_path, trash_path, name, kind, size, deleted_at)
       VALUES
         (@id, @userId, @originalPath, @trashPath, @name, @kind, @size, @deletedAt)`,
    ).run({
      id: input.id,
      userId: input.userId,
      originalPath: input.originalPath,
      trashPath: input.trashPath,
      name: input.name,
      kind: input.kind,
      size: input.size,
      deletedAt: input.deletedAt,
    });
  },

  listByUser(userId: string): TrashRow[] {
    return stmt<[string], TrashRow>(
      'SELECT * FROM file_trash WHERE user_id = ? ORDER BY deleted_at DESC',
    ).all(userId);
  },

  listPage(userId: string, limit: number, offset: number): TrashRow[] {
    return stmt<[string, number, number], TrashRow>(
      `SELECT * FROM file_trash
       WHERE user_id = ?
       ORDER BY deleted_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
  },

  listAfter(userId: string, limit: number, cursor: { deletedAt: number; id: string }): TrashRow[] {
    return stmt<[string, number, number, string, number], TrashRow>(
      `SELECT * FROM file_trash
       WHERE user_id = ?
         AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
       ORDER BY deleted_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.deletedAt, cursor.deletedAt, cursor.id, limit);
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM file_trash WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  findOwned(userId: string, id: string): TrashRow | null {
    return (
      stmt<[string, string], TrashRow>('SELECT * FROM file_trash WHERE user_id = ? AND id = ?').get(
        userId,
        id,
      ) ?? null
    );
  },

  deleteById(userId: string, id: string): void {
    stmt<[string, string]>('DELETE FROM file_trash WHERE user_id = ? AND id = ?').run(userId, id);
  },

  deleteAllByUser(userId: string): void {
    stmt<[string]>('DELETE FROM file_trash WHERE user_id = ?').run(userId);
  },
};
