import { stat } from 'node:fs/promises';

import { Router } from 'express';
import { z } from 'zod';

import { requireAuth, requireSuperadmin } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { startTask } from '../tasks/service.js';
import { sendFileResponse } from '../files/serve.js';
import { instantService } from './instant.js';
import { emptyLibraryTrash, libraryService, sweepLibrary } from './service.js';
import { cleanupThumbnails } from './thumbnailCleanup.js';

export const libraryRoutes = Router();
libraryRoutes.use(requireAuth);

/** Zod 校验用绝对上限；实际动态上限由 service 读取配置再判断 */
const ABSOLUTE_MAX_BYTES = 100 * 1024 * 1024 * 1024;

const Hash = z.string().regex(/^[a-f0-9]{64}$/, '哈希格式不正确');
const idString = z.string().refine(isUlid, 'ID 格式不正确');

const ProbeInput = z.object({
  size: z.number().int().positive().max(ABSOLUTE_MAX_BYTES),
  quickHash: Hash,
});

const VerifyInput = z.object({
  challengeId: z.string().regex(/^[a-f0-9]{32}$/),
  responses: z
    .array(
      z.object({
        index: z.number().int().nonnegative(),
        hash: Hash,
      }),
    )
    .min(1)
    .max(16),
});

const InstantInput = z.object({
  challengeId: z.string().regex(/^[a-f0-9]{32}$/),
  fullHash: Hash,
  name: z.string().trim().min(1).max(255),
  mime: z.string().max(120).optional(),
});

libraryRoutes.post('/probe', async (req, res) => {
  const input = ProbeInput.parse(req.body ?? {});
  res.json(await libraryService.probe(req.user!.id, input.size, input.quickHash));
});

libraryRoutes.post('/challenge/verify', async (req, res) => {
  const input = VerifyInput.parse(req.body ?? {});
  const passed = await libraryService.verifyChallenge(
    req.user!.id,
    input.challengeId,
    input.responses,
  );
  res.json({ passed });
});

libraryRoutes.post('/instant', async (req, res) => {
  const input = InstantInput.parse(req.body ?? {});
  res.json(
    await libraryService.instant(
      req.user!.id,
      input.challengeId,
      input.fullHash,
      input.name,
      input.mime ?? 'application/octet-stream',
    ),
  );
});

/** 秒传到具体业务目标（聊天/音乐/壁纸/图床/头像/文件管理器/书签图标） */
libraryRoutes.post('/instant-upload', async (req, res) => {
  res.json(await instantService.create(req.user!.id, req.body ?? {}));
});

libraryRoutes.get('/', (req, res) => {
  res.json(libraryService.list(req.user!.id));
});

libraryRoutes.get('/stats', (req, res) => {
  res.json(libraryService.stats(req.user!.id));
});

/** 清理文件库：只清理失效引用、无引用 blob、孤儿文件，不动仍被引用的内容 */
libraryRoutes.post('/cleanup', requireSuperadmin, (req, res) => {
  const task = startTask(
    req.user!.id,
    { app: 'library', type: 'library-cleanup', title: '清理文件库' },
    (context) => sweepLibrary(context),
  );
  res.status(202).json({ task });
});

/** 彻底删除清理文件库时移入的临时目录 */
libraryRoutes.post('/cleanup-trash', requireSuperadmin, (req, res) => {
  const task = startTask(
    req.user!.id,
    { app: 'library', type: 'library-trash-cleanup', title: '彻底删除文件库临时目录' },
    (context) => emptyLibraryTrash(context),
  );
  res.status(202).json({ task });
});

/** 直接删除指定范围的缩略图缓存 */
const ThumbnailScopeInput = z.object({
  scope: z
    .array(z.enum(['image-host', 'chat', 'music', 'wallpapers', 'avatars', 'files']))
    .min(1)
    .max(6),
});

libraryRoutes.post('/cleanup-thumbnails', requireSuperadmin, (req, res) => {
  const input = ThumbnailScopeInput.parse(req.body ?? {});
  const task = startTask(
    req.user!.id,
    { app: 'library', type: 'thumbnail-cleanup', title: '清理缩略图' },
    (context) => cleanupThumbnails(input.scope, context),
  );
  res.status(202).json({ task });
});

/* ------------------------------- 文件访问 ------------------------------- */

libraryRoutes.get('/files/:id/download', async (req, res) => {
  const id = idString.parse(req.params.id);
  const file = libraryService.file(req.user!.id, id);
  const info = await stat(file.path).catch(() => null);
  if (!info) throw AppError.notFound('文件不存在');
  sendFileResponse(res, file.path, file.name, { inline: false, mime: file.mime });
});

libraryRoutes.get('/files/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  const file = libraryService.file(req.user!.id, id);
  const info = await stat(file.path).catch(() => null);
  if (!info) throw AppError.notFound('文件不存在');
  sendFileResponse(res, file.path, file.name, { inline: true, mime: file.mime });
});

libraryRoutes.delete('/files/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  await libraryService.remove(req.user!.id, id);
  res.status(204).end();
});
