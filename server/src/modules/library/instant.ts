import { z } from 'zod';

import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { logger } from '../../utils/logger.js';
import { chatService } from '../chat/service.js';
import { filesService } from '../files/service.js';
import { imageService } from '../images/service.js';
import { musicService } from '../music/service.js';
import { avatarService } from '../user/avatar.js';
import { wallpaperService } from '../wallpapers/service.js';
import { blobPath, libraryService } from './service.js';

const CHALLENGE_ID = /^[a-f0-9]{32}$/;
const FULL_HASH = /^[a-f0-9]{64}$/;

const instantInput = z.object({
  challengeId: z.string().regex(CHALLENGE_ID, '挑战 ID 格式不正确'),
  fullHash: z.string().regex(FULL_HASH, '完整哈希格式不正确'),
  purpose: z.enum(['file', 'chat', 'music', 'wallpaper', 'image', 'avatar', 'bookmark-icon']),
  meta: z.unknown().optional(),
});

const fileMeta = z.object({
  path: z.string().max(1024).default('/'),
  name: z.string().trim().min(1).max(255),
  conflict: z.enum(['error', 'overwrite', 'rename', 'skip']).optional(),
});

const chatMeta = z.object({
  kind: z.enum(['image', 'voice', 'file']),
  name: z.string().trim().min(1).max(255),
  mime: z.string().max(200).optional(),
  conversationId: z.string().max(64).optional(),
  replyToId: z.string().max(64).optional(),
  duration: z.number().int().nonnegative().max(3600).optional(),
});

const musicMeta = z.object({
  filename: z.string().trim().min(1).max(255),
  visibility: z.enum(['public', 'private']).optional(),
  playlistId: z.string().trim().max(64).optional(),
});

const wallpaperMeta = z.object({
  type: z.enum(['desktop', 'mobile']),
  title: z.string().max(100).optional(),
  visibility: z.enum(['public', 'private']).optional(),
});

const imageMeta = z.object({
  title: z.string().max(120).optional(),
});

const EMPTY_META = z.object({}).optional();

interface BlobInfo {
  hash: string;
  size: number;
  mime: string;
}

/**
 * 所有上传目标的秒传入口：挑战 -> blob -> 目标记录。
 * 文件库只做内容寻址存储，不创建文件库条目。
 */
export const instantService = {
  async create(userId: string, raw: unknown) {
    const input = instantInput.parse(raw ?? {});
    const blob = (await libraryService.consumeChallenge(
      userId,
      input.challengeId,
      input.fullHash,
    )) as BlobInfo | null;

    if (!blob) return { matched: false as const };

    switch (input.purpose) {
      case 'file': {
        const meta = fileMeta.parse(input.meta ?? {});
        const copied = await filesService.copyFromBlob(
          userId,
          meta.path,
          meta.name,
          blobPath(blob.hash),
          meta.conflict,
        );

        if ('pending' in copied) {
          const { job, ...pending } = copied;
          void job
            .then((entry) => {
              publishToUser(userId, 'files', {
                type: 'file-ready',
                path: pending.path,
                name: pending.name,
                size: pending.size,
                entry,
              });
            })
            .catch((error: unknown) => {
              logger.warn({ err: error, userId }, '秒传文件后台复制失败');
              publishToUser(userId, 'files', {
                type: 'file-copy-failed',
                path: pending.path,
                name: pending.name,
                message: (error as Error).message || '后台复制失败',
              });
            });
          return { matched: true as const, result: pending };
        }

        return { matched: true as const, result: copied };
      }

      case 'chat': {
        const meta = chatMeta.parse(input.meta ?? {});
        const attachment = await chatService.instantFromBlob(userId, blob, meta);
        if (!meta.conversationId) {
          return { matched: true as const, result: attachment };
        }
        const message = chatService.send(userId, {
          conversationId: meta.conversationId,
          type: meta.kind,
          key: attachment.key,
          name: attachment.name,
          duration: meta.duration ?? 0,
          replyToId: meta.replyToId,
        });
        return { matched: true as const, result: { ...attachment, message } };
      }

      case 'music': {
        const meta = musicMeta.parse(input.meta ?? {});
        return {
          matched: true as const,
          result: await musicService.instantFromBlob(
            userId,
            blob,
            meta.filename,
            meta.visibility ?? 'private',
            meta.playlistId,
          ),
        };
      }

      case 'wallpaper': {
        const meta = wallpaperMeta.parse(input.meta ?? {});
        const result = await wallpaperService.createFromBlob(
          userId,
          blob,
          meta.title ?? '',
          meta.type,
          meta.visibility ?? 'private',
        );
        publishToUser(userId, 'wallpapers', { type: 'library' });
        return { matched: true as const, result };
      }

      case 'image': {
        const meta = imageMeta.parse(input.meta ?? {});
        const result = await imageService.createFromBlob(userId, blob, meta.title ?? '');
        publishToUser(userId, 'images', { type: 'library' });
        return { matched: true as const, result };
      }

      case 'avatar': {
        EMPTY_META.parse(input.meta ?? {});
        return {
          matched: true as const,
          result: await avatarService.createFromBlob(userId, blob),
        };
      }

      case 'bookmark-icon': {
        EMPTY_META.parse(input.meta ?? {});
        if (!blob.mime.toLowerCase().startsWith('image/')) {
          throw AppError.badRequest('图标必须是图片');
        }
        if (blob.size > 512 * 1024) throw AppError.badRequest('图标不能超过 512KB');
        await libraryService.claimBookmarkIconPreview(userId, blob.hash);
        return { matched: true as const, result: { file: blob.hash } };
      }

      default:
        throw AppError.badRequest('不支持的上传目标');
    }
  },
};
