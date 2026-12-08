import { stmt } from '../client.js';

export interface ClipboardRow {
  user_id: string;
  text: string;
  source: string;
  updated_at: number;
}

export const clipboardRepo = {
  get(userId: string): ClipboardRow | null {
    return (
      stmt<[string], ClipboardRow>('SELECT * FROM clipboard WHERE user_id = ?').get(userId) ?? null
    );
  },

  /** 每个用户只保留最新一条，后发覆盖前发 */
  save(input: { userId: string; text: string; source: string; now: number }): ClipboardRow {
    stmt<Record<string, unknown>>(
      `INSERT INTO clipboard (user_id, text, source, updated_at)
       VALUES (@userId, @text, @source, @now)
       ON CONFLICT (user_id) DO UPDATE SET
         text = excluded.text,
         source = excluded.source,
         updated_at = excluded.updated_at`,
    ).run(input);

    return clipboardRepo.get(input.userId)!;
  },
};
