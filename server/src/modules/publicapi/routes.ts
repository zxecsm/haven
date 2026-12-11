import { createHash, timingSafeEqual } from 'node:crypto';
import { readFile } from 'node:fs/promises';

import { Router, type Request, type RequestHandler, type Response } from 'express';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { sniffImageType } from '../../utils/imageSniff.js';
import { parseSafeUrl } from '../../utils/net/ssrf.js';
import { fetchSiteMetadata } from '../bookmarks/metadata.js';
import { blobPath, libraryService } from '../library/service.js';
import { wallpaperService } from '../wallpapers/service.js';

const wallType = z.enum(['desktop', 'mobile']);

const buckets = new Map<string, { count: number; resetAt: number }>();

function takeToken(req: Request) {
  const header = req.get('authorization');
  if (header?.toLowerCase().startsWith('bearer ')) return header.slice(7).trim();
  const key = req.get('x-api-key');
  if (key) return key;
  const query = req.query.key;
  return typeof query === 'string' ? query : '';
}

function hashToken(token: string): string {
  return createHash('sha256').update(token).digest('hex');
}

function isTest(): boolean {
  return process.env.NODE_ENV === 'test';
}

function rateLimit(key: string, limit: number): void {
  if (isTest()) return;
  const now = Date.now();
  const bucket = buckets.get(key);
  if (!bucket || bucket.resetAt <= now) {
    buckets.set(key, { count: 1, resetAt: now + 60_000 });
    return;
  }
  bucket.count += 1;
  if (bucket.count > limit) {
    throw new AppError('PUBLIC_API_RATE_LIMIT', '请求过于频繁', 429, '请稍后再试');
  }
}

/**
 * 公开接口统一的响应头。
 * CORP 必须显式放开：helmet 默认给所有响应加 `Cross-Origin-Resource-Policy: same-origin`，
 * 浏览器会用它拦截跨站加载，报 `net::ERR_BLOCKED_BY_RESPONSE.NotSameOrigin`
 * （即使响应是 200，图片也拿不到）。公开接口本来就是给外部引用的，这里改成 cross-origin。
 */
function setPublicApiHeaders(res: Response): void {
  res.setHeader('Access-Control-Allow-Origin', '*');
  res.setHeader('Access-Control-Allow-Methods', 'GET, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Authorization, X-API-Key');
  res.setHeader('Cross-Origin-Resource-Policy', 'cross-origin');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.setHeader('Referrer-Policy', 'no-referrer');
}

const requirePublicApi =
  (feature: 'randomWallpaper' | 'favicon'): RequestHandler =>
  (req, res, next) => {
    const config = getConfig().publicApi;
    if (!config.enabled || !config[feature]) {
      next(AppError.notFound('接口不存在'));
      return;
    }

    const token = takeToken(req);
    if (!config.allowAnonymous) {
      if (!token || !config.tokenHash) {
        next(new AppError('PUBLIC_API_AUTH', '需要 API Key', 401, '请提供公开接口 Key'));
        return;
      }
      const left = Buffer.from(hashToken(token));
      const right = Buffer.from(config.tokenHash);
      if (left.length !== right.length || !timingSafeEqual(left, right)) {
        next(new AppError('PUBLIC_API_AUTH', 'API Key 不正确', 401, '请检查公开接口 Key'));
        return;
      }
    }

    try {
      rateLimit(token ? `token:${token}` : `ip:${req.ip ?? ''}`, config.rateLimitPerMinute);
    } catch (error) {
      next(error);
      return;
    }

    setPublicApiHeaders(res);
    next();
  };

export const publicApiRoutes = Router();

publicApiRoutes.use((req, res, next) => {
  setPublicApiHeaders(res);
  if (req.method === 'OPTIONS') {
    res.status(204).end();
    return;
  }
  next();
});

/** 把一张公开壁纸作为图片文件直接返回 */
function sendWallpaperFile(
  id: string,
  res: Response,
  cacheControl = 'public, max-age=31536000, immutable',
): void {
  const file = wallpaperService.publicFile(id);
  res.setHeader('Cache-Control', cacheControl);
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(file.mime ?? 'image/jpeg');
  res.sendFile(file.path, { dotfiles: 'allow' });
}

publicApiRoutes.get('/wallpapers/random', requirePublicApi('randomWallpaper'), (req, res) => {
  const query = z
    .object({
      type: wallType.optional(),
      format: z.enum(['image', 'json', 'redirect']).default('image'),
    })
    .parse(req.query);
  const item = wallpaperService.publicRandom(query.type);
  if (!item) throw AppError.notFound('还没有公开壁纸');

  if (query.format === 'image') {
    // 默认直接给图片文件：`<img src=".../wallpapers/random?key=...">` 拿来就能用。
    // 随机结果不能进缓存，否则每次刷新都是同一张。
    sendWallpaperFile(item.id, res, 'no-store');
    return;
  }

  if (query.format === 'redirect') {
    const key = typeof req.query.key === 'string' ? req.query.key : '';
    res.setHeader('Cache-Control', 'no-store');
    res.redirect(302, key ? `${item.url}?key=${encodeURIComponent(key)}` : item.url);
    return;
  }

  res.setHeader('Cache-Control', 'no-store');
  res.json(item);
});

publicApiRoutes.get('/wallpapers/:id/file', requirePublicApi('randomWallpaper'), (req, res) => {
  const id = z.string().refine(isUlid, '壁纸 ID 不正确').parse(req.params.id);
  sendWallpaperFile(id, res);
});

/* ------------------------------- 网站图标 ------------------------------- */

interface IconCache {
  mime: string;
  data: Buffer;
  expiresAt: number;
}

const iconCache = new Map<string, IconCache>();
const ICON_TTL = 7 * 24 * 3600_000;

async function loadIcon(rawUrl: string): Promise<{ data: Buffer; mime: string }> {
  const url = parseSafeUrl(/^https?:\/\//i.test(rawUrl) ? rawUrl : `https://${rawUrl}`);
  const key = url.hostname.toLowerCase();
  const cached = iconCache.get(key);
  if (cached && cached.expiresAt > Date.now()) {
    return { data: cached.data, mime: cached.mime };
  }

  const meta = await fetchSiteMetadata(url.href);
  if (!meta.icon) throw AppError.notFound('没有找到网站图标');

  const path = libraryService.isBlobHash(meta.icon) ? blobPath(meta.icon) : '';
  if (!path) throw AppError.notFound('没有找到网站图标');

  const data = await readFile(path);
  // 库里的 blob 可能来自旧数据：响应前再确认一次内容真的是图片，MIME 以内容为准
  const sniffed = sniffImageType(data);
  if (!sniffed) throw AppError.notFound('没有找到网站图标');

  iconCache.set(key, { data, mime: sniffed.mime, expiresAt: Date.now() + ICON_TTL });
  return { data, mime: sniffed.mime };
}

publicApiRoutes.get('/favicon', requirePublicApi('favicon'), async (req, res) => {
  const query = z
    .object({
      url: z.string().trim().min(1).max(2048),
      format: z.enum(['image', 'json']).default('image'),
    })
    .parse(req.query);

  const icon = await loadIcon(query.url);

  if (query.format === 'json') {
    res.setHeader('Cache-Control', 'public, max-age=3600');
    res.json({
      mime: icon.mime,
      dataUrl: `data:${icon.mime};base64,${icon.data.toString('base64')}`,
    });
    return;
  }

  res.setHeader('Cache-Control', 'public, max-age=604800');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'");
  res.type(icon.mime);
  res.send(icon.data);
});
