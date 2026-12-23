import { stmt, transaction } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';
import type {
  NoteCursor,
  NoteRow,
  NoteSearchRow,
  NoteStatus,
  NoteTreeRow,
} from '../../modules/notes/types.js';
import { ulid } from '../../utils/id.js';

export interface ListNotesParams {
  userId: string;
  notebookId?: string;
  tag?: string;
  cursor?: NoteCursor;
  /** 多取一条用于判断是否还有下一页 */
  limit: number;
}

export interface SearchNotesParams {
  userId: string;
  /** 已经拼好的 FTS MATCH 表达式 */
  match: string;
  /** LIKE 回退时，每个片段对应的 %...% 模式 */
  likes: string[];
  notebookId?: string;
  tag?: string;
  limit: number;
  offset?: number;
}

export interface CreateNoteInput {
  id: string;
  userId: string;
  notebookId: string | null;
  parentNoteId: string | null;
  title: string;
  content: string;
  excerpt: string;
  tagsText: string;
  sortOrder: number;
  now: number;
}

export interface UpdateNoteInput {
  title?: string;
  content?: string;
  excerpt?: string;
  tagsText?: string;
  sortOrder?: number;
  notebookId?: string | null;
  parentNoteId?: string | null;
  status?: NoteStatus;
  deletedAt?: number | null;
  now: number;
}

/**
 * 组装公共过滤条件。
 * 只拼 SQL 片段和占位符，所有值都走参数绑定，避免注入。
 */
function filters(params: { userId: string; notebookId?: string; tag?: string }): {
  sql: string;
  values: unknown[];
} {
  const parts = [
    'n.user_id = ?',
    "n.status = 'active'",
    // 分类本身在回收站里时，里面的笔记也视为不可见
    `(n.notebook_id IS NULL OR EXISTS (
       SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
     ))`,
  ];
  const values: unknown[] = [params.userId];

  if (params.notebookId) {
    parts.push('n.notebook_id = ?');
    values.push(params.notebookId);
  }

  if (params.tag) {
    // EXISTS 比 JOIN + DISTINCT 更轻，且能命中 idx_note_tag_tag
    parts.push(
      `EXISTS (
         SELECT 1 FROM note_tag nt
         JOIN tag t ON t.id = nt.tag_id
         WHERE nt.note_id = n.id AND t.name = ? COLLATE NOCASE
       )`,
    );
    values.push(params.tag);
  }

  return { sql: parts.join(' AND '), values };
}

