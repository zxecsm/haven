import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import {
  wallpaperRepo,
  type WallpaperListCursor,
  type WallpaperRow,
  type WallpaperTrashCursor,
  type WallpaperType,
  type WallpaperVisibility,
} from '../../db/repos/wallpaper.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { readImageMeta, normalizeImageMime } from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { isSuperadmin } from '../user/roles.js';
import { WALLPAPER_LIMITS, assertBatchSize, assertCanCreateWallpapers } from './limits.js';
import { wallpaperThumbnail } from './thumbnails.js';

export type { WallpaperType } from '../../db/repos/wallpaper.repo.js';

const ALLOWED_TYPES = new Set([
  'image/jpeg',
  'image/png',
  'image/webp',
  'image/avif',
  'image/gif',
  'image/bmp',
]);

function extensionFor(contentType: string, detected?: string): string {
  const type = contentType.split(';')[0]?.trim().toLowerCase() ?? '';
  const map: Record<string, string> = {
    'image/jpeg': 'jpg',
    'image/png': 'png',
    'image/webp': 'webp',
    'image/avif': 'avif',
    'image/gif': 'gif',
    'image/bmp': 'bmp',
  };

  const fromType = map[type];
  if (fromType) return fromType;

  const detectedType = (detected ?? '').toLowerCase();
  if (detectedType === 'jpg' || detectedType === 'jpeg') return 'jpg';
  if (['png', 'webp', 'avif', 'gif', 'bmp'].includes(detectedType)) return detectedType;

  throw AppError.badRequest('不支持的图片格式');
}

function userIsSuperadmin(userId: string): boolean {
  return isSuperadmin(userRepo.findById(userId));
}

function wallpaperScope(scope: string, type?: string): string {
  return `wallpapers:${scope}:${type ?? 'all'}`;
}

