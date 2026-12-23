import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { sendProblem } from '../../middleware/error.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { redactUrl } from '../../utils/redact.js';
import { isSuperadmin } from '../user/roles.js';
import { startTask } from '../tasks/service.js';
import { baseName } from './paths.js';
import { zipPaths, unzipFile } from './archive.js';
import { fileExtrasService } from './extras.js';
import { mediaImportService } from './media-import.js';
import { offlineDownload } from './offline.js';
import { filesService, resolveDownload } from './service.js';
import { querySearchSnapshot, startSearchScan } from './search-snapshot.js';
import { sendFileResponse } from './serve.js';
import { imageThumbnail } from './thumbnails.js';

export const fileRoutes = Router();
fileRoutes.use(requireAuth);

const pathQuery = z.object({
  path: z.string().max(1024).default('/'),
});

const treeQuery = pathQuery.extend({
  includeFiles: z.coerce.number().int().min(0).max(1).default(0),
  limit: z.coerce.number().int().min(1).max(500).optional(),
  cursor: z.string().max(4096).optional(),
});

const listQuery = z.object({
  path: z.string().max(1024).default('/'),
  page: z.coerce.number().int().min(1).default(1),
  pageSize: z.coerce.number().int().min(1).max(200).default(100),
  limit: z.coerce.number().int().min(1).max(200).optional(),
  cursor: z.string().max(4096).optional(),
  sort: z.enum(['name', 'size', 'mtime', 'ctime']).default('name'),
  dir: z.enum(['asc', 'desc']).default('asc'),
  q: z.string().trim().max(200).default(''),
  showHidden: z.coerce.number().int().min(0).max(1).default(0),
});

const nameSchema = z.string().trim().min(1).max(255);
const TEXT_INPUT_MAX = 100 * 1024 * 1024;

const createSchema = z.object({
  path: z.string().max(1024).default('/'),
  name: nameSchema,
  content: z.string().max(TEXT_INPUT_MAX).optional(),
});

const renameSchema = z.object({
  path: z.string().min(1).max(1024),
  name: nameSchema,
});

const conflictSchema = z.enum(['error', 'overwrite', 'rename']).default('error');

const batchSchema = z.object({
  paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)),
  to: z.string().max(1024).default('/'),
  conflict: conflictSchema,
});

const textReadSchema = z.object({ path: z.string().min(1).max(1024) });

const textWriteSchema = z.object({
  path: z.string().min(1).max(1024),
  content: z.string().max(TEXT_INPUT_MAX),
});

const trashRestoreSchema = z.object({
  id: z.string().length(26),
  conflict: z.enum(['error', 'rename', 'overwrite']).default('error'),
});

const trashIdParams = z.object({ id: z.string().length(26) });

/* ------------------------------- 列表 / 树 ------------------------------- */

fileRoutes.get('/list', async (req, res) => {
  const query = listQuery.parse(req.query);
  res.json(
    await filesService.list(req.user!.id, query.path, {
      page: query.page,
      pageSize: query.limit ?? query.pageSize,
      sort: query.sort,
      dir: query.dir,
      q: query.q,
      showHidden: query.showHidden === 1,
      cursor: query.cursor,
    }),
  );
});

fileRoutes.post('/exists', async (req, res) => {
  const input = z
    .object({
      path: z.string().max(1024).default('/'),
      names: withBulkLimit(z.array(z.string().min(1).max(255)).min(1)),
    })
    .parse(req.body ?? {});
  res.json({ existing: await filesService.existingNames(req.user!.id, input.path, input.names) });
});

fileRoutes.get('/tree', async (req, res) => {
  const { path, includeFiles, limit, cursor } = treeQuery.parse(req.query);
  res.json(await filesService.tree(req.user!.id, path, includeFiles === 1, { limit, cursor }));
});

fileRoutes.get('/complete', async (req, res) => {
  const { path } = pathQuery.parse(req.query);
  res.json({ items: await filesService.complete(req.user!.id, path) });
});

