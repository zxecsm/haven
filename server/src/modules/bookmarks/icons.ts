import { access } from 'node:fs/promises';

import { bookmarkRepo } from '../../db/repos/bookmark.repo.js';
import { AppError } from '../../utils/errors.js';
import { fetchBuffer } from '../../utils/net/ssrf.js';
import { blobPath, libraryService } from '../library/service.js';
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
    return new URL(url).hostname.toLowerCase();
  } catch {
    return '';
  }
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

async function fetchHostIcon(host: string): Promise<string> {
  if (!host) return '';

  // 绝大多数站点把 favicon 放在根目录，先试这个，避免每次都抓整页 HTML
  for (const protocol of ['https', 'http']) {
    try {
      const icon = await fetchBuffer(`${protocol}://${host}/favicon.ico`, {
        maxBytes: MAX_ICON_BYTES,
        timeoutMs: 4000,
        accept: 'image/*,*/*;q=0.8',
      });
      const type = icon.contentType.split(';')[0]?.trim().toLowerCase() ?? '';
      if (type.startsWith('image/') || icon.finalUrl.pathname.toLowerCase().endsWith('.ico')) {
        return await saveIconBuffer(icon.buffer, type || 'image/x-icon', icon.finalUrl.href);
      }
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
      });
      if (meta.icon) return meta.icon;
    } catch {
      // 页面也抓不到就放弃这个协议
    }
  }

  return '';
}

function cachedHostIcon(host: string): string {
  const hit = successCache.get(host);
  if (!hit) return '';
  if (hit.expiresAt <= Date.now()) {
    successCache.delete(host);
    return '';
  }
  return hit.icon;
}

async function loadHostIcon(host: string, force: boolean): Promise<string> {
  if (!force) {
    const cached = cachedHostIcon(host);
    if (cached) return cached;

    const failedAt = failureCache.get(host);
    if (failedAt && Date.now() - failedAt < FAILURE_TTL_MS) throw iconNotFound();
  }

  const pending = inflight.get(host);
  if (pending) return pending;

  const task = withLimit(() => fetchHostIcon(host))
    .then((icon) => {
      if (!icon) throw iconNotFound();
      successCache.set(host, { icon, expiresAt: Date.now() + SUCCESS_TTL_MS });
      trimCache(successCache);
      failureCache.delete(host);
      return icon;
    })
    .catch((error) => {
      failureCache.set(host, Date.now());
      trimCache(failureCache);
      throw error;
    })
    .finally(() => {
      inflight.delete(host);
    });

  inflight.set(host, task);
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

  const icon = await loadHostIcon(host, options.force === true);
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
