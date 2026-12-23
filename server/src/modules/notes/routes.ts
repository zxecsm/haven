import express, { Router, type Response } from 'express';
import { z } from 'zod';

import { ZipArchive } from 'archiver';
import { requireAuth } from '../../middleware/auth.js';
import { sendProblem } from '../../middleware/error.js';
import { withBulkLimit } from '../../utils/batch.js';
import { isUlid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import {
  NoteCreateInput,
  NoteIdParams,
  NoteListQuery,
  NotePositionInput,
  NoteUpdateInput,
  TrashQuery,
  TreeChildrenQuery,
} from './schema.js';
import { noteService } from './service.js';

export const noteRoutes = Router();

// 所有笔记接口都需要登录
noteRoutes.use(requireAuth);

// 正文上限 2,000,000 字符，UTF-8 中文编码后可达约 6MB，默认 5MB 解析限制会直接 413
const noteJson = express.json({ limit: '16mb' });
const importJson = express.json({ limit: '48mb' });
noteRoutes.use((req, res, next) => {
  if (req.path === '/import') return importJson(req, res, next);
  return noteJson(req, res, next);
});

const noteId = z.string().refine(isUlid, 'ID 格式不正确');

const NoteImportInput = z
  .object({
    notebookId: noteId.nullish(),
    files: withBulkLimit(
      z
        .array(
          z.object({
            name: z.string().trim().min(1).max(255),
            content: z.string().max(2_000_000),
          }),
        )
        .min(1),
    ),
  })
  .refine(
    (value) => value.files.reduce((sum, file) => sum + file.content.length, 0) <= 10_000_000,
    '导入内容总量过大（最多约 1000 万字符）',
  );

/**
 * GET /api/notes
 * - 不带 q：按 手动顺序/更新时间 游标分页
 * - 带 q：全文搜索（返回 top N，不翻页）
 */
noteRoutes.get('/', (req, res) => {
  const query = NoteListQuery.parse(req.query);
  res.json(noteService.list(req.user!.id, query));
});

// 侧边栏树：放在 /:id 之前，避免 "tree" 被当成 ID
noteRoutes.get('/tree', (req, res) => {
  res.json(noteService.tree(req.user!.id));
});

noteRoutes.get('/tree/children', (req, res) => {
  const query = TreeChildrenQuery.parse(req.query);
  res.json(noteService.treeChildren(req.user!.id, query));
});

noteRoutes.get('/tree/path/:id', (req, res) => {
  const { id } = z.object({ id: noteId }).parse(req.params);
  res.json(noteService.treePath(req.user!.id, id));
});

// 侧边栏总数统计：放在 /:id 之前，避免 "stats" 被当成 ID
noteRoutes.get('/stats', (req, res) => {
  res.json(noteService.stats(req.user!.id));
});

noteRoutes.get('/export', async (req, res) => {
  await sendNotesZip(res, req.user!.id);
});

/** 选中的笔记批量下载为 ZIP（单次上限由 limits.bulk 动态控制） */
noteRoutes.post('/export', async (req, res) => {
  const { ids } = z.object({ ids: withBulkLimit(z.array(noteId).min(1)) }).parse(req.body ?? {});
  await sendNotesZip(res, req.user!.id, ids);
});

async function sendNotesZip(res: Response, userId: string, ids?: string[]): Promise<void> {
  const files = noteService.exportMarkdown(userId, ids);
  const date = new Date().toISOString().slice(0, 10);
  const archive = new ZipArchive({ zlib: { level: 6 } });

  res.setHeader('Content-Type', 'application/zip');
  res.setHeader(
    'Content-Disposition',
    `attachment; filename*=UTF-8''${encodeURIComponent(`notes-${date}.zip`)}`,
  );

  archive.on('error', (error) => {
    const requestId = (res.req as { requestId?: string }).requestId;
    logger.error({ err: error, userId, requestId }, '导出笔记压缩失败');
    if (res.headersSent) {
      res.destroy();
      return;
    }
    sendProblem(res, {
      title: '导出失败',
      status: 500,
      code: 'NOTES_EXPORT_FAILED',
      requestId,
    });
  });
  archive.pipe(res);
  for (const file of files) archive.append(file.content, { name: file.name });
  await archive.finalize();
}

noteRoutes.post('/import', (req, res) => {
  const input = NoteImportInput.parse(req.body ?? {});
  res.json(noteService.importMarkdown(req.user!.id, input.files, input.notebookId ?? null));
});

noteRoutes.get('/revisions/:id', (req, res) => {
  const { id } = z.object({ id: noteId }).parse(req.params);
  res.json(noteService.revision(req.user!.id, id));
});

const NoteDraftInput = z.object({
  title: z.string().trim().max(200).default(''),
  content: z.string().max(2_000_000).default(''),
  tags: z.array(z.string().trim().min(1).max(32)).max(20).default([]),
  baseUpdatedAt: z.number().int().nonnegative().nullable().optional(),
});

noteRoutes.get('/:id/draft', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  res.json(noteService.draft(req.user!.id, id));
});