fileRoutes.get('/stat', async (req, res) => {
  const { path } = z.object({ path: z.string().min(1).max(1024) }).parse(req.query);
  res.json(await filesService.statEntry(req.user!.id, path));
});

fileRoutes.post('/search/scan', async (req, res) => {
  const input = z
    .object({
      path: z.string().max(1024).default('/'),
      deep: z.boolean().default(true),
      force: z.boolean().default(false),
    })
    .parse(req.body ?? {});

  const result = await startSearchScan(req.user!.id, input.path, input.deep, input.force);
  res.status(result.task ? 202 : 200).json(result);
});

fileRoutes.get('/search/page', async (req, res) => {
  const query = z
    .object({
      snapshotId: z.string().min(1).max(64),
      q: z.string().trim().min(1).max(200),
      offset: z.coerce.number().int().min(0).default(0),
      limit: z.coerce.number().int().min(1).max(500).default(100),
      sort: z.enum(['name', 'size', 'mtime', 'ctime']).default('name'),
      dir: z.enum(['asc', 'desc']).default('asc'),
      showHidden: z.coerce.number().int().min(0).max(1).default(0),
    })
    .parse(req.query);

  res.json(
    await querySearchSnapshot(req.user!.id, query.snapshotId, {
      q: query.q,
      offset: query.offset,
      limit: query.limit,
      sort: query.sort,
      dir: query.dir,
      showHidden: query.showHidden === 1,
    }),
  );
});

/* ------------------------------- 文本编辑 ------------------------------- */

fileRoutes.get('/text', async (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  res.json(await filesService.readText(req.user!.id, path));
});

fileRoutes.put('/text', async (req, res) => {
  const input = textWriteSchema.parse(req.body ?? {});
  res.json(await filesService.writeText(req.user!.id, input.path, input.content));
});

/* ------------------------------- 新建 ------------------------------- */

fileRoutes.post('/dir', async (req, res) => {
  const input = createSchema.parse(req.body ?? {});
  res.status(201).json(await filesService.createDir(req.user!.id, input.path, input.name));
});

fileRoutes.post('/file', async (req, res) => {
  const input = createSchema.parse(req.body ?? {});
  res
    .status(201)
    .json(await filesService.createFile(req.user!.id, input.path, input.name, input.content ?? ''));
});

/* ------------------------------- 改名 / 移动 / 复制 ------------------------------- */

fileRoutes.patch('/rename', async (req, res) => {
  const input = renameSchema.parse(req.body ?? {});
  res.json(await filesService.rename(req.user!.id, input.path, input.name));
});

fileRoutes.post('/move', (req, res) => {
  const input = batchSchema.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'move', title: `移动 ${input.paths.length} 个项目` },
    async (context) => ({
      moved: await filesService.move(req.user!.id, input.paths, input.to, input.conflict, context),
    }),
  );
  res.status(202).json({ task });
});

fileRoutes.post('/copy', (req, res) => {
  const input = batchSchema.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'copy', title: `复制 ${input.paths.length} 个项目` },
    async (context) => ({
      copied: await filesService.copy(req.user!.id, input.paths, input.to, input.conflict, context),
    }),
  );
  res.status(202).json({ task });
});

/* ---------------------------- 文件夹大小 / 权限 ---------------------------- */

const activeSizeRequests = new Map<string, number>();
const MAX_SIZE_REQUESTS_PER_USER = 2;

