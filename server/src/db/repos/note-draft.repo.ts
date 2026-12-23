import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export interface NoteDraftRow {
  user_id: string;
  note_id: string;
  title: string;
  content: string;
  tags_text: string;
  base_updated_at: number | null;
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
    baseUpdatedAt: number | null;
    now: number;
  }): void {
    stmt<Record<string, unknown>>(
      `INSERT INTO note_draft (user_id, note_id, title, content, tags_text, base_updated_at, updated_at)
       VALUES (@userId, @noteId, @title, @content, @tagsText, @baseUpdatedAt, @now)
       ON CONFLICT (user_id, note_id)
       DO UPDATE SET
         title = excluded.title,
         content = excluded.content,
         tags_text = excluded.tags_text,
         base_updated_at = excluded.base_updated_at,
         updated_at = excluded.updated_at`,
    ).run(input);
  },

  /** 删除指定笔记集合的草稿，用于删除子树时统一清理 */
  removeByNotes(userId: string, noteIds: string[]): number {
    if (noteIds.length === 0) return 0;
    let changes = 0;
    for (const chunk of chunkInternal(noteIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<unknown[], { changes: number }>(
        `DELETE FROM note_draft WHERE user_id = ? AND note_id IN (${placeholders})`,
      ).run(userId, ...chunk).changes;
    }
    return changes;
  },

  remove(userId: string, noteId: string): number {
    return stmt<[string, string]>('DELETE FROM note_draft WHERE user_id = ? AND note_id = ?').run(
      userId,
      noteId,
    ).changes;
  },
};
