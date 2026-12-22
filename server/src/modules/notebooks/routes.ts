import { Router } from 'express';
import { z } from 'zod';

import { transaction } from '../../db/client.js';
import { noteRepo } from '../../db/repos/note.repo.js';
import { notebookRepo, type NotebookRow } from '../../db/repos/notebook.repo.js';
import { requireAuth } from '../../middleware/auth.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid, ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { publishToUser } from '../../realtime/hub.js';
import { revokeSharesForTarget } from '../shares/cleanup.js';
import {
  assertCanCreateFolder,
  assertCanMoveFolder,
  assertCanRestoreFolder,
} from '../notes/limits.js';

export const notebookRoutes = Router();
notebookRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');

const CreateNotebookInput = z.object({
  name: z.string().trim().min(1).max(64),
  parentId: idString.nullish(),
});

const UpdateNotebookInput = z
  .object({
    name: z.string().trim().min(1).max(64).optional(),
    parentId: idString.nullish(),
    sortOrder: z.number().int().min(0).max(1_000_000).optional(),
  })
  .refine((value) => Object.keys(value).length > 0, '至少提供一个要修改的字段');

const NotebookPositionInput = z
  .object({
    parentId: idString.nullish(),
    beforeId: idString.nullish(),
    afterId: idString.nullish(),
  })
  .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点');

const NotebookParams = z.object({ id: idString });

