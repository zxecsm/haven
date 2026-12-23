import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export interface BookmarkGroupRow {
  id: string;
  user_id: string;
  parent_id: string | null;
  name: string;
  icon: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
}

export interface BookmarkRow {
  id: string;
  user_id: string;
  group_id: string | null;
  title: string;
  url: string;
  icon: string;
  description: string;
  tags_text: string;
  pinned: number;
  sort_order: number;
  deleted_at: number | null;
  created_at: number;
  updated_at: number;
}

export interface BookmarkCountsRow {
  all: number;
  ungrouped: number;
  trash: number;
  missingIcons: number;
}

export interface BookmarkListFilters {
  /** true 表示只看未分类，false 表示按 groupId 过滤 */
  ungrouped?: boolean;
  groupId?: string | null;
  /** 已经转义并加好 % 的 LIKE 模式 */
  pattern?: string;
  limit: number;
  offset: number;
}

export interface BookmarkListCursor {
  /** 手动排序时为 sort_order，按新增倒序时为 null */
  sortOrder: number | null;
  /** 手动排序时为 updated_at，按新增倒序时为 created_at */
  timestamp: number;
  id: string;
}

export interface BookmarkTrashCursor {
  deletedAt: number;
  id: string;
}

function compareManualOrder(a: BookmarkRow, b: BookmarkRow): number {
  return (
    a.sort_order - b.sort_order ||
    b.updated_at - a.updated_at ||
    (a.id < b.id ? 1 : a.id > b.id ? -1 : 0)
  );
}

function filterClause(
  userId: string,
  filters: Pick<BookmarkListFilters, 'ungrouped' | 'groupId' | 'pattern'>,
): {
  sql: string;
  values: unknown[];
} {
  const parts: string[] = ['user_id = ?', 'deleted_at IS NULL'];
  const values: unknown[] = [userId];

  if (filters.ungrouped) {
    parts.push('group_id IS NULL');
  } else if (filters.groupId) {
    parts.push('group_id = ?');
    values.push(filters.groupId);
  }

  if (filters.pattern) {
    parts.push(
      "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')",
    );
    values.push(filters.pattern, filters.pattern, filters.pattern, filters.pattern);
  }

  return { sql: parts.join(' AND '), values };
}

