import { randomUUID } from 'node:crypto';
import { createWriteStream, mkdirSync } from 'node:fs';
import { unlink } from 'node:fs/promises';
import { join } from 'node:path';

import { Router } from 'express';
import busboy from 'busboy';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { uploadTempDir } from '../uploads/service.js';
import { sendFileResponse } from '../files/serve.js';
import { subsonicAccountService } from '../subsonic/account.js';
import { musicService } from './service.js';

export const musicRoutes = Router();
musicRoutes.use(requireAuth);

/* ---------------------------- Subsonic 客户端 ---------------------------- */

musicRoutes.get('/subsonic', (req, res) => {
  res.json(subsonicAccountService.status(req.user!.id));
});

musicRoutes.post('/subsonic', (req, res) => {
  res.json(subsonicAccountService.rotate(req.user!.id));
});

musicRoutes.patch('/subsonic', (req, res) => {
  const { enabled } = z.object({ enabled: z.boolean() }).parse(req.body ?? {});
  res.json(subsonicAccountService.setEnabled(req.user!.id, enabled));
});

musicRoutes.delete('/subsonic', (req, res) => {
  res.json(subsonicAccountService.remove(req.user!.id));
});

const idString = z.string().refine(isUlid, 'ID 格式不正确');
const visibility = z.enum(['public', 'private']);
/** 播放队列长度与单歌单一致（默认 2000 首）：从歌单播放时不会丢歌 */
const queueIds = z
  .array(idString)
  .max(100_000)
  .refine((ids) => ids.length <= getConfig().limits.music.playlistTracks, {
    message: '播放队列数量超出上限',
  });

musicRoutes.get('/tracks', (req, res) => {
  const query = z
    .object({
      q: z.string().max(100).optional(),
      scope: z.enum(['mine', 'all', 'favorites']).default('all'),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(100),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
      sort: z.enum(['recent', 'created', 'title', 'artist', 'album']).default('recent'),
      // 只取带 MV 的歌曲；不要用 z.coerce.boolean()，"false" 会被解析成 true
      hasVideo: z.enum(['1', '0', 'true', 'false']).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.list(
      req.user!.id,
      query.q,
      query.scope,
      query.page,
      query.limit ?? query.pageSize,
      query.sort,
      query.cursor,
      query.hasVideo === '1' || query.hasVideo === 'true',
    ),
  );
});

musicRoutes.get('/tracks/counts', (req, res) => {
  res.json(musicService.counts(req.user!.id));
});

const TrackIdsInput = z.object({ ids: withBulkLimit(z.array(idString).min(1)) });

musicRoutes.post('/tracks/batch/favorite', (req, res) => {
  const input = TrackIdsInput.extend({ favorite: z.boolean() }).parse(req.body ?? {});
  res.json(musicService.setTracksFavorite(req.user!.id, input.ids, input.favorite));
});

musicRoutes.post('/tracks/batch/visibility', (req, res) => {
  const input = TrackIdsInput.extend({ visibility }).parse(req.body ?? {});
  res.json(musicService.setTracksVisibility(req.user!.id, input.ids, input.visibility));
});

musicRoutes.post('/tracks/batch/delete', async (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(await musicService.removeTracks(req.user!.id, input.ids));
});

musicRoutes.get('/tracks/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(100),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.trashTracks(req.user!.id, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

musicRoutes.post('/tracks/trash/restore', (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.restoreTracks(req.user!.id, input.ids));
});

musicRoutes.post('/tracks/trash/purge', async (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(await musicService.purgeTracks(req.user!.id, input.ids));
});

musicRoutes.delete('/tracks/trash', async (req, res) => {
  res.json(await musicService.emptyTrackTrash(req.user!.id));
});

musicRoutes.post('/tracks/:id/save', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  res.json(await musicService.savePublicTrack(req.user!.id, id));
});

musicRoutes.get('/tracks/:id', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  res.json(musicService.get(req.user!.id, id));
});

