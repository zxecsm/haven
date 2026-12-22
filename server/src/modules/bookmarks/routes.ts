import { access } from 'node:fs/promises';

import { Router, text as expressText } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { bookmarkRepo } from '../../db/repos/bookmark.repo.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { bookmarkIconPath, bookmarkService, exportBookmarks } from './service.js';
import { libraryService } from '../library/service.js';

export const bookmarkRoutes = Router();
bookmarkRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');

const urlString = z.string().trim().min(1, '请输入网址').max(2048, '网址过长');
const iconString = z.string().max(120).optional();
const tagsArray = z.array(z.string().trim().min(1).max(32)).max(20).optional();

const CreateBookmarkInput = z.object({
  url: urlString,
  title: z.string().max(200).optional(),
  groupId: idString.nullish(),
  icon: iconString,
  description: z.string().max(2000).optional(),
  tags: tagsArray,
});

const UpdateBookmarkInput = z
  .object({
    url: urlString.optional(),
    title: z.string().max(200).optional(),
    groupId: idString.nullish(),
    icon: iconString,
    description: z.string().max(2000).optional(),
    tags: tagsArray,
    baseUpdatedAt: z.number().int().nonnegative().optional(),
  })
  .refine((value) => Object.keys(value).some((key) => key !== 'baseUpdatedAt'), '至少提供一个字段');

const MoveInput = z.object({
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
  groupId: idString.nullish(),
});

const ReorderInput = z.object({
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
  groupId: idString.nullish(),
});

const GroupReorderInput = z.object({
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
  parentId: idString.nullish(),
});

const IconUploadInput = z.object({
  data: z.string().min(1).max(800_000),
  mime: z.string().trim().min(1).max(100),
});

const TrashInput = z.object({
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
});

const PageQuery = z.object({
  page: z.coerce.number().int().min(1).default(1),
  pageSize: z.coerce.number().int().min(1).max(200).default(60),
  limit: z.coerce.number().int().min(1).max(200).optional(),
  cursor: z.string().max(4096).optional(),
  q: z.string().trim().max(100).optional(),
});

const ListQuery = PageQuery.extend({
  scope: z.enum(['all', 'ungrouped', 'group']).default('all'),
  groupId: idString.nullish(),
});

const PositionInput = z
  .object({
    groupId: idString.nullish(),
    beforeId: idString.nullish(),
    afterId: idString.nullish(),
  })
  .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点');

const IconParams = z.object({
  file: z.string().regex(/^[a-f0-9]{64}$/, '图标名称不合法'),
});

/* ------------------------------ 元信息抓取限流 ------------------------------ */

const metadataLimiter = rateLimit({
  windowMs: 60 * 1000,
  limit: () => getConfig().rateLimits.bookmarkMetadataPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => req.user?.id ?? ipKeyGenerator(req.ip ?? ''),
  handler: (req, res) => {
    res.status(429).json({
      type: 'about:blank',
      title: '请求过于频繁',
      status: 429,
      detail: `获取网站信息每分钟最多 ${getConfig().rateLimits.bookmarkMetadataPerMinute} 次`,
      code: 'RATE_LIMITED',
      requestId: req.requestId,
    });
  },
});

const iconLimiter = rateLimit({
  windowMs: 60 * 1000,
  limit: () => getConfig().rateLimits.bookmarkIconPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => req.user?.id ?? ipKeyGenerator(req.ip ?? ''),
  // 已有图标的懒加载请求直接返回，不占用抓取额度，避免列表一次加载大量图标被误伤
  skip: (req) => {
    if (req.method !== 'GET') return false;
    const id = typeof req.params.id === 'string' ? req.params.id : '';
    const row = req.user && id ? bookmarkRepo.findOwned(req.user.id, id) : null;
    return Boolean(row?.icon);
  },
  handler: (req, res) => {
    res.status(429).json({
      type: 'about:blank',
      title: '请求过于频繁',
      status: 429,
      detail: `操作书签图标每分钟最多 ${getConfig().rateLimits.bookmarkIconPerMinute} 次`,
      code: 'RATE_LIMITED',
      requestId: req.requestId,
    });
  },
});