function readWallpaperCursor(raw: string, scope: string): WallpaperListCursor {
  const values = decodeCursor(raw, scope);
  if (
    !values ||
    typeof values[0] !== 'number' ||
    typeof values[1] !== 'number' ||
    typeof values[2] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { favorite: values[0], createdAt: values[1], id: values[2] };
}

function readWallpaperTrashCursor(raw: string): WallpaperTrashCursor {
  const values = decodeCursor(raw, 'wallpapers:trash');
  if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { deletedAt: values[0], id: values[1] };
}

function canView(row: WallpaperRow, userId: string): boolean {
  return row.user_id === userId || row.visibility === 'public' || userIsSuperadmin(userId);
}

function toPublic(row: WallpaperRow) {
  return {
    id: row.id,
    title: row.title,
    type: row.type,
    width: row.width,
    height: row.height,
    size: row.size,
    visibility: row.visibility,
    ownerId: row.user_id,
    ownerName: row.owner_name ?? '',
    ownerUsername: row.owner_username ?? '',
    favorite: row.favorite === 1,
    favoriteCount: row.favorite_count ?? 0,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
    url: `/api/wallpapers/file/${row.id}`,
    thumbUrl: `/api/wallpapers/thumb/${row.id}?v=3`,
  };
}

/** 当前用户应用的桌面/手机壁纸，无效引用会顺手清空 */
function slotView(userId: string): {
  desktop: ReturnType<typeof toPublic> | null;
  mobile: ReturnType<typeof toPublic> | null;
} {
  const user = userRepo.findById(userId);
  if (!user) return { desktop: null, mobile: null };

  const resolve = (id: string | null, type: WallpaperType) => {
    if (!id) return null;
    const row = wallpaperRepo.findForViewer(userId, id);
    if (!row || !canView(row, userId) || row.type !== type) {
      userRepo.setWallpaperSlot(userId, type, null);
      return null;
    }
    return toPublic(row);
  };

  return {
    desktop: resolve(user.desktop_wallpaper_id, 'desktop'),
    mobile: resolve(user.mobile_wallpaper_id, 'mobile'),
  };
}

function requireOwned(userId: string, id: string): WallpaperRow {
  const row = wallpaperRepo.findOwned(userId, id);
  if (!row) throw AppError.notFound('壁纸不存在');
  return row;
}

function requireVisible(userId: string, id: string): WallpaperRow {
  const row = wallpaperRepo.findForViewer(userId, id);
  if (!row || !canView(row, userId)) throw AppError.notFound('壁纸不存在');
  return row;
}

function validateType(value: string): WallpaperType {
  if (value !== 'desktop' && value !== 'mobile') throw AppError.badRequest('壁纸类型不正确');
  return value;
}

function validateVisibility(value: string): WallpaperVisibility {
  if (value !== 'public' && value !== 'private') throw AppError.badRequest('壁纸可见性不正确');
  return value;
}

async function copyToOwn(
  userId: string,
  source: WallpaperRow,
): Promise<{ row: WallpaperRow; duplicate: boolean }> {
  const existing = wallpaperRepo.findByOwnerAndPath(userId, source.path);
  if (existing) {
    const full = wallpaperRepo.findForViewer(userId, existing.id) ?? existing;
    return { row: full, duplicate: true };
  }

  const trashed = wallpaperRepo.findAnyByOwnerAndPath(userId, source.path);
  if (trashed) {
    wallpaperRepo.restore(userId, trashed.id);
    wallpaperRepo.update(
      trashed.id,
      { title: source.title, type: source.type, visibility: 'private' },
      nowMs(),
    );
    const full = wallpaperRepo.findForViewer(userId, trashed.id) ?? trashed;
    return { row: full, duplicate: true };
  }

  assertCanCreateWallpapers(userId);

  const id = ulid();
  await libraryService.setRef('wallpaper', id, userId, source.path);
  const row = wallpaperRepo.create({
    id,
    userId,
    title: source.title,
    path: source.path,
    type: source.type,
    width: source.width,
    height: source.height,
    size: source.size,
    visibility: 'private',
    now: nowMs(),
  });
  const full = wallpaperRepo.findForViewer(userId, id) ?? row;
  return { row: full, duplicate: false };
}

export const wallpaperService = {
  list(
    userId: string,
    scope: 'mine' | 'public' | 'favorites' | 'all' = 'mine',
    type?: WallpaperType,
    page = 1,
    pageSize = 60,
    rawCursor?: string,
  ) {
    if (scope === 'all' && !userIsSuperadmin(userId)) {
      throw AppError.forbidden('只有超级管理员可以查看全部壁纸');
    }
    const size = Math.min(WALLPAPER_LIMITS.pageSize, Math.max(1, Math.trunc(pageSize) || 60));
    const cursorScope = wallpaperScope(scope, type);

    if (rawCursor) {
      const cursor = readWallpaperCursor(rawCursor, cursorScope);
      const rows = wallpaperRepo.listAfter(userId, scope, type, size + 1, cursor);
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor(cursorScope, [row.favorite ?? 0, row.created_at, row.id]),
      );
      return {
        items: result.items.map(toPublic),
        total: wallpaperRepo.count(userId, scope, type),
        page: 1,
        pageSize: size,
        nextCursor: result.nextCursor,
      };
    }

    const current = Math.max(1, Math.trunc(page) || 1);
    const result = wallpaperRepo.listPage(userId, scope, type, size, (current - 1) * size);
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(toPublic),
      total: result.total,
      page: current,
      pageSize: size,
      nextCursor:
        current * size < result.total && last
          ? encodeCursor(cursorScope, [last.favorite ?? 0, last.created_at, last.id])
          : null,
    };
  },

  /** 当前用户应用的桌面/手机壁纸 */
  slots(userId: string) {
    return slotView(userId);
  },

  /** 应用或清除某一类壁纸，并通知自己的其他客户端 */
  setSlot(userId: string, type: WallpaperType, wallpaperId: string | null) {
    if (wallpaperId) {
      const row = requireVisible(userId, wallpaperId);
      if (row.type !== type) {
        throw AppError.badRequest('壁纸类型不匹配');
      }
    }
    userRepo.setWallpaperSlot(userId, type, wallpaperId);
    const slots = slotView(userId);
    publishToUser(userId, 'user', { kind: 'wallpaper-slots', slots });
    return slots;
  },

  /** 壁纸删除/修改后，把最新槽位同步给自己 */
  notifySlots(userId: string) {
    publishToUser(userId, 'user', { kind: 'wallpaper-slots', slots: slotView(userId) });
    return slotView(userId);
  },

  random(userId: string, type?: WallpaperType) {
    const row = wallpaperRepo.randomOwn(userId, type);
    if (!row) return null;
    const full = wallpaperRepo.findForViewer(userId, row.id) ?? row;
    return toPublic(full);
  },

  /** 公开接口：只从 visibility = public 的壁纸里随机取一张 */
  publicRandom(type?: WallpaperType) {
    const row = wallpaperRepo.randomPublic(type);
    if (!row) return null;
    return {
      id: row.id,
      title: row.title,
      type: row.type,
      width: row.width,
      height: row.height,
      size: row.size,
      url: `/api/public/wallpapers/${row.id}/file`,
    };
  },

  /** 公开接口：只允许读取公开壁纸的原图 */
  publicFile(id: string): { path: string; mime?: string } {
    const row = wallpaperRepo.findById(id);
    if (!row || row.visibility !== 'public' || !libraryService.isBlobHash(row.path)) {
      throw AppError.notFound('壁纸不存在');
    }
    return { path: blobPath(row.path), mime: libraryService.blobMime(row.path) };
  },

  /**
   * 保存上传的图片：未指定类型时按宽高自动判断桌面 / 手机。
   * 文件进入共享文件库。
   */
  async save(
    userId: string,
    buffer: Buffer,
    contentType: string,
    title: string,
    type?: WallpaperType,
    visibility: WallpaperVisibility = 'private',
  ) {
    if (buffer.length === 0) throw AppError.badRequest('文件为空');
    if (buffer.length > getConfig().uploads.wallpaper) {
      throw AppError.badRequest('图片大小超过系统限制');
    }
    if (
      contentType &&
      !contentType.startsWith('image/') &&
      contentType !== 'application/octet-stream'
    ) {
      throw AppError.badRequest('只支持图片文件');
    }
    const wallpaperVisibility = validateVisibility(visibility);

    let dimensions;
    try {
      dimensions = await readImageMeta(buffer);
    } catch {
      dimensions = null;
    }
    if (!dimensions) {
      throw AppError.badRequest('无法识别图片，请上传 JPG/PNG/WebP 等格式');
    }

    if (!dimensions.width || !dimensions.height) throw AppError.badRequest('图片尺寸不正确');
    if (dimensions.width * dimensions.height > 80_000_000) {
      throw AppError.badRequest('图片尺寸过大');
    }

    const wallpaperType = type
      ? validateType(type)
      : dimensions.width >= dimensions.height
        ? 'desktop'
        : 'mobile';

    const ext = extensionFor(contentType, dimensions.type);
    if (
      contentType &&
      !ALLOWED_TYPES.has(contentType.split(';')[0]?.trim().toLowerCase() ?? '') &&
      contentType !== 'application/octet-stream'
    ) {
      // 扩展名可信时仍允许，兼容部分客户端的非标准 content-type
    }

    const mimeType = normalizeImageMime(contentType).startsWith('image/')
      ? normalizeImageMime(contentType)
      : ext === 'jpg'
        ? 'image/jpeg'
        : `image/${ext}`;
    const stored = await libraryService.storeBuffer(buffer, mimeType);
    const existing = wallpaperRepo.findByOwnerAndPath(userId, stored.hash);
    if (existing) {
      const full = wallpaperRepo.findForViewer(userId, existing.id) ?? existing;
      return { ...toPublic(full), duplicate: true };
    }

    // 同内容壁纸可能还在回收站，恢复旧记录而不是插入新行，避免唯一索引冲突
    const trashed = wallpaperRepo.findAnyByOwnerAndPath(userId, stored.hash);
    if (trashed) {
      wallpaperRepo.restore(userId, trashed.id);
      wallpaperRepo.update(
        trashed.id,
        {
          title: title.trim().slice(0, 100) || '未命名壁纸',
          type: wallpaperType,
          visibility: wallpaperVisibility,
        },
        nowMs(),
      );
      const full = wallpaperRepo.findForViewer(userId, trashed.id) ?? trashed;
      return { ...toPublic(full), duplicate: true };
    }

    assertCanCreateWallpapers(userId);

    const id = ulid();
    const now = nowMs();
    await libraryService.setRef('wallpaper', id, userId, stored.hash);
    const row = wallpaperRepo.create({
      id,
      userId,
      title: title.trim().slice(0, 100) || '未命名壁纸',
      path: stored.hash,
      type: wallpaperType,
      width: dimensions.width,
      height: dimensions.height,
      size: buffer.length,
      visibility: wallpaperVisibility,
      now,
    });
    const full = wallpaperRepo.findForViewer(userId, id) ?? row;
    return { ...toPublic(full), duplicate: false };
  },

  /** 秒传：blob 已有，校验图片后创建当前用户的壁纸条目 */
  async createFromBlob(
    userId: string,
    blob: { hash: string; size: number; mime: string },
    title: string,
    type: WallpaperType,
    visibility: WallpaperVisibility = 'private',
  ) {
    const buffer = await readFile(blobPath(blob.hash));
    return wallpaperService.save(userId, buffer, blob.mime, title, type, visibility);
  },

  update(
    userId: string,
    id: string,
    patch: { title?: string; type?: WallpaperType; visibility?: WallpaperVisibility },
  ) {
    requireOwned(userId, id);
    const next: { title?: string; type?: WallpaperType; visibility?: WallpaperVisibility } = {};
    if (patch.title !== undefined) {
      const title = patch.title.trim().slice(0, 100);
      if (!title) throw AppError.badRequest('标题不能为空');
      next.title = title;
    }
    if (patch.type !== undefined) next.type = validateType(patch.type);
    if (patch.visibility !== undefined) next.visibility = validateVisibility(patch.visibility);
    if (Object.keys(next).length === 0) throw AppError.badRequest('没有需要修改的内容');

    wallpaperRepo.update(id, next, nowMs());
    const full = wallpaperRepo.findForViewer(userId, id);
    if (!full) throw AppError.notFound('壁纸不存在');
    return toPublic(full);
  },

  async remove(userId: string, id: string): Promise<void> {
    const row = wallpaperRepo.findAnyById(id);
    if (!row) throw AppError.notFound('壁纸不存在');
    if (row.user_id !== userId && !userIsSuperadmin(userId)) {
      throw AppError.forbidden('只能删除自己的壁纸');
    }
    wallpaperRepo.softDelete(row.user_id, id, nowMs());
  },

  async file(
    userId: string,
    id: string,
  ): Promise<{ path: string; filename: string; mime?: string }> {
    const row = requireVisible(userId, id);
    if (!libraryService.isBlobHash(row.path)) throw AppError.notFound('壁纸文件不存在');
    return {
      path: blobPath(row.path),
      filename: row.path,
      mime: libraryService.blobMime(row.path),
    };
  },

  async thumbnail(userId: string, id: string): Promise<string> {
    let row = wallpaperRepo.findForViewer(userId, id);
    if (!row || !canView(row, userId)) {
      const any = wallpaperRepo.findAnyById(id);
      if (!any || any.user_id !== userId) throw AppError.notFound('壁纸不存在');
      row = any;
    }
    if (!libraryService.isBlobHash(row.path)) throw AppError.notFound('壁纸文件不存在');
    return wallpaperThumbnail(row.path);
  },

  async favorite(userId: string, id: string, favorite: boolean) {
    const row = requireVisible(userId, id);
    let copied = false;
    if (favorite && row.user_id !== userId) {
      const result = await copyToOwn(userId, row);
      copied = !result.duplicate;
    }
    wallpaperRepo.setFavorite(userId, id, favorite, nowMs());
    const full = wallpaperRepo.findForViewer(userId, id) ?? row;
    return { wallpaper: toPublic(full), copied };
  },

  async copy(userId: string, id: string) {
    const row = requireVisible(userId, id);
    if (row.user_id === userId) {
      return { wallpaper: toPublic(row), duplicate: true };
    }
    const result = await copyToOwn(userId, row);
    return { wallpaper: toPublic(result.row), duplicate: result.duplicate };
  },

  async favoriteMany(userId: string, ids: string[], favorite: boolean) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const rows = unique.map((id) => requireVisible(userId, id));

    if (favorite) {
      const seen = new Set<string>();
      let needed = 0;
      for (const row of rows) {
        if (row.user_id === userId || seen.has(row.path)) continue;
        seen.add(row.path);
        if (!wallpaperRepo.findByOwnerAndPath(userId, row.path)) needed += 1;
      }
      assertCanCreateWallpapers(userId, needed);
    }

    let copied = 0;
    for (const id of unique) {
      const result = await wallpaperService.favorite(userId, id, favorite);
      if (result.copied) copied += 1;
    }
    return { updated: unique.length, copied };
  },

  async removeMany(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    for (const id of unique) {
      const row = wallpaperRepo.findById(id);
      if (!row) throw AppError.notFound('壁纸不存在');
      if (row.user_id !== userId && !userIsSuperadmin(userId)) {
        throw AppError.forbidden('只能删除自己的壁纸');
      }
    }
    for (const id of unique) {
      await wallpaperService.remove(userId, id);
    }
    return { removed: unique.length };
  },

  trashList(userId: string, page = 1, pageSize = 60, rawCursor?: string) {
    const size = Math.min(WALLPAPER_LIMITS.pageSize, Math.max(1, Math.trunc(pageSize) || 60));

    if (rawCursor) {
      const cursor = readWallpaperTrashCursor(rawCursor);
      const rows = wallpaperRepo.listTrashAfter(userId, size + 1, cursor);
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor('wallpapers:trash', [row.deleted_at, row.id]),
      );
      return {
        items: result.items.map(toPublic),
        total: wallpaperRepo.countTrash(userId),
        page: 1,
        pageSize: size,
        nextCursor: result.nextCursor,
      };
    }

    const current = Math.max(1, Math.trunc(page) || 1);
    const result = wallpaperRepo.listTrashPage(userId, size, (current - 1) * size);
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(toPublic),
      total: result.total,
      page: current,
      pageSize: size,
      nextCursor:
        current * size < result.total && last
          ? encodeCursor('wallpapers:trash', [last.deleted_at, last.id])
          : null,
    };
  },

  restore(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    let restored = 0;
    for (const id of unique) {
      const row = wallpaperRepo.findAnyById(id);
      if (!row || (row.user_id !== userId && !userIsSuperadmin(userId))) {
        throw AppError.notFound('壁纸不存在');
      }
      restored += wallpaperRepo.restore(row.user_id, id);
    }
    return { restored };
  },

  async purge(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    let purged = 0;
    for (const id of unique) {
      const row = wallpaperRepo.findAnyById(id);
      if (!row || (row.user_id !== userId && !userIsSuperadmin(userId))) continue;
      wallpaperRepo.removeAny(id);
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('wallpaper', id);
      }
      purged += 1;
    }
    return { purged };
  },

  async emptyTrash(userId: string) {
    const rows = wallpaperRepo.emptyTrash(userId);
    for (const row of rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('wallpaper', row.id);
      }
    }
    return { purged: rows.length };
  },

  setVisibilityMany(
    userId: string,
    ids: string[],
    visibility: WallpaperVisibility,
  ): { updated: number; skipped: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const next = validateVisibility(visibility);
    let updated = 0;
    let skipped = 0;
    const now = nowMs();

    for (const id of unique) {
      const row = wallpaperRepo.findById(id);
      // 权限只认壁纸所有者，管理员也不能修改别人的可见性
      if (!row || row.user_id !== userId) {
        skipped += 1;
        continue;
      }
      wallpaperRepo.update(id, { visibility: next }, now);
      updated += 1;
    }

    return { updated, skipped };
  },
};