musicRoutes.patch('/tracks/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = z
    .object({
      title: z.string().max(200).optional(),
      artist: z.string().max(200).optional(),
      album: z.string().max(200).optional(),
      lyrics: z.string().max(200_000).optional(),
      cover: z.string().max(128).optional(),
      visibility: visibility.optional(),
    })
    .refine((value) => Object.keys(value).length > 0, '至少提供一个字段')
    .parse(req.body ?? {});

  res.json(await musicService.update(req.user!.id, id, input));
});

musicRoutes.patch('/tracks/:id/favorite', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { favorite } = z.object({ favorite: z.boolean() }).parse(req.body ?? {});
  res.json(musicService.setFavorite(req.user!.id, id, favorite));
});

musicRoutes.delete('/tracks/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  await musicService.remove(req.user!.id, id);
  res.status(204).end();
});

musicRoutes.delete('/tracks/:id/video', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  res.json(await musicService.removeVideo(req.user!.id, id));
});

musicRoutes.get('/video-limit', (_req, res) => {
  res.json({ maxBytes: getConfig().uploads.musicVideo });
});

musicRoutes.get('/video/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const file = musicService.video(req.user!.id, id);
  sendFileResponse(res, file.path, file.filename, {
    inline: true,
    mime: file.mime ?? 'video/mp4',
    cacheControl: 'private, max-age=31536000, immutable',
    acceptRanges: true,
  });
});

musicRoutes.get('/stream/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const file = musicService.audio(req.user!.id, id);
  const ext = file.filename.split('.').pop() ?? 'mp3';
  // 音频在文件库里按内容哈希寻址：允许长期缓存，并且用统一的响应封装按 MIME 强制内联/附件策略。
  sendFileResponse(res, file.path, file.filename || `track.${ext}`, {
    inline: true,
    mime: file.mime ?? (ext === 'mp3' ? 'audio/mpeg' : 'application/octet-stream'),
    cacheControl: 'private, max-age=31536000, immutable',
    acceptRanges: true,
  });
});

musicRoutes.get('/cover/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { size } = z
    .object({ size: z.coerce.number().int().min(32).max(1024).optional() })
    .parse(req.query);

  if (size) {
    const file = await musicService.coverThumbnail(req.user!.id, id, size);
    res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.type('image/webp');
    res.sendFile(file, { dotfiles: 'allow' });
    return;
  }

  const file = musicService.cover(req.user!.id, id);
  sendFileResponse(res, file.path, file.filename, {
    inline: true,
    mime: file.mime,
    cacheControl: 'private, max-age=31536000, immutable',
  });
});

/* ------------------------------ 多端播放状态 ------------------------------ */

musicRoutes.get('/devices', (req, res) => {
  res.json({ items: musicService.devices(req.user!.id) });
});

const remoteCommand = z.discriminatedUnion('type', [
  z.object({ type: z.literal('play') }),
  z.object({ type: z.literal('pause') }),
  z.object({ type: z.literal('toggle') }),
  z.object({ type: z.literal('next') }),
  z.object({ type: z.literal('previous') }),
  z.object({ type: z.literal('sync') }),
  z.object({
    type: z.literal('playTrack'),
    trackId: idString,
    queue: queueIds.optional(),
  }),
  z.object({ type: z.literal('seek'), position: z.number().min(0).max(86_400) }),
  z.object({ type: z.literal('volume'), volume: z.number().min(0).max(1) }),
  z.object({ type: z.literal('rate'), rate: z.number().min(0.25).max(4) }),
  z.object({ type: z.literal('repeat'), repeat: z.enum(['off', 'all', 'one']) }),
  z.object({ type: z.literal('shuffle'), shuffle: z.boolean() }),
  z.object({
    type: z.literal('playMode'),
    repeat: z.enum(['off', 'all', 'one']),
    shuffle: z.boolean(),
  }),
]);

musicRoutes.post('/remote', (req, res) => {
  const input = z
    .object({
      targetDeviceId: z.string().trim().min(1).max(64),
      fromDeviceId: z.string().trim().min(1).max(64),
      fromDeviceName: z.string().max(64).optional(),
      command: remoteCommand,
    })
    .parse(req.body ?? {});

  res.json(musicService.remote(req.user!.id, input));
});