/* ---------------------------------- 查询 ---------------------------------- */

bookmarkRoutes.get('/tree', (req, res) => {
  res.json(bookmarkService.tree(req.user!.id));
});

bookmarkRoutes.get('/list', (req, res) => {
  const query = ListQuery.parse(req.query);
  res.json(
    bookmarkService.list(req.user!.id, {
      scope: query.scope,
      groupId: query.groupId ?? null,
      q: query.q,
      page: query.page,
      pageSize: query.limit ?? query.pageSize,
      cursor: query.cursor,
    }),
  );
});

bookmarkRoutes.get('/search', (req, res) => {
  const query = z
    .object({
      q: z.string().trim().min(1).max(100),
      limit: z.coerce.number().int().min(1).max(200).default(50),
    })
    .parse(req.query);
  res.json(bookmarkService.search(req.user!.id, query.q, query.limit));
});

/* --------------------------------- 导出 ---------------------------------- */

bookmarkRoutes.get('/export', async (req, res) => {
  const html = await exportBookmarks(req.user!.id);
  res.setHeader('Content-Type', 'text/html; charset=utf-8');
  res.setHeader('Content-Disposition', 'attachment; filename="bookmarks.html"');
  res.send(html);
});

/* ---------------------------------- 抓取 ---------------------------------- */

bookmarkRoutes.post('/fetch', metadataLimiter, async (req, res) => {
  const input = z.object({ url: urlString }).parse(req.body ?? {});
  res.json(await bookmarkService.metadata(req.user!.id, input.url));
});

/* --------------------------------- 图标 ---------------------------------- */

bookmarkRoutes.get('/icons/:file', async (req, res) => {
  const { file } = IconParams.parse(req.params);
  const userId = req.user!.id;
  if (
    !bookmarkRepo.existsIconForUser(userId, file) &&
    !libraryService.hasBookmarkIconPreview(userId, file)
  ) {
    throw AppError.notFound('图标不存在');
  }
  const path = bookmarkIconPath(file);

  try {
    await access(path);
  } catch {
    throw AppError.notFound('图标不存在');
  }

  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  // SVG 图标即使被直接打开也不能执行脚本
  res.setHeader('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'");
  res.type(libraryService.blobMime(file) || 'image/png');
  res.sendFile(path, { dotfiles: 'allow' });
});

bookmarkRoutes.post('/icon', iconLimiter, async (req, res) => {
  const input = IconUploadInput.parse(req.body ?? {});
  let buffer: Buffer;
  try {
    buffer = Buffer.from(input.data, 'base64');
  } catch {
    throw AppError.badRequest('图标数据不正确');
  }
  if (buffer.length === 0) throw AppError.badRequest('图标数据为空');
  if (buffer.length > 512 * 1024) throw AppError.badRequest('图标不能超过 512KB');

  const file = await bookmarkService.uploadIcon(req.user!.id, buffer, input.mime);
  res.status(201).json({ file });
});

/* -------------------------------- 导入 / 回收站 -------------------------------- */

bookmarkRoutes.post(
  '/import',
  expressText({ type: 'text/html', limit: '20mb' }),
  async (req, res) => {
    const html = typeof req.body === 'string' ? req.body : '';
    if (!html.trim()) throw AppError.badRequest('导入内容为空');
    res.json(await bookmarkService.importBookmarks(req.user!.id, html));
  },
);

bookmarkRoutes.post('/trash', (req, res) => {
  const input = TrashInput.parse(req.body ?? {});
  res.json({ trashed: bookmarkService.trash(req.user!.id, input.ids) });
});

bookmarkRoutes.get('/trash', (req, res) => {
  const query = PageQuery.parse(req.query);
  res.json(
    bookmarkService.trashPage(req.user!.id, {
      q: query.q,
      page: query.page,
      pageSize: query.limit ?? query.pageSize,
      cursor: query.cursor,
    }),
  );
});

bookmarkRoutes.get('/trash/count', (req, res) => {
  res.json({ count: bookmarkService.trashCount(req.user!.id) });
});

bookmarkRoutes.post('/trash/restore', (req, res) => {
  const input = TrashInput.parse(req.body ?? {});
  res.json({ restored: bookmarkService.restore(req.user!.id, input.ids) });
});

bookmarkRoutes.post('/trash/purge', async (req, res) => {
  const input = TrashInput.parse(req.body ?? {});
  res.json({ purged: await bookmarkService.purge(req.user!.id, input.ids) });
});

bookmarkRoutes.delete('/trash', async (req, res) => {
  res.json({ purged: await bookmarkService.emptyTrash(req.user!.id) });
});

bookmarkRoutes.delete('/trash/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  res.json({ purged: await bookmarkService.purge(req.user!.id, [id]) });
});

