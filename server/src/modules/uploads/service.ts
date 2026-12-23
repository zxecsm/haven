import type { IncomingMessage } from 'node:http';
import { createReadStream, createWriteStream } from 'node:fs';
import { lstat, mkdir, readFile, readdir, rm, stat, writeFile } from 'node:fs/promises';
import { Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { join } from 'node:path';

import { createBLAKE3 } from 'hash-wasm';

import { getConfig } from '../../config/index.js';
import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';
import { movePath, sameDevice } from '../../utils/fs.js';
import { logger } from '../../utils/logger.js';
import { isUlid, ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import {
  chatService,
  chatUploadLimits,
  requireConversationMember,
  type ChatUploadKind,
} from '../chat/service.js';
import { filesService } from '../files/service.js';
import { musicService } from '../music/service.js';
import {
  assertCanCreateAt,
  assertValidName,
  joinRel,
  resolveExistingDir,
  resolveNewTarget,
} from '../files/paths.js';
import { quickHashFile } from '../library/hash.js';
import { getTask, startTask, type TaskContext } from '../tasks/service.js';

const MB = 1024 * 1024;

/** 动态分片：按文件大小选择，最少 4MB，最多 50MB，目标约 200 片 */
const MIN_CHUNK_SIZE = 4 * MB;
const MAX_CHUNK_SIZE = 50 * MB;
const TARGET_CHUNKS = 200;

function chooseChunkSize(size: number): number {
  return Math.max(MIN_CHUNK_SIZE, Math.min(MAX_CHUNK_SIZE, Math.ceil(size / TARGET_CHUNKS)));
}

/** 会话超过 7 天没动静就自动清理，避免大文件临时分片占满磁盘 */
const STALE_MS = 7 * 24 * 60 * 60 * 1000;

function formatBytes(value: number): string {
  if (value >= 1024 ** 3)
    return `${(value / 1024 ** 3).toFixed(value % 1024 ** 3 === 0 ? 0 : 1)}GB`;
  return `${Math.round(value / 1024 ** 2)}MB`;
}

export type UploadPurpose = 'file' | 'chat' | 'music-video';
export type UploadConflict = 'error' | 'overwrite' | 'rename' | 'skip';

export interface UploadInitInput {
  purpose: UploadPurpose;
  name: string;
  size: number;
  mime?: string;
  kind?: ChatUploadKind;
  path?: string;
  conflict?: UploadConflict;
  /** 聊天附件完成后在服务端直接创建消息 */
  conversationId?: string;
  /** 回复的消息 ID */
  replyToId?: string;
  /** 音乐 MV 对应的歌曲 */
  trackId?: string;
  duration?: number;
}

interface UploadMeta {
  id: string;
  userId: string;
  purpose: UploadPurpose;
  name: string;
  mime: string;
  size: number;
  kind?: ChatUploadKind;
  path?: string;
  conflict?: UploadConflict;
  conversationId?: string;
  replyToId?: string;
  trackId?: string;
  duration?: number;
  /** 跨设备落盘时指向后台任务，用于重试幂等复用 */
  taskId?: string;
  createdAt: number;
}

export class UploadOffsetError extends AppError {
  readonly offset: number;

  constructor(offset: number) {
    super('UPLOAD_OFFSET', '上传偏移不一致', 409, `服务器已收到 ${offset} 字节`);
    this.offset = offset;
  }
}

function userDir(userId: string): string {
  if (!/^[0-9A-Za-z_-]{16,64}$/.test(userId)) throw AppError.forbidden('用户标识不合法');
  return appPath('uploads', userId);
}

/** 普通上传（文件管理、聊天附件、音乐等）共用的临时目录 */
export function uploadTempDir(userId: string): string {
  return userDir(userId);
}

function partPath(userId: string, id: string): string {
  return join(userDir(userId), `${id}.part`);
}

function metaPath(userId: string, id: string): string {
  return join(userDir(userId), `${id}.json`);
}

async function sizeOf(filePath: string): Promise<number> {
  const info = await stat(filePath).catch(() => null);
  return info ? Number(info.size) : 0;
}

/* --------------------------- 增量哈希 / 断点续传状态 --------------------------- */

type Blake3Hasher = Awaited<ReturnType<typeof createBLAKE3>>;

interface HashSession {
  hasher: Blake3Hasher;
  offset: number;
}

const hashSessions = new Map<string, HashSession>();

function hashStatePath(userId: string, id: string): string {
  return join(userDir(userId), `${id}.hash`);
}

async function newHasher(): Promise<Blake3Hasher> {
  const hasher = await createBLAKE3();
  hasher.init();
  return hasher;
}

async function saveHashState(userId: string, id: string, session: HashSession): Promise<void> {
  const target = hashStatePath(userId, id);
  const temp = `${target}.tmp`;
  const payload = JSON.stringify({
    offset: session.offset,
    state: Buffer.from(session.hasher.save()).toString('base64'),
  });
  await writeFile(temp, payload, { encoding: 'utf8', mode: 0o600 });
  await movePath(temp, target);
}

async function loadHashState(userId: string, id: string): Promise<HashSession | null> {
  const raw = await readFile(hashStatePath(userId, id), 'utf8').catch(() => null);
  if (!raw) return null;

  try {
    const parsed = JSON.parse(raw) as { offset?: unknown; state?: unknown };
    if (typeof parsed.offset !== 'number' || typeof parsed.state !== 'string') return null;
    const hasher = await newHasher();
    hasher.load(Buffer.from(parsed.state, 'base64'));
    return { hasher, offset: parsed.offset };
  } catch {
    return null;
  }
}

/** 取会话 hasher；服务器重启后从 .hash 恢复，只补算落下的尾部 */
async function ensureHashSession(userId: string, id: string, part: string): Promise<HashSession> {
  const key = `${userId}:${id}`;
  let session = hashSessions.get(key) ?? (await loadHashState(userId, id));

  if (!session) session = { hasher: await newHasher(), offset: 0 };

  const current = await sizeOf(part);
  if (session.offset > current) {
    session = { hasher: await newHasher(), offset: 0 };
  }

  if (session.offset < current) {
    for await (const chunk of createReadStream(part, {
      start: session.offset,
      end: current - 1,
    })) {
      session.hasher.update(chunk as Buffer);
    }
    session.offset = current;
  }

  hashSessions.set(key, session);
  return session;
}

/** 仅测试用：模拟服务器重启清空内存 hasher */
export function clearUploadHashCache(): void {
  hashSessions.clear();
}

/** 账号删除时释放该用户所有未完成上传的内存 hasher */
export function clearUserUploadHashCache(userId: string): void {
  const prefix = `${userId}:`;
  for (const key of hashSessions.keys()) {
    if (key.startsWith(prefix)) hashSessions.delete(key);
  }
}

/** 同名文件按 (2)、(3)… 生成新名字 */
async function uniqueNameIn(dirAbs: string, name: string): Promise<string> {
  let index = 1;
  let candidate = name;
  while (await lstat(join(dirAbs, candidate)).catch(() => null)) {
    index += 1;
    const dot = name.lastIndexOf('.');
    candidate =
      dot > 0 ? `${name.slice(0, dot)} (${index})${name.slice(dot)}` : `${name} (${index})`;
  }
  return candidate;
}

async function readMeta(userId: string, id: string): Promise<UploadMeta> {
  if (!isUlid(id)) throw AppError.badRequest('上传会话 ID 不正确');

  let raw: string;
  try {
    raw = await readFile(metaPath(userId, id), 'utf8');
  } catch {
    throw AppError.notFound('上传会话不存在或已过期');
  }

  let meta: UploadMeta;
  try {
    meta = JSON.parse(raw) as UploadMeta;
  } catch {
    throw AppError.notFound('上传会话已损坏');
  }

  if (meta.id !== id || meta.userId !== userId) throw AppError.notFound('上传会话不存在');
  return meta;
}

/**
 * 同一会话的追加请求串行化。
 * 前端本身也是串行发分片，但多标签页 / 重试可能并发，必须避免两个流同时写。
 */
const locks = new Map<string, Promise<unknown>>();

async function withLock<T>(key: string, task: () => Promise<T>): Promise<T> {
  const previous = locks.get(key) ?? Promise.resolve();
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  const next = previous.then(() => gate);
  locks.set(key, next);

  await previous;
  try {
    return await task();
  } finally {
    release();
    if (locks.get(key) === next) locks.delete(key);
  }
}

async function completeLocked(userId: string, id: string, context?: TaskContext): Promise<unknown> {
  // 之前已经建好消息（比如响应丢了重试）：直接回放，保证幂等
  const replay = chatService.replayUpload(userId, id);
  if (replay) return replay;

  const meta = await readMeta(userId, id);
  const part = partPath(userId, id);
  const size = await sizeOf(part);

  if (size !== meta.size) throw new UploadOffsetError(size);

  let result: unknown;
  if (meta.purpose === 'file') {
    context?.set({ detail: `正在落盘 ${meta.name}` });
    result = await filesService.finishUpload(
      userId,
      meta.path ?? '/',
      meta.name,
      part,
      meta.conflict ?? 'rename',
      context,
    );
    context?.set({ filesDone: 1, filesTotal: 1, detail: '落盘完成' });
  } else if (meta.purpose === 'music-video') {
    if (!meta.trackId) throw AppError.badRequest('上传会话缺少歌曲 ID');
    result = await musicService.attachVideo(
      userId,
      meta.trackId,
      part,
      meta.name,
      meta.mime,
      meta.size,
    );
  } else {
    const hashSession = await ensureHashSession(userId, id, part);
    const fullHash = hashSession.hasher.digest('hex');
    hashSessions.delete(`${userId}:${id}`);

    const quickHash = await quickHashFile(part);
    const attachment = await chatService.saveUploadedFile(
      userId,
      part,
      {
        kind: meta.kind ?? 'file',
        mime: meta.mime,
        name: meta.name,
      },
      { fullHash, quickHash },
    );

    if (meta.conversationId) {
      const message = chatService.send(userId, {
        id,
        conversationId: meta.conversationId,
        type: meta.kind ?? 'file',
        key: attachment.key,
        name: attachment.name,
        duration: meta.duration ?? 0,
        replyToId: meta.replyToId,
      });
      result = { ...attachment, message };
    } else {
      result = attachment;
    }
  }

  await rm(metaPath(userId, id), { force: true }).catch(() => undefined);
  await rm(hashStatePath(userId, id), { force: true }).catch(() => undefined);
  hashSessions.delete(`${userId}:${id}`);
  return result;
}

/** 清理当前用户 7 天前的未完成会话（尽力而为，不影响主流程） */
async function cleanupStale(userId: string): Promise<number> {
  const dir = userDir(userId);
  const entries = await readdir(dir).catch(() => [] as string[]);
  const now = nowMs();
  let removed = 0;

  for (const entry of entries) {
    if (
      !entry.endsWith('.part') &&
      !entry.endsWith('.json') &&
      !entry.endsWith('.hash') &&
      !entry.endsWith('.tmp')
    ) {
      continue;
    }
    const file = join(dir, entry);
    const info = await lstat(file).catch(() => null);
    if (!info || now - Number(info.mtimeMs) < STALE_MS) continue;
    await rm(file, { force: true }).catch(() => undefined);
    const id = entry.slice(0, entry.lastIndexOf('.'));
    if (isUlid(id)) hashSessions.delete(`${userId}:${id}`);
    removed += 1;
  }
  return removed;
}

const staleCleanups = new Map<string, Promise<number>>();

/** 同一用户的过期分片清理只跑一份，避免多标签页并发 init 反复扫描目录 */
function scheduleStaleCleanup(userId: string): void {
  if (staleCleanups.has(userId)) return;
  const run = cleanupStale(userId)
    .catch((error) => {
      logger.warn({ err: error, userId }, '清理过期上传分片失败');
      return 0;
    })
    .finally(() => staleCleanups.delete(userId));
  staleCleanups.set(userId, run);
}

/** 全局清理所有用户残留的分片；启动时和定时任务调用，不依赖用户下次登录 */
export async function cleanupAllStaleUploads(): Promise<number> {
  const root = appPath('uploads');
  const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
  let removed = 0;
  for (const entry of entries) {
    if (!entry.isDirectory()) continue;
    try {
      removed += await cleanupStale(entry.name);
    } catch (error) {
      logger.warn({ err: error, userId: entry.name }, '清理过期上传分片失败');
    }
  }
  return removed;
}

export const uploadService = {
  async init(userId: string, input: UploadInitInput) {
    let name = input.name.trim();
    let mime = (input.mime ?? '').trim().slice(0, 200);
    let targetPath = '';
    let kind: ChatUploadKind | undefined;
    let conversationId = '';
    let replyToId = '';
    let trackId = '';
    let duration = 0;

    if (!Number.isInteger(input.size) || input.size < 0) {
      throw AppError.badRequest('文件大小不合法');
    }

    if (input.purpose === 'file') {
      const limit = getConfig().uploads.fileManager;
      if (input.size > limit) {
        throw AppError.badRequest(`单个文件不能超过 ${formatBytes(limit)}`);
      }
      assertValidName(name);
      const dest = await resolveExistingDir(userId, input.path ?? '/');
      assertCanCreateAt(dest.rel, name);
      targetPath = dest.rel;

      const conflict = input.conflict ?? 'rename';
      const target = await resolveNewTarget(userId, joinRel(dest.rel, name));
      const exists = await lstat(target.abs).catch(() => null);

      if (exists) {
        if (conflict === 'error') throw AppError.conflict(`同名文件已存在：${name}`);
        if (conflict === 'rename') {
          name = await uniqueNameIn(dest.abs, name);
        } else if (conflict === 'overwrite' && exists.isDirectory()) {
          throw AppError.conflict('同名文件夹已存在，无法覆盖');
        }
      }
    } else if (input.purpose === 'music-video') {
      if (!input.trackId || !isUlid(input.trackId)) {
        throw AppError.badRequest('歌曲 ID 不正确');
      }
      const spec = musicService.videoUploadSpec(userId, input.trackId, name, mime, input.size);
      name = spec.name;
      mime = spec.mime;
      trackId = input.trackId;
    } else {
      kind = input.kind;
      if (!kind) throw AppError.badRequest('缺少附件类型');
      if (input.size === 0) throw AppError.badRequest('文件为空');
      const limit = chatUploadLimits()[kind];
      if (input.size > limit) {
        throw AppError.badRequest(
          `${kind === 'image' ? '图片' : kind === 'voice' ? '语音' : '文件'}不能超过 ${formatBytes(limit)}`,
        );
      }

      if (input.conversationId !== undefined) {
        if (!isUlid(input.conversationId)) throw AppError.badRequest('会话不正确');
        requireConversationMember(userId, input.conversationId);
        conversationId = input.conversationId;
      }
      if (input.replyToId !== undefined) {
        if (!isUlid(input.replyToId)) throw AppError.badRequest('回复的消息不正确');
        if (!conversationId) throw AppError.badRequest('回复消息缺少会话');
        replyToId = input.replyToId;
      }
      if (input.duration !== undefined) {
        const value = Number(input.duration);
        if (!Number.isFinite(value) || value < 0 || value > 3600) {
          throw AppError.badRequest('语音时长不正确');
        }
        duration = value;
      }

      // 复用聊天附件的大小/扩展名校验，并拿到清洗后的文件名
      const spec = chatService.attachmentSpec(kind, mime, name);
      name = spec.name;
      mime = spec.mime;
    }

    scheduleStaleCleanup(userId);

    const id = ulid();
    const chunkSize = chooseChunkSize(input.size);
    const meta: UploadMeta = {
      id,
      userId,
      purpose: input.purpose,
      name,
      mime,
      size: input.size,
      ...(kind ? { kind } : {}),
      ...(targetPath ? { path: targetPath } : {}),
      ...(input.purpose === 'file' ? { conflict: input.conflict ?? 'rename' } : {}),
      ...(conversationId ? { conversationId } : {}),
      ...(replyToId ? { replyToId } : {}),
      ...(trackId ? { trackId } : {}),
      ...(duration ? { duration } : {}),
      createdAt: nowMs(),
    };

    const dir = userDir(userId);
    await mkdir(dir, { recursive: true });
    await writeFile(partPath(userId, id), Buffer.alloc(0));
    await writeFile(metaPath(userId, id), JSON.stringify(meta), 'utf8');

    return {
      id,
      offset: 0,
      size: input.size,
      chunkSize,
      minChunkSize: MIN_CHUNK_SIZE,
      maxChunkSize: MAX_CHUNK_SIZE,
      name,
      purpose: input.purpose,
    };
  },

  async status(userId: string, id: string) {
    const meta = await readMeta(userId, id);
    const offset = await sizeOf(partPath(userId, id));

    return {
      id: meta.id,
      purpose: meta.purpose,
      name: meta.name,
      size: meta.size,
      offset,
      chunkSize: chooseChunkSize(meta.size),
      minChunkSize: MIN_CHUNK_SIZE,
      maxChunkSize: MAX_CHUNK_SIZE,
    };
  },

  /**
   * 追加分片。offset 必须等于服务器当前已有的字节数；
   * 不一致时返回 409 + `X-Upload-Offset`，前端据此续传。
   */
  async append(
    userId: string,
    id: string,
    offset: number,
    request: IncomingMessage,
  ): Promise<{ offset: number }> {
    return withLock(`${userId}:${id}`, async () => {
      const meta = await readMeta(userId, id);
      const part = partPath(userId, id);
      const current = await sizeOf(part);

      if (offset !== current) {
        request.resume();
        throw new UploadOffsetError(current);
      }

      const remaining = meta.size - current;
      if (remaining < 0) {
        request.resume();
        throw new UploadOffsetError(current);
      }
      if (remaining === 0) {
        request.resume();
        return { offset: current };
      }

      const declared = Number(request.headers['content-length'] ?? Number.NaN);
      if (Number.isFinite(declared) && declared > remaining) {
        request.resume();
        throw AppError.badRequest('本次分片超过文件剩余大小');
      }
      if (Number.isFinite(declared) && declared > MAX_CHUNK_SIZE) {
        request.resume();
        throw AppError.badRequest('分片不能超过 50MB');
      }

      const hashSession =
        meta.purpose === 'chat' ? await ensureHashSession(userId, id, part) : null;

      let written = 0;
      const guard = new Transform({
        transform(chunk: Buffer, _encoding, callback) {
          written += chunk.length;
          if (written > remaining) {
            callback(AppError.badRequest('本次分片超过文件剩余大小'));
            return;
          }
          if (written > MAX_CHUNK_SIZE) {
            callback(AppError.badRequest('分片不能超过 50MB'));
            return;
          }
          if (hashSession) hashSession.hasher.update(chunk);
          callback(null, chunk);
        },
      });

      try {
        await pipeline(request, guard, createWriteStream(part, { flags: 'a' }));
      } catch (error) {
        // 半截分片可能已经写进 part，丢弃内存 hasher，下一次按 .hash/part 重新补齐
        if (hashSession) hashSessions.delete(`${userId}:${id}`);
        throw error;
      }

      if (hashSession) {
        hashSession.offset = current + written;
        await saveHashState(userId, id, hashSession).catch(() => undefined);
      }

      return { offset: current + written };
    });
  },

  /** 完成上传：文件落到用户目录；聊天附件按采样哈希去重落到 chat/files */
  async complete(userId: string, id: string, context?: TaskContext) {
    return withLock(`${userId}:${id}`, () => completeLocked(userId, id, context));
  },

  /**
   * 判定并执行完成请求。判定、创建后台任务和写回 taskId 在同一上传锁内完成，
   * 并发 complete 只会生成一个落盘任务。
   */
  async completeRequest(
    userId: string,
    id: string,
  ): Promise<
    { kind: 'result'; result: unknown } | { kind: 'task'; task: ReturnType<typeof startTask> }
  > {
    return withLock(`${userId}:${id}`, async () => {
      const meta = await readMeta(userId, id).catch(() => null);
      if (!meta || meta.purpose !== 'file') {
        return { kind: 'result', result: await completeLocked(userId, id) };
      }

      const dest = await resolveExistingDir(userId, meta.path ?? '/');
      const cross = !(await sameDevice(partPath(userId, id), dest.abs));
      if (!cross) return { kind: 'result', result: await completeLocked(userId, id) };

      const existing = meta.taskId ? getTask(userId, meta.taskId) : null;
      if (existing && (existing.status === 'queued' || existing.status === 'running')) {
        return { kind: 'task', task: existing };
      }

      const task = startTask(
        userId,
        { app: 'files', type: 'upload-complete', title: `上传落盘：${meta.name}` },
        (context) => uploadService.complete(userId, id, context),
      );
      // 任务 runner 会等待当前锁释放后才执行，确保这里写回的 taskId 不会与 complete 删 meta 竞争
      meta.taskId = task.id;
      await writeFile(metaPath(userId, id), JSON.stringify(meta), 'utf8');
      return { kind: 'task', task };
    });
  },

  async abort(userId: string, id: string): Promise<void> {
    await withLock(`${userId}:${id}`, async () => {
      await readMeta(userId, id);
      await rm(partPath(userId, id), { force: true }).catch(() => undefined);
      await rm(metaPath(userId, id), { force: true }).catch(() => undefined);
      await rm(hashStatePath(userId, id), { force: true }).catch(() => undefined);
      hashSessions.delete(`${userId}:${id}`);
    });
  },
};