musicRoutes.get('/playback', (req, res) => {
  res.json(musicService.playback(req.user!.id));
});

musicRoutes.put('/playback', (req, res) => {
  const input = z
    .object({
      trackId: idString.nullable().optional(),
      queue: queueIds.optional(),
      position: z.number().min(0).max(86_400).optional(),
      playing: z.boolean().optional(),
      repeat: z.enum(['off', 'all', 'one']).optional(),
      shuffle: z.boolean().optional(),
      deviceId: z.string().trim().min(1).max(64),
      deviceName: z.string().max(64).optional(),
      claim: z.boolean().optional(),
    })
    .parse(req.body ?? {});

  res.json(musicService.setPlayback(req.user!.id, input));
});

/* ------------------------------ 自己编辑歌曲 ------------------------------ */

musicRoutes.post('/tracks/:id/edit', (req, res, next) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const parser = busboy({
    headers: req.headers,
    limits: { files: 1, fileSize: getConfig().uploads.musicCover, fields: 10 },
  });

  const fields: Record<string, string> = {};
  let cover: Buffer | null = null;
  let coverMime = '';
  let exceeded = false;

  parser.on('field', (name, value) => {
    fields[name] = value;
  });

  parser.on('file', (name, stream, info) => {
    if (name !== 'cover') {
      stream.resume();
      return;
    }
    if (!/^image\//i.test(info.mimeType ?? '')) {
      stream.resume();
      return;
    }
    coverMime = info.mimeType ?? 'image/jpeg';
    const chunks: Buffer[] = [];
    stream.on('data', (chunk: Buffer) => chunks.push(chunk));
    stream.on('limit', () => {
      exceeded = true;
    });
    stream.on('end', () => {
      if (!exceeded) cover = Buffer.concat(chunks);
    });
  });

  parser.on('error', (error) => next(error));
  parser.on('close', () => {
    void (async () => {
      try {
        if (exceeded) throw AppError.badRequest('封面大小超过系统限制');
        const result = await musicService.updateWithCover(
          req.user!.id,
          id,
          {
            ...(fields.title !== undefined ? { title: fields.title } : {}),
            ...(fields.artist !== undefined ? { artist: fields.artist } : {}),
            ...(fields.album !== undefined ? { album: fields.album } : {}),
            ...(fields.lyrics !== undefined ? { lyrics: fields.lyrics } : {}),
            ...(fields.visibility !== undefined
              ? { visibility: fields.visibility as 'public' | 'private' }
              : {}),
          },
          cover ? { buffer: cover, mime: coverMime } : undefined,
        );
        res.json(result);
      } catch (error) {
        next(error);
      }
    })();
  });

  req.pipe(parser);
});

/* --------------------------------- 歌单 --------------------------------- */

musicRoutes.get('/playlists', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(500).default(100),
      limit: z.coerce.number().int().min(1).max(500).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.playlists(req.user!.id, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

musicRoutes.get('/playlists/favorites', (req, res) => {
  const query = z
    .object({
      q: z.string().max(100).optional(),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(500).default(50),
      limit: z.coerce.number().int().min(1).max(500).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.favoritePlaylists(
      req.user!.id,
      query.q,
      query.page,
      query.limit ?? query.pageSize,
      query.cursor,
    ),
  );
});

musicRoutes.get('/playlists/public', (req, res) => {
  const query = z
    .object({
      q: z.string().max(100).optional(),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(100).default(20),
      limit: z.coerce.number().int().min(1).max(100).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.publicPlaylists(
      req.user!.id,
      query.q,
      query.page,
      query.limit ?? query.pageSize,
      query.cursor,
    ),
  );
});

musicRoutes.post('/playlists', (req, res) => {
  const input = z
    .object({
      name: z.string().min(1).max(100),
      visibility: visibility.default('private'),
    })
    .parse(req.body ?? {});
  res.status(201).json(musicService.createPlaylist(req.user!.id, input.name, input.visibility));
});

musicRoutes.post('/playlists/batch/visibility', (req, res) => {
  const input = TrackIdsInput.extend({ visibility }).parse(req.body ?? {});
  res.json(musicService.setPlaylistsVisibility(req.user!.id, input.ids, input.visibility));
});

musicRoutes.post('/playlists/batch/delete', (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.removePlaylists(req.user!.id, input.ids));
});

musicRoutes.get('/playlists/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(100),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    musicService.trashPlaylists(
      req.user!.id,
      query.page,
      query.limit ?? query.pageSize,
      query.cursor,
    ),
  );
});

