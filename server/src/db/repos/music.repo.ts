import { stmt, transaction } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export type MusicVisibility = 'public' | 'private';
export type MusicRepeat = 'off' | 'all' | 'one';

export interface MusicTrackRow {
  id: string;
  user_id: string;
  title: string;
  artist: string;
  album: string;
  duration: number;
  path: string;
  cover: string;
  video_path: string;
  video_size: number;
  lyrics: string;
  visibility: MusicVisibility;
  favorite: number;
  size: number;
  deleted_at: number | null;
  created_at: number;
  updated_at: number;
  title_sort: string;
  artist_sort: string;
  album_sort: string;
  owner_name?: string;
  owner_username?: string;
}

export interface MusicPlaylistRow {
  id: string;
  user_id: string;
  name: string;
  visibility: MusicVisibility;
  sort_order: number;
  created_at: number;
  updated_at: number;
  deleted_at: number | null;
  favorite?: number;
  favorite_count?: number;
  owner_name?: string;
  owner_username?: string;
  track_count?: number;
  first_track_id?: string | null;
  cover?: string;
}

export interface MusicPlaybackRow {
  user_id: string;
  track_id: string | null;
  queue: string;
  position: number;
  playing: number;
  repeat: MusicRepeat;
  shuffle: number;
  device_id: string;
  device_name: string;
  updated_at: number;
}

export type MusicTrackSort = 'recent' | 'created' | 'title' | 'artist' | 'album';

export interface MusicTrackCursor {
  createdAt: number;
  titleSort: string;
  artistSort: string;
  albumSort: string;
  id: string;
}

export interface PublicPlaylistCursor {
  favorite: number;
  favoriteCount: number;
  updatedAt: number;
  id: string;
}

/** 我的歌单按 sort_order, created_at, id 排序 */
export interface OwnPlaylistCursor {
  sortOrder: number;
  createdAt: number;
  id: string;
}

/** 收藏歌单按 updated_at desc, id desc 排序 */
export interface FavoritePlaylistCursor {
  updatedAt: number;
  id: string;
}

const FAVORITE_EXPR = `(CASE WHEN EXISTS(
  SELECT 1 FROM music_favorite f
  WHERE f.track_id = t.id AND f.user_id = ?
) THEN 1 ELSE 0 END)`;

export interface MusicTrackQuery {
  ownerId?: string;
  includeAll?: boolean;
  favoritesOnly?: boolean;
  /** 只看带 MV 的歌曲：MV 列表复用曲目分页，不需要单独的 MV 表 */
  videosOnly?: boolean;
  q?: string;
  /** 精确匹配歌手名，用于 Subsonic 的专辑/艺人目录 */
  artist?: string;
  /** 精确匹配专辑名，通常与 artist 一起使用 */
  album?: string;
  sort?: MusicTrackSort;
  limit?: number;
  offset?: number;
}

const TRACK_SELECT = `
  SELECT t.*,
    COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
    u.username AS owner_username,
    EXISTS(
      SELECT 1 FROM music_favorite f
      WHERE f.track_id = t.id AND f.user_id = ?
    ) AS favorite
  FROM music_track t
  JOIN user u ON u.id = t.user_id
`;

function trackConditions(
  viewerId: string,
  options: MusicTrackQuery,
): { where: string; params: unknown[] } {
  const clauses: string[] = ['t.deleted_at IS NULL'];
  const params: unknown[] = [];

  if (options.ownerId) {
    clauses.push('t.user_id = ?');
    params.push(options.ownerId);
  }
  if (!options.includeAll) {
    clauses.push("(t.visibility = 'public' OR t.user_id = ?)");
    params.push(viewerId);
  }
  if (options.favoritesOnly) {
    clauses.push(
      'EXISTS(SELECT 1 FROM music_favorite mf WHERE mf.track_id = t.id AND mf.user_id = ?)',
    );
    params.push(viewerId);
  }
  if (options.videosOnly) {
    clauses.push("t.video_path <> ''");
  }
  if (options.artist !== undefined) {
    clauses.push('t.artist = ?');
    params.push(options.artist);
  }
  if (options.album !== undefined) {
    clauses.push('t.album = ?');
    params.push(options.album);
  }
  if (options.q?.trim()) {
    const pattern = searchPattern(options.q);
    clauses.push(`(
        t.title LIKE ? ESCAPE '\\'
        OR t.artist LIKE ? ESCAPE '\\'
        OR t.album LIKE ? ESCAPE '\\'
        OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\\'
      )`);
    params.push(pattern, pattern, pattern, pattern);
  }

  return {
    where: clauses.length > 0 ? `WHERE ${clauses.join(' AND ')}` : '',
    params,
  };
}

