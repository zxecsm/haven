import { stmt, transaction } from '../client.js';
import { nowMs } from '../../utils/time.js';
import { escapeLike } from '../../utils/text.js';
import { chunkInternal } from '../../utils/batch.js';

export interface NotebookRow {
  id: string;
  user_id: string;
  parent_id: string | null;
  name: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
  deleted_at: number | null;
}

export const notebookRepo = {
  listByUser(userId: string): NotebookRow[] {
    return stmt<[string], NotebookRow>(
      `SELECT * FROM notebook
       WHERE user_id = ? AND deleted_at IS NULL
       ORDER BY sort_order, name COLLATE NOCASE, id`,
    ).all(userId);
  },

  /** 未删除分类数量：分页下拉先探测规模，避免超大账号直接拉全量 */
  countActive(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM notebook WHERE user_id = ? AND deleted_at IS NULL',
      ).get(userId)?.total ?? 0
    );
  },

  /** 按名称搜索分类（远程下拉用），只返回匹配项，祖先由调用方补齐 */
  searchByUser(userId: string, q: string, limit = 200): NotebookRow[] {
    const pattern = `%${escapeLike(q)}%`;
    return stmt<[string, string, number], NotebookRow>(
      `SELECT * FROM notebook
       WHERE user_id = ? AND deleted_at IS NULL
         AND name LIKE ? ESCAPE '\\'
       ORDER BY sort_order, name COLLATE NOCASE, id
       LIMIT ?`,
    ).all(userId, pattern, Math.max(1, Math.min(500, Math.trunc(limit))));
  },

  /** 按 id 批量取分类，用于给搜索结果补齐祖先路径 */
  listByIds(userId: string, ids: string[]): NotebookRow[] {
    if (ids.length === 0) return [];
    const rows: NotebookRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], NotebookRow>(
          `SELECT * FROM notebook
           WHERE user_id = ? AND deleted_at IS NULL AND id IN (${placeholders})`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  /** 懒加载树：只取某个分类的直接子分类，并带上是否还有子节点 */
  listChildren(
    userId: string,
    parentId: string | null,
  ): Array<NotebookRow & { has_children: number }> {
    return stmt<[string, string | null, string | null], NotebookRow & { has_children: number }>(
      `SELECT b.*,
              (
                EXISTS (
                  SELECT 1 FROM notebook c
                  WHERE c.parent_id = b.id AND c.deleted_at IS NULL AND c.user_id = b.user_id
                )
                OR EXISTS (
                  SELECT 1 FROM note n
                  WHERE n.notebook_id = b.id
                    AND n.user_id = b.user_id
                    AND n.parent_note_id IS NULL
                    AND n.status = 'active'
                )
              ) AS has_children
       FROM notebook b
       WHERE b.user_id = ? AND b.deleted_at IS NULL
         AND ((? IS NULL AND b.parent_id IS NULL) OR b.parent_id = ?)
       ORDER BY b.sort_order, b.name COLLATE NOCASE, b.id`,
    ).all(userId, parentId, parentId);
  },

  /** 某父分类下的直接子分类，用于拖拽定位计算顺序 */
  siblings(userId: string, parentId: string | null): NotebookRow[] {
    return stmt<[string, string | null, string | null], NotebookRow>(
      `SELECT * FROM notebook
       WHERE user_id = ? AND deleted_at IS NULL
         AND ((? IS NULL AND parent_id IS NULL) OR parent_id = ?)
       ORDER BY sort_order, id`,
    ).all(userId, parentId, parentId);
  },

  /** 目标父分类下当前最大的手动顺序 */
  maxSortOrder(userId: string, parentId: string | null): number {
    return (
      stmt<[string, string | null, string | null], { value: number }>(
        `SELECT COALESCE(MAX(sort_order), 0) AS value
         FROM notebook
         WHERE user_id = ? AND deleted_at IS NULL
           AND ((? IS NULL AND parent_id IS NULL) OR parent_id = ?)`,
      ).get(userId, parentId, parentId)?.value ?? 0
    );
  },

  /** 拖拽定位写回：只改父级与顺序，不刷新 updated_at */
  setPosition(
    id: string,
    userId: string,
    patch: { parentId: string | null; sortOrder: number },
  ): NotebookRow {
    const row = stmt<[string | null, number, string, string], NotebookRow>(
      `UPDATE notebook SET parent_id = ?, sort_order = ?
       WHERE id = ? AND user_id = ? AND deleted_at IS NULL
       RETURNING *`,
    ).get(patch.parentId, patch.sortOrder, id, userId);
    if (!row) throw new Error('更新分类位置失败');
    return row;
  },

  setSortOrder(id: string, userId: string, sortOrder: number): void {
    stmt<[number, string, string]>(
      'UPDATE notebook SET sort_order = ? WHERE id = ? AND user_id = ?',
    ).run(sortOrder, id, userId);
  },

  /** 包含回收站中的分类 */
  countAll(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM notebook WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  /** 分类在树中的层级，根分类为 1 */
  depth(userId: string, id: string): number {
    return (
      stmt<[string, string, string], { depth: number }>(
        `WITH RECURSIVE up(id, parent_id, depth) AS (
           SELECT id, parent_id, 1 FROM notebook
           WHERE id = ? AND user_id = ? AND deleted_at IS NULL
           UNION ALL
           SELECT b.id, b.parent_id, up.depth + 1
           FROM notebook b JOIN up ON b.id = up.parent_id
           WHERE b.user_id = ? AND b.deleted_at IS NULL
         )
         SELECT COALESCE(MAX(depth), 0) AS depth FROM up`,
      ).get(id, userId, userId)?.depth ?? 0
    );
  },

  /** 分类子树的最大相对层级（含其中的笔记和子笔记，叶子为 0） */
  subtreeHeight(userId: string, id: string): number {
    return (
      stmt<[string, string, string, string, string], { depth: number }>(
        `WITH RECURSIVE nodes(id, kind, depth) AS (
           SELECT id, 'folder', 0 FROM notebook
           WHERE id = ? AND user_id = ? AND deleted_at IS NULL
           UNION ALL
           SELECT b.id, 'folder', nodes.depth + 1
           FROM notebook b JOIN nodes ON b.parent_id = nodes.id
           WHERE nodes.kind = 'folder' AND b.user_id = ? AND b.deleted_at IS NULL
           UNION ALL
           SELECT n.id, 'note', nodes.depth + 1
           FROM note n JOIN nodes ON n.notebook_id = nodes.id
           WHERE nodes.kind = 'folder' AND n.user_id = ?
             AND n.parent_note_id IS NULL AND n.status = 'active'
           UNION ALL
           SELECT n.id, 'note', nodes.depth + 1
           FROM note n JOIN nodes ON n.parent_note_id = nodes.id
           WHERE nodes.kind = 'note' AND n.user_id = ? AND n.status = 'active'
         )
         SELECT COALESCE(MAX(depth), 0) AS depth FROM nodes`,
      ).get(id, userId, userId, userId, userId)?.depth ?? 0
    );
  },

  findOwned(userId: string, id: string): NotebookRow | null {
    return (
      stmt<[string, string], NotebookRow>(
        'SELECT * FROM notebook WHERE user_id = ? AND id = ? AND deleted_at IS NULL',
      ).get(userId, id) ?? null
    );
  },

  /** 包含回收站里的分类：恢复/彻底删除前需要读到 deleted 行 */
  findAnyOwned(userId: string, id: string): NotebookRow | null {
    return (
      stmt<[string, string], NotebookRow>(
        'SELECT * FROM notebook WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  /** 批量读取（含回收站分类），按 500 分片 */
  findAnyOwnedByIds(userId: string, ids: string[]): NotebookRow[] {
    const rows: NotebookRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], NotebookRow>(
          `SELECT * FROM notebook WHERE user_id = ? AND id IN (${placeholders})`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  create(input: {
    id: string;
    userId: string;
    parentId: string | null;
    name: string;
    sortOrder: number;
  }): NotebookRow {
    const now = nowMs();
    const row = stmt<Record<string, unknown>, NotebookRow>(
      `INSERT INTO notebook (id, user_id, parent_id, name, sort_order, created_at, updated_at)
       VALUES (@id, @userId, @parentId, @name, @sortOrder, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      parentId: input.parentId,
      name: input.name,
      sortOrder: input.sortOrder,
      now,
    });

    if (!row) throw new Error('创建笔记本失败');
    return row;
  },

  update(
    id: string,
    userId: string,
    patch: { name?: string; parentId?: string | null; sortOrder?: number },
  ): NotebookRow {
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

    sets.push('updated_at = ?');
    values.push(nowMs());

    const row = stmt<unknown[], NotebookRow>(
      `UPDATE notebook SET ${sets.join(', ')} WHERE id = ? AND user_id = ? RETURNING *`,
    ).get(...values, id, userId);

    if (!row) throw new Error('更新笔记本失败');
    return row;
  },

  /** 物理删除（清空回收站时使用） */
  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM notebook WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  /** 删除分类：整棵子分类一起进回收站 */
  softDeleteSubtree(id: string, userId: string, now: number): number {
    return stmt<[string, string, number, number, string]>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM notebook WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
       )
       UPDATE notebook SET deleted_at = ?, updated_at = ?
       WHERE id IN (SELECT id FROM sub) AND user_id = ? AND deleted_at IS NULL`,
    ).run(id, userId, now, now, userId).changes;
  },

  /** 恢复整棵分类（笔记不用动，分类恢复后会自动重新可见） */
  restoreSubtree(id: string, userId: string, now: number): number {
    return stmt<[string, string, number, string]>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM notebook WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
       )
       UPDATE notebook SET deleted_at = NULL, updated_at = ?
       WHERE id IN (SELECT id FROM sub) AND user_id = ? AND deleted_at IS NOT NULL`,
    ).run(id, userId, now, userId).changes;
  },

  /** 彻底删除分类：分类下的笔记（含子树）和分类一起删掉 */
  purgeSubtree(id: string, userId: string): { folders: number; notes: number } {
    return transaction(() => {
      const notes = stmt<[string, string, string], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM notebook WHERE id = ? AND user_id = ?
           UNION ALL
           SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
         )
         DELETE FROM note
         WHERE user_id = ? AND notebook_id IN (SELECT id FROM sub)`,
      ).run(id, userId, userId).changes;

      const folders = stmt<[string, string, string], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM notebook WHERE id = ? AND user_id = ?
           UNION ALL
           SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
         )
         DELETE FROM notebook
         WHERE user_id = ? AND id IN (SELECT id FROM sub)`,
      ).run(id, userId, userId).changes;

      return { folders, notes };
    });
  },

  /** 批量彻底删除回收站分类（含子树及其中笔记），按 500 分片 */
  purgeSubtrees(
    userId: string,
    ids: string[],
  ): { folders: number; notes: number; purgedIds: string[] } {
    const unique = [...new Set(ids)];
    let folders = 0;
    let notes = 0;
    const purgedIds: string[] = [];
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      notes += stmt<unknown[], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM notebook WHERE id IN (${placeholders}) AND user_id = ? AND deleted_at IS NOT NULL
           UNION ALL
           SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
           WHERE n.user_id = ?
         )
         DELETE FROM note WHERE user_id = ? AND notebook_id IN (SELECT id FROM sub)`,
      ).run(...chunk, userId, userId, userId).changes;

      const deleted = stmt<unknown[], { id: string }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM notebook WHERE id IN (${placeholders}) AND user_id = ? AND deleted_at IS NOT NULL
           UNION ALL
           SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
           WHERE n.user_id = ?
         )
         DELETE FROM notebook WHERE user_id = ? AND id IN (SELECT id FROM sub)
         RETURNING id`,
      ).all(...chunk, userId, userId, userId);
      folders += deleted.length;
      for (const row of deleted) {
        if (chunk.includes(row.id)) purgedIds.push(row.id);
      }
    }
    return { folders, notes, purgedIds };
  },

  /** 彻底删除回收站里的全部分类及其中的笔记 */
  purgeAllTrashed(userId: string): { folders: number; notes: number } {
    return transaction(() => {
      const notes = stmt<[string, string], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM notebook WHERE user_id = ? AND deleted_at IS NOT NULL
           UNION ALL
           SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
         )
         DELETE FROM note
         WHERE user_id = ? AND notebook_id IN (SELECT id FROM sub)`,
      ).run(userId, userId).changes;

      const folders = stmt<[string]>(
        'DELETE FROM notebook WHERE user_id = ? AND deleted_at IS NOT NULL',
      ).run(userId).changes;

      return { folders, notes };
    });
  },

  /** 包含已删除分类的分类子树最大相对层级（用于恢复前校验） */
  subtreeHeightAny(userId: string, id: string): number {
    return (
      stmt<[string, string, string, string, string], { depth: number }>(
        `WITH RECURSIVE nodes(id, kind, depth) AS (
           SELECT id, 'folder', 0 FROM notebook WHERE id = ? AND user_id = ?
           UNION ALL
           SELECT b.id, 'folder', nodes.depth + 1
           FROM notebook b JOIN nodes ON b.parent_id = nodes.id
           WHERE nodes.kind = 'folder' AND b.user_id = ?
           UNION ALL
           SELECT n.id, 'note', nodes.depth + 1
           FROM note n JOIN nodes ON n.notebook_id = nodes.id
           WHERE nodes.kind = 'folder' AND n.user_id = ? AND n.status = 'active'
           UNION ALL
           SELECT n.id, 'note', nodes.depth + 1
           FROM note n JOIN nodes ON n.parent_note_id = nodes.id
           WHERE nodes.kind = 'note' AND n.user_id = ? AND n.status = 'active'
         )
         SELECT COALESCE(MAX(depth), 0) AS depth FROM nodes`,
      ).get(id, userId, userId, userId, userId)?.depth ?? 0
    );
  },

  /** 分类子树全部 id（含已删除后代），用于删除时统一处理分享等附属数据 */
  subtreeIds(userId: string, id: string): string[] {
    return stmt<[string, string, string], { id: string }>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM notebook WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM notebook n JOIN sub ON n.parent_id = sub.id
         WHERE n.user_id = ?
       )
       SELECT id FROM sub`,
    )
      .all(id, userId, userId)
      .map((row) => row.id);
  },

  /** 回收站根分类：自己已删除，但父分类没有删除 */
  listDeletedRoots(userId: string): NotebookRow[] {
    return stmt<[string], NotebookRow>(
      `SELECT n.* FROM notebook n
       LEFT JOIN notebook p ON p.id = n.parent_id
       WHERE n.user_id = ? AND n.deleted_at IS NOT NULL
         AND (n.parent_id IS NULL OR p.id IS NULL OR p.deleted_at IS NULL)
       ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC`,
    ).all(userId);
  },

  /** 回收站根分类分页：按删除时间倒序取前 N 条，用于和笔记合并后分页 */
  listDeletedRootsPage(userId: string, limit: number): NotebookRow[] {
    return stmt<[string, number], NotebookRow>(
      `SELECT n.* FROM notebook n
       LEFT JOIN notebook p ON p.id = n.parent_id
       WHERE n.user_id = ? AND n.deleted_at IS NOT NULL
         AND (n.parent_id IS NULL OR p.id IS NULL OR p.deleted_at IS NULL)
       ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC
       LIMIT ?`,
    ).all(userId, limit);
  },

  countDeletedRoots(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total FROM notebook n
         LEFT JOIN notebook p ON p.id = n.parent_id
         WHERE n.user_id = ? AND n.deleted_at IS NOT NULL
           AND (n.parent_id IS NULL OR p.id IS NULL OR p.deleted_at IS NULL)`,
      ).get(userId)?.total ?? 0
    );
  },

  /** 指定已删除分类根对应的子树里还有多少篇活跃笔记 */
  deletedRootNoteCounts(userId: string, rootIds: readonly string[]): Map<string, number> {
    if (rootIds.length === 0) return new Map();
    const placeholders = rootIds.map(() => '?').join(',');
    const rows = stmt<string[], { root_id: string; total: number }>(
      `WITH RECURSIVE tree(root_id, id) AS (
         SELECT id, id FROM notebook
         WHERE user_id = ? AND deleted_at IS NOT NULL AND id IN (${placeholders})
         UNION ALL
         SELECT tree.root_id, n.id FROM notebook n
         JOIN tree ON n.parent_id = tree.id
         WHERE n.deleted_at IS NOT NULL AND n.user_id = ?
       )
       SELECT tree.root_id, COUNT(note.id) AS total
       FROM tree
       LEFT JOIN note ON note.notebook_id = tree.id AND note.status = 'active'
       GROUP BY tree.root_id`,
    ).all(userId, ...rootIds, userId);

    return new Map(rows.map((row) => [row.root_id, row.total]));
  },
};
