import { Router } from 'express';
import { z } from 'zod';

import { notebookRepo, type NotebookRow } from '../../db/repos/notebook.repo.js';
import { requireAuth } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { isUlid, ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { publishToUser } from '../../realtime/hub.js';
import { revokeSharesForTarget } from '../shares/cleanup.js';
import { assertCanCreateFolder, assertCanMoveFolder } from '../notes/limits.js';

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

notebookRoutes.get('/', (req, res) => {
  res.json(notebookRepo.listByUser(req.user!.id).map(toPublic));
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

  const row = notebookRepo.create({
    id: ulid(),
    userId,
    parentId: input.parentId ?? null,
    name: input.name,
    sortOrder: 0,
  });

  publishToUser(userId, 'notes', { kind: 'folder-created', folder: toPublic(row) });
  res.status(201).json(toPublic(row));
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

  const row = notebookRepo.update(id, {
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
  const { ids } = z.object({ ids: z.array(idString).min(1).max(200) }).parse(req.body ?? {});
  const userId = req.user!.id;
  let restored = 0;
  const restoredIds: string[] = [];

  for (const id of new Set(ids)) {
    const row = notebookRepo.findAnyOwned(userId, id);
    if (!row || row.deleted_at == null) continue;
    notebookRepo.restoreSubtree(id, userId, nowMs());
    restored += 1;
    restoredIds.push(id);
  }

  if (restoredIds.length > 0) {
    publishToUser(userId, 'notes', { kind: 'folder-restored', ids: restoredIds });
  }
  res.json({ restored });
});

notebookRoutes.post('/purge', (req, res) => {
  const { ids } = z.object({ ids: z.array(idString).min(1).max(200) }).parse(req.body ?? {});
  const userId = req.user!.id;
  let folders = 0;
  let notes = 0;
  const purgedIds: string[] = [];

  for (const id of new Set(ids)) {
    const row = notebookRepo.findAnyOwned(userId, id);
    if (!row || row.deleted_at == null) continue;
    const result = notebookRepo.purgeSubtree(id, userId);
    folders += result.folders;
    notes += result.notes;
    purgedIds.push(id);
  }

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

  // 整个分类（含子分类和笔记）进回收站；笔记本身不标记删除，恢复分类后自动重新可见
  const all = notebookRepo.listByUser(userId);
  const subtree = new Set<string>([id]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const folder of all) {
      if (folder.parent_id && subtree.has(folder.parent_id) && !subtree.has(folder.id)) {
        subtree.add(folder.id);
        grew = true;
      }
    }
  }

  notebookRepo.softDeleteSubtree(id, userId, nowMs());
  for (const folderId of subtree) {
    revokeSharesForTarget(userId, 'notebook', folderId);
  }
  publishToUser(userId, 'notes', {
    kind: 'folder-deleted',
    ids: [...subtree],
    rootId: id,
  });
  res.status(204).end();
});
