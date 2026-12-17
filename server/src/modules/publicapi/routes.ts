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

function matchesToken(token: string, storedHash: string): boolean {
  if (!token || !storedHash) return false;
  const left = Buffer.from(hashToken(token));
  const right = Buffer.from(storedHash);
  return left.length === right.length && timingSafeEqual(left, right);
}

function isTest(): boolean {
  return process.env.NODE_ENV === 'test';
}

let lastPruneAt = 0;

function pruneBuckets(now: number): void {
  if (now - lastPruneAt < 60_000 && buckets.size < 5_000) return;
  lastPruneAt = now;
  for (const [key, bucket] of buckets) {
    if (bucket.resetAt <= now) buckets.delete(key);
  }
}

function rateLimit(key: string, limit: number): void {
  if (isTest()) return;
  const now = Date.now();
  pruneBuckets(now);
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
    const validToken = matchesToken(token, config.tokenHash);
    if (!config.allowAnonymous) {
      if (!token || !config.tokenHash) {
        next(new AppError('PUBLIC_API_AUTH', '需要 API Key', 401, '请提供公开接口 Key'));
        return;
      }
      if (!validToken) {
        next(new AppError('PUBLIC_API_AUTH', 'API Key 不正确', 401, '请检查公开接口 Key'));
        return;
      }
    }

    try {
      // 只有校验通过的 Key 才单独配额；伪造的任意 key 不能生成新桶，避免绕过限流和撑爆内存
      const bucketKey = validToken ? `token:${config.tokenHash}` : `ip:${req.ip ?? ''}`;
      rateLimit(bucketKey, config.rateLimitPerMinute);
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
async function sendWallpaperFile(
  id: string,
  res: Response,
  cacheControl = 'public, max-age=31536000, immutable',
): Promise<void> {
  const file = await wallpaperService.publicFile(id);
  res.setHeader('Cache-Control', cacheControl);
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(file.mime ?? 'image/jpeg');
  res.sendFile(file.path, { dotfiles: 'allow' });
}

publicApiRoutes.get('/wallpapers/random', requirePublicApi('randomWallpaper'), async (req, res) => {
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
    await sendWallpaperFile(item.id, res, 'no-store');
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

publicApiRoutes.get(
  '/wallpapers/:id/file',
  requirePublicApi('randomWallpaper'),
  async (req, res) => {
    const id = z.string().refine(isUlid, '壁纸 ID 不正确').parse(req.params.id);
    await sendWallpaperFile(id, res);
  },
);

/* ------------------------------- 网站图标 ------------------------------- */

interface IconCache {
  mime: string;
  data: Buffer;
  expiresAt: number;
}

const iconCache = new Map<string, IconCache>();
const ICON_TTL = 7 * 24 * 3600_000;
/** 失败结果也要缓存一小会儿：坏域名 / 无图标站点被反复请求时不必每次都去抓 */
const ICON_MISS_TTL = 60_000;
/** 上限兜底：接口是公开的，不限大小的话 Map 会随访问域名无限增长 */
const ICON_CACHE_MAX = 300;
const ICON_CACHE_MAX_BYTES = 32 * 1024 * 1024;
const ICON_MISS_MAX = 1000;

const iconMisses = new Map<string, number>();
let iconCacheBytes = 0;

/** 读取缓存；命中后挪到队尾，淘汰时优先丢最久没用的 */
function readIconCache(key: string): IconCache | null {
  const entry = iconCache.get(key);
  if (!entry) return null;
  iconCache.delete(key);
  if (entry.expiresAt <= Date.now()) {
    iconCacheBytes -= entry.data.length;
    return null;
  }
  iconCache.set(key, entry);
  return entry;
}

function writeIconCache(key: string, data: Buffer, mime: string): void {
  const previous = iconCache.get(key);
  if (previous) {
    iconCache.delete(key);
    iconCacheBytes -= previous.data.length;
  }
  iconCache.set(key, { data, mime, expiresAt: Date.now() + ICON_TTL });
  iconCacheBytes += data.length;

  const overLimit = () => iconCache.size > ICON_CACHE_MAX || iconCacheBytes > ICON_CACHE_MAX_BYTES;

  const now = Date.now();
  for (const [oldKey, entry] of iconCache) {
    if (!overLimit()) break;
    if (entry.expiresAt <= now) {
      iconCache.delete(oldKey);
      iconCacheBytes -= entry.data.length;
    }
  }
  // 过期项不够删就按插入顺序丢最旧的
  for (const [oldKey, entry] of iconCache) {
    if (!overLimit()) break;
    iconCache.delete(oldKey);
    iconCacheBytes -= entry.data.length;
  }
}

function isRecentMiss(key: string): boolean {
  const until = iconMisses.get(key);
  if (!until) return false;
  if (until > Date.now()) return true;
  iconMisses.delete(key);
  return false;
}

function rememberMiss(key: string): void {
  if (!iconMisses.has(key) && iconMisses.size >= ICON_MISS_MAX) {
    const oldest = iconMisses.keys().next();
    if (!oldest.done) iconMisses.delete(oldest.value);
  }
  iconMisses.set(key, Date.now() + ICON_MISS_TTL);
}

/**
 * 解析抓取目标。
 * `url` 允许直接写域名（`example.com`），但不接受相对路径：
 * `https://` + `/pub/audio.html` 会拼出 `https://pub/...`，拿 "pub" 去查 DNS
 * 只会得到 ENOTFOUND，所以这里直接按参数错误拒绝。
 */
function resolveIconUrl(rawUrl: string): URL {
  const value = rawUrl.trim();
  const hasScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(value);
  if (!hasScheme && (value.startsWith('/') || value.startsWith('.'))) {
    throw AppError.badRequest('url 需要是完整网址或域名，例如 https://example.com');
  }

  const url = parseSafeUrl(hasScheme ? value : `https://${value}`);
  if (!hasScheme && !url.hostname.includes('.')) {
    throw AppError.badRequest('url 需要是完整网址或域名，例如 https://example.com');
  }
  return url;
}

async function loadIcon(rawUrl: string): Promise<{ data: Buffer; mime: string }> {
  const url = resolveIconUrl(rawUrl);
  const key = url.hostname.toLowerCase();

  const cached = readIconCache(key);
  if (cached) return { data: cached.data, mime: cached.mime };
  if (isRecentMiss(key)) throw AppError.notFound('暂时没有找到网站图标，请稍后重试');

  try {
    const meta = await fetchSiteMetadata(url.href);
    if (!meta.icon) throw AppError.notFound('没有找到网站图标');

    const path = libraryService.isBlobHash(meta.icon) ? blobPath(meta.icon) : '';
    if (!path) throw AppError.notFound('没有找到网站图标');

    const data = await readFile(path);
    // 库里的 blob 可能来自旧数据：响应前再确认一次内容真的是图片，MIME 以内容为准
    const sniffed = sniffImageType(data);
    if (!sniffed) throw AppError.notFound('没有找到网站图标');

    writeIconCache(key, data, sniffed.mime);
    return { data, mime: sniffed.mime };
  } catch (error) {
    // 只记「地址不可用 / 没图标」这类结果；真正的意外错误照常冒到 500，别被负缓存掩盖
    if (error instanceof AppError && error.status < 500) rememberMiss(key);
    throw error;
  }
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