export const noteRepo = {
  findById(userId: string, id: string): NoteRow | null {
    return (
      stmt<[string, string], NoteRow>(
        `SELECT n.* FROM note n
         WHERE n.user_id = ? AND n.id = ? AND n.status != 'trashed'
           AND (n.notebook_id IS NULL OR EXISTS (
             SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
           ))`,
      ).get(userId, id) ?? null
    );
  },

  /** 批量取活跃且所在分类未删除的笔记，用于批量移动/删除前校验 */
  findActiveByIds(userId: string, ids: string[]): NoteRow[] {
    const rows: NoteRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], NoteRow>(
          `SELECT n.* FROM note n
           WHERE n.user_id = ? AND n.id IN (${placeholders}) AND n.status != 'trashed'
             AND (n.notebook_id IS NULL OR EXISTS (
               SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
             ))`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  create(input: CreateNoteInput): NoteRow {
    const row = stmt<Record<string, unknown>, NoteRow>(
      `INSERT INTO note
         (id, user_id, notebook_id, parent_note_id, title, content, excerpt, tags_text, sort_order, status, created_at, updated_at)
       VALUES
         (@id, @userId, @notebookId, @parentNoteId, @title, @content, @excerpt, @tagsText, @sortOrder, 'active', @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      notebookId: input.notebookId,
      parentNoteId: input.parentNoteId,
      title: input.title,
      content: input.content,
      excerpt: input.excerpt,
      tagsText: input.tagsText,
      sortOrder: input.sortOrder,
      now: input.now,
    });

    if (!row) throw new Error('创建笔记失败');
    return row;
  },

  update(id: string, userId: string, patch: UpdateNoteInput): NoteRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    // 只更新真正传入的字段，避免无意义的写放大
    if (patch.title !== undefined) {
      sets.push('title = ?');
      values.push(patch.title);
    }
    if (patch.content !== undefined) {
      sets.push('content = ?');
      values.push(patch.content);
    }
    if (patch.excerpt !== undefined) {
      sets.push('excerpt = ?');
      values.push(patch.excerpt);
    }
    if (patch.tagsText !== undefined) {
      sets.push('tags_text = ?');
      values.push(patch.tagsText);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }
    if (patch.notebookId !== undefined) {
      sets.push('notebook_id = ?');
      values.push(patch.notebookId);
    }
    if (patch.parentNoteId !== undefined) {
      sets.push('parent_note_id = ?');
      values.push(patch.parentNoteId);
    }
    if (patch.status !== undefined) {
      sets.push('status = ?');
      values.push(patch.status);
    }
    if (patch.deletedAt !== undefined) {
      sets.push('deleted_at = ?');
      values.push(patch.deletedAt);
    }

    sets.push('updated_at = ?');
    values.push(patch.now);

    const row = stmt<unknown[], NoteRow>(
      `UPDATE note SET ${sets.join(', ')} WHERE id = ? AND user_id = ? RETURNING *`,
    ).get(...values, id, userId);

    if (!row) throw new Error('更新笔记失败');
    return row;
  },

  /** 软删除：连同子树一起进回收站，避免留下看不见的孤儿笔记 */
  softDelete(id: string, userId: string, now: number): void {
    stmt<[string, string, string, number, number, string]>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM note WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
         WHERE n.user_id = ?
       )
       UPDATE note SET status = 'trashed', deleted_at = ?, updated_at = ?
       WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status != 'trashed'`,
    ).run(id, userId, userId, now, now, userId);
  },

  /** 批量软删除（含各自子树），按 500 分片 */
  softDeleteMany(userId: string, ids: string[], now: number): void {
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      stmt<unknown[], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM note WHERE id IN (${placeholders}) AND user_id = ?
           UNION ALL
           SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
           WHERE n.user_id = ?
         )
         UPDATE note SET status = 'trashed', deleted_at = ?, updated_at = ?
         WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status != 'trashed'`,
      ).run(...chunk, userId, userId, now, now, userId);
    }
  },

  /** 指定分类（含子分类）内的所有笔记 id，用于分类删除时撤销笔记分享 */
  idsByNotebookIds(userId: string, notebookIds: string[]): string[] {
    if (notebookIds.length === 0) return [];
    const result: string[] = [];
    for (const chunk of chunkInternal(notebookIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      result.push(
        ...stmt<unknown[], { id: string }>(
          `SELECT id FROM note WHERE user_id = ? AND notebook_id IN (${placeholders})`,
        )
          .all(userId, ...chunk)
          .map((row) => row.id),
      );
    }
    return result;
  },

  /** 某篇笔记的整棵子树 id（含自己），用于删除时统一清理附属数据 */
  subtreeIds(userId: string, id: string): string[] {
    return stmt<[string, string, string], { id: string }>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM note WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
         WHERE n.user_id = ?
       )
       SELECT id FROM sub`,
    )
      .all(id, userId, userId)
      .map((row) => row.id);
  },

  /** 批量取多篇笔记的整棵子树 id（并集），按 500 分片 */
  subtreeIdsMany(userId: string, ids: string[]): string[] {
    const result = new Set<string>();
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      const rows = stmt<unknown[], { id: string }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM note WHERE id IN (${placeholders}) AND user_id = ?
           UNION ALL
           SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
           WHERE n.user_id = ?
         )
         SELECT id FROM sub`,
      ).all(...chunk, userId, userId);
      for (const row of rows) result.add(row.id);
    }
    return [...result];
  },

  /** 回收站根节点：自己处于 trashed，但父节点不是 trashed（或没有父节点） */
  listTrashedRoots(userId: string, limit: number, offset: number): NoteRow[] {
    return stmt<[string, number, number], NoteRow>(
      `SELECT n.* FROM note n
       LEFT JOIN note p ON p.id = n.parent_note_id
       WHERE n.user_id = ? AND n.status = 'trashed'
         AND (n.parent_note_id IS NULL OR p.id IS NULL OR p.status != 'trashed')
       ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
  },

  /** 回收站所有根节点（分类也进回收站后由服务层合并排序） */
  listTrashedRootsAll(userId: string): NoteRow[] {
    return stmt<[string], NoteRow>(
      `SELECT n.* FROM note n
       LEFT JOIN note p ON p.id = n.parent_note_id
       WHERE n.user_id = ? AND n.status = 'trashed'
         AND (n.parent_note_id IS NULL OR p.id IS NULL OR p.status != 'trashed')
       ORDER BY n.deleted_at DESC, n.updated_at DESC, n.id DESC`,
    ).all(userId);
  },

  countTrashedRoots(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total FROM note n
         LEFT JOIN note p ON p.id = n.parent_note_id
         WHERE n.user_id = ? AND n.status = 'trashed'
           AND (n.parent_note_id IS NULL OR p.id IS NULL OR p.status != 'trashed')`,
      ).get(userId)?.total ?? 0
    );
  },

  /** 指定删除根对应的整棵 trashed 子树有多少条（含自己） */
  trashedSubtreeSizes(userId: string, rootIds: readonly string[]): Map<string, number> {
    if (rootIds.length === 0) return new Map();
    const placeholders = rootIds.map(() => '?').join(',');
    const rows = stmt<string[], { root_id: string; total: number }>(
      `WITH RECURSIVE tree(root_id, id) AS (
         SELECT id, id FROM note
         WHERE user_id = ? AND status = 'trashed' AND id IN (${placeholders})
         UNION ALL
         SELECT tree.root_id, n.id FROM note n
         JOIN tree ON n.parent_note_id = tree.id
         WHERE n.status = 'trashed' AND n.user_id = ?
       )
       SELECT root_id, COUNT(*) AS total FROM tree GROUP BY root_id`,
    ).all(userId, ...rootIds, userId);

    return new Map(rows.map((row) => [row.root_id, row.total]));
  },

  /** 包含回收站中的笔记：恢复/彻底删除前需要读到 trashed 行 */
  findAnyById(userId: string, id: string): NoteRow | null {
    return (
      stmt<[string, string], NoteRow>('SELECT * FROM note WHERE user_id = ? AND id = ?').get(
        userId,
        id,
      ) ?? null
    );
  },

  /** 批量读取（含回收站笔记），按 500 分片 */
  findAnyByIds(userId: string, ids: string[]): NoteRow[] {
    const rows: NoteRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], NoteRow>(
          `SELECT * FROM note WHERE user_id = ? AND id IN (${placeholders})`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },

  /** 包含回收站中的笔记 */
  countAll(userId: string): number {
    return (
      stmt<[string], { total: number }>('SELECT COUNT(*) AS total FROM note WHERE user_id = ?').get(
        userId,
      )?.total ?? 0
    );
  },

  /** 活跃笔记总数：已进回收站和所属分类已删除的都不算，和树里可见的笔记保持一致 */
  countActive(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total FROM note n
         WHERE n.user_id = ? AND n.status = 'active'
           AND (n.notebook_id IS NULL OR EXISTS (
             SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
           ))`,
      ).get(userId)?.total ?? 0
    );
  },

  /** 某个容器下的直接活跃笔记数：父笔记或分类根层 */
  countDirectActive(
    userId: string,
    notebookId: string | null,
    parentNoteId: string | null,
  ): number {
    if (parentNoteId) {
      return (
        stmt<[string, string], { total: number }>(
          `SELECT COUNT(*) AS total FROM note
           WHERE user_id = ? AND parent_note_id = ? AND status = 'active'`,
        ).get(userId, parentNoteId)?.total ?? 0
      );
    }
    if (notebookId) {
      return (
        stmt<[string, string], { total: number }>(
          `SELECT COUNT(*) AS total FROM note
           WHERE user_id = ? AND notebook_id = ? AND parent_note_id IS NULL
             AND status = 'active'`,
        ).get(userId, notebookId)?.total ?? 0
      );
    }
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total FROM note
         WHERE user_id = ? AND notebook_id IS NULL AND parent_note_id IS NULL
           AND status = 'active'`,
      ).get(userId)?.total ?? 0
    );
  },

  /** 笔记子树的最大相对层级（叶子为 0） */
  subtreeHeight(userId: string, id: string): number {
    return (
      stmt<[string, string, string], { depth: number }>(
        `WITH RECURSIVE sub(id, depth) AS (
           SELECT id, 0 FROM note WHERE id = ? AND user_id = ?
           UNION ALL
           SELECT n.id, sub.depth + 1
           FROM note n JOIN sub ON n.parent_note_id = sub.id
           WHERE n.user_id = ?
         )
         SELECT COALESCE(MAX(depth), 0) AS depth FROM sub`,
      ).get(id, userId, userId)?.depth ?? 0
    );
  },

  /** 批量计算笔记子树最大相对层级，用于批量移动前校验 */
  subtreeHeights(userId: string, ids: string[]): Map<string, number> {
    const result = new Map<string, number>();
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      const rows = stmt<unknown[], { root_id: string; depth: number }>(
        `WITH RECURSIVE sub(root_id, id, depth) AS (
           SELECT id, id, 0 FROM note WHERE id IN (${placeholders}) AND user_id = ?
           UNION ALL
           SELECT sub.root_id, n.id, sub.depth + 1
           FROM note n JOIN sub ON n.parent_note_id = sub.id
           WHERE n.user_id = ?
         )
         SELECT root_id, COALESCE(MAX(depth), 0) AS depth FROM sub GROUP BY root_id`,
      ).all(...chunk, userId, userId);
      for (const row of rows) result.set(row.root_id, row.depth);
    }
    return result;
  },

  /** 恢复整棵被删除的子树；如果原分类在回收站里，恢复后归入未分类（调用方负责事务） */
  restoreSubtree(id: string, userId: string, now: number): number {
    const changes = stmt<[string, string, number, string]>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM note WHERE id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
       )
       UPDATE note SET status = 'active', deleted_at = NULL, updated_at = ?
       WHERE id IN (SELECT id FROM sub) AND user_id = ? AND status = 'trashed'`,
    ).run(id, userId, now, userId).changes;

    if (changes > 0) {
      stmt<[string, string, string]>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM note WHERE id = ? AND user_id = ?
           UNION ALL
           SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
         )
         UPDATE note SET notebook_id = NULL
         WHERE id IN (SELECT id FROM sub) AND user_id = ?
           AND notebook_id IN (SELECT id FROM notebook WHERE deleted_at IS NOT NULL)`,
      ).run(id, userId, userId);
    }

    return changes;
  },

  /** 彻底删除一条（子树由 parent_note_id ON DELETE CASCADE 清理） */
  purge(id: string, userId: string): number {
    return stmt<[string, string]>(
      "DELETE FROM note WHERE id = ? AND user_id = ? AND status = 'trashed'",
    ).run(id, userId).changes;
  },

  /** 批量彻底删除回收站根笔记，返回实际删除的 id（按 500 分片） */
  purgeMany(userId: string, ids: string[]): string[] {
    const purged: string[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      const rows = stmt<unknown[], { id: string }>(
        `DELETE FROM note WHERE user_id = ? AND status = 'trashed' AND id IN (${placeholders})
         RETURNING id`,
      ).all(userId, ...chunk);
      for (const row of rows) purged.push(row.id);
    }
    return purged;
  },

  /** 清空回收站 */
  purgeAll(userId: string): number {
    return stmt<[string]>("DELETE FROM note WHERE user_id = ? AND status = 'trashed'").run(userId)
      .changes;
  },

  /**
   * 列表：游标分页（keyset）。
   *
   * 相比 OFFSET，翻到第 N 页时不需要扫描前 N-1 页的数据，
   * 配合 idx_note_list 的覆盖索引，深分页也能保持稳定耗时。
   */
  list(params: ListNotesParams): NoteRow[] {
    const { sql: where, values } = filters(params);
    const parts = [where];

    if (params.cursor) {
      // 排序是 sort_order DESC, updated_at DESC, id DESC。
      // 用行值比较表达 keyset 条件，SQLite 能直接沿索引定位，不会像 OR 组合那样退化。
      parts.push('(n.sort_order, n.updated_at, n.id) < (?, ?, ?)');
      values.push(params.cursor.sortOrder, params.cursor.updatedAt, params.cursor.id);
    }

    values.push(params.limit);

    return stmt<unknown[], NoteRow>(
      `SELECT n.* FROM note n
       WHERE ${parts.join(' AND ')}
       ORDER BY n.sort_order DESC, n.updated_at DESC, n.id DESC
       LIMIT ?`,
    ).all(...values);
  },

  /**
   * 全文搜索（FTS5 / trigram）。
   *
   * - bm25 权重：标题 5、正文 1，标题命中优先；
   * - snippet 直接由 SQLite 生成高亮片段，避免把整篇正文传给前端；
   * - rank 越小越相关。
   */
  searchFts(params: SearchNotesParams): NoteSearchRow[] {
    const { sql: where, values } = filters(params);

    return stmt<unknown[], NoteSearchRow>(
      `SELECT n.*,
              bm25(note_fts, 5.0, 1.0) AS rank,
              snippet(note_fts, 0, '<mark>', '</mark>', '…', 16) AS title_snippet,
              snippet(note_fts, 1, '<mark>', '</mark>', '…', 24) AS content_snippet
       FROM note_fts
       JOIN note n ON n.rowid = note_fts.rowid
       WHERE note_fts MATCH ? AND ${where}
       ORDER BY rank, n.updated_at DESC
       LIMIT ? OFFSET ?`,
    ).all(params.match, ...values, params.limit, params.offset ?? 0);
  },

  /**
   * 短关键词回退（< 3 字符）。
   * trigram 索引最少要 3 个字符，这里走 LIKE；配合覆盖索引 + LIMIT，
   * 在几万条笔记的规模下仍然可控。
   */
  searchLike(params: SearchNotesParams): NoteRow[] {
    const { sql: where, values } = filters(params);

    // 每个片段都要求命中标题或正文：AND 连接，保持「多词同时包含」的语义
    const likeClause = params.likes
      .map(() => "(n.title LIKE ? ESCAPE '\\' OR n.content LIKE ? ESCAPE '\\')")
      .join(' AND ');
    const likeValues = params.likes.flatMap((pattern) => [pattern, pattern]);

    return stmt<unknown[], NoteRow>(
      `SELECT n.* FROM note n
       WHERE ${where}
         AND ${likeClause}
       ORDER BY n.updated_at DESC
       LIMIT ? OFFSET ?`,
    ).all(...values, ...likeValues, params.limit, params.offset ?? 0);
  },

  /**
   * 树形列表：一次取回当前用户所有未删除笔记的轻量字段（不含正文），
   * 前端负责组树，避免递归查询 N 次。
   */
  listTree(userId: string): NoteTreeRow[] {
    return stmt<[string], NoteTreeRow>(
      `SELECT id, title, notebook_id, parent_note_id, sort_order, updated_at, excerpt
       FROM note n
       WHERE user_id = ? AND status = 'active'
         AND (notebook_id IS NULL OR EXISTS (
           SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
         ))
       ORDER BY sort_order DESC, updated_at DESC, id DESC`,
    ).all(userId);
  },

  /** 懒加载树：取某个分类或某篇笔记的直接子笔记（50 条一页） */
  listTreeChildren(params: {
    userId: string;
    notebookId?: string | null;
    parentNoteId?: string | null;
    root?: boolean;
    cursor?: NoteCursor;
    limit: number;
  }): Array<NoteTreeRow & { has_children: number }> {
    const parts = [
      'n.user_id = ?',
      "n.status = 'active'",
      `(n.notebook_id IS NULL OR EXISTS (
         SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
       ))`,
    ];
    const values: unknown[] = [params.userId];

    if (params.root) {
      parts.push('n.notebook_id IS NULL');
      parts.push('n.parent_note_id IS NULL');
    } else if (params.parentNoteId) {
      parts.push('n.parent_note_id = ?');
      values.push(params.parentNoteId);
    } else {
      parts.push('n.notebook_id = ?');
      values.push(params.notebookId ?? '');
      parts.push('n.parent_note_id IS NULL');
    }

    if (params.cursor) {
      parts.push('(n.sort_order, n.updated_at, n.id) < (?, ?, ?)');
      values.push(params.cursor.sortOrder, params.cursor.updatedAt, params.cursor.id);
    }

    values.push(params.limit);

    return stmt<unknown[], NoteTreeRow & { has_children: number }>(
      `SELECT n.id, n.title, n.notebook_id, n.parent_note_id, n.sort_order, n.updated_at, n.excerpt,
              EXISTS (
                SELECT 1 FROM note c
                WHERE c.parent_note_id = n.id AND c.status = 'active'
              ) AS has_children
       FROM note n
       WHERE ${parts.join(' AND ')}
       ORDER BY n.sort_order DESC, n.updated_at DESC, n.id DESC
       LIMIT ?`,
    ).all(...values);
  },

  /** 导出用：带正文的全部未删除笔记 */
  listAllWithContent(userId: string): NoteRow[] {
    return stmt<[string], NoteRow>(
      `SELECT * FROM note n
       WHERE user_id = ? AND status = 'active'
         AND (notebook_id IS NULL OR EXISTS (
           SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
         ))
       ORDER BY updated_at DESC, id DESC`,
    ).all(userId);
  },

  /** 导出用：只取指定 id 的未删除笔记，避免全库正文加载 */
  listByIdsWithContent(userId: string, ids: string[]): NoteRow[] {
    if (ids.length === 0) return [];
    const rows: NoteRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], NoteRow>(
          `SELECT * FROM note n
           WHERE user_id = ? AND status = 'active' AND id IN (${placeholders})
             AND (notebook_id IS NULL OR EXISTS (
               SELECT 1 FROM notebook b WHERE b.id = n.notebook_id AND b.deleted_at IS NULL
             ))`,
        ).all(userId, ...chunk),
      );
    }
    return rows.sort(
      (a, b) => b.updated_at - a.updated_at || (a.id < b.id ? 1 : a.id > b.id ? -1 : 0),
    );
  },

  /**
   * 笔记换文件夹时，整棵子树跟着换，保证树和 notebook_id 不漂移。
   * 递归 CTE 一条语句完成，避免在 JS 里逐层查询。
   */
  moveDescendantsToNotebook(
    noteId: string,
    notebookId: string | null,
    userId: string,
    now: number,
  ): number {
    return stmt<[string, string, string, string | null, number, string]>(
      `WITH RECURSIVE sub(id) AS (
         SELECT id FROM note WHERE parent_note_id = ? AND user_id = ?
         UNION ALL
         SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id WHERE n.user_id = ?
       )
       UPDATE note SET notebook_id = ?, updated_at = ?
       WHERE id IN (SELECT id FROM sub) AND user_id = ?`,
    ).run(noteId, userId, userId, notebookId, now, userId).changes;
  },

  /** 批量同步多篇笔记的整棵子树到目标分类，按 500 分片 */
  moveDescendantsManyToNotebook(
    noteIds: string[],
    notebookId: string | null,
    userId: string,
    now: number,
  ): number {
    let changes = 0;
    for (const chunk of chunkInternal(noteIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<unknown[], { changes: number }>(
        `WITH RECURSIVE sub(id) AS (
           SELECT id FROM note WHERE id IN (${placeholders}) AND user_id = ?
           UNION ALL
           SELECT n.id FROM note n JOIN sub ON n.parent_note_id = sub.id
           WHERE n.user_id = ?
         )
         UPDATE note SET notebook_id = ?, updated_at = ?
         WHERE id IN (SELECT id FROM sub) AND user_id = ?`,
      ).run(...chunk, userId, userId, notebookId, now, userId).changes;
    }
    return changes;
  },

  /** 批量移动到分类根层：固定字段更新，复用预编译语句 */
  moveToNotebookRoot(
    id: string,
    userId: string,
    notebookId: string | null,
    sortOrder: number,
    now: number,
  ): NoteRow {
    const row = stmt<[string | null, number, number, string, string], NoteRow>(
      `UPDATE note SET notebook_id = ?, parent_note_id = NULL, sort_order = ?, updated_at = ?
       WHERE id = ? AND user_id = ? AND status != 'trashed'
       RETURNING *`,
    ).get(notebookId, sortOrder, now, id, userId);
    if (!row) throw new Error('更新笔记位置失败');
    return row;
  },

  /** 目标位置当前最大的手动顺序，新笔记默认排最前 */
  maxSortOrder(userId: string, notebookId: string | null, parentNoteId: string | null): number {
    const row = stmt<[string, string | null, string | null], { value: number }>(
      `SELECT COALESCE(MAX(sort_order), 0) AS value
       FROM note
       WHERE user_id = ? AND status = 'active' AND notebook_id IS ? AND parent_note_id IS ?`,
    ).get(userId, notebookId, parentNoteId);
    return row?.value ?? 0;
  },

  /** 同一父节点下的笔记顺序，用于拖拽定位 */
  siblings(
    userId: string,
    notebookId: string | null,
    parentNoteId: string | null,
  ): Array<{ id: string; sort_order: number }> {
    return stmt<[string, string | null, string | null], { id: string; sort_order: number }>(
      `SELECT id, sort_order FROM note
       WHERE user_id = ? AND status = 'active' AND notebook_id IS ? AND parent_note_id IS ?
       ORDER BY sort_order DESC, updated_at DESC, id DESC`,
    ).all(userId, notebookId, parentNoteId);
  },

  /** 拖拽定位写回：不更新 updated_at，避免影响编辑器乐观锁 */
  setPosition(
    id: string,
    userId: string,
    patch: { notebookId: string | null; parentNoteId: string | null; sortOrder: number },
  ): NoteRow {
    const row = stmt<[string | null, string | null, number, string, string], NoteRow>(
      `UPDATE note SET notebook_id = ?, parent_note_id = ?, sort_order = ?
       WHERE id = ? AND user_id = ? AND status != 'trashed'
       RETURNING *`,
    ).get(patch.notebookId, patch.parentNoteId, patch.sortOrder, id, userId);
    if (!row) throw new Error('更新笔记位置失败');
    return row;
  },

  setSortOrder(id: string, userId: string, sortOrder: number): void {
    stmt<[number, string, string]>(
      'UPDATE note SET sort_order = ? WHERE id = ? AND user_id = ?',
    ).run(sortOrder, id, userId);
  },

  /**
   * 同步标签：先清空再按名字 upsert，整体放进一个事务。
   * 返回规范化后的标签名列表（去重、去空、截断长度）。
   */
  syncTags(noteId: string, userId: string, names: string[]): string[] {
    const cleaned = [...new Set(names.map((name) => name.trim()).filter((name) => name.length > 0))]
      .map((name) => name.slice(0, 32))
      .slice(0, 20);

    transaction(() => {
      stmt<[string, string, string]>(
        `DELETE FROM note_tag
         WHERE note_id = ?
           AND EXISTS (SELECT 1 FROM note WHERE id = ? AND user_id = ?)`,
      ).run(noteId, noteId, userId);

      for (const name of cleaned) {
        const tag = stmt<Record<string, unknown>, { id: string }>(
          `INSERT INTO tag (id, user_id, name, created_at)
           VALUES (@id, @userId, @name, @now)
           ON CONFLICT (user_id, name) DO UPDATE SET name = excluded.name
           RETURNING id`,
        ).get({ id: ulid(), userId, name, now: Date.now() });

        if (tag) {
          stmt<[string, string]>(
            'INSERT OR IGNORE INTO note_tag (note_id, tag_id) VALUES (?, ?)',
          ).run(noteId, tag.id);
        }
      }
    });

    return cleaned;
  },

  /** 一次查出整页笔记的标签，避免 N+1 查询 */
  tagsByNoteIds(noteIds: string[]): Map<string, string[]> {
    const result = new Map<string, string[]>();
    if (noteIds.length === 0) return result;

    for (const chunk of chunkInternal(noteIds)) {
      const placeholders = chunk.map(() => '?').join(',');
      const rows = stmt<unknown[], { note_id: string; name: string }>(
        `SELECT nt.note_id, t.name
         FROM note_tag nt
         JOIN tag t ON t.id = nt.tag_id
         WHERE nt.note_id IN (${placeholders})
         ORDER BY t.name`,
      ).all(...chunk);

      for (const row of rows) {
        const list = result.get(row.note_id) ?? [];
        list.push(row.name);
        result.set(row.note_id, list);
      }
    }
    return result;
  },
};
