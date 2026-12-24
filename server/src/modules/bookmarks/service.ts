import { readFile } from 'node:fs/promises';

import { transaction } from '../../db/client.js';
import {
  bookmarkGroupRepo,
  bookmarkRepo,
  type BookmarkListCursor,
  type BookmarkRow,
  type BookmarkTrashCursor,
} from '../../db/repos/bookmark.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { parseHttpUrl } from '../../utils/net/ssrf.js';
import { escapeLike, normalizeTags } from '../../utils/text.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { revokeSharesForTargets } from '../shares/cleanup.js';
import { isSuperadmin } from '../user/roles.js';
import { resolveBookmarkIcon, requestBookmarkIcon } from './icons.js';
import {
  BOOKMARK_LIMITS,
  assertCanCreateBookmark,
  assertCanCreateGroup,
  assertCanFitSubtree,
  assertCanImportBookmarks,
  assertCanMoveGroup,
  groupRelationsHeight,
} from './limits.js';
import { fetchSiteMetadata, saveIconBuffer } from './metadata.js';

export interface PublicBookmark {
  id: string;
  title: string;
  url: string;
  icon: string;
  description: string;
  tags: string[];
  groupId: string | null;
  sortOrder: number;
  deletedAt: number | null;
  createdAt: number;
  updatedAt: number;
}

export interface PublicBookmarkCounts {
  all: number;
  ungrouped: number;
  trash: number;
  missingIcons: number;
  byGroup: Record<string, number>;
}

export type BookmarkScope = 'all' | 'ungrouped' | 'group';

export interface BookmarkListInput {
  scope: BookmarkScope;
  groupId?: string | null;
  q?: string;
  page: number;
  pageSize: number;
  cursor?: string;
}

