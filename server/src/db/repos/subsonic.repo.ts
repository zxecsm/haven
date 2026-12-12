import { stmt } from '../client.js';

export interface SubsonicAccountRow {
  user_id: string;
  password_enc: string;
  enabled: number;
  created_at: number;
  updated_at: number;
}

export type SubsonicAlbumSort =
  | 'newest'
  | 'recent'
  | 'alphabeticalByName'
  | 'alphabeticalByArtist'
  | 'random'
  | 'starred'
  | 'frequent'
  | 'highest';

export interface SubsonicAlbumQuery {
  includeAll: boolean;
  q?: string;
  artist?: string;
  album?: string;
  starredOnly?: boolean;
  sort?: SubsonicAlbumSort;
  limit?: number;
  offset?: number;
}

export interface SubsonicAlbumRow {
  artist: string;
  album: string;
  artist_sort: string;
  album_sort: string;
  song_count: number;
  duration: number;
  created_at: number;
  cover_track_id: string | null;
}

export interface SubsonicArtistRow {
  artist: string;
  artist_sort: string;
  album_count: number;
  song_count: number;
  created_at: number;
  cover_track_id: string | null;
}

function visibility(viewerId: string, includeAll: boolean): { sql: string; params: unknown[] } {
  if (includeAll) return { sql: '', params: [] };
  return {
    sql: " AND (t.visibility = 'public' OR t.user_id = ?)",
    params: [viewerId],
  };
}

function searchPattern(q: string): string {
  return `%${q.trim().replace(/[\\%_]/g, (char) => `\\${char}`)}%`;
}

function albumOrder(sort: SubsonicAlbumSort | undefined, starredOnly: boolean): string {
  if (sort === 'alphabeticalByName') {
    return 'ORDER BY album_sort ASC, artist_sort ASC, album ASC';
  }
  if (sort === 'alphabeticalByArtist') {
    return 'ORDER BY artist_sort ASC, album_sort ASC, album ASC';
  }
  if (sort === 'random') return 'ORDER BY RANDOM()';
  if (sort === 'starred' || starredOnly) {
    return 'ORDER BY created_at DESC, album_sort ASC, artist_sort ASC';
  }
  // newest / recent / frequent / highest：没有播放次数和评分，统一按加入时间降级。
  return 'ORDER BY created_at DESC, album_sort ASC, artist_sort ASC';
}

function albumQuery(
  viewerId: string,
  query: SubsonicAlbumQuery,
): { sql: string; params: unknown[] } {
  const clauses = ['t.deleted_at IS NULL'];
  const params: unknown[] = [];

  const vis = visibility(viewerId, query.includeAll);
  clauses.push(vis.sql ? vis.sql.replace(/^ AND /, '') : '1 = 1');
  params.push(...vis.params);

  if (query.artist !== undefined) {
    clauses.push('t.artist = ?');
    params.push(query.artist);
  }
  if (query.album !== undefined) {
    clauses.push('t.album = ?');
    params.push(query.album);
  }
  if (query.q?.trim()) {
    const pattern = searchPattern(query.q);
    clauses.push(`(t.album LIKE ? ESCAPE '\\' OR t.artist LIKE ? ESCAPE '\\')`);
    params.push(pattern, pattern);
  }

  const having: string[] = [];
  if (query.starredOnly) {
    having.push(`EXISTS (
      SELECT 1 FROM music_favorite f
      JOIN music_track ft ON ft.id = f.track_id
      WHERE f.user_id = ? AND ft.artist = t.artist AND ft.album = t.album
        AND ft.deleted_at IS NULL
    )`);
    params.push(viewerId);
  }

  const limit =
    query.limit !== undefined
      ? ` LIMIT ${Math.max(0, Math.trunc(query.limit))} OFFSET ${Math.max(
          0,
          Math.trunc(query.offset ?? 0),
        )}`
      : '';

  return {
    sql: `
      SELECT
        t.artist AS artist,
        t.album AS album,
        MIN(t.artist_sort) AS artist_sort,
        MIN(t.album_sort) AS album_sort,
        COUNT(*) AS song_count,
        COALESCE(SUM(t.duration), 0) AS duration,
        MAX(t.created_at) AS created_at,
        MAX(CASE WHEN t.cover <> '' THEN t.id END) AS cover_track_id
      FROM music_track t
      WHERE ${clauses.join(' AND ')}
      GROUP BY t.artist, t.album
      ${having.length > 0 ? `HAVING ${having.join(' AND ')}` : ''}
      ${albumOrder(query.sort, Boolean(query.starredOnly))}${limit}
    `,
    params,
  };
}

