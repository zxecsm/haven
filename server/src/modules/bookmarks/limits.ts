import { getConfig } from '../../config/index.js';
import { bookmarkGroupRepo, bookmarkRepo } from '../../db/repos/bookmark.repo.js';
import { AppError } from '../../utils/errors.js';

export const BOOKMARK_LIMITS = {
  get bookmarks() {
    return getConfig().limits.bookmarks.count;
  },
  get groups() {
    return getConfig().limits.bookmarks.groups;
  },
  get depth() {
    return getConfig().limits.bookmarks.depth;
  },
};

function depthError(): AppError {
  return AppError.badRequest(`分组层级最多 ${BOOKMARK_LIMITS.depth} 层`);
}

/** 分组深度：根分组为 1 */
export function groupDepth(userId: string, groupId: string): number {
  const groups = bookmarkGroupRepo.listByUser(userId);
  const parents = new Map(groups.map((group) => [group.id, group.parent_id]));
  const memo = new Map<string, number>();

  function resolve(id: string): number {
    const cached = memo.get(id);
    if (cached) return cached;

    const seen = new Set<string>();
    let depth = 1;
    let cursor = parents.get(id) ?? null;
    while (cursor && !seen.has(cursor)) {
      seen.add(cursor);
      depth += 1;
      cursor = parents.get(cursor) ?? null;
    }

    memo.set(id, depth);
    return depth;
  }

  return resolve(groupId);
}

/** 子树高度：叶子为 1 */
export function groupSubtreeHeight(userId: string, groupId: string): number {
  const groups = bookmarkGroupRepo.listByUser(userId);
  const children = new Map<string, string[]>();
  for (const group of groups) {
    if (!group.parent_id) continue;
    const list = children.get(group.parent_id) ?? [];
    list.push(group.id);
    children.set(group.parent_id, list);
  }

  function height(id: string, seen: Set<string>): number {
    if (seen.has(id)) return 1;
    seen.add(id);
    let max = 0;
    for (const child of children.get(id) ?? []) max = Math.max(max, height(child, seen));
    seen.delete(id);
    return max + 1;
  }

  return height(groupId, new Set());
}

export function assertCanCreateBookmark(userId: string): void {
  if (bookmarkRepo.countAll(userId) >= BOOKMARK_LIMITS.bookmarks) {
    throw AppError.badRequest(
      `书签数量已达上限（${BOOKMARK_LIMITS.bookmarks} 个），请先清空回收站或删除旧书签`,
    );
  }
}

export function assertCanCreateGroup(userId: string, parentId: string | null): void {
  if (bookmarkGroupRepo.countAll(userId) >= BOOKMARK_LIMITS.groups) {
    throw AppError.badRequest(`分组数量已达上限（${BOOKMARK_LIMITS.groups} 个），请先删除旧分组`);
  }

  if (parentId && groupDepth(userId, parentId) + 1 > BOOKMARK_LIMITS.depth) {
    throw depthError();
  }
}

/** 传入的父子关系（例如分享子树）中 rootId 的高度：叶子为 1 */
export function groupRelationsHeight(
  groups: ReadonlyArray<{ id: string; parentId: string | null }>,
  rootId: string,
): number {
  const children = new Map<string, string[]>();
  for (const group of groups) {
    if (!group.parentId || group.id === rootId) continue;
    const list = children.get(group.parentId) ?? [];
    list.push(group.id);
    children.set(group.parentId, list);
  }

  function height(id: string, seen: Set<string>): number {
    if (seen.has(id)) return 1;
    seen.add(id);
    let max = 0;
    for (const child of children.get(id) ?? []) max = Math.max(max, height(child, seen));
    seen.delete(id);
    return max + 1;
  }

  return height(rootId, new Set());
}

/** 校验把指定高度的子树挂到 parentId 下不会超过层级上限 */
export function assertCanFitSubtree(
  userId: string,
  parentId: string | null,
  subtreeHeight: number,
): void {
  const parentDepth = parentId ? groupDepth(userId, parentId) : 0;
  if (parentDepth + subtreeHeight > BOOKMARK_LIMITS.depth) throw depthError();
}

/** 移动分组时校验目标位置深度，子树不能超过上限 */
export function assertCanMoveGroup(userId: string, groupId: string, parentId: string | null): void {
  assertCanFitSubtree(userId, parentId, groupSubtreeHeight(userId, groupId));
}

export function assertCanImportBookmarks(
  userId: string,
  newBookmarks: number,
  newGroups: number,
): void {
  if (
    newBookmarks > 0 &&
    bookmarkRepo.countAll(userId) + newBookmarks > BOOKMARK_LIMITS.bookmarks
  ) {
    throw AppError.badRequest(
      `导入后会超过书签数量上限（${BOOKMARK_LIMITS.bookmarks} 个），请先清理回收站或减少文件`,
    );
  }

  if (newGroups > 0 && bookmarkGroupRepo.countAll(userId) + newGroups > BOOKMARK_LIMITS.groups) {
    throw AppError.badRequest(
      `导入后会超过分组数量上限（${BOOKMARK_LIMITS.groups} 个），请先删除旧分组或减少文件`,
    );
  }
}
