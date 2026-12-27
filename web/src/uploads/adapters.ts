import { bookmarksApi } from '@/api/bookmarks';
import { chatApi } from '@/api/chat';
import { imagesApi } from '@/api/images';
import { musicApi } from '@/api/music';
import { sshApi } from '@/api/ssh';
import { uploadWithResume, type UploadConflict } from '@/api/uploads';
import { userApi } from '@/api/user';
import { wallpapersApi, type WallpaperType } from '@/api/wallpapers';
import type { FileEntry, MusicTrack, MusicVisibility, WallpaperVisibility } from '@/types/api';

import { tryInstant } from './instant';
import type { UploadAdapter, UploadContext, UploadTarget } from './types';

/** 先尝试文件库秒传；未命中/挑战失败再走原来的上传 */
async function withInstant<T>(
  file: File,
  target: UploadTarget,
  meta: Record<string, unknown>,
  context: UploadContext,
  fallback: () => Promise<T>,
): Promise<T> {
  const instant = await tryInstant(file, target, meta, context.signal, context.onProgress);
  if (instant !== null) return instant as T;

  context.onProgress(0);
  return fallback();
}

/**
 * 每个目标一个适配器：
 * - 文件 / 聊天 / 音乐 MV 走服务端分片续传
 * - 音乐 / 壁纸 / 图床 / 头像 / 书签图标 / SFTP 走各自的 multipart 接口
 * - 除 SFTP 外，所有目标上传前都会先查文件库，命中就走秒传
 */
export const uploadAdapters: Record<UploadTarget, UploadAdapter> = {
  file: (file, meta, context) =>
    withInstant(
      file,
      'file',
      {
        path: typeof meta.path === 'string' ? meta.path : '/',
        name: typeof meta.name === 'string' ? meta.name : file.name,
        conflict: meta.conflict,
      },
      context,
      () =>
        uploadWithResume<FileEntry>(
          file,
          {
            purpose: 'file',
            path: typeof meta.path === 'string' ? meta.path : '/',
            name: typeof meta.name === 'string' ? meta.name : file.name,
            mime: file.type || 'application/octet-stream',
            conflict: meta.conflict as UploadConflict | undefined,
          },
          (progress) => context.onProgress(progress.percent),
          context.signal,
        ),
    ),

  chat: (file, meta, context) =>
    withInstant(
      file,
      'chat',
      {
        kind: meta.kind,
        name: file.name,
        mime: file.type,
        conversationId: meta.conversationId,
        replyToId: meta.replyToId,
        duration: meta.duration,
      },
      context,
      () =>
        chatApi.upload(
          file,
          (meta.kind as 'image' | 'voice' | 'file' | undefined) ?? 'file',
          (progress) => context.onProgress(progress.percent),
          context.signal,
          {
            conversationId: String(meta.conversationId ?? '') || undefined,
            replyToId: typeof meta.replyToId === 'string' ? meta.replyToId : undefined,
            duration: typeof meta.duration === 'number' ? meta.duration : undefined,
          },
        ),
    ),

  music: (file, meta, context) => {
    const playlistId = typeof meta.playlistId === 'string' ? meta.playlistId : undefined;
    return withInstant(
      file,
      'music',
      {
        filename: file.name,
        visibility: meta.visibility,
        ...(playlistId ? { playlistId } : {}),
      },
      context,
      () =>
        musicApi.upload(
          file,
          (meta.visibility as MusicVisibility | undefined) ?? 'private',
          (percent) => context.onProgress(percent),
          context.signal,
          playlistId,
        ),
    );
  },

  'music-video': (file, meta, context) => {
    const inferred = file.name.toLowerCase().endsWith('.webm') ? 'video/webm' : 'video/mp4';
    const mime = file.type || inferred;
    const trackId = String(meta.trackId ?? '');
    return withInstant(
      file,
      'music-video',
      { trackId, name: file.name, mime },
      context,
      () =>
        uploadWithResume<MusicTrack>(
          file,
          {
            purpose: 'music-video',
            trackId,
            name: file.name,
            mime,
          },
          (progress) => context.onProgress(progress.percent),
          context.signal,
        ),
    );
  },

  wallpaper: (file, meta, context) => {
    const title = typeof meta.title === 'string' ? meta.title : file.name.replace(/\.[^.]+$/, '');
    return withInstant(
      file,
      'wallpaper',
      {
        type: meta.type,
        title,
        visibility: meta.visibility,
      },
      context,
      () =>
        wallpapersApi.upload(
          file,
          (meta.type as WallpaperType | undefined) ?? 'desktop',
          title,
          (meta.visibility as WallpaperVisibility | undefined) ?? 'private',
          (percent) => context.onProgress(percent),
          context.signal,
        ),
    );
  },

  image: (file, meta, context) => {
    const title = typeof meta.title === 'string' ? meta.title : undefined;
    return withInstant(file, 'image', { title }, context, () =>
      imagesApi.upload(file, title, (percent) => context.onProgress(percent), context.signal),
    );
  },

  avatar: (file, _meta, context) =>
    withInstant(file, 'avatar', {}, context, () =>
      userApi.uploadAvatar(file, (percent) => context.onProgress(percent), context.signal),
    ),

  'bookmark-icon': (file, _meta, context) =>
    withInstant(file, 'bookmark-icon', {}, context, () => bookmarksApi.uploadIcon(file)),

  sftp: (file, meta, context) =>
    sshApi.sftpUpload(
      String(meta.sessionId ?? ''),
      String(meta.path ?? '/'),
      file,
      {
        name: typeof meta.name === 'string' ? meta.name : file.name,
        conflict: typeof meta.conflict === 'string' ? meta.conflict : undefined,
      },
      (percent) => context.onProgress(percent),
      context.signal,
    ),
};
