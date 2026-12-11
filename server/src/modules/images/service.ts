import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import {
  imageRepo,
  type ImageHostRow,
  type ImageListCursor,
  type ImageTrashCursor,
} from '../../db/repos/image.repo.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { readImageMeta, normalizeImageMime } from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { IMAGE_LIMITS, assertBatchSize, assertCanCreateImages } from './limits.js';
import { imageHostThumbnail } from './thumbnails.js';

const MIME_EXT: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/avif': 'avif',
  'image/bmp': 'bmp',
};

const EXT_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  bmp: 'image/bmp',
};

function publicUrl(id: string): string {
  return `/i/${id}`;
}

function publicThumbUrl(id: string): string {
  return `/api/images/thumb/${id}`;
}

function sourceFor(row: ImageHostRow): { path: string; key: string } {
  if (!libraryService.isBlobHash(row.path)) throw AppError.notFound('图片不存在');
  return { path: blobPath(row.path), key: row.path };
}

function toPublic(row: ImageHostRow) {
  return {
    id: row.id,
    title: row.title,
    width: row.width,
    height: row.height,
    size: row.size,
    mime: row.mime,
    createdAt: row.created_at,
    url: publicUrl(row.id),
    thumbUrl: publicThumbUrl(row.id),
    markdown: `![${row.title}](${publicUrl(row.id)})`,
    html: `<img src="${publicUrl(row.id)}" alt="${row.title}" />`,
  };
}

function readImageCursor(raw: string): ImageListCursor {
  const values = decodeCursor(raw, 'images:list');
  if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { createdAt: values[0], id: values[1] };
}

function readImageTrashCursor(raw: string): ImageTrashCursor {
  const values = decodeCursor(raw, 'images:trash');
  if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { deletedAt: values[0], id: values[1] };
}

