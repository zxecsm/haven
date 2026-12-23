import { readdir, readFile, rm } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { env } from '../../config/env.js';
import { fileDraftRepo, fileRevisionRepo } from '../../db/repos/file-extra.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { describeChild, extensionOf, mimeOf, resolveExistingDir } from '../files/paths.js';
import { musicService } from '../music/service.js';
import { revokeFileSharesForPaths } from '../shares/cleanup.js';
import { wallpaperService } from '../wallpapers/service.js';
import type { TaskContext } from '../tasks/service.js';
import { throwIfAborted } from '../tasks/service.js';
import { bumpFilesRevision } from './revision.js';

export type MediaKind = 'music' | 'wallpaper';

function safeErrorMessage(error: unknown): string {
  const raw = error instanceof Error ? error.message : String(error);
  return raw.split(env.dataDir).join('[data]').slice(0, 500);
}

export interface MediaImportInput {
  path: string;
  kind: MediaKind;
  recursive: boolean;
  visibility: 'private' | 'public';
  wallpaperType: 'auto' | 'desktop' | 'mobile';
  playlistId?: string;
  /** true：复制导入并保留原文件；false：导入成功后删除原文件（移动） */
  keepOriginal: boolean;
}

interface Candidate {
  rel: string;
  abs: string;
  name: string;
  size: number;
}

const AUDIO_EXT = new Set(['mp3', 'flac', 'wav', 'ogg', 'm4a', 'aac', 'opus', 'webm']);
const IMAGE_EXT = new Set(['jpg', 'jpeg', 'png', 'webp', 'avif', 'gif', 'bmp']);
const SYSTEM_DIRS = new Set(['.h_config', '.h_trash']);
function scanFileLimit(): number {
  return getConfig().limits.files.scanFiles;
}

function scanErrorLimit(): number {
  return getConfig().limits.files.scanErrors;
}

function extensionSet(kind: MediaKind): Set<string> {
  return kind === 'music' ? AUDIO_EXT : IMAGE_EXT;
}

function isBlockedPath(rel: string): boolean {
  return (
    rel === '/.h_config' ||
    rel.startsWith('/.h_config/') ||
    rel === '/.h_trash' ||
    rel.startsWith('/.h_trash/')
  );
}

