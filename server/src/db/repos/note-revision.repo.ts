import { stmt } from '../client.js';

export interface NoteRevisionRow {
  id: string;
  user_id: string;
  note_id: string;
  title: string;
  content: string;
  size: number;
  created_at: number;
}

export const noteRevisionRepo = {
  insert(input: {
    id: string;
    userId: string;
    noteId: string;
    title: string;
    content: string;
    size: number;
    now: number;
  }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO note_revision (id, user_id, note_id, title, content, size, created_at)
       VALUES (@id, @userId, @noteId, @title, @content, @size, @now)`,
    ).run(input);

    // 每篇笔记只保留最近 20 版
    stmt<[string, string, string, string, number]>(
      `DELETE FROM note_revision
       WHERE user_id = ?
         AND note_id = ?
         AND id NOT IN (
           SELECT id FROM note_revision
           WHERE user_id = ? AND note_id = ?
           ORDER BY created_at DESC LIMIT ?
         )`,
    ).run(input.userId, input.noteId, input.userId, input.noteId, 20);
  },

  list(userId: string, noteId: string) {
    return stmt<[string, string], NoteRevisionRow>(
      `SELECT id, user_id, note_id, title, size, created_at, '' AS content
       FROM note_revision
       WHERE user_id = ? AND note_id = ?
       ORDER BY created_at DESC`,
    ).all(userId, noteId);
  },

  findOwned(userId: string, id: string): NoteRevisionRow | null {
    return (
      stmt<[string, string], NoteRevisionRow>(
        'SELECT * FROM note_revision WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  removeByNote(userId: string, noteId: string): number {
    return stmt<[string, string]>(
      'DELETE FROM note_revision WHERE user_id = ? AND note_id = ?',
    ).run(userId, noteId).changes;
  },
};
