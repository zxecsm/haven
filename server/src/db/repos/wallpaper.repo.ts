import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';
import { nowMs } from '../../utils/time.js';

export type WallpaperType = 'desktop' | 'mobile';
export type WallpaperVisibility = 'public' | 'private';
export type WallpaperScope = 'mine' | 'public' | 'favorites' | 'all';

export interface WallpaperRow {
  id: string;
  user_id: string;
  title: string;
  path: string;
  type: WallpaperType;
  width: number;
  height: number;
  size: number;
  visibility: WallpaperVisibility;
  created_at: number;
  updated_at: number;
  deleted_at: number | null;
  owner_name?: string;
  owner_username?: string;
  favorite?: number;
  favorite_count?: number;
  /** 当前查看者收藏这张壁纸的时间，未收藏为 null */
  favorite_at?: number | null;
}

/** 当前查看者的收藏时间，收藏范围按它倒序（最新收藏在最前） */
const FAVORITE_AT_EXPR = `(SELECT wf.created_at FROM wallpaper_favorite wf
    WHERE wf.wallpaper_id = w.id AND wf.user_id = ?)`;

const WALLPAPER_SELECT = `
  SELECT w.*,
    COALESCE(NULLIF(u.display_name, ''), u.username) AS owner_name,
    u.username AS owner_username,
    (
      SELECT COUNT(*) FROM wallpaper_favorite wf
      WHERE wf.wallpaper_id = w.id
    ) AS favorite_count,
    EXISTS(
      SELECT 1 FROM wallpaper_favorite wf
      WHERE wf.wallpaper_id = w.id AND wf.user_id = ?
    ) AS favorite,
    ${FAVORITE_AT_EXPR} AS favorite_at
  FROM wallpaper w
  JOIN user u ON u.id = w.user_id
`;

export interface WallpaperListCursor {
  /** 排序时间：收藏范围是收藏时间，其它范围是壁纸创建时间 */
  sortAt: number;
  id: string;
}

export interface WallpaperTrashCursor {
  deletedAt: number;
  id: string;
}

/** 列表 / 计数共用的筛选条件，params 顺序与占位符一致 */
function buildFilter(
  viewerId: string,
  scope: WallpaperScope,
  type: WallpaperType | undefined,
): { where: string[]; params: unknown[] } {
  const where: string[] = ['w.deleted_at IS NULL'];
  const params: unknown[] = [];

  if (scope === 'mine') {
    where.push('w.user_id = ?');
    params.push(viewerId);
  } else if (scope === 'public') {
    where.push("w.visibility = 'public'");
  } else if (scope === 'favorites') {
    where.push(
      'EXISTS(SELECT 1 FROM wallpaper_favorite mine WHERE mine.wallpaper_id = w.id AND mine.user_id = ?)',
    );
    params.push(viewerId);
    where.push("(w.visibility = 'public' OR w.user_id = ?)");
    params.push(viewerId);
  }

  if (type) {
    where.push('w.type = ?');
    params.push(type);
  }

  return { where, params };
}

/**
 * 其它范围按新增时间倒序（最新在前）；
 * 收藏范围按收藏时间倒序，最新收藏的排最前。
 */
function orderClause(scope: WallpaperScope): string {
  return scope === 'favorites'
    ? 'ORDER BY favorite_at DESC, w.id DESC'
    : 'ORDER BY w.created_at DESC, w.id DESC';
}

