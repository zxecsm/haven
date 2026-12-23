import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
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
import {
  detectImageFormatFromFile,
  formatFromDetectedType,
  readImageMeta,
} from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { isSuperadmin } from '../user/roles.js';
import { WALLPAPER_LIMITS, assertBatchSize, assertCanCreateWallpapers } from './limits.js';
import { wallpaperThumbnail } from './thumbnails.js';

export type { WallpaperType } from '../../db/repos/wallpaper.repo.js';

function userIsSuperadmin(userId: string): boolean {
  return isSuperadmin(userRepo.findById(userId));
}

function wallpaperScope(scope: string, type?: string): string {
  return `wallpapers:v2:${scope}:${type ?? 'all'}`;
}

function readWallpaperCursor(raw: string, scope: string): WallpaperListCursor {
  const values = decodeCursor(raw, scope);
  if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { sortAt: values[0], id: values[1] };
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
): Promise<{ row: WallpaperRow; duplicate: boolean; restored: boolean }> {
  const existing = wallpaperRepo.findByOwnerAndPath(userId, source.path);
  if (existing) {
    const full = wallpaperRepo.findForViewer(userId, existing.id) ?? existing;
    return { row: full, duplicate: true, restored: false };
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
    return { row: full, duplicate: false, restored: true };
  }

  assertCanCreateWallpapers(userId);

  const id = ulid();
  await libraryService.setRef('wallpaper', id, userId, source.path);
  let row: WallpaperRow;
  try {
    assertCanCreateWallpapers(userId);
    row = wallpaperRepo.create({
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
  } catch (error) {
    await libraryService.removeRef('wallpaper', id).catch(() => undefined);
    const raced = wallpaperRepo.findByOwnerAndPath(userId, source.path);
    if (raced) {
      const full = wallpaperRepo.findForViewer(userId, raced.id) ?? raced;
      return { row: full, duplicate: true, restored: false };
    }
    throw error;
  }
  const full = wallpaperRepo.findForViewer(userId, id) ?? row;
  return { row: full, duplicate: false, restored: false };
}

export const wallpaperService = {
  counts(userId: string) {
    return {
      trash: wallpaperRepo.countTrash(userId),
    };
  },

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
    /** 收藏范围按收藏时间排序，游标也要用收藏时间 */
    const sortAt = (row: WallpaperRow): number =>
      scope === 'favorites' ? (row.favorite_at ?? 0) : row.created_at;

    if (rawCursor) {
      const cursor = readWallpaperCursor(rawCursor, cursorScope);
      const rows = wallpaperRepo.listAfter(userId, scope, type, size + 1, cursor);
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor(cursorScope, [sortAt(row), row.id]),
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
          ? encodeCursor(cursorScope, [sortAt(last), last.id])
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
    const slots = slotView(userId);
    publishToUser(userId, 'user', { kind: 'wallpaper-slots', slots });
    return slots;
  },

  /** 当前把该壁纸设成槽位的用户，用于可见性/类型/删除变化后逐一失效通知 */
  slotUsers(id: string): string[] {
    return userRepo.findSlotUsers(id);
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
  async publicFile(id: string): Promise<{ path: string; mime?: string }> {
    const row = wallpaperRepo.findById(id);
    if (!row || row.visibility !== 'public' || !libraryService.isBlobHash(row.path)) {
      throw AppError.notFound('壁纸不存在');
    }
    const path = blobPath(row.path);
    const detected = await detectImageFormatFromFile(path);
    return { path, mime: detected?.mime ?? libraryService.blobMime(row.path) };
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
    const declaredType = contentType.split(';')[0]?.trim().toLowerCase() ?? '';
    if (
      declaredType &&
      !declaredType.startsWith('image/') &&
      declaredType !== 'application/octet-stream'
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

    const format = formatFromDetectedType(dimensions.type);
    if (!format) throw AppError.badRequest('不支持的图片格式');

    const wallpaperType = type
      ? validateType(type)
      : dimensions.width >= dimensions.height
        ? 'desktop'
        : 'mobile';

    const hashed = await libraryService.hashBuffer(buffer);
    const existing = wallpaperRepo.findByOwnerAndPath(userId, hashed.hash);
    if (existing) {
      const full = wallpaperRepo.findForViewer(userId, existing.id) ?? existing;
      return { ...toPublic(full), duplicate: true, restored: false };
    }

    // 同内容壁纸可能还在回收站，恢复旧记录而不是插入新行，避免唯一索引冲突
    const trashed = wallpaperRepo.findAnyByOwnerAndPath(userId, hashed.hash);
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
      return { ...toPublic(full), duplicate: true, restored: true };
    }

    assertCanCreateWallpapers(userId);

    const stored = await libraryService.storeBuffer(buffer, format.mime);
    const id = ulid();
    const now = nowMs();
    await libraryService.setRef('wallpaper', id, userId, stored.hash);
    let row: WallpaperRow;
    try {
      // setRef 有异步让出，并发上传时在真正插入前再校验一次数量上限
      assertCanCreateWallpapers(userId);
      row = wallpaperRepo.create({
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
    } catch (error) {
      await libraryService.removeRef('wallpaper', id).catch(() => undefined);
      const raced = wallpaperRepo.findByOwnerAndPath(userId, stored.hash);
      if (raced) {
        const full = wallpaperRepo.findForViewer(userId, raced.id) ?? raced;
        return { ...toPublic(full), duplicate: true, restored: false };
      }
      throw error;
    }
    const full = wallpaperRepo.findForViewer(userId, id) ?? row;
    return { ...toPublic(full), duplicate: false, restored: false };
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

  async remove(userId: string, id: string): Promise<string> {
    const row = wallpaperRepo.findAnyById(id);
    if (!row) throw AppError.notFound('壁纸不存在');
    if (row.user_id !== userId && !userIsSuperadmin(userId)) {
      throw AppError.forbidden('只能删除自己的壁纸');
    }
    wallpaperRepo.softDelete(row.user_id, id, nowMs());
    return row.user_id;
  },

  async file(
    userId: string,
    id: string,
  ): Promise<{ path: string; filename: string; mime?: string }> {
    let row = wallpaperRepo.findForViewer(userId, id);
    if (!row || !canView(row, userId)) {
      // 本人回收站里的壁纸仍可查看原图，供回收站预览使用；其他人始终不可见
      const any = wallpaperRepo.findAnyById(id);
      if (!any || any.user_id !== userId) throw AppError.notFound('壁纸不存在');
      row = any;
    }
    if (!libraryService.isBlobHash(row.path)) throw AppError.notFound('壁纸文件不存在');
    const path = blobPath(row.path);
    const detected = await detectImageFormatFromFile(path);
    return {
      path,
      filename: row.path,
      mime: detected?.mime ?? libraryService.blobMime(row.path),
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
      return { wallpaper: toPublic(row), duplicate: true, restored: false };
    }
    const result = await copyToOwn(userId, row);
    return {
      wallpaper: toPublic(result.row),
      duplicate: result.duplicate,
      restored: result.restored,
    };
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
        // 活跃副本直接复用，回收站副本恢复不增加数量；只有全新路径才占配额
        if (
          !wallpaperRepo.findByOwnerAndPath(userId, row.path) &&
          !wallpaperRepo.findAnyByOwnerAndPath(userId, row.path)
        ) {
          needed += 1;
        }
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
    const now = nowMs();
    return transaction(() => {
      const rows = wallpaperRepo.findAnyByIds(unique);
      const byId = new Map(rows.map((row) => [row.id, row]));
      const ownerIds = new Set<string>();
      const idsByOwner = new Map<string, string[]>();
      for (const id of unique) {
        const row = byId.get(id);
        if (!row) throw AppError.notFound('壁纸不存在');
        if (row.user_id !== userId && !userIsSuperadmin(userId)) {
          throw AppError.forbidden('只能删除自己的壁纸');
        }
        ownerIds.add(row.user_id);
        const ids = idsByOwner.get(row.user_id) ?? [];
        ids.push(id);
        idsByOwner.set(row.user_id, ids);
      }
      for (const [owner, ids] of idsByOwner) wallpaperRepo.softDeleteMany(owner, ids, now);
      return { removed: unique.length, ownerIds: [...ownerIds] };
    });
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
    return transaction(() => {
      const rows = wallpaperRepo.findAnyByIds(unique);
      const byId = new Map(rows.map((row) => [row.id, row]));
      const ownerIds = new Set<string>();
      const idsByOwner = new Map<string, string[]>();
      for (const id of unique) {
        const row = byId.get(id);
        if (!row || (row.user_id !== userId && !userIsSuperadmin(userId))) {
          throw AppError.notFound('壁纸不存在');
        }
        ownerIds.add(row.user_id);
        const ids = idsByOwner.get(row.user_id) ?? [];
        ids.push(id);
        idsByOwner.set(row.user_id, ids);
      }
      let restored = 0;
      for (const [owner, ids] of idsByOwner) restored += wallpaperRepo.restoreMany(owner, ids);
      return { restored, ownerIds: [...ownerIds] };
    });
  },

  async purge(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const removed = transaction(() => {
      const all = wallpaperRepo.findAnyByIds(unique);
      const byId = new Map(all.map((row) => [row.id, row]));
      const eligible: WallpaperRow[] = [];
      const idsByOwner = new Map<string, string[]>();
      for (const id of unique) {
        const row = byId.get(id);
        if (!row || (row.user_id !== userId && !userIsSuperadmin(userId))) continue;
        // 只允许彻底删除回收站里的记录，防止绕过软删除直接抹掉活跃壁纸
        if (row.deleted_at === null) continue;
        eligible.push(row);
        const ids = idsByOwner.get(row.user_id) ?? [];
        ids.push(id);
        idsByOwner.set(row.user_id, ids);
      }
      const slotMap = userRepo.findSlotUsersMany(eligible.map((row) => row.id));
      const slotUserIds = new Set<string>();
      for (const users of slotMap.values()) for (const uid of users) slotUserIds.add(uid);
      const rows: WallpaperRow[] = [];
      const ownerIds = new Set<string>();
      for (const [owner, ids] of idsByOwner) {
        const deleted = wallpaperRepo.purgeMany(owner, ids);
        for (const row of deleted) {
          ownerIds.add(row.user_id);
          rows.push(row);
        }
      }
      return { rows, ownerIds: [...ownerIds], slotUserIds: [...slotUserIds] };
    });
    for (const row of removed.rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('wallpaper', row.id);
      }
    }
    return {
      purged: removed.rows.length,
      ownerIds: removed.ownerIds,
      slotUserIds: removed.slotUserIds,
    };
  },

  async emptyTrash(userId: string) {
    const pending = wallpaperRepo.findAllTrash(userId);
    const slotUserIds = new Set<string>();
    for (const users of userRepo.findSlotUsersMany(pending.map((row) => row.id)).values()) {
      for (const uid of users) slotUserIds.add(uid);
    }
    const rows = wallpaperRepo.emptyTrash(userId);
    for (const row of rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('wallpaper', row.id);
      }
    }
    return { purged: rows.length, slotUserIds: [...slotUserIds] };
  },

  setVisibilityMany(
    userId: string,
    ids: string[],
    visibility: WallpaperVisibility,
  ): { updated: number; skipped: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const next = validateVisibility(visibility);
    const now = nowMs();

    return transaction(() => {
      let updated = 0;
      let skipped = 0;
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
    });
  },
};
