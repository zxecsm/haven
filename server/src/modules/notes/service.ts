import { transaction } from '../../db/client.js';
import { noteRepo } from '../../db/repos/note.repo.js';
import { noteDraftRepo } from '../../db/repos/note-draft.repo.js';
import { noteRevisionRepo } from '../../db/repos/note-revision.repo.js';
import { notebookRepo } from '../../db/repos/notebook.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { escapeLike, normalizeTags, toExcerpt, tokenizeQuery } from '../../utils/text.js';
import { nowMs } from '../../utils/time.js';
import { revokeSharesForTarget, revokeSharesForTargets } from '../shares/cleanup.js';
import {
  assertCanCreateNote,
  assertCanImportNotes,
  assertCanMoveNote,
  assertCanMoveNotes,
  assertCanRestoreNote,
} from './limits.js';
import type { NoteCreateInput, NoteListQuery, NoteUpdateInput } from './schema.js';
import type { NoteCursor, NoteDetail, NoteRow, NoteSummary } from './types.js';

function toSummary(
  row: NoteRow,
  tags: string[],
  extra?: { snippet?: string | null; rank?: number },
): NoteSummary {
  return {
    id: row.id,
    title: row.title,
    excerpt: row.excerpt,
    snippet: extra?.snippet ?? null,
    sortOrder: row.sort_order,
    notebookId: row.notebook_id,
    parentNoteId: row.parent_note_id,
    tags,
    status: row.status,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
    ...(extra?.rank !== undefined ? { rank: extra.rank } : {}),
  };
}

function toDetail(row: NoteRow, tags: string[]): NoteDetail {
  return { ...toSummary(row, tags), content: row.content };
}

/** 游标：base64url(sortOrder.updatedAt.id)，前端只当作不透明字符串 */
function encodeCursor(row: Pick<NoteRow, 'sort_order' | 'updated_at' | 'id'>): string {
  return Buffer.from(`${row.sort_order}.${row.updated_at}.${row.id}`).toString('base64url');
}

function decodeCursor(raw: string | undefined): NoteCursor | undefined {
  if (!raw) return undefined;

  try {
    const [sortOrder, updatedAt, id] = Buffer.from(raw, 'base64url').toString('utf8').split('.');
    if (!sortOrder || !updatedAt || !id) throw new Error('bad cursor');

    const cursor: NoteCursor = {
      sortOrder: Number(sortOrder),
      updatedAt: Number(updatedAt),
      id,
    };

    if (!Number.isFinite(cursor.sortOrder) || !Number.isFinite(cursor.updatedAt)) {
      throw new Error('bad cursor');
    }
    return cursor;
  } catch {
    throw AppError.badRequest('分页游标无效');
  }
}

/** 搜索结果用 offset 游标；BM25 rank 是浮点数，不适合直接做 keyset */
function encodeSearchCursor(offset: number): string {
  return Buffer.from(`search:${offset}`).toString('base64url');
}

function decodeSearchCursor(raw: string | undefined): number {
  if (!raw) return 0;
  try {
    const text = Buffer.from(raw, 'base64url').toString('utf8');
    if (!text.startsWith('search:')) throw new Error('bad cursor');
    const value = Number(text.slice('search:'.length));
    if (!Number.isInteger(value) || value < 0) throw new Error('bad cursor');
    return value;
  } catch {
    throw AppError.badRequest('分页游标无效');
  }
}

/** 回收站用 offset 游标：笔记和分类两个来源合并后才分页 */
function encodeTrashCursor(offset: number): string {
  return Buffer.from(`trash:${offset}`).toString('base64url');
}

function decodeTrashCursor(raw: string | undefined): number {
  if (!raw) return 0;
  try {
    const text = Buffer.from(raw, 'base64url').toString('utf8');
    if (!text.startsWith('trash:')) throw new Error('bad cursor');
    const value = Number(text.slice('trash:'.length));
    if (!Number.isInteger(value) || value < 0) throw new Error('bad cursor');
    return value;
  } catch {
    throw AppError.badRequest('回收站游标无效');
  }
}

function assertNotebook(userId: string, notebookId: string | null | undefined): void {
  if (!notebookId) return;
  if (!notebookRepo.findOwned(userId, notebookId)) {
    throw AppError.badRequest('笔记本不存在');
  }
}

/**
 * 校验父笔记并防止成环：
 * 从候选父节点一路向上走，如果遇到自己就拒绝。
 */
function assertParent(userId: string, noteId: string | null, parentId: string): NoteRow {
  const parent = noteRepo.findById(userId, parentId);
  if (!parent) throw AppError.badRequest('父笔记不存在');

  const seen = new Set<string>();
  if (noteId) seen.add(noteId);

  let cursor: string | null = parentId;
  while (cursor) {
    if (seen.has(cursor)) throw AppError.badRequest('不能把笔记移动到自己的子笔记下');
    seen.add(cursor);

    const row = noteRepo.findById(userId, cursor);
    if (!row) throw AppError.badRequest('父笔记不存在');
    cursor = row.parent_note_id;
  }

  return parent;
}

