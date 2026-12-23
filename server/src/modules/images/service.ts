import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
import {
  imageRepo,
  type ImageHostRow,
  type ImageListCursor,
  type ImageTrashCursor,
} from '../../db/repos/image.repo.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { formatFromDetectedType, readImageMeta } from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { IMAGE_LIMITS, assertBatchSize, assertCanCreateImages } from './limits.js';
import { imageHostThumbnail } from './thumbnails.js';

function publicUrl(id: string): string {
  return `/i/${id}`;
}

function publicThumbUrl(id: string): string {
  return `/api/images/thumb/${id}`;
}

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function escapeMarkdownAlt(value: string): string {
  return value.replace(/([\\\[\]])/g, '\\$1');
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
    markdown: `![${escapeMarkdownAlt(row.title)}](${publicUrl(row.id)})`,
    html: `<img src="${publicUrl(row.id)}" alt="${escapeHtml(row.title)}" />`,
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
  counts(userId: string) {
    return {
      active: imageRepo.countActive(userId),
      trash: imageRepo.countTrash(userId),
    };
  },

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
    const declaredType = mime.split(';')[0]?.trim().toLowerCase() ?? '';
    if (
      declaredType &&
      !declaredType.startsWith('image/') &&
      declaredType !== 'application/octet-stream'
    ) {
      throw AppError.badRequest('只支持图片文件');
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

    const format = formatFromDetectedType(dimensions.type);
    if (!format) throw AppError.badRequest('只支持 PNG/JPG/GIF/WebP/AVIF 等格式');

    const hashed = await libraryService.hashBuffer(buffer);
    const existing = imageRepo.findByOwnerAndPath(userId, hashed.hash);
    if (existing) {
      return { ...toPublic(existing), duplicate: true, restored: false };
    }

    const itemTitle = title.trim().slice(0, 120) || `${ulid().slice(-6)}.${format.ext}`;
    const trashed = imageRepo.findAnyByOwnerAndPath(userId, hashed.hash);
    if (trashed) {
      imageRepo.revive(userId, trashed.id, {
        title: itemTitle,
        mime: format.mime,
        width: dimensions.width,
        height: dimensions.height,
        size: buffer.length,
      });
      const row = imageRepo.findOwned(userId, trashed.id) ?? trashed;
      return { ...toPublic(row), duplicate: true, restored: true };
    }

    assertCanCreateImages(userId);

    const stored = await libraryService.storeBuffer(buffer, format.mime);
    const id = ulid();
    const now = nowMs();
    await libraryService.setRef('image', id, userId, stored.hash);

    let row: ImageHostRow;
    try {
      // setRef 有异步让出，并发上传时在真正插入前再校验一次数量上限
      assertCanCreateImages(userId);
      row = imageRepo.create({
        id,
        userId,
        title: itemTitle,
        path: stored.hash,
        mime: format.mime,
        width: dimensions.width,
        height: dimensions.height,
        size: buffer.length,
        now,
      });
    } catch (error) {
      await libraryService.removeRef('image', id).catch(() => undefined);
      const raced = imageRepo.findByOwnerAndPath(userId, stored.hash);
      if (raced) return { ...toPublic(raced), duplicate: true, restored: false };
      throw error;
    }

    return { ...toPublic(row), duplicate: false, restored: false };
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
    const now = nowMs();
    return transaction(() => {
      for (const id of unique) {
        if (!imageRepo.findOwned(userId, id)) throw AppError.notFound('图片不存在');
      }
      for (const id of unique) imageRepo.softDelete(userId, id, now);
      return { removed: unique.length };
    });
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
    return transaction(() => {
      for (const id of unique) {
        if (!imageRepo.findAnyOwned(userId, id)) throw AppError.notFound('图片不存在');
      }
      let restored = 0;
      for (const id of unique) restored += imageRepo.restore(userId, id);
      return { restored };
    });
  },

  async purge(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const removed = transaction(() => {
      const rows: ImageHostRow[] = [];
      for (const id of unique) {
        const row = imageRepo.purge(userId, id);
        if (row) rows.push(row);
      }
      return rows;
    });
    for (const row of removed) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('image', row.id);
      }
    }
    return { purged: removed.length };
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

  /** 本人原图（含回收站），供图床窗口和回收站预览统一用原图 */
  file(userId: string, id: string): { path: string; mime: string } {
    const row = imageRepo.findAnyOwned(userId, id);
    if (!row) throw AppError.notFound('图片不存在');
    const source = sourceFor(row);
    return { path: source.path, mime: row.mime };
  },

  /** 公开图床缩略图：/i/:id 本来就是公开的，公开笔记预览也需要缩略图 */
  async publicThumbnail(id: string): Promise<string> {
    if (!/^[0-9A-Za-z]{20,32}$/.test(id)) throw AppError.notFound('图片不存在');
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
