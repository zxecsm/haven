import { access } from 'node:fs/promises';

import { bookmarkRepo } from '../../db/repos/bookmark.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { fetchBuffer } from '../../utils/net/ssrf.js';
import { blobPath, libraryService } from '../library/service.js';
import { isSuperadmin } from '../user/roles.js';
import { fetchSiteMetadata, saveIconBuffer } from './metadata.js';

const MAX_ICON_BYTES = 512 * 1024;
const CONCURRENCY = 6;
const SUCCESS_TTL_MS = 30 * 60 * 1000;
const FAILURE_TTL_MS = 60 * 60 * 1000;

interface CachedIcon {
  icon: string;
  expiresAt: number;
}

const successCache = new Map<string, CachedIcon>();
const failureCache = new Map<string, number>();
const inflight = new Map<string, Promise<string>>();
const CACHE_LIMIT = 2_000;

function trimCache<K, V>(map: Map<K, V>): void {
  while (map.size > CACHE_LIMIT) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
}

let active = 0;
const waiters: Array<() => void> = [];

function hostOf(url: string): string {
  try {
    // 保留非默认端口，否则自定义端口站点会去抓 80/443 上的 favicon
    return new URL(url).host.toLowerCase();
  } catch {
    return '';
  }
}

/** 超管抓内网和普通抓公网分开缓存，避免内网图标被其他成员复用 */
function cacheKey(host: string, allowPrivate: boolean): string {
  return allowPrivate ? `~${host}` : host;
}

function allowPrivateFor(userId: string): boolean {
  return isSuperadmin(userRepo.findById(userId));
}

function iconNotFound(): AppError {
  return AppError.notFound('没有找到可用的网站图标');
}

function iconFileExists(file: string): Promise<boolean> {
  if (!libraryService.isBlobHash(file)) return Promise.resolve(false);
  return access(blobPath(file)).then(
    () => true,
    () => false,
  );
}

async function withLimit<T>(fn: () => Promise<T>): Promise<T> {
  if (active >= CONCURRENCY) {
    await new Promise<void>((resolve) => waiters.push(resolve));
  }

  active += 1;
  try {
    return await fn();
  } finally {
    active -= 1;
    waiters.shift()?.();
  }
}

async function fetchHostIcon(host: string, allowPrivate = false): Promise<string> {
  if (!host) return '';

  // 绝大多数站点把 favicon 放在根目录，先试这个，避免每次都抓整页 HTML
  for (const protocol of ['https', 'http']) {
    try {
      const icon = await fetchBuffer(`${protocol}://${host}/favicon.ico`, {
        maxBytes: MAX_ICON_BYTES,
        timeoutMs: 4000,
        accept: 'image/*,*/*;q=0.8',
        allowPrivate,
      });
      // 只按内容判断：/favicon.ico 经常返回 HTML 错误页，交给 saveIconBuffer 拒绝
      return await saveIconBuffer(icon.buffer, icon.contentType);
    } catch {
      // 换下一个协议 / 继续解析页面
    }
  }

  for (const protocol of ['https', 'http']) {
    try {
      const meta = await fetchSiteMetadata(`${protocol}://${host}/`, {
        pageTimeoutMs: 5000,
        iconTimeoutMs: 3000,
        maxIcons: 2,
        allowPrivate,
      });
      if (meta.icon) return meta.icon;
    } catch {
      // 页面也抓不到就放弃这个协议
    }
  }

  return '';
}

function cachedHostIcon(key: string): string {
  const hit = successCache.get(key);
  if (!hit) return '';
  if (hit.expiresAt <= Date.now()) {
    successCache.delete(key);
    return '';
  }
  return hit.icon;
}

async function loadHostIcon(host: string, force: boolean, allowPrivate: boolean): Promise<string> {
  const key = cacheKey(host, allowPrivate);

  if (!force) {
    const cached = cachedHostIcon(key);
    if (cached) return cached;

    const failedAt = failureCache.get(key);
    if (failedAt && Date.now() - failedAt < FAILURE_TTL_MS) throw iconNotFound();
  }

  const pending = inflight.get(key);
  if (pending) return pending;

  const task = withLimit(() => fetchHostIcon(host, allowPrivate))
    .then((icon) => {
      if (!icon) throw iconNotFound();
      successCache.set(key, { icon, expiresAt: Date.now() + SUCCESS_TTL_MS });
      trimCache(successCache);
      failureCache.delete(key);
      return icon;
    })
    .catch((error) => {
      failureCache.set(key, Date.now());
      trimCache(failureCache);
      throw error;
    })
    .finally(() => {
      inflight.delete(key);
    });

  inflight.set(key, task);
  return task;
}

async function applyIcon(
  userId: string,
  id: string,
  icon: string,
  options: { overwrite?: boolean } = {},
): Promise<string> {
  const row = bookmarkRepo.findOwned(userId, id);
  if (!row) throw AppError.notFound('书签不存在');

  // 后台抓取期间用户可能已经手动设置了图标，不能覆盖
  if (row.icon && row.icon !== icon && !options.overwrite) return row.icon;

  bookmarkRepo.setIcon(id, icon);
  await libraryService.setRef('bookmark_icon', id, userId, icon);
  await libraryService.releaseBookmarkIconPreview(userId, icon);
  publishToUser(userId, 'bookmarks', { kind: 'bookmark-icon', id, icon });
  return icon;
}

/**
 * 按需解析书签图标。
 * 有图标直接返回；没有图标时按域名抓取，并把结果写入文件库。
 */
export async function resolveBookmarkIcon(
  userId: string,
  id: string,
  options: { force?: boolean } = {},
): Promise<string> {
  const row = bookmarkRepo.findOwned(userId, id);
  if (!row) throw AppError.notFound('书签不存在');

  const existingValid = Boolean(row.icon) && (await iconFileExists(row.icon));
  if (!options.force && existingValid) return row.icon;

  const host = hostOf(row.url);
  if (!host) throw iconNotFound();

  const icon = await loadHostIcon(host, options.force === true, allowPrivateFor(userId));
  return applyIcon(userId, id, icon, {
    overwrite: options.force === true || !existingValid,
  });
}

/**
 * 图片懒加载入口：已有图标立即返回；没有图标时先返回空并后台抓取，
 * 避免几十张图片同时占用浏览器到同源的连接。
 */
export async function requestBookmarkIcon(userId: string, id: string): Promise<string> {
  const row = bookmarkRepo.findOwned(userId, id);
  if (!row) throw AppError.notFound('书签不存在');
  if (row.icon && (await iconFileExists(row.icon))) return row.icon;

  void resolveBookmarkIcon(userId, id).catch(() => undefined);
  return '';
}

export { fetchHostIcon };