musicRoutes.post('/playlists/trash/restore', (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.restorePlaylists(req.user!.id, input.ids));
});

musicRoutes.post('/playlists/trash/purge', (req, res) => {
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.purgePlaylists(req.user!.id, input.ids));
});

musicRoutes.delete('/playlists/trash', (req, res) => {
  res.json(musicService.emptyPlaylistTrash(req.user!.id));
});

musicRoutes.get('/playlists/:id', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  res.json(musicService.playlist(req.user!.id, id));
});

musicRoutes.patch('/playlists/:id', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = z
    .object({
      name: z.string().min(1).max(100).optional(),
      visibility: visibility.optional(),
    })
    .refine((value) => Object.keys(value).length > 0, '至少提供一个字段')
    .parse(req.body ?? {});
  res.json(musicService.updatePlaylist(req.user!.id, id, input));
});

musicRoutes.delete('/playlists/:id', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  musicService.removePlaylist(req.user!.id, id);
  res.status(204).end();
});

musicRoutes.get('/playlists/:id/tracks', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  res.json({ items: musicService.playlistTracks(req.user!.id, id) });
});

musicRoutes.post('/playlists/:id/tracks/batch', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.addPlaylistTracks(req.user!.id, id, input.ids));
});

musicRoutes.post('/playlists/:id/tracks/batch-remove', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = TrackIdsInput.parse(req.body ?? {});
  res.json(musicService.removePlaylistTracks(req.user!.id, id, input.ids));
});

musicRoutes.patch('/playlists/:id/tracks/position', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = TrackIdsInput.merge(
    z
      .object({ beforeId: idString.nullish(), afterId: idString.nullish() })
      .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点'),
  ).parse(req.body ?? {});
  res.json(
    musicService.positionPlaylistTracks(req.user!.id, id, input.ids, {
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    }),
  );
});

musicRoutes.patch('/playlists/:id/tracks/:trackId/position', (req, res) => {
  const { id, trackId } = z.object({ id: idString, trackId: idString }).parse(req.params);
  const input = z
    .object({ beforeId: idString.nullish(), afterId: idString.nullish() })
    .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点')
    .parse(req.body ?? {});
  res.json(
    musicService.positionPlaylistTrack(req.user!.id, id, trackId, {
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    }),
  );
});

musicRoutes.patch('/playlists/:id/position', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = z
    .object({ beforeId: idString.nullish(), afterId: idString.nullish() })
    .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点')
    .parse(req.body ?? {});
  res.json(
    musicService.positionPlaylist(req.user!.id, id, {
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    }),
  );
});

musicRoutes.post('/playlists/:id/tracks', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { trackId } = z.object({ trackId: idString }).parse(req.body ?? {});
  res.json(musicService.addPlaylistTrack(req.user!.id, id, trackId));
});

musicRoutes.delete('/playlists/:id/tracks/:trackId', (req, res) => {
  const { id, trackId } = z.object({ id: idString, trackId: idString }).parse(req.params);
  res.json(musicService.removePlaylistTrack(req.user!.id, id, trackId));
});

musicRoutes.post('/playlists/:id/favorite', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { favorite } = z.object({ favorite: z.boolean() }).parse(req.body ?? {});
  res.json(musicService.favoritePlaylist(req.user!.id, id, favorite));
});

musicRoutes.post('/playlists/:id/copy', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { name } = z.object({ name: z.string().max(100).optional() }).parse(req.body ?? {});
  res.status(201).json(musicService.copyPlaylist(req.user!.id, id, name));
});