export interface BookmarkListResult {
  items: PublicBookmark[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  counts: PublicBookmarkCounts;
}

export interface PublicBookmarkGroup {
  id: string;
  name: string;
  parentId: string | null;
  icon: string;
  sortOrder: number;
}

export interface CreateBookmarkInput {
  url: string;
  title?: string;
  groupId?: string | null;
  icon?: string;
  description?: string;
  tags?: string[];
}

export type UpdateBookmarkInput = Partial<CreateBookmarkInput>;

const ICON_HASH = /^[a-f0-9]{64}$/;

export function isBookmarkIconHash(icon: string): boolean {
  return ICON_HASH.test(icon);
}

export function bookmarkIconPath(icon: string): string {
  if (!isBookmarkIconHash(icon)) throw AppError.badRequest('图标格式不正确');
  return blobPath(icon);
}

function splitTags(tagsText: string): string[] {
  return tagsText ? tagsText.split(/\s+/).filter(Boolean) : [];
}

function normalizeBookmarkTags(tags: string[]): string[] {
  // 书签标签以空白分隔存储，先把单个标签里的空白拆开，避免存取不一致
  return normalizeTags(tags.flatMap((tag) => tag.split(/\s+/)));
}

function toPublic(row: BookmarkRow): PublicBookmark {
  return {
    id: row.id,
    title: row.title,
    url: row.url,
    icon: row.icon,
    description: row.description,
    tags: splitTags(row.tags_text),
    groupId: row.group_id,
    sortOrder: row.sort_order,
    deletedAt: row.deleted_at,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function normalizeUrl(raw: string): string {
  // 保存书签允许内网地址（只是给浏览器打开），但仍限制 http/https
  return parseHttpUrl(raw, false).href;
}

function normalizeIcon(userId: string, icon: string | undefined): string {
  if (!icon) return '';
  if (!ICON_HASH.test(icon)) {
    throw AppError.badRequest('图标格式不正确');
  }
  if (!libraryService.blobMime(icon).toLowerCase().startsWith('image/')) {
    throw AppError.badRequest('图标必须是图片');
  }
  if (
    !bookmarkRepo.existsIconForUser(userId, icon) &&
    !libraryService.hasBookmarkIconPreview(userId, icon)
  ) {
    throw AppError.badRequest('图标不存在或无权使用');
  }
  return icon;
}

/** 从分享复制书签时复用来源的图标 blob（不要求目标用户此前拥有该图标引用） */
function sanitizeSharedIcon(icon: string | undefined): string {
  if (!icon || !ICON_HASH.test(icon)) return '';
  if (!libraryService.blobMime(icon).toLowerCase().startsWith('image/')) return '';
  return icon;
}

function fallbackTitle(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '');
  } catch {
    return url;
  }
}

function countsFor(userId: string): PublicBookmarkCounts {
  const counts = bookmarkRepo.counts(userId);
  const byGroup: Record<string, number> = {};
  for (const row of bookmarkRepo.countByGroup(userId)) byGroup[row.group_id] = row.count;
  return { ...counts, byGroup };
}

function uniqueGroupName(userId: string, parentId: string | null, base: string): string {
  const names = new Set(
    bookmarkGroupRepo
      .listByUser(userId)
      .filter((group) => group.parent_id === parentId)
      .map((group) => group.name),
  );
  const trimmed = base.trim().slice(0, 64) || '分享分组';
  if (!names.has(trimmed)) return trimmed;
  for (let index = 2; index < 1000; index += 1) {
    const candidate = `${trimmed}（${index}）`.slice(0, 64);
    if (!names.has(candidate)) return candidate;
  }
  return `${trimmed.slice(0, 56)}（分享）`;
}

function emit(userId: string, data: Record<string, unknown>): void {
  publishToUser(userId, 'bookmarks', data);
}

async function insertBookmark(
  userId: string,
  input: CreateBookmarkInput,
  icon: string,
  releasePreview: boolean,
): Promise<PublicBookmark> {
  const url = normalizeUrl(input.url);
  const groupId = input.groupId ?? null;
  assertGroup(userId, groupId);
  assertCanCreateBookmark(userId);

  const tags = normalizeBookmarkTags(input.tags ?? []);
  const row = bookmarkRepo.create({
    id: ulid(),
    userId,
    groupId,
    title: (input.title ?? '').trim().slice(0, 200) || fallbackTitle(url),
    url,
    icon,
    description: (input.description ?? '').trim().slice(0, 2000),
    tagsText: tags.join(' '),
    pinned: false,
    sortOrder: bookmarkRepo.maxSortOrder(userId, groupId) + 1024,
    now: nowMs(),
  });

  if (icon) {
    await libraryService.setRef('bookmark_icon', row.id, userId, icon);
    if (releasePreview) await libraryService.releaseBookmarkIconPreview(userId, icon);
  }

  const bookmark = toPublic(row);
  emit(userId, { kind: 'bookmark-created', bookmark });
  return bookmark;
}

/** 书签行已删除后逐个释放图标引用；单个失败不影响其余清理，残留引用交给 sweep 兜底 */
async function removeIconRefs(
  userId: string,
  rows: Array<Pick<BookmarkRow, 'id' | 'icon'>>,
): Promise<void> {
  for (const row of rows) {
    if (!row.icon) continue;
    try {
      await libraryService.removeRef('bookmark_icon', row.id);
    } catch (error) {
      logger.warn({ err: error, userId, bookmarkId: row.id }, '释放书签图标引用失败');
    }
  }
}

function likePattern(query: string | undefined): string | undefined {
  const value = query?.trim();
  return value ? `%${escapeLike(value)}%` : undefined;
}

function bookmarkScope(input: Pick<BookmarkListInput, 'scope' | 'groupId' | 'q'>): string {
  return `bookmarks:list:${input.scope}:${input.groupId ?? ''}:${input.q?.trim() ?? ''}`;
}

function readBookmarkCursor(raw: string, scope: string, manual: boolean): BookmarkListCursor {
  const values = decodeCursor(raw, scope);
  const sortOrder = values?.[0];
  if (
    !values ||
    (manual ? typeof sortOrder !== 'number' : sortOrder !== null) ||
    typeof values[1] !== 'number' ||
    typeof values[2] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return {
    sortOrder: manual ? (sortOrder as number) : null,
    timestamp: values[1] as number,
    id: values[2] as string,
  };
}

function bookmarkCursorValues(row: BookmarkRow, manual: boolean): Array<string | number | null> {
  return [manual ? row.sort_order : null, manual ? row.updated_at : row.created_at, row.id];
}

function trashCursorScope(q: string | undefined): string {
  return `bookmarks:trash:${q?.trim() ?? ''}`;
}

function readBookmarkTrashCursor(raw: string, scope: string): BookmarkTrashCursor {
  const values = decodeCursor(raw, scope);
  if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { deletedAt: values[0], id: values[1] };
}

function assertGroup(userId: string, groupId: string | null | undefined): void {
  if (!groupId) return;
  if (!bookmarkGroupRepo.findOwned(userId, groupId)) {
    throw AppError.badRequest('分组不存在');
  }
}

/** 分组不能移到自己或自己的后代下 */
function assertGroupParent(userId: string, id: string, parentId: string): void {
  if (parentId === id) throw AppError.badRequest('不能把分组移动到自身');

  const seen = new Set<string>([id]);
  let cursor: string | null = parentId;

  while (cursor) {
    if (seen.has(cursor)) throw AppError.badRequest('不能把分组移动到自己的子分组');
    seen.add(cursor);

    const row = bookmarkGroupRepo.findOwned(userId, cursor);
    if (!row) throw AppError.badRequest('父分组不存在');
    cursor = row.parent_id;
  }
}

export const bookmarkService = {
  tree(userId: string): { groups: PublicBookmarkGroup[]; counts: PublicBookmarkCounts } {
    return {
      groups: bookmarkGroupRepo.listByUser(userId).map((row) => ({
        id: row.id,
        name: row.name,
        parentId: row.parent_id,
        icon: row.icon,
        sortOrder: row.sort_order,
      })),
      counts: countsFor(userId),
    };
  },

  get(userId: string, id: string): PublicBookmark {
    const row = bookmarkRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('书签不存在');
    return toPublic(row);
  },

  list(userId: string, input: BookmarkListInput): BookmarkListResult {
    const groupId = input.scope === 'group' ? (input.groupId ?? null) : null;
    if (input.scope === 'group') {
      if (!groupId) throw AppError.badRequest('请选择分组');
      assertGroup(userId, groupId);
    }

    const pageSize = Math.min(200, Math.max(1, Math.trunc(input.pageSize)));
    const pattern = likePattern(input.q);
    const manual = Boolean(groupId || input.scope === 'ungrouped');
    const scope = bookmarkScope(input);
    const filters = {
      ungrouped: input.scope === 'ungrouped',
      groupId,
      pattern,
    };
    const total = bookmarkRepo.countList(userId, filters);
    const counts = countsFor(userId);

    if (input.cursor) {
      const cursor = readBookmarkCursor(input.cursor, scope, manual);
      const page = toCursorPage(
        bookmarkRepo.listAfter(userId, filters, cursor, pageSize + 1),
        pageSize,
        (row) => encodeCursor(scope, bookmarkCursorValues(row, manual)),
      );
      return {
        items: page.items.map(toPublic),
        total,
        page: 1,
        pageSize,
        nextCursor: page.nextCursor,
        counts,
      };
    }

    const totalPages = Math.max(1, Math.ceil(total / pageSize));
    const page = Math.min(totalPages, Math.max(1, Math.trunc(input.page)));
    const rows =
      page === 1
        ? bookmarkRepo.listPage(userId, { ...filters, limit: pageSize, offset: 0 }).rows
        : bookmarkRepo.listPage(userId, {
            ...filters,
            limit: pageSize,
            offset: (page - 1) * pageSize,
          }).rows;
    const last = rows[rows.length - 1];

    return {
      items: rows.map(toPublic),
      total,
      page,
      pageSize,
      nextCursor:
        page * pageSize < total && last
          ? encodeCursor(scope, bookmarkCursorValues(last, manual))
          : null,
      counts,
    };
  },

  trashPage(
    userId: string,
    input: { q?: string; page: number; pageSize: number; cursor?: string },
  ): {
    items: PublicBookmark[];
    total: number;
    page: number;
    pageSize: number;
    nextCursor: string | null;
  } {
    const pageSize = Math.min(200, Math.max(1, Math.trunc(input.pageSize)));
    const pattern = likePattern(input.q);
    const total = bookmarkRepo.trashCountFiltered(userId, pattern);
    const scope = trashCursorScope(input.q);

    if (input.cursor) {
      const cursor = readBookmarkTrashCursor(input.cursor, scope);
      const page = toCursorPage(
        bookmarkRepo.trashAfter(userId, { pattern }, cursor, pageSize + 1),
        pageSize,
        (row) => encodeCursor(scope, [row.deleted_at, row.id]),
      );
      return {
        items: page.items.map(toPublic),
        total,
        page: 1,
        pageSize,
        nextCursor: page.nextCursor,
      };
    }

    const totalPages = Math.max(1, Math.ceil(total / pageSize));
    const page = Math.min(totalPages, Math.max(1, Math.trunc(input.page)));
    const rows =
      page === 1
        ? bookmarkRepo.trashPage(userId, { pattern, limit: pageSize, offset: 0 }).rows
        : bookmarkRepo.trashPage(userId, {
            pattern,
            limit: pageSize,
            offset: (page - 1) * pageSize,
          }).rows;
    const last = rows[rows.length - 1];

    return {
      items: rows.map(toPublic),
      total,
      page,
      pageSize,
      nextCursor:
        page * pageSize < total && last ? encodeCursor(scope, [last.deleted_at, last.id]) : null,
    };
  },

  search(userId: string, query: string, limit = 500): PublicBookmark[] {
    const pattern = `%${escapeLike(query.trim())}%`;
    return bookmarkRepo.search(userId, pattern, limit).map(toPublic);
  },

  async metadata(userId: string, url: string) {
    try {
      const allowPrivate = isSuperadmin(userRepo.findById(userId));
      const result = await fetchSiteMetadata(url, { allowPrivate });
      if (result.icon) await libraryService.claimBookmarkIconPreview(userId, result.icon);
      return result;
    } catch (error) {
      if (error instanceof AppError) throw error;
      throw AppError.badRequest('无法获取网站信息，请检查地址或稍后重试');
    }
  },

  async create(userId: string, input: CreateBookmarkInput): Promise<PublicBookmark> {
    return insertBookmark(userId, input, normalizeIcon(userId, input.icon), true);
  },

  /** 保存分享里的单个书签：允许复用来源图标，并在目标用户下登记图标引用 */
  async copySharedBookmark(userId: string, input: CreateBookmarkInput): Promise<PublicBookmark> {
    return insertBookmark(userId, input, sanitizeSharedIcon(input.icon), false);
  },

  async update(
    userId: string,
    id: string,
    input: UpdateBookmarkInput,
    baseUpdatedAt?: number,
  ): Promise<PublicBookmark> {
    const existing = bookmarkRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('书签不存在');

    if (baseUpdatedAt !== undefined && existing.updated_at !== baseUpdatedAt) {
      throw new AppError(
        'BOOKMARK_CONFLICT',
        '书签已被其他设备修改',
        409,
        '该书签已在其他设备更新，请确认最新内容后再保存',
      );
    }

    if (input.groupId !== undefined) assertGroup(userId, input.groupId);

    const nextGroupId = input.groupId !== undefined ? (input.groupId ?? null) : existing.group_id;
    const groupChanged = input.groupId !== undefined && nextGroupId !== (existing.group_id ?? null);
    const url = input.url !== undefined ? normalizeUrl(input.url) : undefined;
    const title =
      input.title !== undefined
        ? input.title.trim().slice(0, 200) || fallbackTitle(url ?? existing.url)
        : undefined;
    const tags = input.tags !== undefined ? normalizeBookmarkTags(input.tags) : undefined;
    const icon = input.icon !== undefined ? normalizeIcon(userId, input.icon) : undefined;

    const row = bookmarkRepo.update(
      id,
      {
        ...(input.groupId !== undefined ? { groupId: nextGroupId } : {}),
        ...(title !== undefined ? { title } : {}),
        ...(url !== undefined ? { url } : {}),
        ...(icon !== undefined ? { icon } : {}),
        ...(input.description !== undefined
          ? { description: input.description.trim().slice(0, 2000) }
          : {}),
        ...(tags ? { tagsText: tags.join(' ') } : {}),
        ...(groupChanged
          ? { sortOrder: bookmarkRepo.maxSortOrder(userId, nextGroupId) + 1024 }
          : {}),
      },
      nowMs(),
    );

    if (icon !== undefined) {
      if (icon) {
        await libraryService.setRef('bookmark_icon', id, userId, icon);
        await libraryService.releaseBookmarkIconPreview(userId, icon);
      } else {
        await libraryService.removeRef('bookmark_icon', id);
      }
      if (existing.icon && existing.icon !== icon) {
        await libraryService.releaseBookmarkIconPreview(userId, existing.icon);
      }
    }

    const bookmark = toPublic(row);
    emit(userId, { kind: 'bookmark-updated', bookmark });
    return bookmark;
  },

  remove(userId: string, id: string): void {
    const existing = bookmarkRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('书签不存在');
    bookmarkRepo.trash(userId, [id], nowMs());
    emit(userId, { kind: 'bookmark-trashed', ids: [id] });
  },

  trash(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    if (bookmarkRepo.findOwnedMany(userId, unique).length !== unique.length) {
      throw AppError.notFound('书签不存在');
    }
    const count = transaction(() => bookmarkRepo.trash(userId, unique, nowMs()));
    emit(userId, { kind: 'bookmark-trashed', ids: unique });
    return count;
  },

  trashList(userId: string): PublicBookmark[] {
    return bookmarkRepo.trashList(userId).map(toPublic);
  },

  trashCount(userId: string): number {
    return bookmarkRepo.trashCount(userId);
  },

  restore(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    if (bookmarkRepo.findTrashedMany(userId, unique).length !== unique.length) {
      throw AppError.notFound('回收站里没有这个书签');
    }
    const count = transaction(() => bookmarkRepo.restore(userId, unique, nowMs()));
    emit(userId, { kind: 'bookmark-restored', ids: unique });
    return count;
  },

  async purge(userId: string, ids: string[]): Promise<number> {
    const unique = [...new Set(ids)];
    const rows = bookmarkRepo.findTrashedMany(userId, unique);
    if (rows.length !== unique.length) throw AppError.notFound('回收站里没有这个书签');
    const count = transaction(() => bookmarkRepo.purge(userId, unique));
    await removeIconRefs(userId, rows);
    emit(userId, { kind: 'bookmark-purged', ids: unique });
    return count;
  },

  async emptyTrash(userId: string): Promise<number> {
    const rows = bookmarkRepo.trashList(userId);
    const count = bookmarkRepo.emptyTrash(userId);
    await removeIconRefs(userId, rows);
    emit(userId, { kind: 'bookmark-purged', ids: rows.map((row) => row.id) });
    return count;
  },

  async importBookmarks(
    userId: string,
    html: string,
  ): Promise<{ groups: number; bookmarks: number; skipped: number }> {
    const parsed = flattenImported(parseImportHtml(html));

    const ROOT_KEY = 'root';
    const existingKey = (id: string): string => `existing:${id}`;
    const groupCache = new Map<string, string>();
    for (const group of bookmarkGroupRepo.listByUser(userId)) {
      const parentKey = group.parent_id ? existingKey(group.parent_id) : ROOT_KEY;
      groupCache.set(`${parentKey}\u0000${group.name}`, existingKey(group.id));
    }

    // 同分组内相同 URL 视为重复，避免重复导入同一个书签文件直接翻倍
    const seen = new Set(
      bookmarkRepo.listActiveKeys(userId).map((row) => {
        const groupKey = row.group_id ? existingKey(row.group_id) : ROOT_KEY;
        return `${groupKey}\u0000${row.url}`;
      }),
    );

    const plannedGroups: Array<{ key: string; name: string; parentKey: string }> = [];
    const plannedBookmarks: Array<{
      groupKey: string;
      title: string;
      url: string;
      description: string;
      icon: string;
    }> = [];
    let skipped = 0;

    function resolveGroup(group: ImportedGroup, parentKey: string): string {
      const cacheKey = `${parentKey}\u0000${group.name}`;
      const cached = groupCache.get(cacheKey);
      if (cached) return cached;

      const key = `new:${plannedGroups.length}`;
      groupCache.set(cacheKey, key);
      plannedGroups.push({ key, name: group.name, parentKey });
      return key;
    }

    function planBookmark(item: ImportedBookmark, groupKey: string): void {
      let url: string;
      try {
        url = normalizeUrl(item.url);
      } catch {
        skipped += 1;
        return;
      }

      const dedupeKey = `${groupKey}\u0000${url}`;
      if (seen.has(dedupeKey)) {
        skipped += 1;
        return;
      }
      seen.add(dedupeKey);
      plannedBookmarks.push({
        groupKey,
        title: item.title,
        url,
        description: item.description,
        icon: item.icon,
      });
    }

    function planGroups(list: ImportedGroup[], parentKey: string): void {
      for (const group of list) {
        const groupKey = resolveGroup(group, parentKey);
        for (const bookmark of group.bookmarks) planBookmark(bookmark, groupKey);
        planGroups(group.groups, groupKey);
      }
    }

    for (const bookmark of parsed.bookmarks) planBookmark(bookmark, ROOT_KEY);
    planGroups(parsed.groups, ROOT_KEY);

    // 先按实际可创建数量校验上限，再为真正会保留的书签解析图标
    assertCanImportBookmarks(userId, plannedBookmarks.length, plannedGroups.length);

    const MAX_ICON_BYTES = 512 * 1024;
    const MAX_ICON_DATA_LENGTH = Math.ceil((MAX_ICON_BYTES * 4) / 3) + 256;
    const iconCache = new Map<string, string>();
    async function resolveIcon(raw: string): Promise<string> {
      if (!raw) return '';
      if (iconCache.has(raw)) return iconCache.get(raw) ?? '';
      if (raw.length > MAX_ICON_DATA_LENGTH) {
        iconCache.set(raw, '');
        return '';
      }
      const match = /^data:([^;,]+)(;base64)?,(.*)$/i.exec(raw.trim());
      if (!match?.[1] || !match[2] || !match[3]) {
        iconCache.set(raw, '');
        return '';
      }
      if (match[3].length > MAX_ICON_DATA_LENGTH) {
        iconCache.set(raw, '');
        return '';
      }
      const buffer = Buffer.from(match[3], 'base64');
      let file = '';
      if (buffer.length > 0 && buffer.length <= MAX_ICON_BYTES) {
        try {
          file = await saveIconBuffer(buffer, match[1]);
        } catch {
          file = '';
        }
      }
      iconCache.set(raw, file);
      return file;
    }

    for (const item of plannedBookmarks) item.icon = await resolveIcon(item.icon);

    const now = nowMs();
    const createdGroupIds: string[] = [];
    const createdBookmarkIds: string[] = [];
    const iconRefs: Array<{ id: string; icon: string }> = [];

    try {
      // 落图标期间可能有并发写入，提交前按最新数量再校验一次
      assertCanImportBookmarks(userId, plannedBookmarks.length, plannedGroups.length);
      transaction(() => {
        const groupIds = new Map<string, string>();
        const resolveTarget = (key: string): string | null => {
          if (key === ROOT_KEY) return null;
          if (key.startsWith('existing:')) return key.slice('existing:'.length);
          return groupIds.get(key) ?? null;
        };

        plannedGroups.forEach((group, index) => {
          const row = bookmarkGroupRepo.create({
            id: ulid(),
            userId,
            parentId: resolveTarget(group.parentKey),
            name: group.name,
            sortOrder: now + index,
            now: now + index,
          });
          groupIds.set(group.key, row.id);
          createdGroupIds.push(row.id);
        });

        plannedBookmarks.forEach((item, index) => {
          const row = bookmarkRepo.create({
            id: ulid(),
            userId,
            groupId: resolveTarget(item.groupKey),
            title: item.title.trim().slice(0, 200) || fallbackTitle(item.url),
            url: item.url,
            icon: item.icon,
            description: item.description.trim().slice(0, 2000),
            tagsText: '',
            pinned: false,
            sortOrder: now + index,
            now: now + index,
          });
          createdBookmarkIds.push(row.id);
          if (row.icon) iconRefs.push({ id: row.id, icon: row.icon });
        });
      });

      for (const ref of iconRefs) {
        await libraryService.setRef('bookmark_icon', ref.id, userId, ref.icon);
      }
    } catch (error) {
      for (const ref of iconRefs) {
        await libraryService.removeRef('bookmark_icon', ref.id).catch(() => undefined);
      }
      for (const id of createdBookmarkIds) {
        try {
          bookmarkRepo.remove(userId, id);
        } catch {
          // 事务已回滚时记录不存在
        }
      }
      for (const id of [...createdGroupIds].reverse()) {
        try {
          bookmarkGroupRepo.remove(userId, id);
        } catch {
          // 忽略回滚后的清理失败
        }
      }
      // 图标 blob 保留在文件库中，不随导入回滚删除，之后仍可秒传或由超管手动清理
      throw error;
    }

    emit(userId, {
      kind: 'bookmarks-imported',
      groups: plannedGroups.length,
      bookmarks: plannedBookmarks.length,
      skipped,
    });

    return { groups: plannedGroups.length, bookmarks: plannedBookmarks.length, skipped };
  },

  move(userId: string, ids: string[], groupId: string | null): number {
    assertGroup(userId, groupId);
    const unique = [...new Set(ids)];
    for (const id of unique) {
      if (!bookmarkRepo.findOwned(userId, id)) throw AppError.notFound('书签不存在');
    }
    const moved = transaction(() => bookmarkRepo.move(unique, groupId, userId, nowMs()));
    emit(userId, { kind: 'bookmark-moved', ids: unique, groupId });
    return moved;
  },

  /** 拖拽定位：把书签插到目标分组某个锚点前后，分页时也能正确排序 */
  place(
    userId: string,
    id: string,
    input: { groupId: string | null; beforeId?: string | null; afterId?: string | null },
  ): PublicBookmark {
    const bookmark = bookmarkRepo.findOwned(userId, id);
    if (!bookmark) throw AppError.notFound('书签不存在');
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId === id) return toPublic(bookmark);
    assertGroup(userId, input.groupId);

    const targetGroup = input.groupId ?? null;
    const anchor = anchorId ? bookmarkRepo.findOwned(userId, anchorId) : null;

    let sortOrder: number;
    let order = bookmarkRepo.orderInGroup(userId, targetGroup);
    const anchorIndex =
      anchor && (anchor.group_id ?? null) === targetGroup && anchor.id !== id
        ? order.findIndex((item) => item.id === anchor.id)
        : -1;

    if (anchorIndex >= 0) {
      const insertBefore = Boolean(input.beforeId);
      order = order.filter((item) => item.id !== id);

      let index = order.findIndex((item) => item.id === anchorId);
      if (index < 0) index = order.length;
      if (!insertBefore) index += 1;

      const prev = order[index - 1];
      const next = order[index];
      if (prev && next) {
        if (next.sort_order - prev.sort_order > 1) {
          sortOrder = prev.sort_order + Math.floor((next.sort_order - prev.sort_order) / 2);
        } else {
          // 间隔用尽，整组重排后再插
          order.forEach((item, itemIndex) => {
            const value = (itemIndex + 1) * 1024;
            bookmarkRepo.setSortOrder(item.id, value);
            item.sort_order = value;
          });
          const before = order[index - 1];
          const after = order[index];
          sortOrder = before && after ? before.sort_order + 512 : (after?.sort_order ?? 1024);
        }
      } else if (prev) {
        sortOrder = prev.sort_order + 1024;
      } else if (next) {
        sortOrder = next.sort_order - 1024;
      } else {
        sortOrder = 1024;
      }
    } else {
      sortOrder = bookmarkRepo.maxSortOrder(userId, targetGroup) + 1024;
    }

    const row = bookmarkRepo.update(id, { groupId: targetGroup, sortOrder }, nowMs());
    const result = toPublic(row);
    emit(userId, { kind: 'bookmark-reordered', bookmark: result, groupId: targetGroup });
    return result;
  },

  /** 拖拽排序：ids 是目标分组里完整的顺序（包含被拖动项） */
  reorder(userId: string, ids: string[], groupId: string | null): number {
    assertGroup(userId, groupId);
    const unique = [...new Set(ids)];
    for (const id of unique) {
      if (!bookmarkRepo.findOwned(userId, id)) throw AppError.notFound('书签不存在');
    }
    const moved = transaction(() => bookmarkRepo.reorder(unique, groupId, userId, nowMs()));
    emit(userId, { kind: 'bookmark-reordered', ids: unique, groupId });
    return moved;
  },

  async requestIcon(userId: string, id: string): Promise<string> {
    return requestBookmarkIcon(userId, id);
  },

  async fetchIcon(userId: string, id: string): Promise<PublicBookmark> {
    const row = bookmarkRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('书签不存在');

    await resolveBookmarkIcon(userId, id, { force: true });
    const updated = bookmarkRepo.findOwned(userId, id);
    return toPublic(updated ?? row);
  },

  async uploadIcon(userId: string, buffer: Buffer, mime: string): Promise<string> {
    const file = await saveIconBuffer(buffer, mime);
    await libraryService.claimBookmarkIconPreview(userId, file);
    return file;
  },

  reorderGroups(userId: string, ids: string[], parentId: string | null): number {
    if (parentId && !bookmarkGroupRepo.findOwned(userId, parentId)) {
      throw AppError.badRequest('父分组不存在');
    }
    const unique = [...new Set(ids)];
    for (const id of unique) {
      if (!bookmarkGroupRepo.findOwned(userId, id)) throw AppError.notFound('分组不存在');
      if (parentId) assertGroupParent(userId, id, parentId);
      assertCanMoveGroup(userId, id, parentId);
    }
    const moved = transaction(() => bookmarkGroupRepo.reorder(userId, unique, parentId, nowMs()));
    emit(userId, { kind: 'group-reordered', ids: unique, parentId });
    return moved;
  },

  createGroup(userId: string, name: string, parentId: string | null): PublicBookmarkGroup {
    const trimmed = name.trim().slice(0, 64);
    if (!trimmed) throw AppError.badRequest('分组名称不能为空');
    if (parentId) {
      const parent = bookmarkGroupRepo.findOwned(userId, parentId);
      if (!parent) throw AppError.badRequest('父分组不存在');
    }
    assertCanCreateGroup(userId, parentId);

    const row = bookmarkGroupRepo.create({
      id: ulid(),
      userId,
      parentId,
      name: trimmed,
      sortOrder: nowMs(),
      now: nowMs(),
    });

    const group: PublicBookmarkGroup = {
      id: row.id,
      name: row.name,
      parentId: row.parent_id,
      icon: row.icon,
      sortOrder: row.sort_order,
    };
    emit(userId, { kind: 'group-created', group });
    return group;
  },

  /** 把公开分享里的书签分组复制到当前用户书签树 */
  copySharedGroup(
    userId: string,
    input: {
      rootId: string;
      name: string;
      groups: Array<{ id: string; parentId: string | null; name: string }>;
      bookmarks: Array<{
        groupId: string | null;
        title: string;
        url: string;
        description: string;
        tags: string[];
        createdAt: number;
        icon?: string;
      }>;
    },
    parentId: string | null = null,
  ): {
    group: PublicBookmarkGroup;
    bookmarks: number;
    /** 需要在事务外登记引用、但不返回给前端的分享图标 */
    iconRefs: Array<{ id: string; icon: string }>;
  } {
    if (parentId) assertGroup(userId, parentId);

    const groupsById = new Map<string, { id: string; parentId: string | null; name: string }>();
    for (const group of input.groups) {
      if (!group || typeof group.id !== 'string' || !group.id || groupsById.has(group.id)) {
        throw AppError.badRequest('分享分组结构不完整');
      }
      groupsById.set(group.id, group);
    }
    if (!groupsById.has(input.rootId)) throw AppError.badRequest('分享分组结构不完整');

    const children = new Map<string, string[]>();
    for (const group of input.groups) {
      if (group.id === input.rootId) continue;
      if (!group.parentId || !groupsById.has(group.parentId)) {
        throw AppError.badRequest('分享分组结构不完整');
      }
      const list = children.get(group.parentId) ?? [];
      list.push(group.id);
      children.set(group.parentId, list);
    }

    // 校验所有分组都挂在 rootId 下且没有环
    const visited = new Set<string>();
    const stack = [input.rootId];
    while (stack.length > 0) {
      const id = stack.pop()!;
      if (visited.has(id)) throw AppError.badRequest('分享分组结构不完整');
      visited.add(id);
      for (const child of children.get(id) ?? []) stack.push(child);
    }
    if (visited.size !== input.groups.length) {
      throw AppError.badRequest('分享分组结构不完整');
    }

    const height = groupRelationsHeight(
      input.groups.map((group) => ({
        id: group.id,
        parentId: group.id === input.rootId ? null : group.parentId,
      })),
      input.rootId,
    );
    assertCanFitSubtree(userId, parentId, height);

    const bookmarks: Array<(typeof input.bookmarks)[number] & { url: string }> = [];
    for (const bookmark of input.bookmarks) {
      let url: string;
      try {
        url = normalizeUrl(bookmark.url);
      } catch {
        continue;
      }
      bookmarks.push({ ...bookmark, url });
    }
    assertCanImportBookmarks(userId, bookmarks.length, input.groups.length);

    const now = nowMs();
    const mapping = new Map<string, string>();
    const iconRefs: Array<{ id: string; icon: string }> = [];
    let root: PublicBookmarkGroup | null = null;

    transaction(() => {
      if (parentId && !bookmarkGroupRepo.findOwned(userId, parentId)) {
        throw AppError.badRequest('父分组不存在');
      }

      let groupSeq = 0;
      const createSubtree = (sourceId: string, targetParent: string | null): void => {
        const source = groupsById.get(sourceId);
        if (!source) throw AppError.badRequest('分享分组结构不完整');

        const name =
          sourceId === input.rootId
            ? uniqueGroupName(userId, targetParent, input.name)
            : source.name.trim().slice(0, 64) || '未命名分组';
        const row = bookmarkGroupRepo.create({
          id: ulid(),
          userId,
          parentId: targetParent,
          name,
          sortOrder: now + groupSeq,
          now,
        });
        groupSeq += 1;
        mapping.set(sourceId, row.id);
        if (sourceId === input.rootId) {
          root = {
            id: row.id,
            name: row.name,
            parentId: row.parent_id,
            icon: row.icon,
            sortOrder: row.sort_order,
          };
        }
        for (const childId of children.get(sourceId) ?? []) createSubtree(childId, row.id);
      };
      createSubtree(input.rootId, parentId);

      const counters = new Map<string, number>();
      for (const bookmark of bookmarks) {
        const groupId = bookmark.groupId ? (mapping.get(bookmark.groupId) ?? null) : null;
        const order = counters.get(groupId ?? '') ?? 0;
        counters.set(groupId ?? '', order + 1);
        const tags = normalizeBookmarkTags(bookmark.tags);
        const icon = sanitizeSharedIcon(bookmark.icon);
        const id = ulid();
        bookmarkRepo.create({
          id,
          userId,
          groupId,
          title: bookmark.title.trim().slice(0, 200) || bookmark.url,
          url: bookmark.url,
          icon,
          description: bookmark.description.trim().slice(0, 2000),
          tagsText: tags.join(' '),
          pinned: false,
          sortOrder: (order + 1) * 1024,
          now,
        });
        if (icon) iconRefs.push({ id, icon });
      }
    });

    if (!root) throw AppError.badRequest('分享分组结构不完整');
    emit(userId, {
      kind: 'bookmarks-imported',
      groups: input.groups.length,
      bookmarks: bookmarks.length,
      skipped: input.bookmarks.length - bookmarks.length,
    });
    return { group: root, bookmarks: bookmarks.length, iconRefs };
  },

  updateGroup(
    userId: string,
    id: string,
    patch: { name?: string; parentId?: string | null },
  ): PublicBookmarkGroup {
    const existing = bookmarkGroupRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('分组不存在');

    if (patch.parentId !== undefined && patch.parentId !== null) {
      assertGroupParent(userId, id, patch.parentId);
      assertCanMoveGroup(userId, id, patch.parentId);
    }

    const name =
      patch.name !== undefined ? patch.name.trim().slice(0, 64) || existing.name : undefined;
    if (patch.name !== undefined && !name) throw AppError.badRequest('分组名称不能为空');

    const row = bookmarkGroupRepo.update(
      id,
      {
        ...(name !== undefined ? { name } : {}),
        ...(patch.parentId !== undefined ? { parentId: patch.parentId ?? null } : {}),
      },
      nowMs(),
    );

    const group: PublicBookmarkGroup = {
      id: row.id,
      name: row.name,
      parentId: row.parent_id,
      icon: row.icon,
      sortOrder: row.sort_order,
    };
    emit(userId, { kind: 'group-updated', group, previousParentId: existing.parent_id });
    return group;
  },

  removeGroup(userId: string, id: string): void {
    const existing = bookmarkGroupRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('分组不存在');

    // 先收集所有后代分组，删除后它们的分享也一起失效
    const groups = bookmarkGroupRepo.listByUser(userId);
    const ids = new Set<string>([id]);
    let grew = true;
    while (grew) {
      grew = false;
      for (const item of groups) {
        if (item.parent_id && ids.has(item.parent_id) && !ids.has(item.id)) {
          ids.add(item.id);
          grew = true;
        }
      }
    }

    // 子分组级联删除，书签 group_id 由外键置空（未分类）
    bookmarkGroupRepo.remove(userId, id);
    revokeSharesForTargets(userId, 'bookmark_group', [...ids]);
    emit(userId, { kind: 'group-removed', ids: [...ids] });
  },

  removeGroups(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    if (unique.length === 0) throw AppError.badRequest('请选择要删除的分组');

    const groups = bookmarkGroupRepo.listByUser(userId);
    const byId = new Map(groups.map((group) => [group.id, group]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('分组不存在');
    }

    // 只删除“选中集合里的最上层分组”，子分组由外键级联，避免重复删除
    const selected = new Set(unique);
    const topmost = unique.filter((id) => {
      let parent = byId.get(id)?.parent_id ?? null;
      while (parent) {
        if (selected.has(parent)) return false;
        parent = byId.get(parent)?.parent_id ?? null;
      }
      return true;
    });

    const removed = new Set<string>();
    const collect = (id: string): void => {
      if (removed.has(id)) return;
      removed.add(id);
      for (const group of groups) {
        if (group.parent_id === id) collect(group.id);
      }
    };
    for (const id of topmost) collect(id);

    transaction(() => {
      for (const id of topmost) bookmarkGroupRepo.remove(userId, id);
    });
    revokeSharesForTargets(userId, 'bookmark_group', [...removed]);
    emit(userId, { kind: 'group-removed', ids: [...removed] });
    return removed.size;
  },
};

/* ------------------------------ 浏览器格式导出 ------------------------------ */

const MAX_EXPORT_ICON_BYTES = 128 * 1024;

function htmlEscape(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;');
}

function addDate(ms: number): string {
  return String(Math.max(0, Math.floor(ms / 1000)));
}

async function exportIcon(file: string): Promise<string> {
  if (!file) return '';
  try {
    const buffer = await readFile(bookmarkIconPath(file));
    if (buffer.length > MAX_EXPORT_ICON_BYTES) return '';
    const mime = libraryService.blobMime(file) || 'image/png';
    return `data:${mime};base64,${buffer.toString('base64')}`;
  } catch {
    return '';
  }
}

/** 导出 Netscape Bookmark File，Chrome / Edge / Firefox 都能直接导入 */
export async function exportBookmarks(userId: string): Promise<string> {
  const groups = bookmarkGroupRepo.listByUser(userId);
  const bookmarks = bookmarkRepo.listByUser(userId);

  const lines: string[] = [
    '<!DOCTYPE NETSCAPE-Bookmark-file-1>',
    '<!-- This is an automatically generated file. -->',
    '<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">',
    '<TITLE>Bookmarks</TITLE>',
    '<H1>Bookmarks</H1>',
    '<DL><p>',
  ];

  const iconCache = new Map<string, string>();
  async function iconFor(file: string): Promise<string> {
    if (!file) return '';
    if (!iconCache.has(file)) iconCache.set(file, await exportIcon(file));
    return iconCache.get(file) ?? '';
  }

  async function renderBookmarks(groupId: string | null, depth: number): Promise<void> {
    const pad = '    '.repeat(depth);
    for (const bookmark of bookmarks.filter((item) => item.group_id === groupId)) {
      const icon = await iconFor(bookmark.icon);
      const iconAttr = icon ? ` ICON="${htmlEscape(icon)}"` : '';
      lines.push(
        `${pad}<DT><A HREF="${htmlEscape(bookmark.url)}" ADD_DATE="${addDate(
          bookmark.created_at,
        )}"${iconAttr}>${htmlEscape(bookmark.title)}</A>`,
      );
      if (bookmark.description) lines.push(`${pad}<DD>${htmlEscape(bookmark.description)}`);
    }
  }

  async function renderGroups(parentId: string | null, depth: number): Promise<void> {
    const pad = '    '.repeat(depth);
    for (const group of groups.filter((item) => item.parent_id === parentId)) {
      lines.push(
        `${pad}<DT><H3 ADD_DATE="${addDate(group.created_at)}" LAST_MODIFIED="${addDate(
          group.updated_at,
        )}">${htmlEscape(group.name)}</H3>`,
      );
      lines.push(`${pad}<DL><p>`);
      await renderBookmarks(group.id, depth + 1);
      await renderGroups(group.id, depth + 1);
      lines.push(`${pad}</DL><p>`);
    }
  }

  await renderBookmarks(null, 1);
  await renderGroups(null, 1);
  lines.push('</DL><p>', '');

  return lines.join('\n');
}

/* ------------------------------ 浏览器格式导入 ------------------------------ */

interface ImportedBookmark {
  title: string;
  url: string;
  description: string;
  icon: string;
}

interface ImportedGroup {
  name: string;
  bookmarks: ImportedBookmark[];
  groups: ImportedGroup[];
}

interface ImportedRoot {
  bookmarks: ImportedBookmark[];
  groups: ImportedGroup[];
}

function decodeCodePoint(raw: string, radix: number): string {
  const code = parseInt(raw, radix);
  if (!Number.isFinite(code) || code < 0 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff)) {
    return '\uFFFD';
  }
  try {
    return String.fromCodePoint(code);
  } catch {
    return '\uFFFD';
  }
}

function decodeEntities(value: string): string {
  return value
    .replace(/&#x([0-9a-f]+);/gi, (_, hex: string) => decodeCodePoint(hex, 16))
    .replace(/&#(\d+);/g, (_, code: string) => decodeCodePoint(code, 10))
    .replaceAll('&nbsp;', ' ')
    .replaceAll('&quot;', '"')
    .replaceAll('&#39;', "'")
    .replaceAll('&lt;', '<')
    .replaceAll('&gt;', '>')
    .replaceAll('&amp;', '&');
}

function strippedText(value: string): string {
  return decodeEntities(value.replace(/<[^>]*>/g, ' '))
    .replace(/\s+/g, ' ')
    .trim();
}

function readAttribute(attributes: string, name: string): string {
  const pattern = new RegExp(`${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)'|([^\\s>]+))`, 'i');
  const match = pattern.exec(attributes);
  return decodeEntities(match?.[1] ?? match?.[2] ?? match?.[3] ?? '').trim();
}

/** 超过层级上限的深层分组压平到第 8 层，避免整次导入失败 */
function flattenImported(root: ImportedRoot): ImportedRoot {
  function collect(group: ImportedGroup, out: ImportedBookmark[]): void {
    out.push(...group.bookmarks);
    for (const child of group.groups) collect(child, out);
  }

  function walk(group: ImportedGroup, depth: number, out: ImportedGroup): void {
    out.bookmarks.push(...group.bookmarks);

    for (const child of group.groups) {
      if (depth >= BOOKMARK_LIMITS.depth) {
        collect(child, out.bookmarks);
        continue;
      }

      const copy: ImportedGroup = { name: child.name, bookmarks: [], groups: [] };
      out.groups.push(copy);
      walk(child, depth + 1, copy);
    }
  }

  const result: ImportedRoot = { bookmarks: [...root.bookmarks], groups: [] };
  for (const group of root.groups) {
    const copy: ImportedGroup = { name: group.name, bookmarks: [], groups: [] };
    result.groups.push(copy);
    walk(group, 1, copy);
  }
  return result;
}

/**
 * 解析 Netscape Bookmark File。
 * 浏览器导出本质是逐行的 DL/DT/H3/A 结构，用行级解析比 DOM 更不容易被
 * 不规范标签影响嵌套关系。
 */
function parseImportHtml(html: string): ImportedRoot {
  const root: ImportedRoot = { bookmarks: [], groups: [] };
  const stack: Array<ImportedGroup | null> = [];
  let pendingGroup: ImportedGroup | null = null;
  let lastBookmark: ImportedBookmark | null = null;

  for (const rawLine of html.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;

    const heading = /<H3\b[^>]*>([\s\S]*?)<\/H3>/i.exec(line);
    const link = /<A\b([^>]*)>([\s\S]*?)<\/A>/i.exec(line);
    const description = /<DD\b[^>]*>([\s\S]*?)(?=<|$)/i.exec(line);

    if (heading) {
      const group: ImportedGroup = {
        name: strippedText(heading[1] ?? '') || '未命名分组',
        bookmarks: [],
        groups: [],
      };
      const parent = stack[stack.length - 1] ?? null;
      if (parent) parent.groups.push(group);
      else root.groups.push(group);
      pendingGroup = group;
      lastBookmark = null;
    }

    if (link) {
      // 空分组后面没有 DL，下一个书签属于当前父级
      pendingGroup = null;

      const url = readAttribute(link[1] ?? '', 'href');
      if (/^https?:\/\//i.test(url)) {
        const bookmark: ImportedBookmark = {
          title: strippedText(link[2] ?? ''),
          url,
          description: '',
          icon: readAttribute(link[1] ?? '', 'icon'),
        };
        const parent = stack[stack.length - 1] ?? null;
        if (parent) parent.bookmarks.push(bookmark);
        else root.bookmarks.push(bookmark);
        lastBookmark = bookmark;
      }
    } else if (description && lastBookmark) {
      lastBookmark.description = strippedText(description[1] ?? '');
    }

    if (/<DL\b/i.test(line)) {
      stack.push(pendingGroup ?? stack[stack.length - 1] ?? null);
      pendingGroup = null;
      lastBookmark = null;
    }

    if (/<\/DL>/i.test(line)) {
      stack.pop();
      pendingGroup = null;
      lastBookmark = null;
    }
  }

  return root;
}
