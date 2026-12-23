import { Router } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { rateLimitHandler } from '../../middleware/rateLimit.js';
import { publishToUser } from '../../realtime/hub.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { readMultipartSingleFile } from '../../utils/multipart.js';
import { imageService } from './service.js';

export const imageRoutes = Router();
imageRoutes.use(requireAuth);

/** 图床变更：一次操作/批量操作只通知一次 */
function notifyImageLibrary(userId: string): void {
  publishToUser(userId, 'images', { type: 'library' });
}

const idString = z.string().refine(isUlid, 'ID 格式不正确');

imageRoutes.get('/', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(60),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    imageService.list(req.user!.id, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

imageRoutes.get('/counts', (req, res) => {
  res.json(imageService.counts(req.user!.id));
});

imageRoutes.get('/thumb/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  const file = await imageService.thumbnail(req.user!.id, id);
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('webp');
  res.sendFile(file, { dotfiles: 'allow' });
});

/** 本人原图（含回收站），供预览统一获取原图；公开外链仍走 /i/:id */
imageRoutes.get('/file/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const file = imageService.file(req.user!.id, id);
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(file.mime);
  res.sendFile(file.path, { dotfiles: 'allow' });
});

const ImageIdsInput = z.object({ ids: withBulkLimit(z.array(idString).min(1)) });

imageRoutes.get('/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(60),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    imageService.trashList(req.user!.id, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

imageRoutes.post('/trash/restore', (req, res) => {
  const input = ImageIdsInput.parse(req.body ?? {});
  const result = imageService.restore(req.user!.id, input.ids);
  notifyImageLibrary(req.user!.id);
  res.json(result);
});

imageRoutes.post('/trash/purge', async (req, res) => {
  const input = ImageIdsInput.parse(req.body ?? {});
  const result = await imageService.purge(req.user!.id, input.ids);
  notifyImageLibrary(req.user!.id);
  res.json(result);
});

imageRoutes.delete('/trash', async (req, res) => {
  const result = await imageService.emptyTrash(req.user!.id);
  notifyImageLibrary(req.user!.id);
  res.json(result);
});

imageRoutes.post('/batch/delete', async (req, res) => {
  const input = ImageIdsInput.parse(req.body ?? {});
  const result = await imageService.removeMany(req.user!.id, input.ids);
  notifyImageLibrary(req.user!.id);
  res.json(result);
});

imageRoutes.delete('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  await imageService.remove(req.user!.id, id);
  notifyImageLibrary(req.user!.id);
  res.status(204).end();
});

imageRoutes.post('/upload', async (req, res, next) => {
  try {
    const form = await readMultipartSingleFile(req, res, {
      fileSize: getConfig().uploads.imageHost,
      maxFields: 5,
      sizeMessage: '图片大小超过系统限制',
    });
    // 客户端取消上传时跳过落库
    if (form.aborted) return;
    if (!form.file) throw AppError.badRequest('请选择图片');
    const title = form.fields.title || form.file.filename;
    const item = await imageService.save(req.user!.id, form.file.buffer, form.file.mime, title);
    notifyImageLibrary(req.user!.id);
    res.status(201).json(item);
  } catch (error) {
    next(error);
  }
});

/** 公开图床访问，不走登录 */
export const publicImageRoutes = Router();

/** /i 独立限流：互联网图片直链可能被高频抓取，不能只依赖已登录 API 的限流 */
const publicImageLimiter = rateLimit({
  windowMs: 60_000,
  limit: () => Math.max(120, getConfig().rateLimits.apiPerMinute),
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => ipKeyGenerator(req.ip ?? ''),
  handler: rateLimitHandler('图片请求过于频繁，请稍后再试'),
});
publicImageRoutes.use(publicImageLimiter);
// 公开图床就是拿来外链的：helmet 默认的 CORP: same-origin 会让别的站点引用时
// 报 net::ERR_BLOCKED_BY_RESPONSE.NotSameOrigin，这里显式放开
publicImageRoutes.use((_req, res, next) => {
  res.setHeader('Cross-Origin-Resource-Policy', 'cross-origin');
  next();
});

publicImageRoutes.get('/:id/thumb', async (req, res) => {
  const file = await imageService.publicThumbnail(req.params.id);
  res.setHeader('Cache-Control', 'public, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('image/webp');
  res.sendFile(file, { dotfiles: 'allow' });
});

publicImageRoutes.get('/:id', (req, res) => {
  const file = imageService.publicFile(req.params.id);
  if (!file) throw AppError.notFound('图片不存在');

  res.setHeader('Cache-Control', 'public, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'");
  res.type(file.mime);
  res.sendFile(file.path, { dotfiles: 'allow' });
});