fileRoutes.get('/size', async (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  const userId = req.user!.id;
  const current = activeSizeRequests.get(userId) ?? 0;
  if (current >= MAX_SIZE_REQUESTS_PER_USER) {
    throw AppError.badRequest('正在统计的目录过多，请等待当前统计完成');
  }
  activeSizeRequests.set(userId, current + 1);

  const controller = new AbortController();
  const onClose = (): void => {
    if (!res.writableEnded) controller.abort();
  };
  res.on('close', onClose);

  try {
    const result = await filesService.directorySize(userId, path, controller.signal);
    if (!res.writableEnded) res.json(result);
  } catch (err) {
    if (controller.signal.aborted) return;
    throw err;
  } finally {
    res.off('close', onClose);
    const left = (activeSizeRequests.get(userId) ?? 1) - 1;
    if (left <= 0) activeSizeRequests.delete(userId);
    else activeSizeRequests.set(userId, left);
  }
});

fileRoutes.post('/size', (req, res) => {
  const { path } = textReadSchema.parse(req.body ?? {});
  const name = path.split('/').filter(Boolean).pop() ?? '根目录';
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'size', title: `计算 ${name} 大小`, ephemeral: true },
    (context) => filesService.directorySize(req.user!.id, path, context.signal, context),
  );
  res.status(202).json({ task });
});

const modeInput = z.object({
  paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)),
  mode: z.string().regex(/^[0-7]{3}$/, '权限必须是三位八进制数字'),
  recursive: z.boolean().default(false),
});

fileRoutes.post('/mode', (req, res) => {
  if (!isSuperadmin(req.user!)) throw AppError.forbidden('只有超级管理员可以修改权限');
  const input = modeInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'mode', title: `设置权限（${input.paths.length} 个项目）` },
    (context) =>
      filesService.setMode(req.user!.id, input.paths, input.mode, input.recursive, context),
  );
  res.status(202).json({ task });
});

const ownerInput = z.object({
  paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)),
  uid: z.number().int().min(0).max(4_294_967_295),
  gid: z.number().int().min(0).max(4_294_967_295),
  recursive: z.boolean().default(false),
});

fileRoutes.post('/chown', (req, res) => {
  if (!isSuperadmin(req.user!)) throw AppError.forbidden('只有超级管理员可以修改所属用户');
  const input = ownerInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'chown', title: `设置所属用户（${input.paths.length} 个项目）` },
    (context) =>
      filesService.setOwner(
        req.user!.id,
        input.paths,
        input.uid,
        input.gid,
        input.recursive,
        context,
      ),
  );
  res.status(202).json({ task });
});

/* ------------------------------- 回收站 ------------------------------- */

fileRoutes.post('/trash', (req, res) => {
  const input = z
    .object({ paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)) })
    .parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'trash', title: `移入回收站 ${input.paths.length} 个项目` },
    (context) => filesService.trash(req.user!.id, input.paths, context),
  );
  res.status(202).json({ task });
});

/** 直接从磁盘删除，不经过回收站 */
fileRoutes.delete('/', (req, res) => {
  const input = z
    .object({ paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)) })
    .parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'delete', title: `删除 ${input.paths.length} 个项目` },
    (context) => filesService.remove(req.user!.id, input.paths, context),
  );
  res.status(202).json({ task });
});

fileRoutes.get('/trash/count', (req, res) => {
  res.json(filesService.countTrash(req.user!.id));
});

fileRoutes.get('/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(50),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    filesService.listTrash(req.user!.id, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

fileRoutes.post('/trash/restore', async (req, res) => {
  const input = trashRestoreSchema.parse(req.body ?? {});
  res.json({ path: await filesService.restore(req.user!.id, input.id, input.conflict) });
});

/** 批量恢复（任务） */
fileRoutes.post('/trash/restore-batch', (req, res) => {
  const input = z
    .object({
      ids: withBulkLimit(z.array(z.string().length(26)).min(1)),
      conflict: z.enum(['error', 'rename', 'overwrite']).default('rename'),
    })
    .parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'trash-restore', title: `恢复 ${input.ids.length} 个项目` },
    (context) => filesService.restoreMany(req.user!.id, input.ids, input.conflict, context),
  );
  res.status(202).json({ task });
});

