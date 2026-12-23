import { getConfig } from '../../config/index.js';
import { noteRepo } from '../../db/repos/note.repo.js';
import { notebookRepo } from '../../db/repos/notebook.repo.js';
import { AppError } from '../../utils/errors.js';

export const NOTE_LIMITS = {
  get notes() {
    return getConfig().limits.notes.count;
  },
  get folders() {
    return getConfig().limits.notes.folders;
  },
  get depth() {
    return getConfig().limits.notes.depth;
  },
  get directNotes() {
    return getConfig().limits.notes.direct;
  },
};

function depthError(): AppError {
  return AppError.badRequest(`笔记层级最多 ${NOTE_LIMITS.depth} 层`);
}

export function folderDepth(userId: string, folderId: string): number {
  return notebookRepo.depth(userId, folderId);
}

/** 笔记在混合树中的层级：分类层级 + 父笔记链长度 */
export function noteDepth(userId: string, noteId: string): number {
  let current = noteRepo.findById(userId, noteId);
  let count = 0;
  let top = current;

  while (current) {
    count += 1;
    top = current;
    current = current.parent_note_id ? noteRepo.findById(userId, current.parent_note_id) : null;
  }

  if (!top) return 0;
  return count + (top.notebook_id ? folderDepth(userId, top.notebook_id) : 0);
}

function targetDepth(
  userId: string,
  notebookId: string | null,
  parentNoteId: string | null,
): number {
  if (parentNoteId) return noteDepth(userId, parentNoteId) + 1;
  if (notebookId) return folderDepth(userId, notebookId) + 1;
  return 1;
}

function assertDepth(depth: number): void {
  if (depth > NOTE_LIMITS.depth) throw depthError();
}

export function assertCanCreateNote(
  userId: string,
  notebookId: string | null,
  parentNoteId: string | null,
): void {
  if (noteRepo.countAll(userId) >= NOTE_LIMITS.notes) {
    throw AppError.badRequest(
      `笔记数量已达上限（${NOTE_LIMITS.notes} 篇），请先清理回收站或删除旧笔记`,
    );
  }

  assertDepth(targetDepth(userId, notebookId, parentNoteId));

  if (noteRepo.countDirectActive(userId, notebookId, parentNoteId) >= NOTE_LIMITS.directNotes) {
    throw AppError.badRequest(`该位置下笔记数量已达上限（${NOTE_LIMITS.directNotes} 篇）`);
  }
}

export function assertCanMoveNote(
  userId: string,
  noteId: string,
  notebookId: string | null,
  parentNoteId: string | null,
): void {
  const existing = noteRepo.findById(userId, noteId);
  if (!existing) return;

  const depth = targetDepth(userId, notebookId, parentNoteId);
  assertDepth(depth + noteRepo.subtreeHeight(userId, noteId));

  if (existing.notebook_id === notebookId && existing.parent_note_id === parentNoteId) return;
  if (noteRepo.countDirectActive(userId, notebookId, parentNoteId) >= NOTE_LIMITS.directNotes) {
    throw AppError.badRequest(`目标位置下笔记数量已达上限（${NOTE_LIMITS.directNotes} 篇）`);
  }
}

/** 批量移动：一次校验，批量读取笔记与子树高度，避免循环里重复查询 */
export function assertCanMoveNotes(
  userId: string,
  noteIds: string[],
  notebookId: string | null,
): void {
  const depth = targetDepth(userId, notebookId, null);
  const ids = [...new Set(noteIds)];
  const direct = noteRepo.countDirectActive(userId, notebookId, null);
  const active = new Map(noteRepo.findActiveByIds(userId, ids).map((row) => [row.id, row]));
  const movingIds = ids.filter((id) => active.has(id));
  const heights = noteRepo.subtreeHeights(userId, movingIds);
  let additions = 0;

  for (const id of movingIds) {
    const existing = active.get(id)!;
    assertDepth(depth + (heights.get(id) ?? 0));
    if (existing.notebook_id === notebookId && existing.parent_note_id === null) continue;
    additions += 1;
  }

  if (direct + additions > NOTE_LIMITS.directNotes) {
    throw AppError.badRequest(`目标位置下笔记数量已达上限（${NOTE_LIMITS.directNotes} 篇）`);
  }
}

/** 恢复回收站笔记前校验层级与目标位置的直接数量上限 */
export function assertCanRestoreNote(
  userId: string,
  noteId: string,
  preloaded?: { status: string; parent_note_id: string | null; notebook_id: string | null },
): void {
  const row = preloaded !== undefined ? preloaded : noteRepo.findAnyById(userId, noteId);
  if (!row || row.status !== 'trashed') return;

  let targetNotebookId: string | null = null;
  let targetParentNoteId: string | null = null;

  const parent = row.parent_note_id ? noteRepo.findById(userId, row.parent_note_id) : null;
  if (parent) {
    targetNotebookId = parent.notebook_id;
    targetParentNoteId = parent.id;
  } else if (row.notebook_id && notebookRepo.findOwned(userId, row.notebook_id)) {
    targetNotebookId = row.notebook_id;
  }

  assertDepth(
    targetDepth(userId, targetNotebookId, targetParentNoteId) +
      noteRepo.subtreeHeight(userId, noteId),
  );

  const direct = noteRepo.countDirectActive(userId, targetNotebookId, targetParentNoteId);
  if (direct + 1 > NOTE_LIMITS.directNotes) {
    throw AppError.badRequest(`目标位置下笔记数量已达上限（${NOTE_LIMITS.directNotes} 篇）`);
  }
}

/** 恢复回收站分类前校验层级上限 */
export function assertCanRestoreFolder(
  userId: string,
  folderId: string,
  preloaded?: { parent_id: string | null; deleted_at: number | null },
): void {
  const row = preloaded !== undefined ? preloaded : notebookRepo.findAnyOwned(userId, folderId);
  if (!row || row.deleted_at == null) return;

  const parent = row.parent_id ? notebookRepo.findOwned(userId, row.parent_id) : null;
  const depth = parent ? folderDepth(userId, parent.id) + 1 : 1;
  assertDepth(depth + notebookRepo.subtreeHeightAny(userId, folderId));
}

export function assertCanImportNotes(
  userId: string,
  notebookId: string | null,
  count: number,
): void {
  if (count <= 0) return;
  if (noteRepo.countAll(userId) + count > NOTE_LIMITS.notes) {
    throw AppError.badRequest(
      `导入后会超过笔记数量上限（${NOTE_LIMITS.notes} 篇），请先清理回收站或减少文件`,
    );
  }
  assertDepth(targetDepth(userId, notebookId, null));
  if (noteRepo.countDirectActive(userId, notebookId, null) + count > NOTE_LIMITS.directNotes) {
    throw AppError.badRequest(`导入后会超过该位置下的笔记上限（${NOTE_LIMITS.directNotes} 篇）`);
  }
}

export function assertCanCreateFolder(userId: string, parentId: string | null): void {
  if (notebookRepo.countAll(userId) >= NOTE_LIMITS.folders) {
    throw AppError.badRequest(
      `分类数量已达上限（${NOTE_LIMITS.folders} 个），请先清理回收站或删除旧分类`,
    );
  }
  const depth = parentId ? folderDepth(userId, parentId) + 1 : 1;
  assertDepth(depth);
}

export function assertCanMoveFolder(
  userId: string,
  folderId: string,
  parentId: string | null,
): void {
  const depth = parentId ? folderDepth(userId, parentId) + 1 : 1;
  assertDepth(depth + notebookRepo.subtreeHeight(userId, folderId));
}