export const wallpaperRepo = {
  listPage(
    viewerId: string,
    scope: WallpaperScope,
    type: WallpaperType | undefined,
    limit: number,
    offset: number,
  ): { items: WallpaperRow[]; total: number } {
    const { where, params } = buildFilter(viewerId, scope, type);
    const clause = `WHERE ${where.join(' AND ')}`;
    const items = stmt<unknown[], WallpaperRow>(
      `${WALLPAPER_SELECT}
       ${clause}
       ${orderClause(scope)}
       LIMIT ? OFFSET ?`,
    ).all(viewerId, viewerId, ...params, limit, offset);
    const total =
      stmt<unknown[], { total: number }>(`SELECT COUNT(*) AS total FROM wallpaper w ${clause}`).get(
        ...params,
      )?.total ?? 0;

    return { items, total };
  },

  listAfter(
    viewerId: string,
    scope: WallpaperScope,
    type: WallpaperType | undefined,
    limit: number,
    cursor: WallpaperListCursor,
  ): WallpaperRow[] {
    const { where, params } = buildFilter(viewerId, scope, type);

    if (scope === 'favorites') {
      // 收藏范围按收藏时间翻页，收藏顺序会随用户操作变化，前端按 id 去重
      where.push(`(${FAVORITE_AT_EXPR}, w.id) < (?, ?)`);
      params.push(viewerId, cursor.sortAt, cursor.id);
    } else {
      where.push('(w.created_at, w.id) < (?, ?)');
      params.push(cursor.sortAt, cursor.id);
    }

    return stmt<unknown[], WallpaperRow>(
      `${WALLPAPER_SELECT}
       WHERE ${where.join(' AND ')}
       ${orderClause(scope)}
       LIMIT ?`,
    ).all(viewerId, viewerId, ...params, limit);
  },

  count(viewerId: string, scope: WallpaperScope, type: WallpaperType | undefined): number {
    const { where, params } = buildFilter(viewerId, scope, type);

    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total FROM wallpaper w WHERE ${where.join(' AND ')}`,
      ).get(...params)?.total ?? 0
    );
  },

  countByOwner(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM wallpaper WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  findOwned(userId: string, id: string): WallpaperRow | null {
    return (
      stmt<[string, string, string, string], WallpaperRow>(
        `${WALLPAPER_SELECT} WHERE w.user_id = ? AND w.id = ? AND w.deleted_at IS NULL`,
      ).get(userId, userId, userId, id) ?? null
    );
  },

  findById(id: string): WallpaperRow | null {
    return (
      stmt<[string], WallpaperRow>(
        'SELECT * FROM wallpaper WHERE id = ? AND deleted_at IS NULL',
      ).get(id) ?? null
    );
  },

  findAnyById(id: string): WallpaperRow | null {
    return stmt<[string], WallpaperRow>('SELECT * FROM wallpaper WHERE id = ?').get(id) ?? null;
  },

  findForViewer(viewerId: string, id: string): WallpaperRow | null {
    return (
      stmt<[string, string, string], WallpaperRow>(
        `${WALLPAPER_SELECT} WHERE w.id = ? AND w.deleted_at IS NULL`,
      ).get(viewerId, viewerId, id) ?? null
    );
  },

  findByOwnerAndPath(userId: string, path: string): WallpaperRow | null {
    return (
      stmt<[string, string], WallpaperRow>(
        'SELECT * FROM wallpaper WHERE user_id = ? AND path = ? AND deleted_at IS NULL LIMIT 1',
      ).get(userId, path) ?? null
    );
  },

  /** 包含回收站记录，用于同内容重新上传时恢复旧壁纸 */
  findAnyByOwnerAndPath(userId: string, path: string): WallpaperRow | null {
    return (
      stmt<[string, string], WallpaperRow>(
        `SELECT * FROM wallpaper
         WHERE user_id = ? AND path = ?
         ORDER BY created_at DESC, id DESC LIMIT 1`,
      ).get(userId, path) ?? null
    );
  },

  randomOwn(userId: string, type?: WallpaperType): WallpaperRow | null {
    if (type) {
      return (
        stmt<[string, string], WallpaperRow>(
          `SELECT * FROM wallpaper
           WHERE user_id = ? AND type = ? AND deleted_at IS NULL
           ORDER BY RANDOM() LIMIT 1`,
        ).get(userId, type) ?? null
      );
    }
    return (
      stmt<[string], WallpaperRow>(
        'SELECT * FROM wallpaper WHERE user_id = ? AND deleted_at IS NULL ORDER BY RANDOM() LIMIT 1',
      ).get(userId) ?? null
    );
  },

  randomPublic(type?: WallpaperType): WallpaperRow | null {
    if (type) {
      return (
        stmt<[string], WallpaperRow>(
          `SELECT * FROM wallpaper
           WHERE visibility = 'public' AND type = ? AND deleted_at IS NULL
           ORDER BY RANDOM() LIMIT 1`,
        ).get(type) ?? null
      );
    }
    return (
      stmt<[], WallpaperRow>(
        "SELECT * FROM wallpaper WHERE visibility = 'public' AND deleted_at IS NULL ORDER BY RANDOM() LIMIT 1",
      ).get() ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    title: string;
    path: string;
    type: WallpaperType;
    width: number;
    height: number;
    size: number;
    visibility: WallpaperVisibility;
    now: number;
  }): WallpaperRow {
    const row = stmt<Record<string, unknown>, WallpaperRow>(
      `INSERT INTO wallpaper
         (id, user_id, title, path, type, width, height, size, visibility, created_at, updated_at)
       VALUES
         (@id, @userId, @title, @path, @type, @width, @height, @size, @visibility, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      title: input.title,
      path: input.path,
      type: input.type,
      width: input.width,
      height: input.height,
      size: input.size,
      visibility: input.visibility,
      now: input.now,
    });

    if (!row) throw new Error('保存壁纸失败');
    return row;
  },

  update(
    id: string,
    patch: { title?: string; type?: WallpaperType; visibility?: WallpaperVisibility },
    now: number,
  ): WallpaperRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.title !== undefined) {
      sets.push('title = ?');
      values.push(patch.title);
    }
    if (patch.type !== undefined) {
      sets.push('type = ?');
      values.push(patch.type);
    }
    if (patch.visibility !== undefined) {
      sets.push('visibility = ?');
      values.push(patch.visibility);
    }
    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], WallpaperRow>(
      `UPDATE wallpaper SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新壁纸失败');
    return row;
  },

  findAnyByIds(ids: string[]): WallpaperRow[] {
    const rows: WallpaperRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<string[], WallpaperRow>(
          `SELECT * FROM wallpaper WHERE id IN (${placeholders})`,
        ).all(...chunk),
      );
    }
    return rows;
  },

  softDeleteMany(ownerUserId: string, ids: string[], now: number): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE wallpaper SET deleted_at = ?
         WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
      ).run(now, ownerUserId, ...chunk).changes;
    }
    return count;
  },

  restoreMany(ownerUserId: string, ids: string[]): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE wallpaper SET deleted_at = NULL
         WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})`,
      ).run(ownerUserId, ...chunk).changes;
    }
    return count;
  },

  purgeMany(ownerUserId: string, ids: string[]): WallpaperRow[] {
    const rows: WallpaperRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], WallpaperRow>(
          `DELETE FROM wallpaper
           WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})
           RETURNING *`,
        ).all(ownerUserId, ...chunk),
      );
    }
    return rows;
  },

  softDelete(ownerUserId: string, id: string, now: number): number {
    return stmt<[number, number, string, string]>(
      'UPDATE wallpaper SET deleted_at = ?, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
    ).run(now, now, ownerUserId, id).changes;
  },

  restore(userId: string, id: string): number {
    return stmt<[number, string, string]>(
      'UPDATE wallpaper SET deleted_at = NULL, updated_at = ? WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL',
    ).run(nowMs(), userId, id).changes;
  },

  listTrashPage(
    userId: string,
    limit: number,
    offset: number,
  ): { items: WallpaperRow[]; total: number } {
    const items = stmt<[string, number, number], WallpaperRow>(
      `SELECT * FROM wallpaper
       WHERE user_id = ? AND deleted_at IS NOT NULL
       ORDER BY deleted_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
    const total =
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0;
    return { items, total };
  },

  listTrashAfter(userId: string, limit: number, cursor: WallpaperTrashCursor): WallpaperRow[] {
    return stmt<[string, number, number, string, number], WallpaperRow>(
      `SELECT * FROM wallpaper
       WHERE user_id = ? AND deleted_at IS NOT NULL
         AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
       ORDER BY deleted_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.deletedAt, cursor.deletedAt, cursor.id, limit);
  },

  countTrash(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).get(userId)?.total ?? 0
    );
  },

  findAllTrash(userId: string): WallpaperRow[] {
    return stmt<[string], WallpaperRow>(
      'SELECT * FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL ORDER BY deleted_at DESC, id DESC',
    ).all(userId);
  },

  emptyTrash(userId: string): WallpaperRow[] {
    return stmt<[string], WallpaperRow>(
      'DELETE FROM wallpaper WHERE user_id = ? AND deleted_at IS NOT NULL RETURNING *',
    ).all(userId);
  },

  /** 彻底删除：只允许删除已在回收站中的记录，活跃壁纸必须先软删除 */
  purge(userId: string, id: string): WallpaperRow | null {
    return (
      stmt<[string, string], WallpaperRow>(
        `DELETE FROM wallpaper
         WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL
         RETURNING *`,
      ).get(userId, id) ?? null
    );
  },

  setFavorite(userId: string, wallpaperId: string, favorite: boolean, now: number): void {
    if (favorite) {
      stmt<[string, string, number]>(
        `INSERT INTO wallpaper_favorite (user_id, wallpaper_id, created_at)
         VALUES (?, ?, ?)
         ON CONFLICT (user_id, wallpaper_id) DO NOTHING`,
      ).run(userId, wallpaperId, now);
    } else {
      stmt<[string, string]>(
        'DELETE FROM wallpaper_favorite WHERE user_id = ? AND wallpaper_id = ?',
      ).run(userId, wallpaperId);
    }
  },
};