export const mediaImportService = {
  async validateTarget(userId: string, rel: string): Promise<void> {
    const root = await resolveExistingDir(userId, rel);
    if (isBlockedPath(root.rel)) {
      throw AppError.badRequest('不能扫描系统目录');
    }
  },

  async run(
    userId: string,
    input: MediaImportInput,
    context: TaskContext,
  ): Promise<Record<string, unknown>> {
    const root = await resolveExistingDir(userId, input.path);
    if (isBlockedPath(root.rel)) throw AppError.badRequest('不能扫描系统目录');

    const extensions = extensionSet(input.kind);
    if (input.playlistId) {
      let owned = false;
      let cursor: string | null = null;
      for (let page = 0; page < 200; page += 1) {
        const result = musicService.playlists(userId, 1, 500, cursor ?? undefined);
        if (result.items.some((playlist) => playlist.id === input.playlistId)) {
          owned = true;
          break;
        }
        if (!result.nextCursor) break;
        cursor = result.nextCursor;
      }
      if (!owned) throw AppError.badRequest('歌单不存在');
    }
    const candidates = await collect(userId, root, input, extensions, context);
    const playlistSortStart =
      input.kind === 'music' && input.playlistId
        ? musicService.playlistHeadSortStart(input.playlistId, candidates.length)
        : null;

    context.set({
      itemsTotal: candidates.length,
      filesTotal: candidates.length,
      detail: '开始导入',
    });

    let imported = 0;
    let duplicates = 0;
    let skipped = 0;
    let failed = 0;
    let moved = 0;
    const errors: string[] = [];
    const sizeLimit =
      input.kind === 'music' ? getConfig().uploads.music : getConfig().uploads.wallpaper;

    for (const [candidateIndex, candidate] of candidates.entries()) {
      throwIfAborted(context.signal);

      if (candidate.size <= 0 || candidate.size > sizeLimit) {
        skipped += 1;
        context.add({ items: 1, files: 1, detail: candidate.rel });
        continue;
      }

      let importedOk = false;
      try {
        if (input.kind === 'music') {
          const track = await musicService.importFile(
            userId,
            candidate.abs,
            candidate.name,
            mimeOf(candidate.name),
            input.visibility,
            { publishLibrary: false },
          );
          if (track.duplicate) duplicates += 1;
          else imported += 1;
          if (input.playlistId) {
            musicService.addPlaylistTrack(userId, input.playlistId, track.id, {
              publish: false,
              sortOrder:
                playlistSortStart === null ? undefined : playlistSortStart + candidateIndex * 1024,
            });
          }
        } else {
          const buffer = await readFile(candidate.abs);
          const wallpaper = await wallpaperService.save(
            userId,
            buffer,
            mimeOf(candidate.name),
            candidate.name.replace(/\.[^.]+$/, ''),
            input.wallpaperType === 'auto' ? undefined : input.wallpaperType,
            input.visibility,
          );
          if (wallpaper.duplicate) duplicates += 1;
          else imported += 1;
        }
        importedOk = true;
      } catch (error) {
        failed += 1;
        if (errors.length < scanErrorLimit()) {
          errors.push(`${candidate.rel}：${safeErrorMessage(error)}`);
        }
      }

      if (importedOk && !input.keepOriginal) {
        try {
          await removeOriginal(userId, candidate);
          moved += 1;
        } catch (error) {
          if (errors.length < scanErrorLimit()) {
            errors.push(`移除原文件失败 ${candidate.rel}：${safeErrorMessage(error)}`);
          }
        }
      }

      context.add({
        items: 1,
        files: 1,
        bytes: candidate.size,
        detail: candidate.rel,
      });
    }

    if (imported > 0 || duplicates > 0) {
      publishToUser(userId, input.kind === 'music' ? 'music' : 'wallpapers', {
        type: 'library',
      });
      if (input.kind === 'music' && input.playlistId) {
        publishToUser(userId, 'music', { type: 'playlists', userId });
      }
    }

    return {
      kind: input.kind,
      scanned: candidates.length,
      imported,
      duplicates,
      skipped,
      failed,
      moved,
      errors,
    };
  },
};

/** 不保留原文件时，导入成功后移除源文件并同步清理文件管理器的关联状态 */
async function removeOriginal(userId: string, candidate: Candidate): Promise<void> {
  await rm(candidate.abs, { force: true });
  revokeFileSharesForPaths(userId, [candidate.rel]);
  fileRevisionRepo.removeByPathTree(userId, candidate.rel);
  fileDraftRepo.removeByPathTree(userId, candidate.rel);
  bumpFilesRevision(userId);
}

async function collect(
  userId: string,
  root: Awaited<ReturnType<typeof resolveExistingDir>>,
  input: MediaImportInput,
  extensions: Set<string>,
  context: TaskContext,
): Promise<Candidate[]> {
  const out: Candidate[] = [];
  const stack = [root];

  while (stack.length > 0) {
    throwIfAborted(context.signal);
    const dir = stack.pop()!;
    context.set({ detail: `扫描 ${dir.rel}` });

    let entries;
    try {
      entries = await readdir(dir.abs, { withFileTypes: true });
    } catch {
      continue;
    }

    for (const item of entries) {
      throwIfAborted(context.signal);
      if (item.name.startsWith('.') || SYSTEM_DIRS.has(item.name)) continue;

      let child: Awaited<ReturnType<typeof describeChild>> = null;
      try {
        child = await describeChild(userId, dir, item.name);
      } catch {
        // 单个无法解析的条目只跳过，不能让整个扫描中断
        continue;
      }
      if (!child || child.external || !child.stat || child.stat.isSymbolicLink()) continue;

      if (child.stat.isDirectory()) {
        if (input.recursive) stack.push(child);
        continue;
      }
      if (!child.stat.isFile()) continue;

      const ext = extensionOf(item.name);
      if (!extensions.has(ext)) continue;

      out.push({
        rel: child.rel,
        abs: child.abs,
        name: item.name,
        size: Number(child.stat.size),
      });
      if (out.length > scanFileLimit()) {
        throw AppError.badRequest(`一次最多扫描 ${scanFileLimit()} 个文件，请缩小目录范围`);
      }
    }
  }

  return out.sort((a, b) => a.rel.localeCompare(b.rel));
}