/** 批量彻底删除（任务） */
fileRoutes.post('/trash/purge', (req, res) => {
  const input = z
    .object({ ids: withBulkLimit(z.array(z.string().length(26)).min(1)) })
    .parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'trash-purge', title: `彻底删除 ${input.ids.length} 个项目` },
    (context) => filesService.purgeMany(req.user!.id, input.ids, context),
  );
  res.status(202).json({ task });
});

fileRoutes.delete('/trash/:id', async (req, res) => {
  const { id } = trashIdParams.parse(req.params);
  await filesService.purge(req.user!.id, id);
  res.status(204).end();
});

fileRoutes.delete('/trash', (req, res) => {
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'trash-empty', title: '清空回收站' },
    async (context) => {
      await filesService.emptyTrash(req.user!.id, context);
      return { ok: true };
    },
  );
  res.status(202).json({ task });
});

/* --------------------------- 压缩 / 下载 --------------------------- */

const ZipInput = z.object({
  paths: withBulkLimit(z.array(z.string().min(1).max(1024)).min(1)),
  dest: z.string().max(1024).default('/'),
  name: z.string().trim().min(1).max(200),
});

fileRoutes.post('/zip', (req, res) => {
  const input = ZipInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'zip', title: `压缩 ${input.paths.length} 个项目` },
    (context) => zipPaths(req.user!.id, input.paths, input.dest, input.name, context),
  );
  res.status(202).json({ task });
});

const UnzipInput = z.object({
  path: z.string().min(1).max(1024),
  dest: z.string().max(1024).optional(),
});

fileRoutes.post('/unzip', (req, res) => {
  const input = UnzipInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'unzip', title: '解压文件' },
    (context) => unzipFile(req.user!.id, input.path, input.dest, context),
  );
  res.status(202).json({ task });
});

const OfflineInput = z.object({
  url: z.string().trim().min(1).max(2048),
  path: z.string().max(1024).default('/'),
  name: z.string().trim().max(200).optional(),
});

fileRoutes.post('/offline', (req, res) => {
  const input = OfflineInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'files', type: 'offline', title: '离线下载' },
    (context) => offlineDownload(req.user!.id, input.url, input.path, input.name, context),
  );
  res.status(202).json({ task });
});

/* ------------------------------- 收藏 / 历史 ------------------------------- */

const extraIdsSchema = z.object({
  ids: withBulkLimit(z.array(z.string().min(1).max(100)).min(1)),
});

fileRoutes.get('/favorites', (req, res) => {
  res.json({ items: fileExtrasService.favorites(req.user!.id) });
});

fileRoutes.post('/favorites', async (req, res) => {
  const { path } = z.object({ path: z.string().min(1).max(1024) }).parse(req.body ?? {});
  res.json(await fileExtrasService.toggleFavorite(req.user!.id, path));
});

fileRoutes.post('/favorites/batch/delete', (req, res) => {
  const { ids } = extraIdsSchema.parse(req.body ?? {});
  res.json({ removed: fileExtrasService.removeFavorites(req.user!.id, ids) });
});

fileRoutes.delete('/favorites', (req, res) => {
  res.json({ removed: fileExtrasService.clearFavorites(req.user!.id) });
});

fileRoutes.get('/history', (req, res) => {
  res.json({ items: fileExtrasService.history(req.user!.id) });
});

fileRoutes.post('/history', async (req, res) => {
  const { path } = z.object({ path: z.string().min(1).max(1024) }).parse(req.body ?? {});
  await fileExtrasService.recordHistory(req.user!.id, path);
  res.json({ ok: true });
});

fileRoutes.post('/history/batch/delete', (req, res) => {
  const { ids } = extraIdsSchema.parse(req.body ?? {});
  res.json({ removed: fileExtrasService.removeHistory(req.user!.id, ids) });
});

fileRoutes.delete('/history', (req, res) => {
  fileExtrasService.clearHistory(req.user!.id);
  res.status(204).end();
});

/* ------------------------------ 草稿 / 历史版本 ------------------------------ */

