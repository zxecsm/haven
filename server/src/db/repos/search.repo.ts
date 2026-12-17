import { stmt } from '../client.js';

export interface SearchEngineRow {
  id: string;
  user_id: string;
  name: string;
  letter: string;
  color: string;
  url: string;
  icon: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
}

export interface SearchHistoryRow {
  id: string;
  user_id: string;
  query: string;
  engine_id: string | null;
  engine_name: string;
  kind: 'search' | 'url';
  searched_at: number;
}

export interface BookmarkHistoryRow {
  bookmark_id: string;
  title: string;
  url: string;
  icon: string;
  opened_at: number;
}

export const searchEngineRepo = {
  listByUser(userId: string): SearchEngineRow[] {
    return stmt<[string], SearchEngineRow>(
      `SELECT * FROM search_engine
       WHERE user_id = ?
       ORDER BY sort_order, created_at, id`,
    ).all(userId);
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM search_engine WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  findOwned(userId: string, id: string): SearchEngineRow | null {
    return (
      stmt<[string, string], SearchEngineRow>(
        'SELECT * FROM search_engine WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  existsIconForUser(userId: string, icon: string): boolean {
    return Boolean(
      stmt<[string, string], { ok: number }>(
        'SELECT 1 AS ok FROM search_engine WHERE user_id = ? AND icon = ? LIMIT 1',
      ).get(userId, icon),
    );
  },

  maxSortOrder(userId: string): number {
    return (
      stmt<[string], { value: number }>(
        'SELECT COALESCE(MAX(sort_order), 0) AS value FROM search_engine WHERE user_id = ?',
      ).get(userId)?.value ?? 0
    );
  },

  create(input: {
    id: string;
    userId: string;
    name: string;
    letter: string;
    color: string;
    url: string;
    icon: string;
    sortOrder: number;
    now: number;
  }): SearchEngineRow {
    const row = stmt<Record<string, unknown>, SearchEngineRow>(
      `INSERT INTO search_engine
         (id, user_id, name, letter, color, url, icon, sort_order, created_at, updated_at)
       VALUES
         (@id, @userId, @name, @letter, @color, @url, @icon, @sortOrder, @now, @now)
       RETURNING *`,
    ).get(input);
    if (!row) throw new Error('创建搜索引擎失败');
    return row;
  },

  update(
    userId: string,
    id: string,
    patch: {
      name?: string;
      letter?: string;
      color?: string;
      url?: string;
      icon?: string;
      sortOrder?: number;
    },
    now: number,
  ): SearchEngineRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.name !== undefined) {
      sets.push('name = ?');
      values.push(patch.name);
    }
    if (patch.letter !== undefined) {
      sets.push('letter = ?');
      values.push(patch.letter);
    }
    if (patch.color !== undefined) {
      sets.push('color = ?');
      values.push(patch.color);
    }
    if (patch.url !== undefined) {
      sets.push('url = ?');
      values.push(patch.url);
    }
    if (patch.icon !== undefined) {
      sets.push('icon = ?');
      values.push(patch.icon);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], SearchEngineRow>(
      `UPDATE search_engine SET ${sets.join(', ')}
       WHERE id = ? AND user_id = ?
       RETURNING *`,
    ).get(...values, id, userId);
    if (!row) throw new Error('更新搜索引擎失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM search_engine WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },
};

export const searchPreferenceRepo = {
  get(userId: string): string | null {
    return (
      stmt<[string], { current_engine_id: string | null }>(
        'SELECT current_engine_id FROM search_preference WHERE user_id = ?',
      ).get(userId)?.current_engine_id ?? null
    );
  },

  set(userId: string, engineId: string | null): void {
    stmt<[string, string | null]>(
      `INSERT INTO search_preference (user_id, current_engine_id)
       VALUES (?, ?)
       ON CONFLICT (user_id) DO UPDATE SET current_engine_id = excluded.current_engine_id`,
    ).run(userId, engineId);
  },
};

export const searchHistoryRepo = {
  list(userId: string, limit: number): SearchHistoryRow[] {
    return stmt<[string, number], SearchHistoryRow>(
      `SELECT * FROM search_history
       WHERE user_id = ?
       ORDER BY searched_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, limit);
  },

  upsert(input: {
    id: string;
    userId: string;
    query: string;
    engineId: string | null;
    engineName: string;
    kind: 'search' | 'url';
    now: number;
    /** 每个用户保留的最近记录条数 */
    retention?: number;
  }): SearchHistoryRow {
    const retention = Math.max(1, Math.trunc(input.retention ?? 100));
    const row = stmt<Record<string, unknown>, SearchHistoryRow>(
      `INSERT INTO search_history (id, user_id, query, engine_id, engine_name, kind, searched_at)
       VALUES (@id, @userId, @query, @engineId, @engineName, @kind, @now)
       ON CONFLICT (user_id, query)
       DO UPDATE SET
         engine_id = excluded.engine_id,
         engine_name = excluded.engine_name,
         kind = excluded.kind,
         searched_at = excluded.searched_at
       RETURNING *`,
    ).get(input);

    stmt<[string, string, number]>(
      `DELETE FROM search_history
       WHERE user_id = ?
         AND id NOT IN (
           SELECT id FROM search_history WHERE user_id = ? ORDER BY searched_at DESC, id DESC LIMIT ?
         )`,
    ).run(input.userId, input.userId, retention);

    if (!row) throw new Error('保存搜索历史失败');
    return row;
  },

  clear(userId: string): number {
    return stmt<[string]>('DELETE FROM search_history WHERE user_id = ?').run(userId).changes;
  },
};

export const bookmarkHistoryRepo = {
  list(userId: string, limit: number): BookmarkHistoryRow[] {
    return stmt<[string, number], BookmarkHistoryRow>(
      `SELECT b.id AS bookmark_id, b.title, b.url, b.icon, h.opened_at
       FROM bookmark_history h
       JOIN bookmark b ON b.id = h.bookmark_id
       WHERE h.user_id = ? AND b.deleted_at IS NULL
       ORDER BY h.opened_at DESC, h.bookmark_id DESC
       LIMIT ?`,
    ).all(userId, limit);
  },

  upsert(input: { userId: string; bookmarkId: string; now: number; retention?: number }): void {
    const retention = Math.max(1, Math.trunc(input.retention ?? 100));
    stmt<Record<string, unknown>>(
      `INSERT INTO bookmark_history (user_id, bookmark_id, opened_at)
       VALUES (@userId, @bookmarkId, @now)
       ON CONFLICT (user_id, bookmark_id)
       DO UPDATE SET opened_at = excluded.opened_at`,
    ).run(input);

    stmt<[string, string, number]>(
      `DELETE FROM bookmark_history
       WHERE user_id = ?
         AND bookmark_id NOT IN (
           SELECT bookmark_id FROM bookmark_history
           WHERE user_id = ?
           ORDER BY opened_at DESC, bookmark_id DESC
           LIMIT ?
         )`,
    ).run(input.userId, input.userId, retention);
  },

  clear(userId: string): number {
    return stmt<[string]>('DELETE FROM bookmark_history WHERE user_id = ?').run(userId).changes;
  },
};