/** 草稿标签以 JSON 数组保存，避免标签含空格时被拆碎 */
function encodeDraftTags(tags: string[]): string {
  return JSON.stringify(normalizeTags(tags));
}

function decodeDraftTags(raw: string): string[] {
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed)
      ? parsed.filter((item): item is string => typeof item === 'string')
      : [];
  } catch {
    return [];
  }
}

function safeFileName(name: string): string {
  const cleaned = name
    .replace(/[\\/:*?"<>|\u0000-\u001f]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 120);
  return cleaned || '未命名笔记';
}

function uniqueFileName(name: string, used: Set<string>): string {
  let candidate = `${safeFileName(name)}.md`;
  let index = 1;
  while (used.has(candidate.toLowerCase())) {
    index += 1;
    candidate = `${safeFileName(name)} (${index}).md`;
  }
  used.add(candidate.toLowerCase());
  return candidate;
}

/** 解析可选的 YAML frontmatter，只识别 title/tags，正文原样保留 */
function parseMarkdownFile(raw: string): { title: string; tags: string[]; content: string } {
  const text = raw.replace(/^\uFEFF/, '');
  const match = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?/.exec(text);
  if (!match) return { title: '', tags: [], content: text };

  const meta = match[1] ?? '';
  const content = text.slice(match[0].length);
  let title = '';
  const tags: string[] = [];

  for (const line of meta.split(/\r?\n/)) {
    const separator = line.indexOf(':');
    if (separator < 0) continue;
    const key = line.slice(0, separator).trim().toLowerCase();
    const value = line.slice(separator + 1).trim();
    if (key === 'title') title = value.replace(/^["']|["']$/g, '').trim();
    if (key === 'tags') {
      const json = /^\[(.*)\]$/.exec(value);
      if (json) {
        for (const item of (json[1] ?? '').split(',')) {
          const tag = item
            .trim()
            .replace(/^["']|["']$/g, '')
            .trim();
          if (tag) tags.push(tag);
        }
      } else {
        for (const item of value.split(/[,，]/)) {
          const tag = item
            .trim()
            .replace(/^["']|["']$/g, '')
            .trim();
          if (tag) tags.push(tag);
        }
      }
    }
  }

  return { title, tags, content };
}

export const noteService = {
  /** 列表 + 搜索统一入口：有 q 走搜索，没有 q 走游标分页列表 */
  list(userId: string, query: NoteListQuery): { items: NoteSummary[]; nextCursor: string | null } {
    if (!query.q) {
      const rows = noteRepo.list({
        userId,
        notebookId: query.notebookId,
        tag: query.tag,
        cursor: decodeCursor(query.cursor),
        limit: query.limit + 1,
      });

      const hasMore = rows.length > query.limit;
      const page = hasMore ? rows.slice(0, query.limit) : rows;
      const tagMap = noteRepo.tagsByNoteIds(page.map((row) => row.id));

      return {
        items: page.map((row) => toSummary(row, tagMap.get(row.id) ?? [])),
        nextCursor: hasMore ? encodeCursor(page[page.length - 1] as NoteRow) : null,
      };
    }

    return noteService.search(userId, query);
  },

  /**
   * 搜索策略：
   * - 所有词都 >= 3 字符：走 FTS5 trigram + bm25 排序；
   * - 有 1~2 个字符的词：trigram 索引命不中，回退 LIKE（多词 AND）。
   * 每页 50 左右，用 offset 游标翻页，保持当前排序。
   */
  search(
    userId: string,
    query: NoteListQuery,
  ): { items: NoteSummary[]; nextCursor: string | null } {
    const tokens = tokenizeQuery(query.q ?? '');
    if (tokens.length === 0) return { items: [], nextCursor: null };

    const offset = decodeSearchCursor(query.cursor);
    const limit = query.limit;
    const useFts = tokens.every((token) => token.length >= 3);
    const tagMap = new Map<string, string[]>();

    if (useFts) {
      // 每个词用双引号包成短语，避免用户输入被当作 FTS 语法
      const match = tokens.map((token) => `"${token.replace(/"/g, '""')}"`).join(' AND ');

      const rows = noteRepo.searchFts({
        userId,
        match,
        likes: [],
        notebookId: query.notebookId,
        tag: query.tag,
        limit: limit + 1,
        offset,
      });

      const hasMore = rows.length > limit;
      const page = hasMore ? rows.slice(0, limit) : rows;

      for (const [id, tags] of noteRepo.tagsByNoteIds(page.map((row) => row.id))) {
        tagMap.set(id, tags);
      }

      return {
        items: page.map((row) => {
          // 正文命中优先用正文片段；只命中标题时用标题片段，避免退回未高亮的摘要
          const snippet = row.content_snippet?.includes('<mark>')
            ? row.content_snippet
            : row.title_snippet?.includes('<mark>')
              ? row.title_snippet
              : row.excerpt;

          return toSummary(row, tagMap.get(row.id) ?? [], { snippet, rank: row.rank });
        }),
        nextCursor: hasMore ? encodeSearchCursor(offset + limit) : null,
      };
    }

    const rows = noteRepo.searchLike({
      userId,
      match: '',
      likes: tokens.map((token) => `%${escapeLike(token)}%`),
      notebookId: query.notebookId,
      tag: query.tag,
      limit: limit + 1,
      offset,
    });

    const hasMore = rows.length > limit;
    const page = hasMore ? rows.slice(0, limit) : rows;

    for (const [id, tags] of noteRepo.tagsByNoteIds(page.map((row) => row.id))) {
      tagMap.set(id, tags);
    }

    return {
      items: page.map((row) => toSummary(row, tagMap.get(row.id) ?? [])),
      nextCursor: hasMore ? encodeSearchCursor(offset + limit) : null,
    };
  },

  get(userId: string, id: string): NoteDetail {
    const row = noteRepo.findById(userId, id);
    if (!row) throw AppError.notFound('笔记不存在');

    const tags = noteRepo.tagsByNoteIds([row.id]).get(row.id) ?? [];
    return toDetail(row, tags);
  },

  /** 侧边栏树：文件夹 + 所有未删除笔记的轻量信息，前端组树 */
  tree(userId: string): {
    folders: Array<{ id: string; name: string; parentId: string | null; sortOrder: number }>;
    notes: Array<{
      id: string;
      title: string;
      parentNoteId: string | null;
      notebookId: string | null;
      sortOrder: number;
      updatedAt: number;
      excerpt: string;
    }>;
  } {
    return {
      folders: notebookRepo.listByUser(userId).map((folder) => ({
        id: folder.id,
        name: folder.name,
        parentId: folder.parent_id,
        sortOrder: folder.sort_order,
      })),
      notes: noteRepo.listTree(userId).map((note) => ({
        id: note.id,
        title: note.title,
        parentNoteId: note.parent_note_id,
        notebookId: note.notebook_id,
        sortOrder: note.sort_order,
        updatedAt: note.updated_at,
        excerpt: note.excerpt,
      })),
    };
  },

  /** 侧边栏底部统计：活跃笔记、未删除分类、回收站根节点数量 */
  stats(userId: string): { notes: number; folders: number; trashed: number } {
    return {
      notes: noteRepo.countActive(userId),
      folders: notebookRepo.countActive(userId),
      trashed: noteRepo.countTrashedRoots(userId) + notebookRepo.countDeletedRoots(userId),
    };
  },

  /** 按需加载树：只取某个节点的直接子分类 / 子笔记 */
  treeChildren(
    userId: string,
    input: {
      parentType: 'root' | 'folder' | 'note';
      parentId?: string;
      cursor?: string;
      limit: number;
    },
  ): {
    folders: Array<{
      id: string;
      name: string;
      parentId: string | null;
      sortOrder: number;
      hasChildren: boolean;
    }>;
    notes: Array<{
      id: string;
      title: string;
      parentNoteId: string | null;
      notebookId: string | null;
      sortOrder: number;
      updatedAt: number;
      excerpt: string;
      hasChildren: boolean;
    }>;
    nextCursor: string | null;
  } {
    let notebookId: string | null = null;
    let parentNoteId: string | null = null;
    let folders: Array<{
      id: string;
      name: string;
      parentId: string | null;
      sortOrder: number;
      hasChildren: boolean;
    }> = [];

    if (input.parentType === 'folder') {
      if (!input.parentId) throw AppError.badRequest('缺少分类 ID');
      if (!notebookRepo.findOwned(userId, input.parentId)) {
        throw AppError.notFound('分类不存在');
      }
      notebookId = input.parentId;
      folders = notebookRepo.listChildren(userId, input.parentId).map((folder) => ({
        id: folder.id,
        name: folder.name,
        parentId: folder.parent_id,
        sortOrder: folder.sort_order,
        hasChildren: folder.has_children === 1,
      }));
    } else if (input.parentType === 'note') {
      if (!input.parentId) throw AppError.badRequest('缺少笔记 ID');
      if (!noteRepo.findById(userId, input.parentId)) {
        throw AppError.notFound('笔记不存在');
      }
      parentNoteId = input.parentId;
    } else {
      folders = notebookRepo.listChildren(userId, null).map((folder) => ({
        id: folder.id,
        name: folder.name,
        parentId: folder.parent_id,
        sortOrder: folder.sort_order,
        hasChildren: folder.has_children === 1,
      }));
    }

    const rows = noteRepo.listTreeChildren({
      userId,
      notebookId,
      parentNoteId,
      root: input.parentType === 'root',
      cursor: decodeCursor(input.cursor),
      limit: input.limit + 1,
    });

    const hasMore = rows.length > input.limit;
    const page = hasMore ? rows.slice(0, input.limit) : rows;
    const last = page[page.length - 1];

    return {
      folders,
      notes: page.map((note) => ({
        id: note.id,
        title: note.title,
        parentNoteId: note.parent_note_id,
        notebookId: note.notebook_id,
        sortOrder: note.sort_order,
        updatedAt: note.updated_at,
        excerpt: note.excerpt,
        hasChildren: note.has_children === 1,
      })),
      nextCursor: hasMore && last ? encodeCursor(last) : null,
    };
  },

  /** 当前笔记的所有祖先：用于懒加载后自动展开到目标笔记 */
  treePath(
    userId: string,
    noteId: string,
  ): {
    folders: Array<{ id: string; name: string; parentId: string | null; sortOrder: number }>;
    notes: Array<{ id: string; title: string; parentNoteId: string | null }>;
  } {
    const note = noteRepo.findById(userId, noteId);
    if (!note) throw AppError.notFound('笔记不存在');

    const folders: Array<{
      id: string;
      name: string;
      parentId: string | null;
      sortOrder: number;
    }> = [];
    const seenFolders = new Set<string>();
    let folderId = note.notebook_id;
    while (folderId && !seenFolders.has(folderId)) {
      seenFolders.add(folderId);
      const folder = notebookRepo.findOwned(userId, folderId);
      if (!folder) break;
      folders.unshift({
        id: folder.id,
        name: folder.name,
        parentId: folder.parent_id,
        sortOrder: folder.sort_order,
      });
      folderId = folder.parent_id;
    }

    const notes: Array<{ id: string; title: string; parentNoteId: string | null }> = [];
    const seenNotes = new Set<string>();
    let parentNoteId = note.parent_note_id;
    while (parentNoteId && !seenNotes.has(parentNoteId)) {
      seenNotes.add(parentNoteId);
      const parent = noteRepo.findById(userId, parentNoteId);
      if (!parent) break;
      notes.unshift({
        id: parent.id,
        title: parent.title,
        parentNoteId: parent.parent_note_id,
      });
      parentNoteId = parent.parent_note_id;
    }

    return { folders, notes };
  },

  create(userId: string, input: NoteCreateInput, notify = true, enforceLimits = true): NoteDetail {
    let notebookId = input.notebookId ?? null;
    const parentNoteId = input.parentNoteId ?? null;

    // 子笔记跟随父笔记所在文件夹，避免树和分组不一致
    if (parentNoteId) {
      const parent = assertParent(userId, null, parentNoteId);
      notebookId = parent.notebook_id;
    }

    assertNotebook(userId, notebookId);
    if (enforceLimits) assertCanCreateNote(userId, notebookId, parentNoteId);

    const id = ulid();
    const tags = normalizeTags(input.tags);
    const now = nowMs();

    const row = transaction(() => {
      const created = noteRepo.create({
        id,
        userId,
        notebookId,
        parentNoteId,
        title: input.title,
        content: input.content,
        excerpt: toExcerpt(input.content),
        tagsText: tags.join(' '),
        sortOrder: noteRepo.maxSortOrder(userId, notebookId, parentNoteId) + 1024,
        now,
      });

      noteRepo.syncTags(id, userId, tags);
      return created;
    });

    const detail = toDetail(row, tags);
    if (notify) {
      publishToUser(userId, 'notes', { kind: 'note-created', note: toSummary(row, tags) });
    }
    return detail;
  },

  update(userId: string, id: string, input: NoteUpdateInput): NoteDetail {
    const existing = noteRepo.findById(userId, id);
    if (!existing) throw AppError.notFound('笔记不存在');

    // 乐观锁：正文/标题保存时检查是否被其它设备改过
    if (
      (input.title !== undefined || input.content !== undefined) &&
      input.baseUpdatedAt !== undefined &&
      existing.updated_at !== input.baseUpdatedAt
    ) {
      throw new AppError(
        'NOTE_CONFLICT',
        '笔记已在其他设备更新',
        409,
        '请选择加载最新内容或覆盖保存',
      );
    }

    let nextNotebookId =
      input.notebookId !== undefined ? (input.notebookId ?? null) : existing.notebook_id;
    let nextParentNoteId =
      input.parentNoteId !== undefined ? (input.parentNoteId ?? null) : existing.parent_note_id;

    if (input.parentNoteId !== undefined && input.parentNoteId !== null) {
      const parent = assertParent(userId, id, input.parentNoteId);
      nextNotebookId = parent.notebook_id;
      nextParentNoteId = parent.id;
    } else if (
      input.parentNoteId === undefined &&
      input.notebookId !== undefined &&
      nextNotebookId !== existing.notebook_id &&
      existing.parent_note_id
    ) {
      // 只改分类时必须保持「父子在同一分类」不变量：脱离原父笔记成为目标分类根笔记
      nextParentNoteId = null;
    }

    assertNotebook(userId, nextNotebookId);

    const notebookChanged = nextNotebookId !== existing.notebook_id;
    const parentChanged = nextParentNoteId !== existing.parent_note_id;
    if (notebookChanged || parentChanged) {
      assertCanMoveNote(userId, id, nextNotebookId, nextParentNoteId);
    }

    const tags = input.tags ? normalizeTags(input.tags) : undefined;
    const now = nowMs();

    const contentChanged = input.content !== undefined && input.content !== existing.content;
    const titleChanged = input.title !== undefined && input.title !== existing.title;

    const row = transaction(() => {
      if (contentChanged || titleChanged) {
        noteRevisionRepo.insert({
          id: ulid(),
          userId,
          noteId: existing.id,
          title: existing.title,
          content: existing.content,
          size: Buffer.byteLength(existing.content, 'utf8'),
          now,
        });
      }

      const updated = noteRepo.update(id, userId, {
        ...(input.title !== undefined ? { title: input.title } : {}),
        ...(input.content !== undefined
          ? { content: input.content, excerpt: toExcerpt(input.content) }
          : {}),
        ...(notebookChanged ? { notebookId: nextNotebookId } : {}),
        ...(parentChanged ? { parentNoteId: nextParentNoteId } : {}),
        ...(tags ? { tagsText: tags.join(' ') } : {}),
        now,
      });

      // 换文件夹时整棵子树跟着走
      if (notebookChanged) {
        noteRepo.moveDescendantsToNotebook(id, nextNotebookId, userId, now);
      }

      if (tags) noteRepo.syncTags(id, userId, tags);

      // 手动保存成功，清掉自动保存的草稿
      noteDraftRepo.remove(userId, id);

      return updated;
    });

    const updatedTags = tags ?? noteRepo.tagsByNoteIds([id]).get(id) ?? [];
    const changed: string[] = [];
    if (input.title !== undefined) changed.push('title');
    if (input.content !== undefined) changed.push('content');
    if (input.notebookId !== undefined || input.parentNoteId !== undefined) changed.push('tree');
    if (input.tags !== undefined) changed.push('tags');

    publishToUser(userId, 'notes', {
      kind: 'note-updated',
      note: toSummary(row, updatedTags),
      changed,
    });

    return toDetail(row, updatedTags);
  },

  /** 拖拽定位：把笔记放进目标父节点，并按锚点计算手动顺序 */
  position(
    userId: string,
    id: string,
    input: {
      notebookId?: string | null;
      parentNoteId?: string | null;
      beforeId?: string | null;
      afterId?: string | null;
    },
  ): NoteSummary {
    const existing = noteRepo.findById(userId, id);
    if (!existing) throw AppError.notFound('笔记不存在');

    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId === id) {
      return toSummary(existing, noteRepo.tagsByNoteIds([id]).get(id) ?? []);
    }
    let anchor = anchorId ? noteRepo.findById(userId, anchorId) : null;
    if (anchor?.id === id) anchor = null;

    let parentNoteId: string | null;
    let notebookId: string | null;

    if (input.parentNoteId !== undefined && input.parentNoteId !== null) {
      const parent = assertParent(userId, id, input.parentNoteId);
      parentNoteId = parent.id;
      notebookId = parent.notebook_id;
    } else if (input.parentNoteId === null) {
      parentNoteId = null;
      notebookId =
        input.notebookId !== undefined ? (input.notebookId ?? null) : existing.notebook_id;
    } else if (anchor && input.notebookId === undefined) {
      parentNoteId = anchor.parent_note_id;
      notebookId = anchor.notebook_id;
    } else {
      parentNoteId = existing.parent_note_id;
      notebookId =
        input.notebookId !== undefined ? (input.notebookId ?? null) : existing.notebook_id;
    }

    assertNotebook(userId, notebookId);
    assertCanMoveNote(userId, id, notebookId, parentNoteId);

    if (
      anchor &&
      ((anchor.parent_note_id ?? null) !== parentNoteId ||
        (anchor.notebook_id ?? null) !== notebookId)
    ) {
      anchor = null;
    }

    const now = nowMs();
    const row = transaction(() => {
      let order = noteRepo
        .siblings(userId, notebookId, parentNoteId)
        .filter((item) => item.id !== id);
      let sortOrder = noteRepo.maxSortOrder(userId, notebookId, parentNoteId) + 1024;

      if (anchor) {
        const insertBefore = Boolean(input.beforeId);
        let index = order.findIndex((item) => item.id === anchor.id);
        if (index < 0) index = order.length;
        if (!insertBefore) index += 1;

        const prev = order[index - 1];
        const next = order[index];

        if (prev && next) {
          if (prev.sort_order - next.sort_order > 1) {
            sortOrder = next.sort_order + Math.floor((prev.sort_order - next.sort_order) / 2);
          } else {
            // 间隔用尽，按当前顺序重新分配
            order.forEach((item, itemIndex) => {
              const value = (order.length - itemIndex) * 1024;
              noteRepo.setSortOrder(item.id, userId, value);
              item.sort_order = value;
            });
            const before = order[index - 1];
            const after = order[index];
            sortOrder = after
              ? after.sort_order + Math.floor(((before?.sort_order ?? 0) - after.sort_order) / 2)
              : (before?.sort_order ?? 0) - 1024;
          }
        } else if (prev) {
          sortOrder = prev.sort_order - 1024;
        } else if (next) {
          sortOrder = next.sort_order + 1024;
        }
      }

      const updated = noteRepo.setPosition(id, userId, { notebookId, parentNoteId, sortOrder });
      if (notebookId !== existing.notebook_id) {
        noteRepo.moveDescendantsToNotebook(id, notebookId, userId, now);
      }
      return updated;
    });

    const tags = noteRepo.tagsByNoteIds([id]).get(id) ?? [];
    const summary = toSummary(row, tags);
    publishToUser(userId, 'notes', {
      kind: 'notes-reordered',
      ids: [id],
      notebookId,
      parentNoteId,
      sortOrder: summary.sortOrder,
    });
    return summary;
  },

  draft(userId: string, noteId: string) {
    if (!noteRepo.findById(userId, noteId)) throw AppError.notFound('笔记不存在');
    const row = noteDraftRepo.find(userId, noteId);
    if (!row) return null;
    return {
      title: row.title,
      content: row.content,
      tags: decodeDraftTags(row.tags_text),
      baseUpdatedAt: row.base_updated_at,
      updatedAt: row.updated_at,
    };
  },

  saveDraft(
    userId: string,
    noteId: string,
    input: { title: string; content: string; tags: string[]; baseUpdatedAt?: number | null },
  ) {
    if (!noteRepo.findById(userId, noteId)) throw AppError.notFound('笔记不存在');
    const now = nowMs();
    noteDraftRepo.save({
      userId,
      noteId,
      title: input.title.slice(0, 200),
      content: input.content,
      tagsText: encodeDraftTags(input.tags),
      baseUpdatedAt: input.baseUpdatedAt ?? null,
      now,
    });
    return { savedAt: now };
  },

  removeDraft(userId: string, noteId: string): void {
    noteDraftRepo.remove(userId, noteId);
  },

  revisions(userId: string, noteId: string) {
    const note = noteRepo.findById(userId, noteId);
    if (!note) throw AppError.notFound('笔记不存在');
    return noteRevisionRepo.list(userId, noteId).map((row) => ({
      id: row.id,
      title: row.title,
      size: row.size,
      createdAt: row.created_at,
    }));
  },

  revision(userId: string, id: string) {
    const row = noteRevisionRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('历史版本不存在');
    return {
      id: row.id,
      noteId: row.note_id,
      title: row.title,
      content: row.content,
      size: row.size,
      createdAt: row.created_at,
    };
  },

  clearRevisions(userId: string, noteId: string): number {
    if (!noteRepo.findById(userId, noteId)) throw AppError.notFound('笔记不存在');
    return noteRevisionRepo.removeByNote(userId, noteId);
  },

  /** 导出为一份份 Markdown：带 title/tags frontmatter，文件名就是标题 */
  exportMarkdown(userId: string, ids?: string[]): Array<{ name: string; content: string }> {
    // 指定 id 时只查这些笔记的正文，避免批量下载也把整库正文载入内存
    const rows = ids
      ? noteRepo.listByIdsWithContent(userId, [...new Set(ids)])
      : noteRepo.listAllWithContent(userId);
    const tagMap = noteRepo.tagsByNoteIds(rows.map((row) => row.id));
    const used = new Set<string>();

    return rows.map((row) => {
      const tags = tagMap.get(row.id) ?? [];
      const frontmatter = [
        '---',
        `title: ${JSON.stringify(row.title)}`,
        `tags: ${JSON.stringify(tags)}`,
        `created: ${new Date(row.created_at).toISOString()}`,
        `updated: ${new Date(row.updated_at).toISOString()}`,
        '---',
        '',
      ].join('\n');

      return {
        name: uniqueFileName(row.title, used),
        content: `${frontmatter}${row.content}`,
      };
    });
  },

  /** 导入 Markdown 文件：文件名/frontmatter 作为标题，frontmatter 里的 tags 一并导入 */
  importMarkdown(
    userId: string,
    files: Array<{ name: string; content: string }>,
    notebookId: string | null,
  ): { imported: number; failed: Array<{ name: string; error: string }> } {
    assertNotebook(userId, notebookId);
    assertCanImportNotes(userId, notebookId, files.length);
    let imported = 0;
    const failed: Array<{ name: string; error: string }> = [];

    for (const file of files) {
      try {
        const parsed = parseMarkdownFile(file.content);
        const fallback = file.name.split(/[\\/]/).pop()?.replace(/\.md$/i, '') ?? '';
        noteService.create(
          userId,
          {
            title: (parsed.title || fallback || '无标题笔记').slice(0, 200),
            content: parsed.content,
            notebookId,
            parentNoteId: null,
            tags: parsed.tags.slice(0, 20),
          },
          false,
          false,
        );
        imported += 1;
      } catch (error) {
        failed.push({ name: file.name, error: (error as Error).message });
      }
    }

    if (imported > 0) {
      publishToUser(userId, 'notes', { kind: 'notes-imported', notebookId, count: imported });
    }
    return { imported, failed };
  },

  remove(userId: string, id: string): void {
    const existing = noteRepo.findById(userId, id);
    if (!existing) throw AppError.notFound('笔记不存在');
    const now = nowMs();
    const subtreeIds = noteRepo.subtreeIds(userId, id);
    transaction(() => {
      noteRepo.softDelete(id, userId, now);
      // 子树里的草稿一起清理，避免隐藏后代残留草稿
      noteDraftRepo.removeByNotes(userId, subtreeIds);
    });
    // 子树连同父笔记一起进入回收站，相关分享统一撤销
    // 历史版本保留到彻底删除，恢复后仍可查看
    for (const noteId of subtreeIds) revokeSharesForTarget(userId, 'note', noteId);
    publishToUser(userId, 'notes', { kind: 'note-deleted', ids: [id] });
  },

  /** 批量移入回收站（单次上限由路由校验） */
  removeMany(userId: string, ids: string[]): { removed: number } {
    const now = nowMs();
    const ordered = [...new Set(ids)];
    const activeIds = new Set(noteRepo.findActiveByIds(userId, ordered).map((row) => row.id));
    const removedIds = ordered.filter((id) => activeIds.has(id));
    const affectedIds = noteRepo.subtreeIdsMany(userId, removedIds);

    transaction(() => {
      if (removedIds.length > 0) noteRepo.softDeleteMany(userId, removedIds, now);
      noteDraftRepo.removeByNotes(userId, affectedIds);
    });

    revokeSharesForTargets(userId, 'note', affectedIds);

    if (removedIds.length > 0) {
      publishToUser(userId, 'notes', { kind: 'note-deleted', ids: removedIds });
    }
    return { removed: removedIds.length };
  },

  /** 批量移动到文件夹或未分类（根目录）；子笔记跟随移动 */
  moveMany(
    userId: string,
    ids: string[],
    notebookId: string | null,
  ): { moved: number; notes: NoteSummary[] } {
    const now = nowMs();
    const ordered = [...new Set(ids)];
    const movedIds: string[] = [];
    const movedRows: NoteRow[] = [];

    transaction(() => {
      assertNotebook(userId, notebookId);
      assertCanMoveNotes(userId, ordered, notebookId);
      const activeIds = new Set(noteRepo.findActiveByIds(userId, ordered).map((row) => row.id));
      const base = noteRepo.maxSortOrder(userId, notebookId, null) + 1024;

      ordered.forEach((id, index) => {
        if (!activeIds.has(id)) return;
        const row = noteRepo.moveToNotebookRoot(
          id,
          userId,
          notebookId,
          base + (ordered.length - index) * 1024,
          now,
        );
        movedIds.push(id);
        movedRows.push(row);
      });
      if (movedIds.length > 0) {
        noteRepo.moveDescendantsManyToNotebook(movedIds, notebookId, userId, now);
      }
    });

    // 返回被移动笔记的最新摘要，前端可以直接本地落位，不用整树重载
    const tagMap = noteRepo.tagsByNoteIds(movedIds);
    const notes = movedRows.map((row) => toSummary(row, tagMap.get(row.id) ?? []));

    if (movedIds.length > 0) {
      publishToUser(userId, 'notes', { kind: 'note-moved', ids: movedIds, notebookId, notes });
    }
    return { moved: movedIds.length, notes };
  },

  /** 回收站列表：笔记删除根 + 已删除的分类，按删除时间倒序，每页 50 条 */
  trash(
    userId: string,
    input: { cursor?: string; limit?: number } = {},
  ): {
    items: Array<{
      kind: 'note' | 'folder';
      id: string;
      title: string;
      excerpt: string;
      deletedAt: number | null;
      childCount: number;
    }>;
    total: number;
    nextCursor: string | null;
  } {
    const limit = input.limit ?? 50;
    const offset = decodeTrashCursor(input.cursor);
    // 两个来源分别取前 offset+limit 条，合并排序后再切出当前页
    const fetchLimit = offset + limit;
    const noteRows = noteRepo.listTrashedRoots(userId, fetchLimit, 0);
    const folderRows = notebookRepo.listDeletedRootsPage(userId, fetchLimit);

    const merged = [
      ...noteRows.map((row) => ({
        kind: 'note' as const,
        id: row.id,
        title: row.title,
        excerpt: row.excerpt,
        deletedAt: row.deleted_at,
        childCount: 0,
      })),
      ...folderRows.map((row) => ({
        kind: 'folder' as const,
        id: row.id,
        title: row.name,
        excerpt: '',
        deletedAt: row.deleted_at,
        childCount: 0,
      })),
    ].sort((a, b) => (b.deletedAt ?? 0) - (a.deletedAt ?? 0));

    const page = merged.slice(offset, offset + limit);
    // 只统计当前页的删除根，避免每次翻页都为全部回收站子树跑递归 CTE
    const noteIds = page.filter((item) => item.kind === 'note').map((item) => item.id);
    const folderIds = page.filter((item) => item.kind === 'folder').map((item) => item.id);
    const noteSizes = noteRepo.trashedSubtreeSizes(userId, noteIds);
    const folderCounts = notebookRepo.deletedRootNoteCounts(userId, folderIds);
    const items = page.map((item) => ({
      ...item,
      childCount:
        item.kind === 'note'
          ? Math.max(0, (noteSizes.get(item.id) ?? 1) - 1)
          : (folderCounts.get(item.id) ?? 0),
    }));
    const total = noteRepo.countTrashedRoots(userId) + notebookRepo.countDeletedRoots(userId);

    return {
      items,
      total,
      nextCursor: offset + limit < total ? encodeTrashCursor(offset + limit) : null,
    };
  },

  /** 从回收站恢复整棵子树 */
  restore(userId: string, id: string): number {
    const row = noteRepo.findAnyById(userId, id);
    if (!row || row.status !== 'trashed') throw AppError.notFound('回收站笔记不存在');
    const now = nowMs();
    const restored = transaction(() => {
      assertCanRestoreNote(userId, id);
      return noteRepo.restoreSubtree(id, userId, now);
    });
    publishToUser(userId, 'notes', { kind: 'note-restored', ids: [id] });
    return restored;
  },

  /** 批量恢复（单次上限由路由校验） */
  restoreMany(userId: string, ids: string[]): { restored: number; skipped: number } {
    let restored = 0;
    let skipped = 0;
    const restoredIds: string[] = [];
    const ordered = [...new Set(ids)];
    const rowsById = new Map(noteRepo.findAnyByIds(userId, ordered).map((row) => [row.id, row]));

    transaction(() => {
      for (const id of ordered) {
        const row = rowsById.get(id);
        if (!row || row.status !== 'trashed') {
          skipped += 1;
          continue;
        }
        try {
          assertCanRestoreNote(userId, id, row);
          noteRepo.restoreSubtree(id, userId, nowMs());
        } catch (error) {
          // 超过层级/数量上限的单条跳过，不阻断同批其它可恢复笔记
          if (error instanceof AppError && error.status === 400) {
            skipped += 1;
            continue;
          }
          throw error;
        }
        restored += 1;
        restoredIds.push(id);
      }
    });

    if (restoredIds.length > 0) {
      publishToUser(userId, 'notes', { kind: 'note-restored', ids: restoredIds });
    }
    return { restored, skipped };
  },

  /** 彻底删除（含子树） */
  purge(userId: string, id: string): void {
    const row = noteRepo.findAnyById(userId, id);
    if (!row || row.status !== 'trashed') throw AppError.notFound('回收站笔记不存在');
    transaction(() => {
      noteRepo.purge(id, userId);
    });
    publishToUser(userId, 'notes', { kind: 'note-purged', ids: [id] });
  },

  /** 批量彻底删除（含子树） */
  purgeMany(userId: string, ids: string[]): { purged: number; skipped: number } {
    const ordered = [...new Set(ids)];
    const purgedIds = transaction(() => noteRepo.purgeMany(userId, ordered));
    const purged = purgedIds.length;
    const skipped = ordered.length - purged;

    if (purgedIds.length > 0) {
      publishToUser(userId, 'notes', { kind: 'note-purged', ids: purgedIds });
    }
    return { purged, skipped };
  },

  /** 清空回收站：笔记和已删除分类（以及分类里的笔记）一起原子清掉 */
  emptyTrash(userId: string): { removed: number } {
    const removed = transaction(() => {
      const noteCount = noteRepo.purgeAll(userId);
      const folderResult = notebookRepo.purgeAllTrashed(userId);
      return noteCount + folderResult.notes;
    });
    publishToUser(userId, 'notes', { kind: 'trash-emptied' });
    return { removed };
  },
};
