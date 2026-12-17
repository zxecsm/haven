import { access } from 'node:fs/promises';

import { Router } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { searchEngineRepo } from '../../db/repos/search.repo.js';
import { AppError } from '../../utils/errors.js';
import { libraryService, blobPath } from '../library/service.js';
import {
  CurrentEngineInput,
  SearchEngineIdParams,
  SearchEngineInput,
  SearchEngineUpdateInput,
  SearchHistoryInput,
  SearchIconFetchInput,
  SearchIconUploadInput,
} from './schema.js';
import { searchService } from './service.js';

export const searchRoutes = Router();
searchRoutes.use(requireAuth);

const iconLimiter = rateLimit({
  windowMs: 60 * 1000,
  limit: () => getConfig().rateLimits.searchIconPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => req.user?.id ?? ipKeyGenerator(req.ip ?? ''),
  handler: (req, res) => {
    res.status(429).json({
      type: 'about:blank',
      title: '请求过于频繁',
      status: 429,
      detail: `操作搜索引擎图标每分钟最多 ${getConfig().rateLimits.searchIconPerMinute} 次`,
      code: 'RATE_LIMITED',
      requestId: req.requestId,
    });
  },
});

const IconParams = z.object({ file: z.string().regex(/^[a-f0-9]{64}$/, '图标名称不合法') });

/* ------------------------------ 搜索引擎 ------------------------------ */

searchRoutes.get('/engines', (req, res) => {
  res.json(searchService.engines(req.user!.id));
});

searchRoutes.post('/engines', async (req, res) => {
  const input = SearchEngineInput.parse(req.body ?? {});
  res.status(201).json(await searchService.createEngine(req.user!.id, input));
});

searchRoutes.patch('/engines/:id', async (req, res) => {
  const { id } = SearchEngineIdParams.parse(req.params);
  const input = SearchEngineUpdateInput.parse(req.body ?? {});
  res.json(await searchService.updateEngine(req.user!.id, id, input));
});

searchRoutes.delete('/engines/:id', async (req, res) => {
  const { id } = SearchEngineIdParams.parse(req.params);
  await searchService.deleteEngine(req.user!.id, id);
  res.status(204).end();
});

searchRoutes.put('/current-engine', (req, res) => {
  const input = CurrentEngineInput.parse(req.body ?? {});
  searchService.setCurrentEngine(req.user!.id, input.engineId);
  res.json({ engineId: input.engineId });
});

/* -------------------------------- 图标 -------------------------------- */

searchRoutes.post('/icons', iconLimiter, async (req, res) => {
  const input = SearchIconUploadInput.parse(req.body ?? {});
  let buffer: Buffer;
  try {
    buffer = Buffer.from(input.data, 'base64');
  } catch {
    throw AppError.badRequest('图标数据不正确');
  }
  const file = await searchService.uploadIcon(buffer, input.mime);
  res.status(201).json({ file });
});

searchRoutes.post('/icons/fetch', iconLimiter, async (req, res) => {
  const input = SearchIconFetchInput.parse(req.body ?? {});
  res.json(await searchService.fetchIcon(req.user!.id, input.url));
});

searchRoutes.get('/icons/:file', async (req, res) => {
  const { file } = IconParams.parse(req.params);
  if (!libraryService.isBlobHash(file)) throw AppError.badRequest('图标名称不合法');
  if (!searchEngineRepo.existsIconForUser(req.user!.id, file)) {
    throw AppError.notFound('图标不存在');
  }
  const path = blobPath(file);
  try {
    await access(path);
  } catch {
    throw AppError.notFound('图标不存在');
  }
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'");
  res.type(libraryService.blobMime(file) || 'image/png');
  res.sendFile(path, { dotfiles: 'allow' });
});

/* ------------------------------ 搜索历史 ------------------------------ */

searchRoutes.get('/history', (req, res) => {
  const max = Math.max(1, getConfig().limits.search.history);
  const query = z
    .object({ limit: z.coerce.number().int().min(1).max(max).default(Math.min(50, max)) })
    .parse(req.query);
  res.json({ items: searchService.history(req.user!.id, query.limit) });
});

searchRoutes.post('/history', (req, res) => {
  const input = SearchHistoryInput.parse(req.body ?? {});
  searchService.recordHistory(req.user!.id, input);
  res.status(204).end();
});

searchRoutes.delete('/history', (req, res) => {
  searchService.clearHistory(req.user!.id);
  res.status(204).end();
});

/* ---------------------------- 书签打开历史 ---------------------------- */

searchRoutes.get('/bookmark-history', (req, res) => {
  const max = Math.max(1, getConfig().limits.search.history);
  const query = z
    .object({ limit: z.coerce.number().int().min(1).max(max).default(Math.min(20, max)) })
    .parse(req.query);
  res.json({ items: searchService.bookmarkHistory(req.user!.id, query.limit) });
});

searchRoutes.post('/bookmark-history', async (req, res) => {
  const input = z.object({ bookmarkId: z.string().min(1) }).parse(req.body ?? {});
  searchService.recordBookmarkOpen(req.user!.id, input.bookmarkId);
  res.status(204).end();
});

searchRoutes.delete('/bookmark-history', (req, res) => {
  searchService.clearBookmarkHistory(req.user!.id);
  res.status(204).end();
});
