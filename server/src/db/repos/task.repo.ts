import { stmt } from '../client.js';

export type TaskRowStatus = 'queued' | 'running' | 'done' | 'error' | 'cancelled' | 'interrupted';

export interface TaskRow {
  id: string;
  user_id: string;
  app: string;
  type: string;
  title: string;
  detail: string;
  status: TaskRowStatus;
  files_done: number;
  files_total: number | null;
  bytes_done: number;
  bytes_total: number | null;
  items_done: number;
  items_total: number | null;
  error: string;
  result: string | null;
  created_at: number;
  started_at: number | null;
  finished_at: number | null;
}

export interface TaskWriteInput {
  id: string;
  userId: string;
  app: string;
  type: string;
  title: string;
  detail: string;
  status: TaskRowStatus;
  filesDone: number;
  filesTotal: number | null;
  bytesDone: number;
  bytesTotal: number | null;
  itemsDone: number;
  itemsTotal: number | null;
  error: string;
  result: string | null;
  createdAt: number;
  startedAt: number | null;
  finishedAt: number | null;
}

export const taskRepo = {
  insert(input: TaskWriteInput): void {
    stmt<
      [
        string,
        string,
        string,
        string,
        string,
        string,
        TaskRowStatus,
        number,
        number | null,
        number,
        number | null,
        number,
        number | null,
        string,
        string | null,
        number,
        number | null,
        number | null,
      ]
    >(
      `INSERT INTO task (
         id, user_id, app, type, title, detail, status,
         files_done, files_total, bytes_done, bytes_total,
         items_done, items_total, error, result,
         created_at, started_at, finished_at
       ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
    ).run(
      input.id,
      input.userId,
      input.app,
      input.type,
      input.title,
      input.detail,
      input.status,
      input.filesDone,
      input.filesTotal,
      input.bytesDone,
      input.bytesTotal,
      input.itemsDone,
      input.itemsTotal,
      input.error,
      input.result,
      input.createdAt,
      input.startedAt,
      input.finishedAt,
    );
  },

  update(input: TaskWriteInput): void {
    stmt<
      [
        string,
        string,
        string,
        TaskRowStatus,
        number,
        number | null,
        number,
        number | null,
        number,
        number | null,
        string,
        string | null,
        string | null,
        number | null,
        number | null,
        string,
        string,
      ]
    >(
      `UPDATE task SET
         app = ?, type = ?, title = ?, status = ?,
         files_done = ?, files_total = ?, bytes_done = ?, bytes_total = ?,
         items_done = ?, items_total = ?, detail = ?, error = ?,
         result = ?, started_at = ?, finished_at = ?
       WHERE id = ? AND user_id = ?`,
    ).run(
      input.app,
      input.type,
      input.title,
      input.status,
      input.filesDone,
      input.filesTotal,
      input.bytesDone,
      input.bytesTotal,
      input.itemsDone,
      input.itemsTotal,
      input.detail,
      input.error,
      input.result,
      input.startedAt,
      input.finishedAt,
      input.id,
      input.userId,
    );
  },

  list(userId: string, limit: number): TaskRow[] {
    return stmt<[string, number], TaskRow>(
      `SELECT * FROM task
       WHERE user_id = ?
       ORDER BY created_at DESC
       LIMIT ?`,
    ).all(userId, limit);
  },

  find(userId: string, id: string): TaskRow | null {
    return (
      stmt<[string, string], TaskRow>('SELECT * FROM task WHERE user_id = ? AND id = ?').get(
        userId,
        id,
      ) ?? null
    );
  },

  markInterrupted(now: number): number {
    return stmt<[number]>(
      `UPDATE task
       SET status = 'interrupted', finished_at = ?
       WHERE status IN ('queued', 'running')`,
    ).run(now).changes;
  },

  clearFinished(userId: string): number {
    return stmt<[string]>(
      `DELETE FROM task
       WHERE user_id = ?
         AND status IN ('done', 'error', 'cancelled', 'interrupted')`,
    ).run(userId).changes;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM task WHERE user_id = ? AND id = ?').run(userId, id)
      .changes;
  },

  /** 每个用户只保留最近的一批任务，避免历史无限增长 */
  trim(userId: string, keep: number): void {
    stmt<[string, string, number]>(
      `DELETE FROM task
       WHERE user_id = ?
         AND id NOT IN (
           SELECT id FROM task WHERE user_id = ? ORDER BY created_at DESC LIMIT ?
         )`,
    ).run(userId, userId, keep);
  },
};