/** 默认（recent/created）按创建时间倒序，最新在前；id 兜底保证同毫秒内顺序稳定 */
function trackOrder(sort: MusicTrackSort | undefined): string {
  if (sort === 'title') return 'ORDER BY t.title_sort ASC, t.id ASC';
  if (sort === 'artist') {
    return 'ORDER BY t.artist_sort ASC, t.title_sort ASC, t.id ASC';
  }
  if (sort === 'album') {
    return 'ORDER BY t.album_sort ASC, t.title_sort ASC, t.id ASC';
  }
  return 'ORDER BY t.created_at DESC, t.id DESC';
}

const PLAYLIST_SELECT = `
  SELECT p.*,
    COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
    u.username AS owner_username,
    (
      SELECT COUNT(*) FROM music_playlist_favorite pf
      WHERE pf.playlist_id = p.id
    ) AS favorite_count,
    EXISTS(
      SELECT 1 FROM music_playlist_favorite pf
      WHERE pf.playlist_id = p.id AND pf.user_id = ?
    ) AS favorite,
    (
      SELECT COUNT(*) FROM music_playlist_item i
      JOIN music_track t ON t.id = i.track_id
      WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
    ) AS track_count,
    (
      SELECT t.id
      FROM music_playlist_item i
      JOIN music_track t ON t.id = i.track_id
      WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
      ORDER BY i.sort_order, t.created_at, t.id
      LIMIT 1
    ) AS first_track_id,
    (
      SELECT t.cover
      FROM music_playlist_item i
      JOIN music_track t ON t.id = i.track_id
      WHERE i.playlist_id = p.id AND t.deleted_at IS NULL AND (t.visibility = 'public' OR t.user_id = ?)
      ORDER BY i.sort_order, t.created_at, t.id
      LIMIT 1
    ) AS cover
  FROM music_playlist p
  JOIN user u ON u.id = p.user_id
`;

function searchPattern(q: string): string {
  return `%${q.trim().replace(/[\\%_]/g, (char) => `\\${char}`)}%`;
}

function publicPlaylistConditions(
  viewerId: string,
  q?: string,
): { where: string; params: unknown[] } {
  const where = ["p.visibility = 'public'", 'p.user_id <> ?', 'p.deleted_at IS NULL'];
  const params: unknown[] = [viewerId];

  if (q?.trim()) {
    const pattern = searchPattern(q);
    where.push(`(
        p.name LIKE ? ESCAPE '\\'
        OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\\'
      )`);
    params.push(pattern, pattern);
  }

  return { where: where.join(' AND '), params };
}

function favoritePlaylistConditions(
  viewerId: string,
  q?: string,
): { where: string; params: unknown[] } {
  const where = [
    "p.visibility = 'public'",
    'p.user_id <> ?',
    'p.deleted_at IS NULL',
    `EXISTS (
       SELECT 1 FROM music_playlist_favorite pf
       WHERE pf.playlist_id = p.id AND pf.user_id = ?
     )`,
  ];
  const params: unknown[] = [viewerId, viewerId];

  if (q?.trim()) {
    const pattern = searchPattern(q);
    where.push(`(
      p.name LIKE ? ESCAPE '\\'
      OR COALESCE(NULLIF(u.display_name, ''), u.username) LIKE ? ESCAPE '\\'
    )`);
    params.push(pattern, pattern);
  }

  return { where: where.join(' AND '), params };
}

