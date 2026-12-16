import { join } from 'node:path';
import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { appPath } from '../../config/paths.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { readImageMeta, normalizeImageMime } from '../../utils/imageMeta.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';
import { blobPath, libraryService } from '../library/service.js';
import { clearUserAvatarThumbnails } from '../library/thumbnailCleanup.js';
import { userService } from './service.js';

const MIME_EXT: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/avif': 'avif',
};

export const avatarService = {
  async save(userId: string, buffer: Buffer, mime: string) {
    if (buffer.length === 0) throw AppError.badRequest('文件为空');
    if (buffer.length > getConfig().uploads.avatar) {
      throw AppError.badRequest('头像大小超过系统限制');
    }

    let dimensions;
    try {
      dimensions = await readImageMeta(buffer);
    } catch {
      dimensions = null;
    }
    if (!dimensions) throw AppError.badRequest('无法识别图片格式');
    if (!dimensions.width || !dimensions.height) throw AppError.badRequest('图片尺寸不合法');
    if (dimensions.width * dimensions.height > 40_000_000) {
      throw AppError.badRequest('图片尺寸过大');
    }

    const type = normalizeImageMime(mime);
    const detected = (dimensions.type ?? '').toLowerCase().replace('jpeg', 'jpg');
    const ext =
      MIME_EXT[type] ?? (['png', 'jpg', 'gif', 'webp', 'avif'].includes(detected) ? detected : '');
    if (!ext) throw AppError.badRequest('只支持 PNG/JPG/GIF/WebP/AVIF');

    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const mimeType = MIME_EXT[type] ?? (ext === 'jpg' ? 'image/jpeg' : `image/${ext}`);
    const stored = await libraryService.storeBuffer(buffer, mimeType);
    await libraryService.setRef('avatar', userId, userId, stored.hash);
    const updated = userService.setAvatar(userId, stored.hash);
    await clearUserAvatarThumbnails(userId);
    return updated;
  },

  /** 秒传：blob 已有，校验图片后直接设为头像 */
  async createFromBlob(userId: string, blob: { hash: string; size: number; mime: string }) {
    const buffer = await readFile(blobPath(blob.hash));
    return avatarService.save(userId, buffer, blob.mime);
  },

  file(userId: string): { path: string; mime?: string } {
    const row = userRepo.findById(userId);
    if (!row || !row.avatar || !libraryService.isBlobHash(row.avatar)) {
      throw AppError.notFound('头像不存在');
    }
    return { path: blobPath(row.avatar), mime: libraryService.blobMime(row.avatar) };
  },

  /** 列表统一使用 128px WebP 缩略图；资料预览走原图接口 */
  async thumbnail(userId: string): Promise<string> {
    const row = userRepo.findById(userId);
    if (!row || !row.avatar || !libraryService.isBlobHash(row.avatar)) {
      throw AppError.notFound('头像不存在');
    }

    const target = join(appPath('thumbnails', 'avatars'), `${userId}-${row.updated_at}.webp`);
    await ensureThumbnail({
      source: blobPath(row.avatar),
      target,
      size: 128,
      fit: 'cover',
      quality: 85,
      failMessage: '无法生成头像缩略图',
    });

    return target;
  },

  async remove(userId: string) {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');
    if (row.avatar && libraryService.isBlobHash(row.avatar)) {
      await libraryService.removeRef('avatar', userId);
    }
    const updated = userService.setAvatar(userId, '');
    await clearUserAvatarThumbnails(userId);
    return updated;
  },
};
