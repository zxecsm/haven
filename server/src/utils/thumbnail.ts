import { existsSync } from 'node:fs';
import { mkdir, unlink } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { basename, dirname, join } from 'node:path';

import { AppError } from './errors.js';
import { movePath } from './fs.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: string,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

/** 输入像素总量上限，与上传校验保持一致，用来拦截“解压炸弹” */
const MAX_INPUT_PIXELS = 80_000_000;
/** 单边像素上限，作为兜底挡住异常巨图 */
const MAX_EDGE = 32_768;
/**
 * 长宽比上限：拦截又细又长的图片。
 * 否则一张 1080×60000 的图会被放行，再为一个 320px 缩略图全量解码几千万像素。
 */
const MAX_ASPECT_RATIO = 50;
/** 同时生成的缩略图数量上限，避免高并发请求把 CPU 打满 */
const MAX_CONCURRENCY = 2;
/** 生成失败后的负缓存时长，避免同一张坏图被反复解码 */
const FAILURE_TTL_MS = 60_000;
/** 负缓存条目上限 */
const MAX_FAILURES = 2_000;

export interface ThumbnailTask {
  /** 源图片绝对路径 */
  source: string;
  /** 目标缩略图绝对路径 */
  target: string;
  /** 缩略图边长 */
  size: number;
  /** inside：完整装进方框；cover：裁剪成正方形 */
  fit: 'inside' | 'cover';
  /** WebP 质量 */
  quality: number;
  /** 生成失败时的业务提示 */
  failMessage: string;
  /** 尺寸超限时的业务提示，缺省使用 failMessage */
  oversizeMessage?: string;
}

/** 进行中的生成任务，按目标路径去重（single-flight） */
const inflight = new Map<string, Promise<void>>();
/** 失败负缓存：target -> 过期时间戳 */
const failures = new Map<string, number>();

/**
 * 生成与清理互斥：清理开始后阻塞新的缩略图生成，并等待已在进行的任务结束，
 * 避免清理完成后又被旧任务写回缓存，或生成中的临时文件被清理打断。
 */
let activeUses = 0;
let maintenance: Promise<void> | null = null;
const idleWaiters: Array<() => void> = [];

async function beginThumbnailUse(): Promise<() => void> {
  while (maintenance) await maintenance;
  activeUses += 1;
  let released = false;
  return () => {
    if (released) return;
    released = true;
    activeUses -= 1;
    if (activeUses === 0) {
      for (const wake of idleWaiters.splice(0)) wake();
    }
  };
}

async function withMaintenanceLock<T>(fn: () => Promise<T>): Promise<T> {
  while (maintenance) await maintenance;
  let release!: () => void;
  maintenance = new Promise<void>((resolve) => {
    release = resolve;
  });
  try {
    while (activeUses > 0) {
      await new Promise<void>((resolve) => idleWaiters.push(resolve));
    }
    return await fn();
  } finally {
    maintenance = null;
    release();
  }
}

export async function withThumbnailMaintenance<T>(fn: () => Promise<T>): Promise<T> {
  return withMaintenanceLock(fn);
}

let tempSeq = 0;
let activeCount = 0;
const waiting: Array<() => void> = [];

/** 简易信号量：限制并发解码数量，超出的排队等待 */
async function acquireSlot(): Promise<() => void> {
  if (activeCount < MAX_CONCURRENCY) {
    activeCount += 1;
    return makeRelease();
  }
  await new Promise<void>((resolve) => waiting.push(resolve));
  // 槽位由 release() 直接移交，这里不再自增
  return makeRelease();
}

function makeRelease(): () => void {
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const next = waiting.shift();
    if (next) next();
    else activeCount -= 1;
  };
}

/** 记录一次失败；负缓存按插入顺序过期，因此领先的一定是先到期的 */
function rememberFailure(target: string): void {
  const now = Date.now();
  for (const [key, expireAt] of failures) {
    if (expireAt <= now) failures.delete(key);
    else break;
  }
  if (failures.size >= MAX_FAILURES) {
    const oldest = failures.keys().next().value;
    if (oldest !== undefined) failures.delete(oldest);
  }
  failures.set(target, now + FAILURE_TTL_MS);
}

/**
 * 生成缩略图（如果还没有）。
 *
 * 统一的防护：
 * - 已生成直接返回，不触发解码；
 * - 同一目标的并发请求合并成一次生成（single-flight）；
 * - 失败短时间负缓存，避免坏图被反复解码；
 * - 全局并发上限，避免 CPU 被打满；
 * - 生成前按元数据校验尺寸/长宽比，拦截超长、超宽、超大图。
 */
export async function ensureThumbnail(task: ThumbnailTask): Promise<void> {
  if (existsSync(task.target)) return;

  const expireAt = failures.get(task.target);
  if (expireAt !== undefined) {
    if (expireAt > Date.now()) throw AppError.badRequest(task.failMessage);
    failures.delete(task.target);
  }

  const pending = inflight.get(task.target);
  if (pending) return pending;

  const run = (async () => {
    const release = await beginThumbnailUse();
    try {
      await runTask(task);
    } finally {
      release();
    }
  })().finally(() => inflight.delete(task.target));
  inflight.set(task.target, run);
  return run;
}

async function runTask(task: ThumbnailTask): Promise<void> {
  const release = await acquireSlot();
  try {
    // 双检：排队等待期间可能已被其它请求生成
    if (existsSync(task.target)) return;
    await generate(task);
  } catch (error) {
    rememberFailure(task.target);
    throw error instanceof AppError ? error : AppError.badRequest(task.failMessage);
  } finally {
    release();
  }
}

async function generate(task: ThumbnailTask): Promise<void> {
  const dir = dirname(task.target);
  await mkdir(dir, { recursive: true });

  const oversize = task.oversizeMessage ?? task.failMessage;

  // 只读文件头拿尺寸，不触发整图解码
  const meta = await sharp(task.source, { limitInputPixels: MAX_INPUT_PIXELS }).metadata();
  const width = meta.width ?? 0;
  const height = meta.height ?? 0;
  if (width && height) {
    const ratio = Math.max(width, height) / Math.min(width, height);
    if (
      width * height > MAX_INPUT_PIXELS ||
      width > MAX_EDGE ||
      height > MAX_EDGE ||
      ratio > MAX_ASPECT_RATIO
    ) {
      throw AppError.badRequest(oversize);
    }
  }

  const temp = join(dir, `.${basename(task.target)}-${Date.now()}-${(tempSeq += 1)}.tmp`);
  try {
    await sharp(task.source, { limitInputPixels: MAX_INPUT_PIXELS })
      .rotate()
      .resize(task.size, task.size, {
        fit: task.fit,
        withoutEnlargement: task.fit === 'inside',
      })
      .webp({ quality: task.quality })
      .toFile(temp);
    await movePath(temp, task.target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest(task.failMessage);
  }
}