export const musicRepo = {
  listTracks(viewerId: string, options: MusicTrackQuery = {}): MusicTrackRow[] {
    const { where, params } = trackConditions(viewerId, options);
    const limit =
      options.limit !== undefined
        ? ` LIMIT ${Math.max(0, Math.trunc(options.limit))} OFFSET ${Math.max(
            0,
            Math.trunc(options.offset ?? 0),
          )}`
        : '';

    return stmt<unknown[], MusicTrackRow>(
      `${TRACK_SELECT} ${where} ${trackOrder(options.sort)}${limit}`,
    ).all(viewerId, ...params);
  },

  listAfter(
    viewerId: string,
    options: MusicTrackQuery,
    cursor: MusicTrackCursor,
    limit: number,
  ): MusicTrackRow[] {
    const { where, params } = trackConditions(viewerId, options);
    const sort = options.sort ?? 'recent';
    let predicate = '';
    let cursorParams: unknown[] = [];

    if (sort === 'title') {
      predicate = '(t.title_sort, t.id) > (?, ?)';
      cursorParams = [cursor.titleSort, cursor.id];
    } else if (sort === 'artist') {
      predicate = '(t.artist_sort, t.title_sort, t.id) > (?, ?, ?)';
      cursorParams = [cursor.artistSort, cursor.titleSort, cursor.id];
    } else if (sort === 'album') {
      predicate = '(t.album_sort, t.title_sort, t.id) > (?, ?, ?)';
      cursorParams = [cursor.albumSort, cursor.titleSort, cursor.id];
    } else {
      // recent / created 都是创建时间倒序，最新在前
      predicate = '(t.created_at, t.id) < (?, ?)';
      cursorParams = [cursor.createdAt, cursor.id];
    }

    const clause = where ? `${where} AND ${predicate}` : `WHERE ${predicate}`;
    return stmt<unknown[], MusicTrackRow>(
      `${TRACK_SELECT} ${clause} ${trackOrder(sort)} LIMIT ?`,
    ).all(viewerId, ...params, ...cursorParams, limit);
  },

  /**
   * 专辑内的歌曲没有可靠的 track number（上传时没有保存），
   * 用创建时间近似上传/专辑顺序，比按标题字母序更接近用户预期。
   */
  listAlbumTracks(viewerId: string, options: MusicTrackQuery): MusicTrackRow[] {
    const { where, params } = trackConditions(viewerId, options);
    return stmt<unknown[], MusicTrackRow>(
      `${TRACK_SELECT} ${where} ORDER BY t.created_at ASC, t.id ASC`,
    ).all(viewerId, ...params);
  },

  randomTracks(viewerId: string, options: MusicTrackQuery, limit: number): MusicTrackRow[] {
    const { where, params } = trackConditions(viewerId, options);
    const safeLimit = Math.max(0, Math.trunc(limit));
    return stmt<unknown[], MusicTrackRow>(`${TRACK_SELECT} ${where} ORDER BY RANDOM() LIMIT ?`).all(
      viewerId,
      ...params,
      safeLimit,
    );
  },

  countTracks(viewerId: string, options: MusicTrackQuery = {}): number {
    const { where, params } = trackConditions(viewerId, options);
    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total
         FROM music_track t
         JOIN user u ON u.id = t.user_id
         ${where}`,
      ).get(...params)?.total ?? 0
    );
  },

  findTrack(id: string): MusicTrackRow | null {
    return (
      stmt<[string], MusicTrackRow>(
        'SELECT * FROM music_track WHERE id = ? AND deleted_at IS NULL',
      ).get(id) ?? null
    );
  },

  findAnyTrack(id: string): MusicTrackRow | null {
    return stmt<[string], MusicTrackRow>('SELECT * FROM music_track WHERE id = ?').get(id) ?? null;
  },

  findTrackForViewer(viewerId: string, id: string): MusicTrackRow | null {
    return (
      stmt<[string, string], MusicTrackRow>(
        `${TRACK_SELECT} WHERE t.id = ? AND t.deleted_at IS NULL`,
      ).get(viewerId, id) ?? null
    );
  },

  /** 批量读取曲目：用于播放队列/远程命令，避免逐首查询造成 N+1 */
  findTracksForViewer(viewerId: string, ids: string[]): MusicTrackRow[] {
    const unique = [...new Set(ids)];
    if (unique.length === 0) return [];
    const rows: MusicTrackRow[] = [];
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], MusicTrackRow>(
          `${TRACK_SELECT} WHERE t.id IN (${placeholders}) AND t.deleted_at IS NULL`,
        ).all(viewerId, ...chunk),
      );
    }
    return rows;
  },

  findByOwnerAndPath(userId: string, path: string): MusicTrackRow | null {
    return (
      stmt<[string, string], MusicTrackRow>(
        `SELECT * FROM music_track
         WHERE user_id = ? AND path = ? AND deleted_at IS NULL
         ORDER BY created_at LIMIT 1`,
      ).get(userId, path) ?? null
    );
  },

  /** 包含回收站记录，用于同内容重新上传时恢复旧曲目 */
  findAnyByOwnerAndPath(userId: string, path: string): MusicTrackRow | null {
    return (
      stmt<[string, string], MusicTrackRow>(
        `SELECT * FROM music_track
         WHERE user_id = ? AND path = ?
         ORDER BY created_at DESC, id DESC LIMIT 1`,
      ).get(userId, path) ?? null
    );
  },

  createTrack(input: {
    id: string;
    userId: string;
    title: string;
    artist: string;
    album: string;
    duration: number;
    path: string;
    cover: string;
    videoPath?: string;
    videoSize?: number;
    lyrics: string;
    visibility: MusicVisibility;
    size: number;
    titleSort: string;
    artistSort: string;
    albumSort: string;
    now: number;
  }): MusicTrackRow {
    const row = stmt<Record<string, unknown>, MusicTrackRow>(
      `INSERT INTO music_track
         (id, user_id, title, artist, album, duration, path, cover, video_path, video_size,
          lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
       VALUES
         (@id, @userId, @title, @artist, @album, @duration, @path, @cover, @videoPath, @videoSize,
          @lyrics, @visibility, @size, @titleSort, @artistSort, @albumSort, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      title: input.title,
      artist: input.artist,
      album: input.album,
      duration: input.duration,
      path: input.path,
      cover: input.cover,
      videoPath: input.videoPath ?? '',
      videoSize: input.videoSize ?? 0,
      lyrics: input.lyrics,
      visibility: input.visibility,
      size: input.size,
      titleSort: input.titleSort,
      artistSort: input.artistSort,
      albumSort: input.albumSort,
      now: input.now,
    });

    if (!row) throw new Error('保存音乐失败');
    return row;
  },

  updateTrack(
    id: string,
    patch: {
      title?: string;
      artist?: string;
      album?: string;
      lyrics?: string;
      cover?: string;
      visibility?: MusicVisibility;
      titleSort?: string;
      artistSort?: string;
      albumSort?: string;
    },
    now: number,
  ): MusicTrackRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    for (const [key, column] of Object.entries({
      title: 'title',
      artist: 'artist',
      album: 'album',
      lyrics: 'lyrics',
      cover: 'cover',
      visibility: 'visibility',
      titleSort: 'title_sort',
      artistSort: 'artist_sort',
      albumSort: 'album_sort',
    })) {
      const value = (patch as Record<string, unknown>)[key];
      if (value === undefined) continue;
      sets.push(`${column} = ?`);
      values.push(value);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], MusicTrackRow>(
      `UPDATE music_track SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新音乐失败');
    return row;
  },

  setTrackVideo(
    id: string,
    video: { path: string; size: number } | null,
    now: number,
  ): MusicTrackRow {
    const row = stmt<[string, number, number, string], MusicTrackRow>(
      `UPDATE music_track
       SET video_path = ?, video_size = ?, updated_at = ?
       WHERE id = ?
       RETURNING *`,
    ).get(video?.path ?? '', video?.size ?? 0, now, id);

    if (!row) throw new Error('更新 MV 失败');
    return row;
  },

  removeTrack(id: string): number {
    return stmt<[string]>('DELETE FROM music_track WHERE id = ?').run(id).changes;
  },

  softDeleteTrack(id: string, now: number): number {
    return stmt<[number, number, string]>(
      'UPDATE music_track SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL',
    ).run(now, now, id).changes;
  },

  restoreTrack(id: string, now: number): number {
    return stmt<[number, string]>(
      'UPDATE music_track SET deleted_at = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL',
    ).run(now, id).changes;
  },

  listTrashTracks(
    userId: string,
    limit: number,
    offset: number,
  ): { items: MusicTrackRow[]; total: number } {
    const items = stmt<[string, string, number, number], MusicTrackRow>(
      `${TRACK_SELECT}
       WHERE t.user_id = ? AND t.deleted_at IS NOT NULL
       ORDER BY t.deleted_at DESC, t.id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, userId, limit, offset);
    const total =
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0;
    return { items, total };
  },

  listTrashTracksAfter(
    userId: string,
    cursor: { deletedAt: number; id: string },
    limit: number,
  ): MusicTrackRow[] {
    return stmt<[string, string, number, number, string, number], MusicTrackRow>(
      `${TRACK_SELECT}
       WHERE t.user_id = ? AND t.deleted_at IS NOT NULL
         AND (t.deleted_at < ? OR (t.deleted_at = ? AND t.id < ?))
       ORDER BY t.deleted_at DESC, t.id DESC
       LIMIT ?`,
    ).all(userId, userId, cursor.deletedAt, cursor.deletedAt, cursor.id, limit);
  },

  countTrashTracks(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0
    );
  },

  emptyTrackTrash(userId: string): MusicTrackRow[] {
    return stmt<[string], MusicTrackRow>(
      'DELETE FROM music_track WHERE user_id = ? AND deleted_at IS NOT NULL RETURNING *',
    ).all(userId);
  },

  setFavorite(userId: string, trackId: string, favorite: boolean, now: number): void {
    if (favorite) {
      stmt<[string, string, number]>(
        `INSERT INTO music_favorite (user_id, track_id, created_at)
         VALUES (?, ?, ?)
         ON CONFLICT (user_id, track_id) DO NOTHING`,
      ).run(userId, trackId, now);
    } else {
      stmt<[string, string]>('DELETE FROM music_favorite WHERE user_id = ? AND track_id = ?').run(
        userId,
        trackId,
      );
    }
  },

  countFavorites(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_favorite WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  favoriteTrackIds(userId: string, trackIds: string[]): string[] {
    const result: string[] = [];
    for (const chunk of chunkInternal(trackIds)) {
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => '?').join(', ');
      result.push(
        ...stmt<unknown[], { track_id: string }>(
          `SELECT track_id FROM music_favorite
           WHERE user_id = ? AND track_id IN (${placeholders})`,
        )
          .all(userId, ...chunk)
          .map((row) => row.track_id),
      );
    }
    return result;
  },

  listPlaylists(userId: string, limit?: number, offset = 0): MusicPlaylistRow[] {
    const limitSql =
      limit !== undefined
        ? ` LIMIT ${Math.max(0, Math.trunc(limit))} OFFSET ${Math.max(0, Math.trunc(offset))}`
        : '';

    return stmt<[string, string, string, string, string], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE p.user_id = ? AND p.deleted_at IS NULL
       ORDER BY p.sort_order, p.created_at, p.id${limitSql}`,
    ).all(userId, userId, userId, userId, userId);
  },

  listPlaylistsAfter(userId: string, cursor: OwnPlaylistCursor, limit: number): MusicPlaylistRow[] {
    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE p.user_id = ? AND p.deleted_at IS NULL
         AND (
           p.sort_order > ?
           OR (p.sort_order = ? AND p.created_at > ?)
           OR (p.sort_order = ? AND p.created_at = ? AND p.id > ?)
         )
       ORDER BY p.sort_order, p.created_at, p.id
       LIMIT ?`,
    ).all(
      userId,
      userId,
      userId,
      userId,
      userId,
      cursor.sortOrder,
      cursor.sortOrder,
      cursor.createdAt,
      cursor.sortOrder,
      cursor.createdAt,
      cursor.id,
      limit,
    );
  },

  countActivePlaylists(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL',
      ).get(userId)?.total ?? 0
    );
  },

  findPlaylist(userId: string, id: string): MusicPlaylistRow | null {
    return (
      stmt<[string, string], MusicPlaylistRow>(
        'SELECT * FROM music_playlist WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
      ).get(userId, id) ?? null
    );
  },

  findPlaylistById(id: string): MusicPlaylistRow | null {
    return (
      stmt<[string], MusicPlaylistRow>(
        'SELECT * FROM music_playlist WHERE id = ? AND deleted_at IS NULL',
      ).get(id) ?? null
    );
  },

  findAnyPlaylistById(id: string): MusicPlaylistRow | null {
    return (
      stmt<[string], MusicPlaylistRow>('SELECT * FROM music_playlist WHERE id = ?').get(id) ?? null
    );
  },

  listPublicPlaylists(
    viewerId: string,
    q?: string,
    limit?: number,
    offset = 0,
  ): MusicPlaylistRow[] {
    const { where, params } = publicPlaylistConditions(viewerId, q);
    const limitSql =
      limit !== undefined
        ? ` LIMIT ${Math.max(0, Math.trunc(limit))} OFFSET ${Math.max(0, Math.trunc(offset))}`
        : '';

    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE ${where}
       ORDER BY favorite DESC, favorite_count DESC, p.updated_at DESC, p.id DESC${limitSql}`,
    ).all(viewerId, viewerId, viewerId, viewerId, ...params);
  },

  countPublicPlaylists(viewerId: string, q?: string): number {
    const { where, params } = publicPlaylistConditions(viewerId, q);
    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total
         FROM music_playlist p
         JOIN user u ON u.id = p.user_id
         WHERE ${where}`,
      ).get(...params)?.total ?? 0
    );
  },

  listPublicAfter(
    viewerId: string,
    q: string | undefined,
    cursor: PublicPlaylistCursor,
    limit: number,
  ): MusicPlaylistRow[] {
    const { where, params } = publicPlaylistConditions(viewerId, q);
    const predicate = `
      (
        (CASE WHEN EXISTS(
          SELECT 1 FROM music_playlist_favorite pf
          WHERE pf.playlist_id = p.id AND pf.user_id = ?
        ) THEN 1 ELSE 0 END),
        (SELECT COUNT(*) FROM music_playlist_favorite pc WHERE pc.playlist_id = p.id),
        p.updated_at,
        p.id
      ) < (?, ?, ?, ?)
    `;

    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE ${where} AND ${predicate}
       ORDER BY favorite DESC, favorite_count DESC, p.updated_at DESC, p.id DESC
       LIMIT ?`,
    ).all(
      viewerId,
      viewerId,
      viewerId,
      viewerId,
      ...params,
      viewerId,
      cursor.favorite,
      cursor.favoriteCount,
      cursor.updatedAt,
      cursor.id,
      limit,
    );
  },

  listFavoritePlaylists(
    viewerId: string,
    q?: string,
    limit?: number,
    offset = 0,
  ): MusicPlaylistRow[] {
    const { where, params } = favoritePlaylistConditions(viewerId, q);
    const limitSql =
      limit !== undefined
        ? ` LIMIT ${Math.max(0, Math.trunc(limit))} OFFSET ${Math.max(0, Math.trunc(offset))}`
        : '';

    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE ${where}
       ORDER BY p.updated_at DESC, p.id DESC${limitSql}`,
    ).all(viewerId, viewerId, viewerId, viewerId, ...params);
  },

  listFavoritePlaylistsAfter(
    viewerId: string,
    q: string | undefined,
    cursor: FavoritePlaylistCursor,
    limit: number,
  ): MusicPlaylistRow[] {
    const { where, params } = favoritePlaylistConditions(viewerId, q);

    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE ${where}
         AND (p.updated_at < ? OR (p.updated_at = ? AND p.id < ?))
       ORDER BY p.updated_at DESC, p.id DESC
       LIMIT ?`,
    ).all(
      viewerId,
      viewerId,
      viewerId,
      viewerId,
      ...params,
      cursor.updatedAt,
      cursor.updatedAt,
      cursor.id,
      limit,
    );
  },

  countFavoritePlaylists(viewerId: string, q?: string): number {
    const { where, params } = favoritePlaylistConditions(viewerId, q);
    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total
         FROM music_playlist p
         JOIN user u ON u.id = p.user_id
         WHERE ${where}`,
      ).get(...params)?.total ?? 0
    );
  },

  createPlaylist(input: {
    id: string;
    userId: string;
    name: string;
    visibility: MusicVisibility;
    sortOrder: number;
    now: number;
  }): MusicPlaylistRow {
    const row = stmt<Record<string, unknown>, MusicPlaylistRow>(
      `INSERT INTO music_playlist (id, user_id, name, visibility, sort_order, created_at, updated_at)
       VALUES (@id, @userId, @name, @visibility, @sortOrder, @now, @now)
       RETURNING *`,
    ).get(input);

    if (!row) throw new Error('创建歌单失败');
    return row;
  },

  updatePlaylist(
    id: string,
    patch: { name?: string; visibility?: MusicVisibility; sortOrder?: number },
    now: number,
  ): MusicPlaylistRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.name !== undefined) {
      sets.push('name = ?');
      values.push(patch.name);
    }
    if (patch.visibility !== undefined) {
      sets.push('visibility = ?');
      values.push(patch.visibility);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], MusicPlaylistRow>(
      `UPDATE music_playlist SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新歌单失败');
    return row;
  },

  removePlaylist(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM music_playlist WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  /** 歌单内歌曲变化时刷新 updated_at，用于封面版本与排序 */
  touchPlaylist(id: string, now: number): void {
    stmt<[number, string]>('UPDATE music_playlist SET updated_at = ? WHERE id = ?').run(now, id);
  },

  softDeletePlaylist(userId: string, id: string, now: number): number {
    return stmt<[number, number, string, string]>(
      'UPDATE music_playlist SET deleted_at = ?, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
    ).run(now, now, userId, id).changes;
  },

  restorePlaylist(userId: string, id: string, now: number): number {
    return stmt<[number, string, string]>(
      'UPDATE music_playlist SET deleted_at = NULL, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL',
    ).run(now, userId, id).changes;
  },

  listTrashPlaylists(
    userId: string,
    limit: number,
    offset: number,
  ): { items: MusicPlaylistRow[]; total: number } {
    const items = stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE p.user_id = ? AND p.deleted_at IS NOT NULL
       ORDER BY p.deleted_at DESC, p.id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, userId, userId, userId, userId, limit, offset);
    const total =
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0;
    return { items, total };
  },

  listTrashPlaylistsAfter(
    userId: string,
    cursor: { deletedAt: number; id: string },
    limit: number,
  ): MusicPlaylistRow[] {
    return stmt<unknown[], MusicPlaylistRow>(
      `${PLAYLIST_SELECT}
       WHERE p.user_id = ? AND p.deleted_at IS NOT NULL
         AND (p.deleted_at < ? OR (p.deleted_at = ? AND p.id < ?))
       ORDER BY p.deleted_at DESC, p.id DESC
       LIMIT ?`,
    ).all(
      userId,
      userId,
      userId,
      userId,
      userId,
      cursor.deletedAt,
      cursor.deletedAt,
      cursor.id,
      limit,
    );
  },

  countTrashPlaylists(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0
    );
  },

  emptyPlaylistTrash(userId: string): MusicPlaylistRow[] {
    return stmt<[string], MusicPlaylistRow>(
      'DELETE FROM music_playlist WHERE user_id = ? AND deleted_at IS NOT NULL RETURNING *',
    ).all(userId);
  },

  countTracksByOwner(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_track WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  countPlaylists(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_playlist WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  maxPlaylistSortOrder(userId: string): number {
    return (
      stmt<[string], { value: number }>(
        'SELECT COALESCE(MAX(sort_order), 0) AS value FROM music_playlist WHERE user_id = ? AND deleted_at IS NULL',
      ).get(userId)?.value ?? 0
    );
  },

  playlistOrder(userId: string): Array<{ id: string; sort_order: number }> {
    return stmt<[string], { id: string; sort_order: number }>(
      `SELECT id, sort_order FROM music_playlist
       WHERE user_id = ? AND deleted_at IS NULL
       ORDER BY sort_order, created_at, id`,
    ).all(userId);
  },

  setPlaylistSortOrder(id: string, userId: string, sortOrder: number): void {
    stmt<[number, string, string]>(
      'UPDATE music_playlist SET sort_order = ? WHERE id = ? AND user_id = ?',
    ).run(sortOrder, id, userId);
  },

  playlistStats(id: string): {
    track_count: number;
    first_track_id: string | null;
    cover: string;
  } {
    return (
      stmt<
        [string, string, string],
        { track_count: number; first_track_id: string | null; cover: string }
      >(
        `SELECT
           (SELECT COUNT(*) FROM music_playlist_item i
            JOIN music_track t ON t.id = i.track_id
            WHERE i.playlist_id = ? AND t.deleted_at IS NULL) AS track_count,
           (SELECT t.id
            FROM music_playlist_item i
            JOIN music_track t ON t.id = i.track_id
            WHERE i.playlist_id = ? AND t.deleted_at IS NULL
            ORDER BY i.sort_order, t.created_at, t.id
            LIMIT 1) AS first_track_id,
           (SELECT t.cover
            FROM music_playlist_item i
            JOIN music_track t ON t.id = i.track_id
            WHERE i.playlist_id = ? AND t.deleted_at IS NULL
            ORDER BY i.sort_order, t.created_at, t.id
            LIMIT 1) AS cover`,
      ).get(id, id, id) ?? { track_count: 0, first_track_id: null, cover: '' }
    );
  },

  countPlaylistTracks(playlistId: string): number {
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total
         FROM music_playlist_item i
         JOIN music_track t ON t.id = i.track_id
         WHERE i.playlist_id = ? AND t.deleted_at IS NULL`,
      ).get(playlistId)?.total ?? 0
    );
  },

  playlistItemOrder(playlistId: string): Array<{ track_id: string; sort_order: number }> {
    return stmt<[string], { track_id: string; sort_order: number }>(
      `SELECT i.track_id, i.sort_order
       FROM music_playlist_item i
       JOIN music_track t ON t.id = i.track_id
       WHERE i.playlist_id = ? AND t.deleted_at IS NULL
       ORDER BY i.sort_order, i.track_id`,
    ).all(playlistId);
  },

  setPlaylistItemSortOrder(playlistId: string, trackId: string, sortOrder: number): void {
    stmt<[number, string, string]>(
      'UPDATE music_playlist_item SET sort_order = ? WHERE playlist_id = ? AND track_id = ?',
    ).run(sortOrder, playlistId, trackId);
  },

  listPlaylistTracks(playlistId: string, viewerId: string): MusicTrackRow[] {
    const where = [
      'item.playlist_id = ?',
      't.deleted_at IS NULL',
      // 永远排除第三方用户的私有曲目；viewerId 是歌单所有者时才包含其私有曲目
      "(t.visibility = 'public' OR t.user_id = ?)",
    ];
    const params: unknown[] = [viewerId, playlistId, viewerId];

    return stmt<unknown[], MusicTrackRow>(
      `SELECT t.*,
         COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
         u.username AS owner_username,
         EXISTS(
           SELECT 1 FROM music_favorite f
           WHERE f.track_id = t.id AND f.user_id = ?
         ) AS favorite
       FROM music_playlist_item item
       JOIN music_track t ON t.id = item.track_id
       JOIN user u ON u.id = t.user_id
       WHERE ${where.join(' AND ')}
       ORDER BY item.sort_order, t.created_at`,
    ).all(...params);
  },

  findPlaylistTrack(playlistId: string, viewerId: string, trackId: string): MusicTrackRow | null {
    return (
      stmt<[string, string, string, string], MusicTrackRow>(
        `SELECT t.*,
           COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
           u.username AS owner_username,
           EXISTS(
             SELECT 1 FROM music_favorite f
             WHERE f.track_id = t.id AND f.user_id = ?
           ) AS favorite
         FROM music_playlist_item item
         JOIN music_track t ON t.id = item.track_id
         JOIN user u ON u.id = t.user_id
         WHERE item.playlist_id = ? AND item.track_id = ?
           AND t.deleted_at IS NULL
           AND (t.visibility = 'public' OR t.user_id = ?)
         LIMIT 1`,
      ).get(viewerId, playlistId, trackId, viewerId) ?? null
    );
  },

  minPlaylistItemSortOrder(playlistId: string): number | null {
    return (
      stmt<[string], { value: number | null }>(
        'SELECT MIN(sort_order) AS value FROM music_playlist_item WHERE playlist_id = ?',
      ).get(playlistId)?.value ?? null
    );
  },

  addPlaylistTrack(playlistId: string, trackId: string, sortOrder?: number): boolean {
    if (sortOrder !== undefined) {
      return (
        stmt<[string, string, number]>(
          `INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
           VALUES (?, ?, ?)`,
        ).run(playlistId, trackId, sortOrder).changes > 0
      );
    }
    return (
      stmt<[string, string, string]>(
        `INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
         VALUES (?, ?, (SELECT COALESCE(MIN(sort_order), 1024) - 1024 FROM music_playlist_item WHERE playlist_id = ?))`,
      ).run(playlistId, trackId, playlistId).changes > 0
    );
  },

  addPlaylistTracks(playlistId: string, trackIds: string[]): number {
    if (trackIds.length === 0) return 0;
    return transaction(() => {
      const base = this.minPlaylistItemSortOrder(playlistId) ?? 1024;
      let added = 0;
      // 批量插到最前面，并保持传入顺序；超过分片大小时分批执行
      const batch = 200;
      for (let offset = 0; offset < trackIds.length; offset += batch) {
        const slice = trackIds.slice(offset, offset + batch);
        const placeholders = slice.map(() => '(?, ?, ?)').join(', ');
        const values: Array<string | number> = [];
        for (let i = 0; i < slice.length; i += 1) {
          const globalIndex = offset + i;
          values.push(playlistId, slice[i]!, base - (trackIds.length - globalIndex) * 1024);
        }
        added += stmt<Array<string | number>, { changes: number }>(
          `INSERT OR IGNORE INTO music_playlist_item (playlist_id, track_id, sort_order)
           VALUES ${placeholders}`,
        ).run(...values).changes;
      }
      return added;
    });
  },

  removePlaylistTrack(playlistId: string, trackId: string): void {
    stmt<[string, string]>(
      'DELETE FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?',
    ).run(playlistId, trackId);
  },

  removePlaylistTracks(playlistId: string, trackIds: string[]): number {
    if (trackIds.length === 0) return 0;
    return transaction(() => {
      let removed = 0;
      for (const chunk of chunkInternal(trackIds)) {
        const placeholders = chunk.map(() => '?').join(', ');
        removed += stmt<unknown[], { changes: number }>(
          `DELETE FROM music_playlist_item
           WHERE playlist_id = ? AND track_id IN (${placeholders})`,
        ).run(playlistId, ...chunk).changes;
      }
      return removed;
    });
  },

  setPlaylistFavorite(userId: string, playlistId: string, favorite: boolean, now: number): void {
    if (favorite) {
      stmt<[string, string, number]>(
        `INSERT INTO music_playlist_favorite (user_id, playlist_id, created_at)
         VALUES (?, ?, ?)
         ON CONFLICT (user_id, playlist_id) DO NOTHING`,
      ).run(userId, playlistId, now);
    } else {
      stmt<[string, string]>(
        'DELETE FROM music_playlist_favorite WHERE user_id = ? AND playlist_id = ?',
      ).run(userId, playlistId);
    }
  },

  playlistFavoriteCount(playlistId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM music_playlist_favorite WHERE playlist_id = ?',
      ).get(playlistId)?.total ?? 0
    );
  },

  isPlaylistFavorite(userId: string, playlistId: string): boolean {
    return Boolean(
      stmt<[string, string], { total: number }>(
        `SELECT COUNT(*) AS total FROM music_playlist_favorite
         WHERE user_id = ? AND playlist_id = ?`,
      ).get(userId, playlistId)?.total,
    );
  },

  findPlayback(userId: string): MusicPlaybackRow | null {
    return (
      stmt<[string], MusicPlaybackRow>('SELECT * FROM music_playback WHERE user_id = ?').get(
        userId,
      ) ?? null
    );
  },

  savePlayback(input: {
    userId: string;
    trackId: string | null;
    queue: string;
    position: number;
    playing: boolean;
    repeat: MusicRepeat;
    shuffle: boolean;
    deviceId: string;
    deviceName: string;
    now: number;
  }): MusicPlaybackRow {
    const row = stmt<Record<string, unknown>, MusicPlaybackRow>(
      `INSERT INTO music_playback
         (user_id, track_id, queue, position, playing, repeat, shuffle, device_id, device_name, updated_at)
       VALUES
         (@userId, @trackId, @queue, @position, @playing, @repeat, @shuffle, @deviceId, @deviceName, @now)
       ON CONFLICT (user_id) DO UPDATE SET
         track_id = excluded.track_id,
         queue = excluded.queue,
         position = excluded.position,
         playing = excluded.playing,
         repeat = excluded.repeat,
         shuffle = excluded.shuffle,
         device_id = excluded.device_id,
         device_name = excluded.device_name,
         updated_at = excluded.updated_at
       RETURNING *`,
    ).get({
      userId: input.userId,
      trackId: input.trackId,
      queue: input.queue,
      position: input.position,
      playing: input.playing ? 1 : 0,
      repeat: input.repeat,
      shuffle: input.shuffle ? 1 : 0,
      deviceId: input.deviceId,
      deviceName: input.deviceName,
      now: input.now,
    });

    if (!row) throw new Error('保存播放状态失败');
    return row;
  },

  /** 当前播放或队列中包含这些歌曲的播放状态所属用户 */
  listPlaybackUsersByTrackIds(trackIds: string[]): string[] {
    const unique = [...new Set(trackIds)];
    if (unique.length === 0) return [];
    // 每个 id 会生成一个 OR 分支，必须分片，否则超过约 999 个 id 会触发
    // SQLite 的 "Expression tree is too large (maximum depth 1000)"
    const users = new Set<string>();
    for (const chunk of chunkInternal(unique)) {
      const clauses = chunk.map(() => '(track_id = ? OR queue LIKE ?)').join(' OR ');
      const params: unknown[] = [];
      for (const id of chunk) {
        params.push(id, `%"${id}"%`);
      }
      const rows = stmt<unknown[], { user_id: string }>(
        `SELECT DISTINCT user_id FROM music_playback WHERE ${clauses}`,
      ).all(...params);
      for (const row of rows) users.add(row.user_id);
    }
    return [...users];
  },
};