export const imageService = {
  list(userId: string, page = 1, pageSize = 60, rawCursor?: string) {
    const size = Math.min(IMAGE_LIMITS.pageSize, Math.max(1, Math.trunc(pageSize) || 60));

    if (rawCursor) {
      const cursor = readImageCursor(rawCursor);
      const rows = imageRepo.listAfter(userId, cursor, size + 1);
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor('images:list', [row.created_at, row.id]),
      );
      return {
        items: result.items.map(toPublic),
        total: imageRepo.countActive(userId),
        page: 1,
        pageSize: size,
        nextCursor: result.nextCursor,
      };
    }

    const current = Math.max(1, Math.trunc(page) || 1);
    const result = imageRepo.listPage(userId, size, (current - 1) * size);
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(toPublic),
      total: result.total,
      page: current,
      pageSize: size,
      nextCursor:
        current * size < result.total && last
          ? encodeCursor('images:list', [last.created_at, last.id])
          : null,
    };
  },

  async save(userId: string, buffer: Buffer, mime: string, title: string) {
    if (buffer.length === 0) throw AppError.badRequest('文件为空');
    if (buffer.length > getConfig().uploads.imageHost) {
      throw AppError.badRequest('图片大小超过系统限制');
    }

    let dimensions;
    try {
      dimensions = await readImageMeta(buffer);
    } catch {
      dimensions = null;
    }
    if (!dimensions) throw AppError.badRequest('无法识别图片格式');
    if (!dimensions.width || !dimensions.height) throw AppError.badRequest('图片尺寸不合法');
    if (dimensions.width * dimensions.height > 80_000_000) {
      throw AppError.badRequest('图片尺寸过大');
    }

    const type = normalizeImageMime(mime);
    const ext =
      MIME_EXT[type] ??
      (['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp'].includes(
        (dimensions.type ?? '').toLowerCase(),
      )
        ? (dimensions.type ?? '').toLowerCase().replace('jpeg', 'jpg')
        : '');

    if (!ext || !EXT_MIME[ext]) throw AppError.badRequest('只支持 PNG/JPG/GIF/WebP/AVIF 等格式');

    const mimeType = EXT_MIME[ext] ?? 'application/octet-stream';
    const stored = await libraryService.storeBuffer(buffer, mimeType);
    const existing = imageRepo.findByOwnerAndPath(userId, stored.hash);
    if (existing) {
      return { ...toPublic(existing), duplicate: true };
    }

    const itemTitle = title.trim().slice(0, 120) || `${ulid().slice(-6)}.${ext}`;
    const trashed = imageRepo.findAnyByOwnerAndPath(userId, stored.hash);
    if (trashed) {
      imageRepo.revive(userId, trashed.id, {
        title: itemTitle,
        mime: mimeType,
        width: dimensions.width,
        height: dimensions.height,
        size: buffer.length,
      });
      const row = imageRepo.findOwned(userId, trashed.id) ?? trashed;
      return { ...toPublic(row), duplicate: true };
    }

    assertCanCreateImages(userId);

    const id = ulid();
    const now = nowMs();
    await libraryService.setRef('image', id, userId, stored.hash);

    const row = imageRepo.create({
      id,
      userId,
      title: itemTitle,
      path: stored.hash,
      mime: mimeType,
      width: dimensions.width,
      height: dimensions.height,
      size: buffer.length,
      now,
    });

    return { ...toPublic(row), duplicate: false };
  },

  /** 秒传：blob 已有，校验图片后创建当前用户的图床条目 */
  async createFromBlob(
    userId: string,
    blob: { hash: string; size: number; mime: string },
    title: string,
  ) {
    const buffer = await readFile(blobPath(blob.hash));
    return imageService.save(userId, buffer, blob.mime, title);
  },

  async remove(userId: string, id: string): Promise<void> {
    const row = imageRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('图片不存在');
    imageRepo.softDelete(userId, id, nowMs());
  },

  async removeMany(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    for (const id of unique) {
      if (!imageRepo.findOwned(userId, id)) throw AppError.notFound('图片不存在');
    }
    const now = nowMs();
    for (const id of unique) imageRepo.softDelete(userId, id, now);
    return { removed: unique.length };
  },

  trashList(userId: string, page = 1, pageSize = 60, rawCursor?: string) {
    const size = Math.min(IMAGE_LIMITS.pageSize, Math.max(1, Math.trunc(pageSize) || 60));

    if (rawCursor) {
      const cursor = readImageTrashCursor(rawCursor);
      const rows = imageRepo.listTrashAfter(userId, cursor, size + 1);
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor('images:trash', [row.deleted_at, row.id]),
      );
      return {
        items: result.items.map(toPublic),
        total: imageRepo.countTrash(userId),
        page: 1,
        pageSize: size,
        nextCursor: result.nextCursor,
      };
    }

    const current = Math.max(1, Math.trunc(page) || 1);
    const result = imageRepo.listTrashPage(userId, size, (current - 1) * size);
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(toPublic),
      total: result.total,
      page: current,
      pageSize: size,
      nextCursor:
        current * size < result.total && last
          ? encodeCursor('images:trash', [last.deleted_at, last.id])
          : null,
    };
  },

  restore(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    let restored = 0;
    for (const id of unique) {
      if (!imageRepo.findAnyOwned(userId, id)) throw AppError.notFound('图片不存在');
      restored += imageRepo.restore(userId, id);
    }
    return { restored };
  },

  async purge(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    let purged = 0;
    for (const id of unique) {
      const row = imageRepo.purge(userId, id);
      if (!row) continue;
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('image', id);
      }
      purged += 1;
    }
    return { purged };
  },

  async emptyTrash(userId: string) {
    const rows = imageRepo.emptyTrash(userId);
    for (const row of rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('image', row.id);
      }
    }
    return { purged: rows.length };
  },

  async thumbnail(userId: string, id: string): Promise<string> {
    let row = imageRepo.findOwned(userId, id);
    if (!row) {
      const any = imageRepo.findAnyOwned(userId, id);
      if (!any) throw AppError.notFound('图片不存在');
      row = any;
    }
    const source = sourceFor(row);
    return imageHostThumbnail(source.path, source.key);
  },

  /** 公开图床缩略图：/i/:id 本来就是公开的，公开笔记预览也需要缩略图 */
  async publicThumbnail(id: string): Promise<string> {
    const row = imageRepo.find(id);
    if (!row) throw AppError.notFound('图片不存在');
    const source = sourceFor(row);
    return imageHostThumbnail(source.path, source.key);
  },

  /** 公开图床访问：任何人拿到链接都能看，符合图床用途 */
  publicFile(id: string): { path: string; mime: string } | null {
    if (!/^[0-9A-Za-z]{20,32}$/.test(id)) return null;
    const row = imageRepo.find(id);
    if (!row || !libraryService.isBlobHash(row.path)) return null;
    return {
      path: blobPath(row.path),
      mime: row.mime,
    };
  },
};
