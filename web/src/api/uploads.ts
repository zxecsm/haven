import type { components } from './generated/schema';
import type { FileEntry } from '@/types/api';

import { abortError } from '@/uploads/xhr';

type Schemas = components['schemas'];

/**
 * 断点续传客户端。
 *
 * 流程：
 * 1. POST /api/uploads 创建会话（服务端在 dataDir/uploads/<userId>/ 下建 .part）
 * 2. PATCH /api/uploads/:id?offset=N 逐片追加
 * 3. POST /api/uploads/:id/complete 落盘
 *
 * 会话 id 按「文件 + 目标」存进 localStorage；上传中断后重新选择同一个文件，
 * 会先查服务端偏移，从断点继续，而不是从头再传。
 * 服务端返回 409 时带 `X-Upload-Offset`，客户端据此校正偏移。
 */

export interface UploadProgress {
  loaded: number;
  total: number;
  percent: number;
}

export type UploadConflict = 'error' | 'overwrite' | 'rename' | 'skip';

export interface UploadOptions {
  purpose: 'file' | 'chat' | 'music-video';
  /** purpose=file 时的目标目录 */
  path?: string;
  /** purpose=chat 时的附件类型 */
  kind?: 'image' | 'voice' | 'file';
  name?: string;
  mime?: string;
  /** 同名文件处理方式，默认重命名 */
  conflict?: UploadConflict;
  /** 聊天附件：完成后由服务端直接创建消息 */
  conversationId?: string;
  /** 回复的消息 ID */
  replyToId?: string;
  /** 音乐 MV 对应的歌曲 */
  trackId?: string;
  duration?: number;
}

type UploadSession = Schemas['UploadStatusResponse'];

const STORAGE_PREFIX = 'haven:upload:';
const MAX_RETRIES = 4;

function throwIfAborted(signal?: AbortSignal): void {
  if (signal?.aborted) throw abortError();
}

function sessionKey(file: File, options: UploadOptions): string {
  const parts: Array<string | number> = [
    STORAGE_PREFIX,
    options.purpose,
    options.kind ?? '',
    options.path ?? '',
    options.conflict ?? '',
    // 聊天附件必须带上会话对象，否则同一个文件发给不同的人会复用到同一个会话
    options.conversationId ?? '',
    options.replyToId ?? '',
    options.duration ?? 0,
    // 只有 MV 才追加歌曲 ID，避免改变文件 / 聊天已有会话的 key
    ...(options.trackId ? [options.trackId] : []),
    file.name,
    file.size,
    file.lastModified,
  ];
  return parts.join(':');
}

async function problemError(response: Response): Promise<Error> {
  const payload = (await response.json().catch(() => null)) as {
    detail?: string;
    title?: string;
  } | null;
  return new Error(payload?.detail || payload?.title || `上传失败（${response.status}）`);
}

async function initSession(
  file: File,
  options: UploadOptions,
  signal?: AbortSignal,
): Promise<UploadSession> {
  throwIfAborted(signal);
  const response = await fetch('/api/uploads', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    credentials: 'include',
    signal,
    body: JSON.stringify({
      purpose: options.purpose,
      name: options.name ?? file.name ?? 'upload.bin',
      size: file.size,
      mime: options.mime ?? file.type ?? '',
      ...(options.kind ? { kind: options.kind } : {}),
      ...(options.path !== undefined ? { path: options.path } : {}),
      ...(options.conflict ? { conflict: options.conflict } : {}),
      ...(options.conversationId ? { conversationId: options.conversationId } : {}),
      ...(options.replyToId ? { replyToId: options.replyToId } : {}),
      ...(options.trackId ? { trackId: options.trackId } : {}),
      ...(options.duration ? { duration: options.duration } : {}),
    }),
  });

  if (!response.ok) throw await problemError(response);
  return (await response.json()) as UploadSession;
}