/* ---------------------------------- CRUD ---------------------------------- */

bookmarkRoutes.get('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(bookmarkService.get(req.user!.id, id));
});

bookmarkRoutes.post('/', async (req, res) => {
  const input = CreateBookmarkInput.parse(req.body ?? {});
  res.status(201).json(await bookmarkService.create(req.user!.id, input));
});

bookmarkRoutes.patch('/:id/position', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = PositionInput.parse(req.body ?? {});
  res.json(
    bookmarkService.place(req.user!.id, id, {
      groupId: input.groupId ?? null,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    }),
  );
});

bookmarkRoutes.get('/:id/icon', iconLimiter, async (req, res) => {
  const id = idString.parse(req.params.id);
  res.setHeader('Cache-Control', 'no-store');
  const icon = await bookmarkService.requestIcon(req.user!.id, id);
  if (!icon) {
    res.status(404).end();
    return;
  }
  res.redirect(302, `/api/bookmarks/icons/${icon}`);
});

bookmarkRoutes.post('/:id/icon', iconLimiter, async (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(await bookmarkService.fetchIcon(req.user!.id, id));
});

bookmarkRoutes.patch('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  const input = UpdateBookmarkInput.parse(req.body ?? {});
  res.json(await bookmarkService.update(req.user!.id, id, input, input.baseUpdatedAt));
});

bookmarkRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  bookmarkService.remove(req.user!.id, id);
  res.status(204).end();
});

bookmarkRoutes.post('/move', (req, res) => {
  const input = MoveInput.parse(req.body ?? {});
  const moved = bookmarkService.move(req.user!.id, input.ids, input.groupId ?? null);
  res.json({ moved });
});

bookmarkRoutes.post('/reorder', (req, res) => {
  const input = ReorderInput.parse(req.body ?? {});
  const moved = bookmarkService.reorder(req.user!.id, input.ids, input.groupId ?? null);
  res.json({ moved });
});

/* -------------------------------- 分组 -------------------------------- */

export const bookmarkGroupRoutes = Router();
bookmarkGroupRoutes.use(requireAuth);

const GroupCreateInput = z.object({
  name: z.string().trim().min(1, '请输入分组名称').max(64),
  parentId: idString.nullish(),
});

const GroupUpdateInput = z
  .object({
    name: z.string().trim().min(1).max(64).optional(),
    parentId: idString.nullish(),
  })
  .refine((value) => Object.keys(value).length > 0, '至少提供一个字段');

bookmarkGroupRoutes.post('/', (req, res) => {
  const input = GroupCreateInput.parse(req.body ?? {});
  res
    .status(201)
    .json(bookmarkService.createGroup(req.user!.id, input.name, input.parentId ?? null));
});

bookmarkGroupRoutes.post('/reorder', (req, res) => {
  const input = GroupReorderInput.parse(req.body ?? {});
  const moved = bookmarkService.reorderGroups(req.user!.id, input.ids, input.parentId ?? null);
  res.json({ moved });
});

const GroupBatchDeleteInput = z.object({
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
});

bookmarkGroupRoutes.post('/batch/delete', (req, res) => {
  const input = GroupBatchDeleteInput.parse(req.body ?? {});
  const removed = bookmarkService.removeGroups(req.user!.id, input.ids);
  res.json({ removed });
});

bookmarkGroupRoutes.patch('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = GroupUpdateInput.parse(req.body ?? {});
  res.json(bookmarkService.updateGroup(req.user!.id, id, input));
});

bookmarkGroupRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  bookmarkService.removeGroup(req.user!.id, id);
  res.status(204).end();
});