/* --------------------------------- 上传 --------------------------------- */

musicRoutes.post('/upload', (req, res, next) => {
  const parser = busboy({
    headers: req.headers,
    limits: { files: 1, fileSize: getConfig().uploads.music, fields: 10 },
  });

  const dir = uploadTempDir(req.user!.id);
  const tempPath = join(dir, `.upload-${randomUUID()}.part`);
  let tempCreated = false;
  let exceeded = false;
  let fileInfo: { filename: string; mime: string; size: number } | null = null;
  let lyrics = '';
  let trackVisibility: 'public' | 'private' = 'private';
  let trackPlaylistId: string | null = null;
  let writeStream: ReturnType<typeof createWriteStream> | null = null;
  let writeDone: Promise<void> | null = null;
  let uploadError: AppError | null = null;
  let aborted = false;
  let settled = false;

  function cleanupTemp(): Promise<void> {
    if (!tempCreated) return Promise.resolve();
    tempCreated = false;
    return unlink(tempPath).catch(() => undefined);
  }

  async function discardWrite(): Promise<void> {
    writeStream?.destroy();
    if (writeDone) await writeDone.catch(() => undefined);
    await cleanupTemp();
  }

  // 客户端取消上传时清理临时文件，不能把半截音频存成曲目
  req.on('aborted', () => {
    aborted = true;
  });
  res.on('close', () => {
    if (!res.writableEnded) aborted = true;
  });

  try {
    mkdirSync(dir, { recursive: true });
  } catch (error) {
    next(error);
    return;
  }

  parser.on('field', (name, value) => {
    if (name === 'lyrics') lyrics = value;
    if (name === 'visibility' && (value === 'public' || value === 'private')) {
      trackVisibility = value;
    }
    if (name === 'playlistId') {
      trackPlaylistId = value.trim() || null;
    }
  });

  parser.on('file', (_name, stream, info) => {
    if (!/^audio\//i.test(info.mimeType ?? '')) {
      if (!uploadError) uploadError = AppError.badRequest('只支持音频文件');
      stream.resume();
      return;
    }
    if (fileInfo) {
      stream.resume();
      return;
    }

    fileInfo = { filename: info.filename ?? 'audio', mime: info.mimeType ?? '', size: 0 };
    const write = createWriteStream(tempPath);
    writeStream = write;
    tempCreated = true;
    writeDone = new Promise<void>((resolve, reject) => {
      write.on('finish', resolve);
      write.on('error', reject);
    });
    // 提前挂一个兜底，避免写流先报错时产生未处理的 Promise 拒绝
    void writeDone.catch(() => undefined);

    stream.on('data', (chunk: Buffer) => {
      if (fileInfo) fileInfo.size += chunk.length;
    });
    stream.on('limit', () => {
      exceeded = true;
    });
    stream.pipe(write);
  });

  parser.on('error', (error) => {
    if (settled) return;
    settled = true;
    void (async () => {
      await discardWrite();
      if (!aborted) next(error);
    })();
  });

  parser.on('close', () => {
    void (async () => {
      if (settled) return;
      if (aborted) {
        settled = true;
        await discardWrite();
        return;
      }

      try {
        if (uploadError) throw uploadError;
        if (exceeded) {
          writeStream?.destroy();
          if (writeDone) await writeDone.catch(() => undefined);
          throw AppError.badRequest('音频大小超过系统限制');
        }
        if (!fileInfo) throw AppError.badRequest('请选择音频文件');
        if (writeDone) await writeDone;

        const item = await musicService.saveUpload(
          req.user!.id,
          tempPath,
          fileInfo.filename,
          fileInfo.mime,
          fileInfo.size,
          lyrics,
          trackVisibility,
          trackPlaylistId,
        );
        tempCreated = false;
        settled = true;
        res.status(201).json(item);
      } catch (error) {
        settled = true;
        next(error);
      } finally {
        await cleanupTemp();
      }
    })();
  });

  req.pipe(parser);
});
