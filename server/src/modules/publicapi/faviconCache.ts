import { createHash, randomBytes } from 'node:crypto';
import { mkdir, open, readdir, rename, rm, stat, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { sniffImageType } from '../../utils/imageSniff.js';

/**
 * 公开接口 `/favicon` 的磁盘缓存。
 *
 * - 每个域名一个文件：`<sha256(host)>.img`，内容为图片原始字节；
 * - 过期时间直接用文件 mtime 判断，无需 sidecar 元数据；
 * - MIME 每次读取时用 `sniffImageType` 按文件头重新识别，损坏或非图片文件按未命中处理；
 * - 失败结果写 `<sha256(host)>.miss` 空文件，mtime 为失败时间，只缓存 60 秒；
 * - 公开接口可被任意域名访问，写入后惰性清理，保证目录不会无限增长；
 * - 整个目录随时可以删除，最坏结果只是重新抓取。
 */

/** 网站图标很少变化，成功结果缓存 7 天 */
const ICON_TTL_MS = 7 * 24 * 3600_000;
/** 失败结果也要短缓存：坏域名 / 无图标站点被反复请求时不必每次都去抓 */
const MISS_TTL_MS = 60_000;
/** 单个图标大小上限，与公开接口抓取限制保持一致 */
const MAX_ICON_BYTES = 512 * 1024;
/** 磁盘上界兜底 */
const MAX_ICON_FILES = 1000;
const MAX_MISS_FILES = 1000;
const MAX_TOTAL_BYTES = 64 * 1024 * 1024;
/** 惰性清理节流间隔，不必每次写入都扫目录 */
const SWEEP_INTERVAL_MS = 10 * 60_000;

export interface FaviconCacheEntry {
  data: Buffer;
  mime: string;
}

export interface FaviconSweepLimits {
  maxIconFiles: number;
  maxMissFiles: number;
  maxTotalBytes: number;
}

const DEFAULT_SWEEP_LIMITS: FaviconSweepLimits = {
  maxIconFiles: MAX_ICON_FILES,
  maxMissFiles: MAX_MISS_FILES,
  maxTotalBytes: MAX_TOTAL_BYTES,
};

function cacheDir(): string {
  return appPath('favicons');
}

function cacheKey(host: string): string {
  return createHash('sha256').update(host.trim().toLowerCase()).digest('hex');
}

function iconFile(host: string): string {
  return join(cacheDir(), `${cacheKey(host)}.img`);
}

function missFile(host: string): string {
  return join(cacheDir(), `${cacheKey(host)}.miss`);
}

async function removeQuietly(file: string): Promise<void> {
  await rm(file, { force: true }).catch(() => undefined);
}

let sweeping: Promise<void> | null = null;
let lastSweepAt = 0;

/** 写缓存后顺带触发一次节流清理；不阻塞请求，失败也不影响读写 */
function scheduleSweep(): void {
  const now = Date.now();
  if (sweeping || now - lastSweepAt < SWEEP_INTERVAL_MS) return;
  lastSweepAt = now;
  sweeping = sweepFaviconCache()
    .catch(() => undefined)
    .finally(() => {
      sweeping = null;
    });
}

interface CacheFile {
  path: string;
  kind: 'icon' | 'miss';
  mtimeMs: number;
  size: number;
}

/**
 * 清理缓存目录：先删过期 / 损坏文件，再按写入时间从旧到新淘汰直到满足上界。
 * 正常写入触发的清理使用默认上界；`limits` 供测试注入更小的上界。
 */
export async function sweepFaviconCache(
  limits: FaviconSweepLimits = DEFAULT_SWEEP_LIMITS,
): Promise<void> {
  const dir = cacheDir();
  let names: string[];
  try {
    names = await readdir(dir);
  } catch {
    return;
  }

  const entries = await Promise.all(
    names.map(async (name): Promise<CacheFile | null> => {
      const kind = name.endsWith('.img') ? 'icon' : name.endsWith('.miss') ? 'miss' : null;
      // 跳过正在写入的临时文件和其它未知文件
      if (!kind) return null;

      const path = join(dir, name);
      try {
        const info = await stat(path);
        if (!info.isFile()) return null;
        return { path, kind, mtimeMs: info.mtimeMs, size: info.size };
      } catch {
        return null;
      }
    }),
  );

  const now = Date.now();
  const icons: CacheFile[] = [];
  const misses: CacheFile[] = [];
  const toDelete: CacheFile[] = [];

  for (const entry of entries) {
    if (!entry) continue;
    if (entry.kind === 'icon') {
      const invalid = entry.size === 0 || entry.size > MAX_ICON_BYTES;
      if (invalid || now - entry.mtimeMs > ICON_TTL_MS) toDelete.push(entry);
      else icons.push(entry);
    } else if (now - entry.mtimeMs > MISS_TTL_MS) {
      toDelete.push(entry);
    } else {
      misses.push(entry);
    }
  }

  // 超上界时丢最久没写入的（FIFO），不为了精确 LRU 在每次读取时写 mtime
  icons.sort((a, b) => a.mtimeMs - b.mtimeMs);
  let iconBytes = icons.reduce((sum, entry) => sum + entry.size, 0);
  for (let index = 0; index < icons.length; index += 1) {
    const remaining = icons.length - index;
    if (remaining <= limits.maxIconFiles && iconBytes <= limits.maxTotalBytes) break;
    const victim = icons[index];
    if (!victim) break;
    toDelete.push(victim);
    iconBytes -= victim.size;
  }

  misses.sort((a, b) => a.mtimeMs - b.mtimeMs);
  const excessMisses = misses.length - limits.maxMissFiles;
  for (let index = 0; index < excessMisses; index += 1) {
    const victim = misses[index];
    if (victim) toDelete.push(victim);
  }

  await Promise.all(toDelete.map((entry) => removeQuietly(entry.path)));
}

/** 读取成功结果；过期、损坏或非图片文件按未命中返回 null（并顺手清掉脏文件） */
export async function readFaviconCache(host: string): Promise<FaviconCacheEntry | null> {
  const file = iconFile(host);
  let data: Buffer | undefined;
  let mtimeMs = 0;

  try {
    const handle = await open(file, 'r');
    try {
      const info = await handle.stat();
      mtimeMs = info.mtimeMs;
      if (info.size > 0 && info.size <= MAX_ICON_BYTES) data = await handle.readFile();
    } finally {
      await handle.close();
    }
  } catch {
    return null;
  }

  const expired = Date.now() - mtimeMs > ICON_TTL_MS;
  const sniffed = data ? sniffImageType(data) : null;
  if (expired || !data || !sniffed || sniffed.mime === 'image/svg+xml') {
    await removeQuietly(file);
    return null;
  }
  return { data, mime: sniffed.mime };
}

/**
 * 写入成功结果。
 * 先写同目录临时文件再 rename，保证并发读取不会看到写了一半的文件。
 */
export async function writeFaviconCache(host: string, data: Buffer): Promise<void> {
  const dir = cacheDir();
  await mkdir(dir, { recursive: true });

  const temp = join(dir, `.tmp-${process.pid}-${randomBytes(6).toString('hex')}`);
  try {
    await writeFile(temp, data);
    await rename(temp, iconFile(host));
  } catch (error) {
    await removeQuietly(temp);
    throw error;
  }

  // 之前失败留下的 .miss 已经没用了
  await removeQuietly(missFile(host));
  scheduleSweep();
}

/** 最近是否刚刚抓取失败过 */
export async function isFaviconMissRecent(host: string): Promise<boolean> {
  const file = missFile(host);
  try {
    const info = await stat(file);
    if (Date.now() - info.mtimeMs < MISS_TTL_MS) return true;
  } catch {
    return false;
  }
  await removeQuietly(file);
  return false;
}

/** 记录一次失败结果（60 秒内不再重复抓取） */
export async function rememberFaviconMiss(host: string): Promise<void> {
  await mkdir(cacheDir(), { recursive: true });
  await writeFile(missFile(host), '');
  scheduleSweep();
}
