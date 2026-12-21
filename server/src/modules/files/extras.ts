import { getConfig } from '../../config/index.js';
import {
  fileFavoriteRepo,
  fileHistoryRepo,
  fileDraftRepo,
  fileRevisionRepo,
} from '../../db/repos/file-extra.repo.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { baseName, normalizeRelRead, resolveExisting } from './paths.js';

function favoriteLimit(): number {
  return getConfig().limits.files.favorites;
}

function favoriteView(row: {
  id: string;
  path: string;
  name: string;
  kind: 'file' | 'dir';
  created_at: number;
}) {
  return {
    id: row.id,
    path: row.path,
    name: row.name,
    kind: row.kind,
    createdAt: row.created_at,
  };
}

export const fileExtrasService = {
  favorites(userId: string) {
    return fileFavoriteRepo.listByUser(userId).map(favoriteView);
  },

  removeFavorites(userId: string, ids: string[]): number {
    return fileFavoriteRepo.removeByIds(userId, ids);
  },

  clearFavorites(userId: string): number {
    return fileFavoriteRepo.clear(userId);
  },

  toggleFavorite(userId: string, rel: string) {
    const source = resolveExisting(userId, rel);
    return source.then((resolved) => {
      const existing = fileFavoriteRepo.findByPath(userId, resolved.rel);
      if (existing) {
        fileFavoriteRepo.remove(userId, resolved.rel);
        return { favorited: false };
      }

      if (fileFavoriteRepo.countByUser(userId) >= favoriteLimit()) {
        throw AppError.badRequest(`收藏夹最多 ${favoriteLimit()} 项，请先取消一些收藏`);
      }

      const row = fileFavoriteRepo.insert({
        id: ulid(),
        userId,
        path: resolved.rel,
        name: baseName(resolved.rel) || '根目录',
        kind: resolved.targetStat?.isDirectory() ? 'dir' : 'file',
        now: nowMs(),
      });
      return { favorited: true, favorite: favoriteView(row) };
    });
  },

  history(userId: string) {
    return fileHistoryRepo.listByUser(userId, getConfig().limits.files.history).map((row) => ({
      id: row.id,
      path: row.path,
      name: row.name,
      kind: row.kind,
      openedAt: row.opened_at,
    }));
  },

  async recordHistory(userId: string, rel: string): Promise<void> {
    const resolved = await resolveExisting(userId, rel);
    fileHistoryRepo.upsert({
      id: ulid(),
      userId,
      path: resolved.rel,
      name: baseName(resolved.rel) || '根目录',
      kind: resolved.targetStat?.isDirectory() ? 'dir' : 'file',
      now: nowMs(),
      limit: getConfig().limits.files.history,
    });
  },

  removeHistory(userId: string, ids: string[]): number {
    return fileHistoryRepo.removeByIds(userId, ids);
  },

  clearHistory(userId: string): void {
    fileHistoryRepo.clear(userId);
  },

  draft(userId: string, rel: string) {
    const path = normalizeRelRead(rel);
    const row = fileDraftRepo.find(userId, path);
    return row ? { content: row.content, size: row.size, updatedAt: row.updated_at } : null;
  },

  async saveDraft(userId: string, rel: string, content: string) {
    const resolved = await resolveExisting(userId, rel);
    if (!resolved.targetStat?.isFile()) throw AppError.badRequest('不是文件');
    const size = Buffer.byteLength(content, 'utf8');
    if (size > 2 * 1024 * 1024) throw AppError.badRequest('草稿超过 2MB');
    fileDraftRepo.save({ userId, path: resolved.rel, content, size, now: nowMs() });
    return { savedAt: nowMs() };
  },

  removeDraft(userId: string, rel: string): void {
    fileDraftRepo.remove(userId, normalizeRelRead(rel));
  },

  revisions(userId: string, rel: string) {
    const path = normalizeRelRead(rel);
    return fileRevisionRepo.list(userId, path).map((row) => ({
      id: row.id,
      name: row.name,
      size: row.size,
      createdAt: row.created_at,
    }));
  },

  revision(userId: string, id: string) {
    const row = fileRevisionRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('历史版本不存在');
    return {
      id: row.id,
      path: row.path,
      name: row.name,
      content: row.content,
      size: row.size,
      createdAt: row.created_at,
    };
  },
};
