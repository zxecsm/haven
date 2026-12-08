import { stmt } from '../client.js';

export interface NoteDraftRow {
  user_id: string;
  note_id: string;
  title: string;
  content: string;
  tags_text: string;
  updated_at: number;
}

export const noteDraftRepo = {
  find(userId: string, noteId: string): NoteDraftRow | null {
    return (
      stmt<[string, string], NoteDraftRow>(
        'SELECT * FROM note_draft WHERE user_id = ? AND note_id = ?',
      ).get(userId, noteId) ?? null
    );
  },

  save(input: {
    userId: string;
    noteId: string;
    title: string;
    content: string;
    tagsText: string;
    now: number;
  }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO note_draft (user_id, note_id, title, content, tags_text, updated_at)
       VALUES (@userId, @noteId, @title, @content, @tagsText, @now)
       ON CONFLICT (user_id, note_id)
       DO UPDATE SET
         title = excluded.title,
         content = excluded.content,
         tags_text = excluded.tags_text,
         updated_at = excluded.updated_at`,
    ).run(input);
  },

  remove(userId: string, noteId: string): number {
    return stmt<[string, string]>('DELETE FROM note_draft WHERE user_id = ? AND note_id = ?').run(
      userId,
      noteId,
    ).changes;
  },
};