noteRoutes.put('/:id/draft', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  const input = NoteDraftInput.parse(req.body ?? {});
  res.json(noteService.saveDraft(req.user!.id, id, input));
});

noteRoutes.delete('/:id/draft', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  noteService.removeDraft(req.user!.id, id);
  res.status(204).end();
});

noteRoutes.get('/:id/revisions', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  res.json({ items: noteService.revisions(req.user!.id, id) });
});

noteRoutes.delete('/:id/revisions', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  res.json({ removed: noteService.clearRevisions(req.user!.id, id) });
});

/* ------------------------------- 回收站 ------------------------------- */

noteRoutes.get('/trash', (req, res) => {
  const query = TrashQuery.parse(req.query);
  res.json(noteService.trash(req.user!.id, query));
});

noteRoutes.post('/trash/restore', (req, res) => {
  const { id } = z.object({ id: noteId }).parse(req.body ?? {});
  res.json({ restored: noteService.restore(req.user!.id, id) });
});

const TrashIds = withBulkLimit(z.array(noteId).min(1));

noteRoutes.post('/trash/restore-batch', (req, res) => {
  const { ids } = z.object({ ids: TrashIds }).parse(req.body ?? {});
  res.json(noteService.restoreMany(req.user!.id, ids));
});

noteRoutes.post('/trash/purge', (req, res) => {
  const { ids } = z.object({ ids: TrashIds }).parse(req.body ?? {});
  res.json(noteService.purgeMany(req.user!.id, ids));
});

noteRoutes.delete('/trash/:id', (req, res) => {
  const { id } = z.object({ id: noteId }).parse(req.params);
  noteService.purge(req.user!.id, id);
  res.status(204).end();
});

noteRoutes.delete('/trash', (req, res) => {
  res.json(noteService.emptyTrash(req.user!.id));
});

/* ----------------------------- 批量操作 ----------------------------- */

const BatchIds = withBulkLimit(z.array(noteId).min(1));

noteRoutes.post('/batch/delete', (req, res) => {
  const { ids } = z.object({ ids: BatchIds }).parse(req.body ?? {});
  res.json(noteService.removeMany(req.user!.id, ids));
});

noteRoutes.post('/batch/move', (req, res) => {
  const { ids, notebookId } = z
    .object({ ids: BatchIds, notebookId: noteId.nullish() })
    .parse(req.body ?? {});
  res.json(noteService.moveMany(req.user!.id, ids, notebookId ?? null));
});

noteRoutes.post('/', (req, res) => {
  const input = NoteCreateInput.parse(req.body ?? {});
  const note = noteService.create(req.user!.id, input);
  res.status(201).json(note);
});

noteRoutes.get('/:id', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  res.json(noteService.get(req.user!.id, id));
});

noteRoutes.patch('/:id/position', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  const input = NotePositionInput.parse(req.body ?? {});
  res.json(
    noteService.position(req.user!.id, id, {
      notebookId: input.notebookId,
      parentNoteId: input.parentNoteId,
      beforeId: input.beforeId,
      afterId: input.afterId,
    }),
  );
});

noteRoutes.patch('/:id', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  const input = NoteUpdateInput.parse(req.body ?? {});
  res.json(noteService.update(req.user!.id, id, input));
});

noteRoutes.delete('/:id', (req, res) => {
  const { id } = NoteIdParams.parse(req.params);
  noteService.remove(req.user!.id, id);
  res.status(204).end();
});