async function getSession(id: string, signal?: AbortSignal): Promise<UploadSession | null> {
  throwIfAborted(signal);
  const response = await fetch(`/api/uploads/${id}`, { credentials: 'include', signal });
  if (response.status === 404 || response.status === 410) return null;
  if (!response.ok) throw await problemError(response);
  return (await response.json()) as UploadSession;
}

async function abortSession(id: string): Promise<void> {
  await fetch(`/api/uploads/${id}`, { method: 'DELETE', credentials: 'include' }).catch(
    () => undefined,
  );
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(abortError());
      return;
    }
    const onAbort = () => {
      clearTimeout(timer);
      reject(abortError());
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

async function cancelTask(taskId: string): Promise<void> {
  await fetch(`/api/tasks/${taskId}/cancel`, { method: 'POST', credentials: 'include' }).catch(
    () => undefined,
  );
}

/**
 * 等待后台「落盘任务」结束，返回任务结果。
 *
 * 跨设备上传落盘时服务端返回 202 + task，落盘（复制）在后台进行，
 * 这里轮询任务状态直到结束。
 */
async function waitForTaskResult(taskId: string, signal?: AbortSignal): Promise<unknown> {
  const POLL_MS = 400;
  for (;;) {
    throwIfAborted(signal);
    const response = await fetch(`/api/tasks/${taskId}`, { credentials: 'include', signal });
    if (!response.ok) throw await problemError(response);

    const task = (await response.json()) as { status: string; error?: string; result?: unknown };

    if (task.status === 'done') return task.result;
    if (task.status === 'error') throw new Error(task.error || '上传失败');
    if (task.status === 'cancelled') throw abortError();
    if (task.status === 'interrupted') throw new Error('上传已中断，请重试');

    await sleep(POLL_MS, signal);
  }
}

/** 发一个分片；409 时返回服务器当前偏移 */
async function sendChunk(
  id: string,
  offset: number,
  blob: Blob,
  signal?: AbortSignal,
): Promise<{ offset: number; session?: UploadSession }> {
  throwIfAborted(signal);
  const response = await fetch(`/api/uploads/${id}?offset=${offset}`, {
    method: 'PATCH',
    headers: { 'content-type': 'application/octet-stream' },
    body: blob,
    credentials: 'include',
    signal,
  });

  if (response.status === 409) {
    const header = response.headers.get('x-upload-offset');
    if (header !== null && Number.isFinite(Number(header))) return { offset: Number(header) };

    const info = await getSession(id);
    if (info) return { offset: info.offset, session: info };
    throw await problemError(response);
  }

  if (!response.ok) throw await problemError(response);
  const payload = (await response.json()) as { offset: number };
  return { offset: payload.offset };
}

function resolveChunkSize(session: UploadSession): number {
  const minChunk = session.minChunkSize ?? 4 * 1024 * 1024;
  const maxChunk = session.maxChunkSize ?? 50 * 1024 * 1024;
  return Math.max(minChunk, Math.min(session.chunkSize || minChunk, maxChunk));
}

export async function uploadWithResume<T>(
  file: File,
  options: UploadOptions,
  onProgress?: (progress: UploadProgress) => void,
  signal?: AbortSignal,
): Promise<T> {
  throwIfAborted(signal);

  const key = sessionKey(file, options);
  let session: UploadSession | null = null;

  try {
    const savedId = localStorage.getItem(key);
    if (savedId) {
      session = await getSession(savedId, signal).catch(() => null);
      if (!session || session.size !== file.size) {
        if (session) await abortSession(session.id);
        localStorage.removeItem(key);
        session = null;
      }
    }

    if (!session) {
      session = await initSession(file, options, signal);
      localStorage.setItem(key, session.id);
    }

    let offset = session.offset;
    if (offset > file.size) {
      await abortSession(session.id);
      localStorage.removeItem(key);
      session = await initSession(file, options, signal);
      localStorage.setItem(key, session.id);
      offset = 0;
    }

    const total = file.size;
    let chunkSize = resolveChunkSize(session);

    const report = (loaded: number) => {
      onProgress?.({
        loaded,
        total,
        percent: total > 0 ? loaded / total : 1,
      });
    };
    report(offset);

    let failures = 0;
    while (offset < total) {
      throwIfAborted(signal);
      const end = Math.min(offset + chunkSize, total);
      const blob = file.slice(offset, end);

      try {
        const result = await sendChunk(session.id, offset, blob, signal);
        if (result.session) chunkSize = resolveChunkSize(result.session);
        const next = result.offset;

        // 409 且服务器偏移没前进，说明这个分片被拒了，不能无限重试
        if (next <= offset) {
          failures += 1;
          if (failures >= MAX_RETRIES) throw new Error('上传无法继续，请删除会话后重试');
          continue;
        }

        offset = next;
        failures = 0;
        report(offset);
      } catch (error) {
        if (signal?.aborted) throw error;
        failures += 1;
        if (failures >= MAX_RETRIES) {
          // 保留 localStorage 里的会话 id，下次选同一个文件还能续传
          throw error;
        }

        // 网络中断或服务端限制变化时向服务端要真实偏移和最新分片大小
        const info = await getSession(session.id, signal).catch(() => null);
        if (!info) throw error;
        offset = info.offset;
        chunkSize = resolveChunkSize(info);
        report(offset);
      }
    }

    throwIfAborted(signal);
    const response = await fetch(`/api/uploads/${session.id}/complete`, {
      method: 'POST',
      credentials: 'include',
      signal,
    });

    // 202：跨设备落盘是大文件复制，改由后台任务执行，轮询任务结果
    if (response.status === 202) {
      const payload = (await response.json()) as { task: { id: string } };
      try {
        const result = await waitForTaskResult(payload.task.id, signal);
        localStorage.removeItem(key);
        return result as T;
      } catch (error) {
        if (signal?.aborted) await cancelTask(payload.task.id);
        throw error;
      }
    }

    if (!response.ok) throw await problemError(response);

    localStorage.removeItem(key);
    return (await response.json()) as T;
  } catch (error) {
    // 用户主动取消：清理服务端分片，不留半截会话
    if (signal?.aborted) {
      if (session) await abortSession(session.id);
      localStorage.removeItem(key);
      throw abortError();
    }
    throw error;
  }
}

export interface UploadTargetFile {
  file: File;
  /** 目标目录（POSIX 绝对路径） */
  path: string;
  name?: string;
}

/**
 * 文件管理器：按目标目录逐个上传（支持文件夹里的相对结构），进度按总字节数汇总。
 * 单个文件失败会抛错，已成功的文件保留，续传信息留在 localStorage。
 */
export async function uploadEntries(
  entries: UploadTargetFile[],
  onProgress?: (progress: UploadProgress) => void,
  conflict: UploadConflict = 'rename',
  signal?: AbortSignal,
): Promise<FileEntry[]> {
  const total = entries.reduce((sum, entry) => sum + entry.file.size, 0);
  let doneBytes = 0;
  const uploaded: FileEntry[] = [];

  for (const item of entries) {
    throwIfAborted(signal);
    const entry = await uploadWithResume<FileEntry>(
      item.file,
      {
        purpose: 'file',
        path: item.path,
        name: item.name ?? item.file.name,
        mime: item.file.type || 'application/octet-stream',
        conflict,
      },
      (progress) => {
        onProgress?.({
          loaded: doneBytes + progress.loaded,
          total,
          percent: total > 0 ? (doneBytes + progress.loaded) / total : 1,
        });
      },
      signal,
    );

    uploaded.push(entry);
    doneBytes += item.file.size;
  }

  return uploaded;
}

/** 单目录多文件上传（拖拽/普通文件选择） */
export async function uploadFiles(
  path: string,
  files: File[],
  onProgress?: (progress: UploadProgress) => void,
  conflict: UploadConflict = 'rename',
  signal?: AbortSignal,
): Promise<FileEntry[]> {
  return uploadEntries(
    files.map((file) => ({ file, path })),
    onProgress,
    conflict,
    signal,
  );
}
