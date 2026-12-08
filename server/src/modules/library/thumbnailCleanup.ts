import { readdir, rm, stat } from 'node:fs/promises';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';

export type ThumbnailScope = 'image-host' | 'chat' | 'music' | 'wallpapers' | 'avatars' | 'files';

export const THUMBNAIL_SCOPES: ThumbnailScope[] = [
  'image-host',
  'chat',
  'music',
  'wallpapers',
  'avatars',
  'files',
];

const CACHE_DIRS = new Set<string>(['image-host', 'chat', 'music', 'wallpapers', 'avatars']);

const SCOPE_LABEL: Record<ThumbnailScope, string> = {
  'image-host': '图床',
  chat: '聊天',
  music: '音乐',
  wallpapers: '壁纸',
  avatars: '头像',
  files: '文件管理器',
};

export interface ThumbnailScopeResult {
  scope: ThumbnailScope;
  removedFiles: number;
  freedBytes: number;
}

export interface ThumbnailCleanupResult {
  removedFiles: number;
  freedBytes: number;
  scopes: ThumbnailScopeResult[];
}

function thumbnailRoot(): string {
  return appPath('thumbnails');
}

function thumbnailDir(name: string): string {
  return join(thumbnailRoot(), name);
}

async function measurePath(
  path: string,
  signal: AbortSignal,
): Promise<{ files: number; bytes: number }> {
  throwIfAborted(signal);
  const info = await stat(path).catch(() => null);
  if (!info) return { files: 0, bytes: 0 };
  if (info.isFile()) return { files: 1, bytes: Number(info.size) };
  if (!info.isDirectory()) return { files: 0, bytes: 0 };

  const entries = await readdir(path, { withFileTypes: true }).catch(() => []);
  let files = 0;
  let bytes = 0;
  for (const entry of entries) {
    throwIfAborted(signal);
    const child = await measurePath(join(path, entry.name), signal);
    files += child.files;
    bytes += child.bytes;
  }
  return { files, bytes };
}

async function userThumbnailDirs(): Promise<string[]> {
  const entries = await readdir(thumbnailRoot(), { withFileTypes: true }).catch(() => []);
  return entries
    .filter((entry) => entry.isDirectory() && !CACHE_DIRS.has(entry.name))
    .map((entry) => thumbnailDir(entry.name));
}

/** 直接删除指定范围的缩略图缓存，不做有效性判断 */
export async function cleanupThumbnails(
  scopes: ThumbnailScope[],
  context: TaskContext,
): Promise<ThumbnailCleanupResult> {
  const result: ThumbnailCleanupResult = {
    removedFiles: 0,
    freedBytes: 0,
    scopes: [],
  };

  for (const scope of scopes) {
    throwIfAborted(context.signal);
    const label = SCOPE_LABEL[scope];
    context.set({ detail: `正在清理${label}缩略图` });

    const targets = scope === 'files' ? await userThumbnailDirs() : [thumbnailDir(scope)];
    let files = 0;
    let bytes = 0;

    for (const target of targets) {
      throwIfAborted(context.signal);
      const measured = await measurePath(target, context.signal);
      files += measured.files;
      bytes += measured.bytes;
      await rm(target, { recursive: true, force: true }).catch(() => undefined);
    }

    result.scopes.push({ scope, removedFiles: files, freedBytes: bytes });
    result.removedFiles += files;
    result.freedBytes += bytes;
    context.add({
      files,
      bytes,
      detail: `${label}：已删除 ${files} 个缩略图`,
    });
  }

  context.set({ detail: '缩略图清理完成' });
  return result;
}

function removeMatching(dir: string, predicate: (name: string) => boolean): Promise<void> {
  return readdir(dir)
    .then((entries) =>
      Promise.all(
        entries
          .filter(predicate)
          .map((name) => rm(join(dir, name), { force: true }).catch(() => undefined)),
      ).then(() => undefined),
    )
    .catch(() => undefined);
}

/** 删除某个用户的文件管理器缩略图 */
export async function clearUserFileThumbnails(userId: string): Promise<void> {
  await rm(thumbnailDir(userId), { recursive: true, force: true }).catch(() => undefined);
}

/** 删除某个用户的头像缩略图（含旧版本和临时文件） */
export async function clearUserAvatarThumbnails(userId: string): Promise<void> {
  await removeMatching(
    thumbnailDir('avatars'),
    (name) => name.startsWith(`${userId}-`) || name.startsWith(`.${userId}-`),
  );
}