export const bookmarkGroupRepo = {
  listByUser(userId: string): BookmarkGroupRow[] {
    return stmt<[string], BookmarkGroupRow>(
      `SELECT * FROM bmk_group
       WHERE user_id = ?
       ORDER BY sort_order, name COLLATE NOCASE, id`,
    ).all(userId);
  },

  countAll(userId: string): number {
    const row = stmt<[string], { count: number }>(
      'SELECT COUNT(*) AS count FROM bmk_group WHERE user_id = ?',
    ).get(userId);
    return row?.count ?? 0;
  },

  findOwned(userId: string, id: string): BookmarkGroupRow | null {
    return (
      stmt<[string, string], BookmarkGroupRow>(
        'SELECT * FROM bmk_group WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    parentId: string | null;
    name: string;
    sortOrder: number;
    now: number;
  }): BookmarkGroupRow {
    const row = stmt<Record<string, unknown>, BookmarkGroupRow>(
      `INSERT INTO bmk_group (id, user_id, parent_id, name, sort_order, created_at, updated_at)
       VALUES (@id, @userId, @parentId, @name, @sortOrder, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      parentId: input.parentId,
      name: input.name,
      sortOrder: input.sortOrder,
      now: input.now,
    });

    if (!row) throw new Error('创建书签分组失败');
    return row;
  },

  update(
    id: string,
    patch: { name?: string; parentId?: string | null; sortOrder?: number; icon?: string },
    now: number,
  ): BookmarkGroupRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.name !== undefined) {
      sets.push('name = ?');
      values.push(patch.name);
    }
    if (patch.parentId !== undefined) {
      sets.push('parent_id = ?');
      values.push(patch.parentId);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }
    if (patch.icon !== undefined) {
      sets.push('icon = ?');
      values.push(patch.icon);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], BookmarkGroupRow>(
      `UPDATE bmk_group SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新书签分组失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM bmk_group WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  /**
   * 拖动分组：ids 为目标父级下的完整顺序时按传入顺序重排（0..n-1）；
   * 批量只移动部分分组时保留目标父级已有分组顺序，把传入分组追加到末尾。
   * 只更新传入 ids 的 parent_id / sort_order，不改动同父级的其他分组。
   */
  reorder(userId: string, ids: string[], parentId: string | null, now: number): number {
    const unique = [...new Set(ids)];
    if (unique.length === 0) return 0;

    const passed = new Set(unique);
    const remaining = this.listByUser(userId).filter(
      (group) => group.parent_id === parentId && !passed.has(group.id),
    );
    const base = remaining.reduce((max, group) => Math.max(max, group.sort_order), 0);
    const run = stmt<[string | null, number, number, string, string]>(
      'UPDATE bmk_group SET parent_id = ?, sort_order = ?, updated_at = ? WHERE id = ? AND user_id = ?',
    );

    let count = 0;
    unique.forEach((id, index) => {
      const sortOrder = remaining.length === 0 ? index : base + (index + 1) * 1024;
      count += run.run(parentId, sortOrder, now, id, userId).changes;
    });
    return count;
  },
};

export const bookmarkRepo = {
  listByUser(userId: string): BookmarkRow[] {
    return stmt<[string], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL
       ORDER BY sort_order, updated_at DESC, id DESC`,
    ).all(userId);
  },

  listPage(userId: string, filters: BookmarkListFilters): { rows: BookmarkRow[]; total: number } {
    const { sql, values } = filterClause(userId, filters);
    const total =
      stmt<unknown[], { count: number }>(`SELECT COUNT(*) AS count FROM bookmark WHERE ${sql}`).get(
        ...values,
      )?.count ?? 0;

    // 分组 / 未分类视图按手动顺序，全部 / 搜索按新增时间倒序
    const order =
      filters.groupId || filters.ungrouped
        ? 'sort_order, updated_at DESC, id DESC'
        : 'created_at DESC, id DESC';

    const rows = stmt<unknown[], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE ${sql}
       ORDER BY ${order}
       LIMIT ? OFFSET ?`,
    ).all(...values, filters.limit, filters.offset);

    return { rows, total };
  },

  countList(
    userId: string,
    filters: Pick<BookmarkListFilters, 'ungrouped' | 'groupId' | 'pattern'>,
  ): number {
    const { sql, values } = filterClause(userId, filters);
    return (
      stmt<unknown[], { count: number }>(`SELECT COUNT(*) AS count FROM bookmark WHERE ${sql}`).get(
        ...values,
      )?.count ?? 0
    );
  },

  listAfter(
    userId: string,
    filters: Pick<BookmarkListFilters, 'ungrouped' | 'groupId' | 'pattern'>,
    cursor: BookmarkListCursor,
    limit: number,
  ): BookmarkRow[] {
    const { sql, values } = filterClause(userId, filters);
    const manual = Boolean(filters.groupId || filters.ungrouped);

    if (manual) {
      if (cursor.sortOrder === null) throw new Error('手动排序游标缺少 sort_order');
      return stmt<unknown[], BookmarkRow>(
        `SELECT * FROM bookmark
         WHERE ${sql}
           AND (
             sort_order > ?
             OR (sort_order = ? AND (updated_at < ? OR (updated_at = ? AND id < ?)))
           )
         ORDER BY sort_order, updated_at DESC, id DESC
         LIMIT ?`,
      ).all(
        ...values,
        cursor.sortOrder,
        cursor.sortOrder,
        cursor.timestamp,
        cursor.timestamp,
        cursor.id,
        limit,
      );
    }

    return stmt<unknown[], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE ${sql}
         AND (created_at < ? OR (created_at = ? AND id < ?))
       ORDER BY created_at DESC, id DESC
       LIMIT ?`,
    ).all(...values, cursor.timestamp, cursor.timestamp, cursor.id, limit);
  },

  /** 分页读取多个分组（分享子树）内的活跃书签 */
  listPageByGroups(
    userId: string,
    groupIds: string[],
    limit: number,
    offset: number,
  ): { rows: BookmarkRow[]; total: number } {
    if (groupIds.length === 0) return { rows: [], total: 0 };

    let total = 0;
    const rows: BookmarkRow[] = [];
    const fetchLimit = offset + limit;
    for (const chunk of chunkInternal(groupIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      total +=
        stmt<unknown[], { count: number }>(
          `SELECT COUNT(*) AS count FROM bookmark
           WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (${placeholders})`,
        ).get(userId, ...chunk)?.count ?? 0;
      rows.push(
        ...stmt<unknown[], BookmarkRow>(
          `SELECT * FROM bookmark
           WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (${placeholders})
           ORDER BY sort_order, updated_at DESC, id DESC
           LIMIT ?`,
        ).all(userId, ...chunk, fetchLimit),
      );
    }

    rows.sort(compareManualOrder);
    return { rows: rows.slice(offset, offset + limit), total };
  },

  listAfterByGroups(
    userId: string,
    groupIds: string[],
    cursor: BookmarkListCursor,
    limit: number,
  ): BookmarkRow[] {
    if (groupIds.length === 0) return [];
    if (cursor.sortOrder === null) throw new Error('手动排序游标缺少 sort_order');

    const rows: BookmarkRow[] = [];
    for (const chunk of chunkInternal(groupIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], BookmarkRow>(
          `SELECT * FROM bookmark
           WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (${placeholders})
             AND (
               sort_order > ?
               OR (sort_order = ? AND (updated_at < ? OR (updated_at = ? AND id < ?)))
             )
           ORDER BY sort_order, updated_at DESC, id DESC
           LIMIT ?`,
        ).all(
          userId,
          ...chunk,
          cursor.sortOrder,
          cursor.sortOrder,
          cursor.timestamp,
          cursor.timestamp,
          cursor.id,
          limit,
        ),
      );
    }
    rows.sort(compareManualOrder);
    return rows.slice(0, limit);
  },

  countByGroups(userId: string, groupIds: string[]): number {
    if (groupIds.length === 0) return 0;
    let total = 0;
    for (const chunk of chunkInternal(groupIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      total +=
        stmt<unknown[], { count: number }>(
          `SELECT COUNT(*) AS count FROM bookmark
           WHERE user_id = ? AND deleted_at IS NULL AND group_id IN (${placeholders})`,
        ).get(userId, ...chunk)?.count ?? 0;
    }
    return total;
  },

  counts(userId: string): BookmarkCountsRow {
    const row = stmt<
      [string],
      { total: number; ungrouped: number; trash: number; missingIcons: number }
    >(
      `SELECT
         COALESCE(SUM(CASE WHEN deleted_at IS NULL THEN 1 ELSE 0 END), 0) AS total,
         COALESCE(SUM(CASE WHEN deleted_at IS NULL AND group_id IS NULL THEN 1 ELSE 0 END), 0) AS ungrouped,
         COALESCE(SUM(CASE WHEN deleted_at IS NOT NULL THEN 1 ELSE 0 END), 0) AS trash,
         COALESCE(SUM(CASE WHEN deleted_at IS NULL AND icon = '' THEN 1 ELSE 0 END), 0) AS missingIcons
       FROM bookmark
       WHERE user_id = ?`,
    ).get(userId);

    return {
      all: row?.total ?? 0,
      ungrouped: row?.ungrouped ?? 0,
      trash: row?.trash ?? 0,
      missingIcons: row?.missingIcons ?? 0,
    };
  },

  countByGroup(userId: string): Array<{ group_id: string; count: number }> {
    return stmt<[string], { group_id: string; count: number }>(
      `SELECT group_id, COUNT(*) AS count
       FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL AND group_id IS NOT NULL
       GROUP BY group_id`,
    ).all(userId);
  },

  /** 包含回收站的总数，用于数量上限 */
  countAll(userId: string): number {
    const row = stmt<[string], { count: number }>(
      'SELECT COUNT(*) AS count FROM bookmark WHERE user_id = ?',
    ).get(userId);
    return row?.count ?? 0;
  },

  trashPage(
    userId: string,
    options: { pattern?: string; limit: number; offset: number },
  ): { rows: BookmarkRow[]; total: number } {
    const parts = ['user_id = ?', 'deleted_at IS NOT NULL'];
    const values: unknown[] = [userId];

    if (options.pattern) {
      parts.push(
        "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')",
      );
      values.push(options.pattern, options.pattern, options.pattern, options.pattern);
    }

    const where = parts.join(' AND ');
    const total =
      stmt<unknown[], { count: number }>(
        `SELECT COUNT(*) AS count FROM bookmark WHERE ${where}`,
      ).get(...values)?.count ?? 0;

    const rows = stmt<unknown[], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE ${where}
       ORDER BY deleted_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(...values, options.limit, options.offset);

    return { rows, total };
  },

  trashAfter(
    userId: string,
    options: { pattern?: string },
    cursor: BookmarkTrashCursor,
    limit: number,
  ): BookmarkRow[] {
    const parts = ['user_id = ?', 'deleted_at IS NOT NULL'];
    const values: unknown[] = [userId];

    if (options.pattern) {
      parts.push(
        "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')",
      );
      values.push(options.pattern, options.pattern, options.pattern, options.pattern);
    }

    return stmt<unknown[], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE ${parts.join(' AND ')}
         AND (deleted_at < ? OR (deleted_at = ? AND id < ?))
       ORDER BY deleted_at DESC, id DESC
       LIMIT ?`,
    ).all(...values, cursor.deletedAt, cursor.deletedAt, cursor.id, limit);
  },

  trashCountFiltered(userId: string, pattern?: string): number {
    const parts = ['user_id = ?', 'deleted_at IS NOT NULL'];
    const values: unknown[] = [userId];

    if (pattern) {
      parts.push(
        "(title LIKE ? ESCAPE '\\' OR url LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\' OR tags_text LIKE ? ESCAPE '\\')",
      );
      values.push(pattern, pattern, pattern, pattern);
    }

    return (
      stmt<unknown[], { count: number }>(
        `SELECT COUNT(*) AS count FROM bookmark WHERE ${parts.join(' AND ')}`,
      ).get(...values)?.count ?? 0
    );
  },

  /** 缺失图标的活跃书签，用于后台补全 */
  listEmptyIcons(userId: string): Array<{ id: string; url: string }> {
    return stmt<[string], { id: string; url: string }>(
      `SELECT id, url FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL AND icon = ''
       ORDER BY created_at, id`,
    ).all(userId);
  },

  /** 已有图标的书签，用于按域名复用图标 */
  listIconSources(userId: string): Array<{ url: string; icon: string }> {
    return stmt<[string], { url: string; icon: string }>(
      `SELECT url, icon FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL AND icon <> ''`,
    ).all(userId);
  },

  /** 活跃书签的 (group_id, url)，导入时去重 */
  listActiveKeys(userId: string): Array<{ group_id: string | null; url: string }> {
    return stmt<[string], { group_id: string | null; url: string }>(
      'SELECT group_id, url FROM bookmark WHERE user_id = ? AND deleted_at IS NULL',
    ).all(userId);
  },

  maxSortOrder(userId: string, groupId: string | null): number {
    const row = stmt<[string, string | null], { value: number }>(
      `SELECT COALESCE(MAX(sort_order), 0) AS value
       FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL AND group_id IS ?`,
    ).get(userId, groupId);
    return row?.value ?? 0;
  },

  orderInGroup(userId: string, groupId: string | null): Array<{ id: string; sort_order: number }> {
    return stmt<[string, string | null], { id: string; sort_order: number }>(
      `SELECT id, sort_order FROM bookmark
       WHERE user_id = ? AND deleted_at IS NULL AND group_id IS ?
       ORDER BY sort_order, updated_at DESC, id DESC`,
    ).all(userId, groupId);
  },

  setSortOrder(id: string, sortOrder: number): void {
    stmt<[number, string]>('UPDATE bookmark SET sort_order = ? WHERE id = ?').run(sortOrder, id);
  },

  /** 补图标不刷新 updated_at，避免按最近更新展示时整批跳到前面 */
  setIcon(id: string, icon: string): void {
    stmt<[string, string]>('UPDATE bookmark SET icon = ? WHERE id = ?').run(icon, id);
  },

  existsIconForUser(userId: string, icon: string): boolean {
    return Boolean(
      stmt<[string, string], { ok: number }>(
        `SELECT 1 AS ok FROM bookmark
         WHERE user_id = ? AND icon = ? AND deleted_at IS NULL
         LIMIT 1`,
      ).get(userId, icon),
    );
  },

  search(userId: string, pattern: string, limit = 500): BookmarkRow[] {
    return stmt<[string, string, string, string, string, number], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE user_id = ?
         AND deleted_at IS NULL
         AND (
           title LIKE ? ESCAPE '\\'
           OR url LIKE ? ESCAPE '\\'
           OR description LIKE ? ESCAPE '\\'
           OR tags_text LIKE ? ESCAPE '\\'
         )
       ORDER BY updated_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, pattern, pattern, pattern, pattern, limit);
  },

  findOwned(userId: string, id: string): BookmarkRow | null {
    return (
      stmt<[string, string], BookmarkRow>(
        'SELECT * FROM bookmark WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    groupId: string | null;
    title: string;
    url: string;
    icon: string;
    description: string;
    tagsText: string;
    pinned: boolean;
    sortOrder: number;
    now: number;
  }): BookmarkRow {
    const row = stmt<Record<string, unknown>, BookmarkRow>(
      `INSERT INTO bookmark
         (id, user_id, group_id, title, url, icon, description, tags_text, pinned, sort_order, created_at, updated_at)
       VALUES
         (@id, @userId, @groupId, @title, @url, @icon, @description, @tagsText, @pinned, @sortOrder, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      groupId: input.groupId,
      title: input.title,
      url: input.url,
      icon: input.icon,
      description: input.description,
      tagsText: input.tagsText,
      pinned: input.pinned ? 1 : 0,
      sortOrder: input.sortOrder,
      now: input.now,
    });

    if (!row) throw new Error('创建书签失败');
    return row;
  },

  update(
    id: string,
    patch: {
      groupId?: string | null;
      title?: string;
      url?: string;
      icon?: string;
      description?: string;
      tagsText?: string;
      pinned?: boolean;
      sortOrder?: number;
    },
    now: number,
  ): BookmarkRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.groupId !== undefined) {
      sets.push('group_id = ?');
      values.push(patch.groupId);
    }
    if (patch.title !== undefined) {
      sets.push('title = ?');
      values.push(patch.title);
    }
    if (patch.url !== undefined) {
      sets.push('url = ?');
      values.push(patch.url);
    }
    if (patch.icon !== undefined) {
      sets.push('icon = ?');
      values.push(patch.icon);
    }
    if (patch.description !== undefined) {
      sets.push('description = ?');
      values.push(patch.description);
    }
    if (patch.tagsText !== undefined) {
      sets.push('tags_text = ?');
      values.push(patch.tagsText);
    }
    if (patch.pinned !== undefined) {
      sets.push('pinned = ?');
      values.push(patch.pinned ? 1 : 0);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], BookmarkRow>(
      `UPDATE bookmark SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新书签失败');
    return row;
  },

  move(ids: string[], groupId: string | null, userId: string, now: number): number {
    const base = this.maxSortOrder(userId, groupId);
    const run = stmt<[string | null, number, number, string, string]>(
      'UPDATE bookmark SET group_id = ?, sort_order = ?, updated_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NULL',
    );

    let count = 0;
    ids.forEach((id, index) => {
      count += run.run(groupId, base + (index + 1) * 1024, now, id, userId).changes;
    });
    return count;
  },

  /** 按传入顺序写入分组与排序，用于拖拽排序 / 跨分组移动 */
  reorder(ids: string[], groupId: string | null, userId: string, now: number): number {
    const run = stmt<[string | null, number, number, string, string]>(
      'UPDATE bookmark SET group_id = ?, sort_order = ?, updated_at = ? WHERE id = ? AND user_id = ? AND deleted_at IS NULL',
    );

    let count = 0;
    ids.forEach((id, index) => {
      count += run.run(groupId, index, now, id, userId).changes;
    });
    return count;
  },

  findTrashed(userId: string, id: string): BookmarkRow | null {
    return (
      stmt<[string, string], BookmarkRow>(
        'SELECT * FROM bookmark WHERE user_id = ? AND id = ? AND deleted_at IS NOT NULL',
      ).get(userId, id) ?? null
    );
  },

  trashList(userId: string): BookmarkRow[] {
    return stmt<[string], BookmarkRow>(
      `SELECT * FROM bookmark
       WHERE user_id = ? AND deleted_at IS NOT NULL
       ORDER BY deleted_at DESC, id DESC`,
    ).all(userId);
  },

  trashCount(userId: string): number {
    const row = stmt<[string], { count: number }>(
      'SELECT COUNT(*) AS count FROM bookmark WHERE user_id = ? AND deleted_at IS NOT NULL',
    ).get(userId);
    return row?.count ?? 0;
  },

  findOwnedMany(userId: string, ids: string[]): string[] {
    const found: string[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      const rows = stmt<string[], { id: string }>(
        `SELECT id FROM bookmark
         WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
      ).all(userId, ...chunk);
      for (const row of rows) found.push(row.id);
    }
    return found;
  },

  findTrashedMany(userId: string, ids: string[]): BookmarkRow[] {
    const found: BookmarkRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      found.push(
        ...stmt<string[], BookmarkRow>(
          `SELECT * FROM bookmark
           WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})`,
        ).all(userId, ...chunk),
      );
    }
    return found;
  },

  trash(userId: string, ids: string[], now: number): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE bookmark SET deleted_at = ?, pinned = 0, updated_at = ?
         WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
      ).run(now, now, userId, ...chunk).changes;
    }
    return count;
  },

  restore(userId: string, ids: string[], now: number): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `UPDATE bookmark SET deleted_at = NULL, updated_at = ?
         WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})`,
      ).run(now, userId, ...chunk).changes;
    }
    return count;
  },

  purge(userId: string, ids: string[]): number {
    let count = 0;
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      count += stmt<unknown[], { changes: number }>(
        `DELETE FROM bookmark
         WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})`,
      ).run(userId, ...chunk).changes;
    }
    return count;
  },

  emptyTrash(userId: string): number {
    return stmt<[string]>('DELETE FROM bookmark WHERE user_id = ? AND deleted_at IS NOT NULL').run(
      userId,
    ).changes;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM bookmark WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },
};