function artistQuery(
  viewerId: string,
  query: { includeAll: boolean; q?: string; artist?: string },
): { sql: string; params: unknown[] } {
  const clauses = ['t.deleted_at IS NULL'];
  const params: unknown[] = [];

  const vis = visibility(viewerId, query.includeAll);
  clauses.push(vis.sql ? vis.sql.replace(/^ AND /, '') : '1 = 1');
  params.push(...vis.params);

  if (query.artist !== undefined) {
    clauses.push('t.artist = ?');
    params.push(query.artist);
  }
  if (query.q?.trim()) {
    clauses.push(`t.artist LIKE ? ESCAPE '\\'`);
    params.push(searchPattern(query.q));
  }

  return {
    sql: `
      SELECT
        t.artist AS artist,
        MIN(t.artist_sort) AS artist_sort,
        COUNT(DISTINCT t.album) AS album_count,
        COUNT(*) AS song_count,
        MAX(t.created_at) AS created_at,
        MAX(CASE WHEN t.cover <> '' THEN t.id END) AS cover_track_id
      FROM music_track t
      WHERE ${clauses.join(' AND ')}
      GROUP BY t.artist
      ORDER BY artist_sort ASC, artist ASC
    `,
    params,
  };
}

export const subsonicRepo = {
  findAccount(userId: string): SubsonicAccountRow | null {
    return (
      stmt<[string], SubsonicAccountRow>(
        'SELECT * FROM music_subsonic_account WHERE user_id = ?',
      ).get(userId) ?? null
    );
  },

  upsertAccount(input: {
    userId: string;
    passwordEnc: string;
    enabled: boolean;
    now: number;
  }): SubsonicAccountRow {
    const row = stmt<Record<string, unknown>, SubsonicAccountRow>(
      `INSERT INTO music_subsonic_account (user_id, password_enc, enabled, created_at, updated_at)
       VALUES (@userId, @passwordEnc, @enabled, @now, @now)
       ON CONFLICT (user_id) DO UPDATE SET
         password_enc = excluded.password_enc,
         enabled = excluded.enabled,
         updated_at = excluded.updated_at
       RETURNING *`,
    ).get({
      userId: input.userId,
      passwordEnc: input.passwordEnc,
      enabled: input.enabled ? 1 : 0,
      now: input.now,
    });

    if (!row) throw new Error('保存 Subsonic 凭据失败');
    return row;
  },

  setEnabled(userId: string, enabled: boolean, now: number): SubsonicAccountRow | null {
    return (
      stmt<[number, number, string], SubsonicAccountRow>(
        `UPDATE music_subsonic_account
         SET enabled = ?, updated_at = ?
         WHERE user_id = ?
         RETURNING *`,
      ).get(enabled ? 1 : 0, now, userId) ?? null
    );
  },

  updatePasswordEnc(userId: string, passwordEnc: string, now: number): void {
    stmt<[string, number, string]>(
      'UPDATE music_subsonic_account SET password_enc = ?, updated_at = ? WHERE user_id = ?',
    ).run(passwordEnc, now, userId);
  },

  removeAccount(userId: string): number {
    return stmt<[string]>('DELETE FROM music_subsonic_account WHERE user_id = ?').run(userId)
      .changes;
  },

  listAccounts(): SubsonicAccountRow[] {
    return stmt<[], SubsonicAccountRow>('SELECT * FROM music_subsonic_account').all();
  },

  listAlbums(
    viewerId: string,
    query: SubsonicAlbumQuery = { includeAll: false },
  ): SubsonicAlbumRow[] {
    const built = albumQuery(viewerId, query);
    return stmt<unknown[], SubsonicAlbumRow>(built.sql).all(...built.params);
  },

  findAlbum(
    viewerId: string,
    artist: string,
    album: string,
    includeAll: boolean,
  ): SubsonicAlbumRow | null {
    const built = albumQuery(viewerId, { includeAll, artist, album, limit: 1 });
    return stmt<unknown[], SubsonicAlbumRow>(built.sql).get(...built.params) ?? null;
  },

  listArtists(
    viewerId: string,
    query: { includeAll: boolean; q?: string; artist?: string } = { includeAll: false },
  ): SubsonicArtistRow[] {
    const built = artistQuery(viewerId, query);
    return stmt<unknown[], SubsonicArtistRow>(built.sql).all(...built.params);
  },

  findArtist(viewerId: string, artist: string, includeAll: boolean): SubsonicArtistRow | null {
    const built = artistQuery(viewerId, { includeAll, artist });
    return stmt<unknown[], SubsonicArtistRow>(built.sql).get(...built.params) ?? null;
  },

  favoriteTrackTimes(userId: string): Map<string, number> {
    const rows = stmt<[string], { track_id: string; created_at: number }>(
      `SELECT f.track_id, f.created_at
       FROM music_favorite f
       JOIN music_track t ON t.id = f.track_id
       WHERE f.user_id = ? AND t.deleted_at IS NULL`,
    ).all(userId);
    return new Map(rows.map((row) => [row.track_id, row.created_at]));
  },
};