function toPublic(row: NotebookRow) {
  return {
    id: row.id,
    name: row.name,
    parentId: row.parent_id,
    sortOrder: row.sort_order,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function compareNotebookRows(a: NotebookRow, b: NotebookRow): number {
  return (
    a.sort_order - b.sort_order || a.name.localeCompare(b.name, 'zh-CN') || a.id.localeCompare(b.id)
  );
}

/** 文件夹不能移到自己或自己的后代下面 */
function assertFolderParent(userId: string, id: string, parentId: string): void {
  if (parentId === id) throw AppError.badRequest('不能把文件夹移动到自身');

  const seen = new Set<string>([id]);
  let cursor: string | null = parentId;

  while (cursor) {
    if (seen.has(cursor)) throw AppError.badRequest('不能把文件夹移动到自己的子文件夹');
    seen.add(cursor);

    const row = notebookRepo.findOwned(userId, cursor);
    if (!row) throw AppError.badRequest('父文件夹不存在');
    cursor = row.parent_id;
  }
}

notebookRoutes.get('/count', (req, res) => {
  res.json({ total: notebookRepo.countActive(req.user!.id) });
});

notebookRoutes.get('/', (req, res) => {
  const query = z
    .object({
      q: z.string().trim().max(64).optional(),
      limit: z.coerce.number().int().min(1).max(500).optional(),
    })
    .parse(req.query);
  const userId = req.user!.id;
  const keyword = query.q?.trim();

  if (!keyword) {
    res.json(notebookRepo.listByUser(userId).map(toPublic));
    return;
  }

  // 搜索时把命中节点的祖先一起带回来，前端才能拼出「A / B / C」路径
  const rows = new Map<string, NotebookRow>();
  const matched = notebookRepo.searchByUser(userId, keyword, query.limit ?? 200);
  for (const row of matched) rows.set(row.id, row);

  let pending = new Set(
    matched
      .map((row) => row.parent_id)
      .filter((id): id is string => typeof id === 'string' && !rows.has(id)),
  );
  for (let depth = 0; depth < 32 && pending.size > 0; depth += 1) {
    const parents = notebookRepo.listByIds(userId, [...pending]);
    const next = new Set<string>();
    for (const row of parents) {
      if (rows.has(row.id)) continue;
      rows.set(row.id, row);
      if (row.parent_id && !rows.has(row.parent_id)) next.add(row.parent_id);
    }
    pending = next;
  }

  res.json([...rows.values()].sort(compareNotebookRows).map(toPublic));
});

notebookRoutes.post('/', (req, res) => {
  const input = CreateNotebookInput.parse(req.body ?? {});
  const userId = req.user!.id;

  if (input.parentId) {
    if (!notebookRepo.findOwned(userId, input.parentId)) {
      throw AppError.badRequest('父文件夹不存在');
    }
  }

  assertCanCreateFolder(userId, input.parentId ?? null);

  const parentId = input.parentId ?? null;
  const row = notebookRepo.create({
    id: ulid(),
    userId,
    parentId,
    name: input.name,
    sortOrder: notebookRepo.maxSortOrder(userId, parentId) + 1024,
  });

  publishToUser(userId, 'notes', { kind: 'folder-created', folder: toPublic(row) });
  res.status(201).json(toPublic(row));
});

notebookRoutes.patch('/:id/position', (req, res) => {
  const { id } = NotebookParams.parse(req.params);
  const input = NotebookPositionInput.parse(req.body ?? {});
  const userId = req.user!.id;

  const existing = notebookRepo.findOwned(userId, id);
  if (!existing) throw AppError.notFound('文件夹不存在');

  const anchorId = input.beforeId ?? input.afterId ?? null;
  if (anchorId === id) {
    res.json({ folder: toPublic(existing), siblings: [] });
    return;
  }

  let anchor = anchorId ? notebookRepo.findOwned(userId, anchorId) : null;
  let parentId: string | null;
  if (input.parentId !== undefined) {
    parentId = input.parentId ?? null;
  } else if (anchor) {
    parentId = anchor.parent_id;
  } else {
    parentId = existing.parent_id;
  }

  if (parentId !== null) {
    assertFolderParent(userId, id, parentId);
  }
  if (parentId !== existing.parent_id) {
    assertCanMoveFolder(userId, id, parentId);
  }
  if (anchor && anchor.parent_id !== parentId) anchor = null;

  const siblings = notebookRepo
    .siblings(userId, parentId)
    .filter((item) => item.id !== id)
    .sort(compareNotebookRows);

  let insertIndex = siblings.length;
  if (anchor) {
    const anchorIndex = siblings.findIndex((item) => item.id === anchor!.id);
    if (anchorIndex >= 0) {
      insertIndex = anchorIndex + (input.afterId ? 1 : 0);
    }
  }

  const { row, orders } = transaction(() => {
    const orderedIds = [
      ...siblings.slice(0, insertIndex).map((item) => item.id),
      id,
      ...siblings.slice(insertIndex).map((item) => item.id),
    ];
    const orders = orderedIds.map((folderId, index) => ({
      id: folderId,
      sortOrder: (index + 1) * 1024,
    }));

    let moved: NotebookRow | null = null;
    for (const order of orders) {
      if (order.id === id) {
        moved = notebookRepo.setPosition(id, userId, {
          parentId,
          sortOrder: order.sortOrder,
        });
      } else {
        notebookRepo.setSortOrder(order.id, userId, order.sortOrder);
      }
    }
    if (!moved) throw new Error('更新分类位置失败');
    return { row: moved, orders };
  });

  publishToUser(userId, 'notes', {
    kind: 'folder-updated',
    folder: toPublic(row),
    previousParentId: existing.parent_id,
    siblings: orders,
  });
  res.json({ folder: toPublic(row), siblings: orders });
});

notebookRoutes.patch('/:id', (req, res) => {
  const { id } = NotebookParams.parse(req.params);
  const input = UpdateNotebookInput.parse(req.body ?? {});
  const userId = req.user!.id;

  const existing = notebookRepo.findOwned(userId, id);
  if (!existing) throw AppError.notFound('文件夹不存在');

  if (input.parentId !== undefined && input.parentId !== null) {
    assertFolderParent(userId, id, input.parentId);
  }
  if (input.parentId !== undefined && (input.parentId ?? null) !== existing.parent_id) {
    assertCanMoveFolder(userId, id, input.parentId ?? null);
  }

  const row = notebookRepo.update(id, userId, {
    ...(input.name !== undefined ? { name: input.name } : {}),
    ...(input.parentId !== undefined ? { parentId: input.parentId ?? null } : {}),
    ...(input.sortOrder !== undefined ? { sortOrder: input.sortOrder } : {}),
  });

  publishToUser(userId, 'notes', {
    kind: 'folder-updated',
    folder: toPublic(row),
    previousParentId: existing.parent_id,
  });
  res.json(toPublic(row));
});

notebookRoutes.post('/restore-batch', (req, res) => {
  const { ids } = z
    .object({ ids: z.array(idString).min(1).max(BATCH_LIMIT) })
    .parse(req.body ?? {});
  const userId = req.user!.id;
  let restored = 0;
  let skipped = 0;
  const restoredIds: string[] = [];

  transaction(() => {
    for (const id of new Set(ids)) {
      const row = notebookRepo.findAnyOwned(userId, id);
      if (!row || row.deleted_at == null) {
        skipped += 1;
        continue;
      }
      try {
        assertCanRestoreFolder(userId, id);
        notebookRepo.restoreSubtree(id, userId, nowMs());
      } catch (error) {
        // 超过层级上限的单条跳过，不影响同批其它分类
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
    publishToUser(userId, 'notes', { kind: 'folder-restored', ids: restoredIds });
  }
  res.json({ restored, skipped });
});

notebookRoutes.post('/purge', (req, res) => {
  const { ids } = z
    .object({ ids: z.array(idString).min(1).max(BATCH_LIMIT) })
    .parse(req.body ?? {});
  const userId = req.user!.id;
  let folders = 0;
  let notes = 0;
  const purgedIds: string[] = [];

  transaction(() => {
    for (const id of new Set(ids)) {
      const row = notebookRepo.findAnyOwned(userId, id);
      if (!row || row.deleted_at == null) continue;
      const result = notebookRepo.purgeSubtree(id, userId);
      folders += result.folders;
      notes += result.notes;
      purgedIds.push(id);
    }
  });

  if (purgedIds.length > 0) {
    publishToUser(userId, 'notes', { kind: 'folder-purged', ids: purgedIds });
  }
  res.json({ folders, notes });
});

notebookRoutes.delete('/:id', (req, res) => {
  const { id } = NotebookParams.parse(req.params);
  const userId = req.user!.id;

  if (!notebookRepo.findOwned(userId, id)) {
    throw AppError.notFound('文件夹不存在');
  }

  // 整个分类（含子分类和笔记，包括已进回收站的子分类）进回收站；笔记本身不标记删除，恢复分类后自动重新可见
  const subtree = notebookRepo.subtreeIds(userId, id);
  const noteIds = noteRepo.idsByNotebookIds(userId, subtree);
  notebookRepo.softDeleteSubtree(id, userId, nowMs());
  for (const folderId of subtree) {
    revokeSharesForTarget(userId, 'notebook', folderId);
  }
  for (const noteId of noteIds) {
    revokeSharesForTarget(userId, 'note', noteId);
  }
  publishToUser(userId, 'notes', {
    kind: 'folder-deleted',
    ids: subtree,
    rootId: id,
  });
  res.status(204).end();
});