fileRoutes.get('/draft', (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  res.json(fileExtrasService.draft(req.user!.id, path));
});

fileRoutes.put('/draft', async (req, res) => {
  const input = z
    .object({ path: z.string().min(1).max(1024), content: z.string().max(TEXT_INPUT_MAX) })
    .parse(req.body ?? {});
  res.json(await fileExtrasService.saveDraft(req.user!.id, input.path, input.content));
});

fileRoutes.delete('/draft', (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  fileExtrasService.removeDraft(req.user!.id, path);
  res.status(204).end();
});

fileRoutes.get('/revisions', (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  res.json({ items: fileExtrasService.revisions(req.user!.id, path) });
});

fileRoutes.delete('/revisions', (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  const removed = filesService.clearRevisions(req.user!.id, path);
  res.json({ removed });
});

fileRoutes.post('/revisions/cleanup', async (req, res) => {
  res.json(await filesService.cleanupOrphanRevisions(req.user!.id));
});

fileRoutes.get('/revisions/:id', (req, res) => {
  const id = z.string().refine(isUlid, '版本 ID 不正确').parse(req.params.id);
  res.json(fileExtrasService.revision(req.user!.id, id));
});

/* ------------------------------- 媒体扫描 ------------------------------- */

const MediaImportInput = z.object({
  path: z.string().min(1).max(1024),
  kind: z.enum(['music', 'wallpaper']),
  recursive: z.boolean().default(true),
  visibility: z.enum(['private', 'public']).default('private'),
  wallpaperType: z.enum(['auto', 'desktop', 'mobile']).default('auto'),
  playlistId: z.string().refine(isUlid, '歌单 ID 不正确').optional(),
  keepOriginal: z.boolean().default(true),
});

fileRoutes.post('/import-media', async (req, res) => {
  const input = MediaImportInput.parse(req.body ?? {});
  await mediaImportService.validateTarget(req.user!.id, input.path);

  const targetName = baseName(input.path) || '根目录';
  const kindLabel = input.kind === 'music' ? '音乐' : '图片';
  const task = startTask(
    req.user!.id,
    {
      app: 'files',
      type: 'media-import',
      title: `扫描${kindLabel}：${targetName}`,
    },
    (context) => mediaImportService.run(req.user!.id, input, context),
  );
  res.status(202).json({ task });
});

/* ------------------------------- 下载 / 预览 ------------------------------- */

fileRoutes.get('/thumb', async (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  const file = await imageThumbnail(req.user!.id, path);
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('image/webp');
  res.sendFile(file.path, { dotfiles: 'allow' });
});

fileRoutes.get('/download', async (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  const { abs, name } = await resolveDownload(req.user!.id, path);

  res.download(abs, name, { dotfiles: 'allow' }, (error) => {
    if (!error) return;
    if (res.headersSent) {
      logger.error({ err: error, path: abs, requestId: req.requestId }, '下载响应中断');
      res.destroy();
      return;
    }
    const code = (error as NodeJS.ErrnoException).code;
    if (code === 'ENOENT' || code === 'ENOTDIR') {
      sendProblem(res, {
        title: '文件不存在',
        status: 404,
        detail: '文件不存在或已被删除',
        code: 'FILE_NOT_FOUND',
        instance: redactUrl(req.originalUrl),
        requestId: req.requestId,
      });
      return;
    }
    logger.error({ err: error, path: abs, requestId: req.requestId }, '下载失败');
    sendProblem(res, {
      title: '下载失败',
      status: 500,
      code: 'DOWNLOAD_FAILED',
      instance: redactUrl(req.originalUrl),
      requestId: req.requestId,
    });
  });
});

fileRoutes.get('/raw', async (req, res) => {
  const { path } = textReadSchema.parse(req.query);
  const { abs, name } = await resolveDownload(req.user!.id, path);

  sendFileResponse(res, abs, name, { inline: req.query.download !== '1' });
});
