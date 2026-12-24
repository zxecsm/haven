import { stat } from 'node:fs/promises';

import { parseFile } from 'music-metadata';

import {
  musicRepo,
  type FavoritePlaylistCursor,
  type MusicPlaybackRow,
  type MusicPlaylistRow,
  type MusicRepeat,
  type MusicTrackCursor,
  type MusicTrackRow,
  type MusicTrackSort,
  type MusicVisibility,
  type OwnPlaylistCursor,
  type PublicPlaylistCursor,
} from '../../db/repos/music.repo.js';
import { transaction } from '../../db/client.js';
import { libraryBlobRepo } from '../../db/repos/library.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { isUserDeviceOnline, listUserDevices, publishToUser } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { readImageMeta, normalizeImageMime } from '../../utils/imageMeta.js';
import { pinyinSortKey } from '../../utils/sortKey.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { revokeSharesForTarget } from '../shares/cleanup.js';
import { isSuperadmin } from '../user/roles.js';
import { musicCoverThumbnail } from './thumbnails.js';
import { assertMusicVideoSize, detectMusicVideoMime, normalizeMusicVideoMeta } from './video.js';
import {
  MUSIC_LIMITS,
  assertBatchSize,
  assertCanAddPlaylistTracks,
  assertCanCreatePlaylist,
  assertCanCreateTrack,
  assertCanCreateTracks,
  assertCanFavorite,
  assertCanFavoritePlaylist,
  assertMusicCoverSize,
} from './limits.js';

const AUDIO_EXT = new Set(['mp3', 'flac', 'wav', 'ogg', 'm4a', 'aac', 'opus', 'webm']);

const MIME_EXT: Record<string, string> = {
  'audio/mpeg': 'mp3',
  'audio/mp3': 'mp3',
  'audio/flac': 'flac',
  'audio/x-flac': 'flac',
  'audio/wav': 'wav',
  'audio/x-wav': 'wav',
  'audio/ogg': 'ogg',
  'audio/mp4': 'm4a',
  'audio/aac': 'aac',
  'audio/webm': 'webm',
  'audio/opus': 'opus',
};

const AUDIO_MIME_BY_EXT: Record<string, string> = {
  mp3: 'audio/mpeg',
  flac: 'audio/flac',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  opus: 'audio/opus',
  webm: 'audio/webm',
};

const SAFE_AUDIO_MIME = new Set(Object.values(AUDIO_MIME_BY_EXT));

export interface MusicTrackChanges {
  title?: string;
  artist?: string;
  album?: string;
  lyrics?: string;
  cover?: string;
  visibility?: MusicVisibility;
}

export type MusicRemoteCommand =
  | { type: 'play' | 'pause' | 'toggle' | 'next' | 'previous' | 'sync' }
  | {
      type: 'playTrack';
      trackId: string;
      queue?: string[];
      /** 服务端按 queue 解析好的完整曲目，目标端无需再猜/逐首拉取 */
      queueTracks?: ReturnType<typeof toPublic>[];
    }
  | { type: 'seek'; position: number }
  | { type: 'volume'; volume: number }
  | { type: 'rate'; rate: number }
  | { type: 'repeat'; repeat: MusicRepeat }
  | { type: 'shuffle'; shuffle: boolean }
  | { type: 'playMode'; repeat: MusicRepeat; shuffle: boolean };

/** 播放端心跳间隔 5 秒；留足后台标签页定时器被节流的余量，超时后视为会话已失联 */
const PLAYBACK_STALE_MS = 120_000;

function extensionFor(filename: string, mime: string): string {
  const fromName = filename.split('.').pop()?.toLowerCase() ?? '';
  if (AUDIO_EXT.has(fromName)) return fromName;

  const fromMime = MIME_EXT[mime.split(';')[0]?.trim().toLowerCase() ?? ''];
  if (fromMime) return fromMime;

  throw AppError.badRequest('只支持 mp3/flac/wav/ogg/m4a 等音频格式');
}

function coverExtension(format: string | undefined): string {
  const value = (format ?? '').toLowerCase();
  if (value.includes('png')) return 'png';
  if (value.includes('webp')) return 'webp';
  return 'jpg';
}

function lyricsFromTag(
  tag: NonNullable<Awaited<ReturnType<typeof parseFile>>['common']['lyrics']>[number],
): string {
  if (tag.text?.trim()) return tag.text;
  if (tag.syncText?.length) {
    return tag.syncText
      .map((line) => {
        const ms = line.timestamp && line.timestamp > 0 ? line.timestamp : 0;
        const total = Math.floor(ms / 1000);
        const minutes = String(Math.floor(total / 60)).padStart(2, '0');
        const seconds = String(total % 60).padStart(2, '0');
        const centis = String(Math.floor((ms % 1000) / 10)).padStart(2, '0');
        return `[${minutes}:${seconds}.${centis}]${line.text}`;
      })
      .join('\n');
  }
  return '';
}

/** 音频里可能同时带原文和翻译歌词，按标签顺序合并成同一份 LRC */
function embeddedLyrics(meta: Awaited<ReturnType<typeof parseFile>> | null): string {
  const texts: string[] = [];
  for (const tag of meta?.common.lyrics ?? []) {
    const text = lyricsFromTag(tag).trim();
    if (text && !texts.includes(text)) texts.push(text);
  }
  return texts.join('\n');
}

function userIsSuperadmin(userId: string): boolean {
  return isSuperadmin(userRepo.findById(userId));
}

function canViewTrack(row: MusicTrackRow, userId: string): boolean {
  return row.user_id === userId || row.visibility === 'public' || userIsSuperadmin(userId);
}

function toPublic(row: MusicTrackRow, includeLyrics = false) {
  return {
    id: row.id,
    title: row.title,
    artist: row.artist,
    album: row.album,
    duration: row.duration,
    favorite: row.favorite === 1,
    visibility: row.visibility,
    ownerId: row.user_id,
    ownerName: row.owner_name ?? '',
    ownerUsername: row.owner_username ?? '',
    size: row.size,
    createdAt: row.created_at,
    hasLyrics: row.lyrics.length > 0,
    hasVideo: Boolean(row.video_path),
    videoSize: row.video_size,
    streamUrl: `/api/music/stream/${row.id}`,
    videoUrl: row.video_path ? `/api/music/video/${row.id}?v=${row.video_path.slice(0, 12)}` : '',
    coverUrl: row.cover ? `/api/music/cover/${row.id}?v=${row.updated_at}` : '',
    ...(includeLyrics ? { lyrics: row.lyrics } : {}),
  };
}

function playlistOwnerName(row: MusicPlaylistRow): string {
  if (row.owner_name) return row.owner_name;
  const user = userRepo.findById(row.user_id);
  return user?.display_name || user?.username || '';
}

function toPublicPlaylist(
  row: MusicPlaylistRow,
  trackCount: number,
  extras: {
    favorite?: boolean;
    favoriteCount?: number;
    ownerName?: string;
    ownerUsername?: string;
    cover?: string;
    firstTrackId?: string | null;
  } = {},
) {
  const cover = extras.cover ?? row.cover ?? '';
  const firstTrackId = extras.firstTrackId ?? row.first_track_id ?? null;
  return {
    id: row.id,
    name: row.name,
    visibility: row.visibility,
    ownerId: row.user_id,
    ownerName: extras.ownerName ?? playlistOwnerName(row),
    ownerUsername: extras.ownerUsername ?? row.owner_username ?? '',
    trackCount,
    favorite: extras.favorite ?? row.favorite === 1,
    favoriteCount: extras.favoriteCount ?? row.favorite_count ?? 0,
    // 封面版本直接用内容哈希：歌单内第一首歌换封面后 URL 必然变化，不会命中旧缓存
    coverUrl: cover && firstTrackId ? `/api/music/cover/${firstTrackId}?v=${cover}` : '',
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function requireTrack(id: string): MusicTrackRow {
  const track = musicRepo.findTrack(id);
  if (!track) throw AppError.notFound('音乐不存在');
  return track;
}

function trackScope(scope: string, sort: MusicTrackSort, q?: string, videosOnly = false): string {
  return `music:tracks:${scope}:${sort}:${q?.trim() ?? ''}${videosOnly ? ':video' : ''}`;
}

function readTrackCursor(raw: string, scope: string): MusicTrackCursor {
  const values = decodeCursor(raw, scope);
  if (
    !values ||
    values.length !== 5 ||
    typeof values[0] !== 'number' ||
    typeof values[1] !== 'string' ||
    typeof values[2] !== 'string' ||
    typeof values[3] !== 'string' ||
    typeof values[4] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return {
    createdAt: values[0],
    titleSort: values[1],
    artistSort: values[2],
    albumSort: values[3],
    id: values[4],
  };
}

function trackCursorValues(row: MusicTrackRow): Array<string | number | null> {
  return [row.created_at, row.title_sort, row.artist_sort, row.album_sort, row.id];
}

function playlistCursorScope(q?: string): string {
  return `music:public-playlists:${q?.trim() ?? ''}`;
}

function readPublicPlaylistCursor(raw: string, scope: string): PublicPlaylistCursor {
  const values = decodeCursor(raw, scope);
  if (
    !values ||
    values.length !== 4 ||
    typeof values[0] !== 'number' ||
    typeof values[1] !== 'number' ||
    typeof values[2] !== 'number' ||
    typeof values[3] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return {
    favorite: values[0],
    favoriteCount: values[1],
    updatedAt: values[2],
    id: values[3],
  };
}

function playlistCursorValues(row: MusicPlaylistRow): Array<string | number | null> {
  return [row.favorite ?? 0, row.favorite_count ?? 0, row.updated_at, row.id];
}

function ownPlaylistScope(): string {
  return 'music:playlists';
}

function readOwnPlaylistCursor(raw: string): OwnPlaylistCursor {
  const values = decodeCursor(raw, ownPlaylistScope());
  if (
    !values ||
    values.length !== 3 ||
    typeof values[0] !== 'number' ||
    typeof values[1] !== 'number' ||
    typeof values[2] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { sortOrder: values[0], createdAt: values[1], id: values[2] };
}

function ownPlaylistCursorValues(row: MusicPlaylistRow): Array<string | number | null> {
  return [row.sort_order, row.created_at, row.id];
}

function favoritePlaylistScope(q?: string): string {
  return `music:favorite-playlists:${q?.trim() ?? ''}`;
}

function readFavoritePlaylistCursor(raw: string, scope: string): FavoritePlaylistCursor {
  const values = decodeCursor(raw, scope);
  if (
    !values ||
    values.length !== 2 ||
    typeof values[0] !== 'number' ||
    typeof values[1] !== 'string'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }
  return { updatedAt: values[0], id: values[1] };
}

function favoritePlaylistCursorValues(row: MusicPlaylistRow): Array<string | number | null> {
  return [row.updated_at, row.id];
}

function requireTrackAccess(userId: string, id: string): MusicTrackRow {
  const row = musicRepo.findTrackForViewer(userId, id);
  if (!row || !canViewTrack(row, userId)) throw AppError.notFound('音乐不存在');
  return row;
}

/** 批量按顺序解析当前用户可见的曲目，过滤掉已删除/不可见/不存在的 id */
function resolveTracksForViewer(userId: string, ids: string[]): MusicTrackRow[] {
  if (ids.length === 0) return [];
  const byId = new Map(
    musicRepo.findTracksForViewer(userId, ids).map((row) => [row.id, row] as const),
  );
  return ids
    .map((id) => byId.get(id))
    .filter((row): row is MusicTrackRow => Boolean(row && canViewTrack(row, userId)));
}

/** 封面允许歌曲所有者在回收站中继续读取，音频流仍然只允许正常歌曲 */
function requireTrackCoverAccess(userId: string, id: string): MusicTrackRow {
  const visible = musicRepo.findTrackForViewer(userId, id);
  if (visible && canViewTrack(visible, userId)) return visible;

  const any = musicRepo.findAnyTrack(id);
  if (!any || any.deleted_at == null || any.user_id !== userId) {
    throw AppError.notFound('音乐不存在');
  }
  return any;
}

const COVER_MIME = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/avif',
  'image/gif',
  'image/bmp',
]);

const COVER_EXT_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  webp: 'image/webp',
  avif: 'image/avif',
  gif: 'image/gif',
  bmp: 'image/bmp',
};

async function validateCoverMime(buffer: Buffer, rawMime: string): Promise<string> {
  const meta = await readImageMeta(buffer);
  if (!meta) throw AppError.badRequest('无法识别封面图片');
  const detected = meta.type;

  const type = normalizeImageMime(rawMime);
  const resolved = COVER_MIME.has(type) ? type : COVER_EXT_MIME[detected];
  if (!resolved) throw AppError.badRequest('封面只支持 PNG/JPG/WebP/AVIF/GIF/BMP');
  return resolved;
}

function assertCoverHash(userId: string, hash: string): void {
  if (!libraryService.isBlobHash(hash)) throw AppError.badRequest('封面格式不正确');
  const blob = libraryBlobRepo.findByHash(hash);
  if (!blob || !COVER_MIME.has(blob.mime.toLowerCase())) {
    throw AppError.badRequest('封面必须是图片');
  }
  if (!libraryService.hasRefForUser(userId, hash, ['music_cover'])) {
    throw AppError.badRequest('封面不存在或无权使用');
  }
}

function cleanTrackChanges(userId: string, input: MusicTrackChanges): MusicTrackChanges {
  const result: MusicTrackChanges = {};
  if (input.title !== undefined) {
    const title = input.title.trim().slice(0, 200);
    if (!title) throw AppError.badRequest('标题不能为空');
    result.title = title;
  }
  if (input.artist !== undefined) result.artist = input.artist.trim().slice(0, 200);
  if (input.album !== undefined) result.album = input.album.trim().slice(0, 200);
  if (input.lyrics !== undefined) result.lyrics = input.lyrics.slice(0, 200_000);
  if (input.cover) {
    assertCoverHash(userId, input.cover);
    result.cover = input.cover;
  }
  if (input.visibility !== undefined) {
    if (input.visibility !== 'public' && input.visibility !== 'private') {
      throw AppError.badRequest('歌曲可见性不正确');
    }
    result.visibility = input.visibility;
  }
  return result;
}

function applyCover(
  trackId: string,
  ownerType: string,
  userId: string,
  hash: string,
): Promise<void> {
  return libraryService.setRef(ownerType, trackId, userId, hash);
}

function publishPlaylists(userId: string): void {
  publishToUser(userId, 'music', { type: 'playlists', userId });
}

function publishLibrary(userId: string): void {
  publishToUser(userId, 'music', { type: 'library' });
}

function publishFavorite(userId: string, ids: string[], favorite: boolean): void {
  publishToUser(userId, 'music', { type: 'favorite', ids, favorite });
}

/** 队列上限跟随「播放队列」设置，读写两端保持一致，避免只同步前 500 首 */
function parseQueue(raw: string): string[] {
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!Array.isArray(parsed)) return [];
    return [...new Set(parsed.filter((value): value is string => typeof value === 'string'))].slice(
      0,
      MUSIC_LIMITS.queue,
    );
  } catch {
    return [];
  }
}

function toPublicPlayback(row: MusicPlaybackRow | null, userId: string) {
  const serverNow = nowMs();
  if (!row) {
    return {
      track: null,
      queue: [] as ReturnType<typeof toPublic>[],
      position: 0,
      playing: false,
      repeat: 'all' as MusicRepeat,
      shuffle: false,
      deviceId: '',
      deviceName: '',
      updatedAt: serverNow,
      serverNow,
    };
  }

  const queueRows = resolveTracksForViewer(userId, parseQueue(row.queue));
  const queue = queueRows.map((track) => toPublic(track));
  const current = row.track_id ? musicRepo.findTrackForViewer(userId, row.track_id) : null;
  // 设备异常退出后不再有 5 秒心跳；超时后按暂停处理，避免其它设备看到无限外推的“幽灵播放”
  const playing = row.playing === 1 && serverNow - row.updated_at <= PLAYBACK_STALE_MS;

  return {
    track: current && canViewTrack(current, userId) ? toPublic(current, true) : null,
    queue,
    position: row.position,
    playing,
    repeat: row.repeat,
    shuffle: row.shuffle === 1,
    deviceId: row.device_id,
    deviceName: row.device_name,
    updatedAt: row.updated_at,
    serverNow,
  };
}

/** 歌曲可见性变化后，清理受影响播放队列里的不可见项并广播最新状态 */
function refreshPlaybackAccess(userId: string): void {
  const row = musicRepo.findPlayback(userId);
  if (!row) return;

  const now = nowMs();
  const queueIds = parseQueue(row.queue);
  const queue = resolveTracksForViewer(userId, queueIds).map((track) => track.id);
  const current = row.track_id ? musicRepo.findTrackForViewer(userId, row.track_id) : null;
  const trackAccessible = !row.track_id || Boolean(current && canViewTrack(current, userId));
  const nextTrackId = trackAccessible ? row.track_id : null;
  const freshPlaying = row.playing === 1 && now - row.updated_at <= PLAYBACK_STALE_MS;
  const nextPlaying = trackAccessible && freshPlaying;

  if (queue.length !== queueIds.length || nextTrackId !== row.track_id) {
    musicRepo.savePlayback({
      userId,
      trackId: nextTrackId,
      queue: JSON.stringify(queue),
      position: row.position,
      playing: nextPlaying,
      repeat: row.repeat,
      shuffle: row.shuffle === 1,
      deviceId: row.device_id,
      deviceName: row.device_name,
      now,
    });
  }

  const state = toPublicPlayback(musicRepo.findPlayback(userId), userId);
  publishToUser(userId, 'music', { type: 'playback', state });
}

function refreshPlaybackAccessForTracks(trackIds: string[]): void {
  for (const userId of musicRepo.listPlaybackUsersByTrackIds(trackIds)) {
    refreshPlaybackAccess(userId);
  }
}

/**
 * 歌曲被删除后同步清理所有受影响用户的播放状态：
 * 从队列移除被删歌曲；当前歌曲被删时按原队列顺序接续下一首并保持播放状态。
 * 返回需要广播播放状态的用户 ID。
 */
function removeTracksFromPlayback(trackIds: string[]): string[] {
  const removed = new Set(trackIds.filter(Boolean));
  if (removed.size === 0) return [];
  const users = musicRepo.listPlaybackUsersByTrackIds([...removed]);
  const now = nowMs();
  for (const userId of users) {
    const row = musicRepo.findPlayback(userId);
    if (!row) continue;
    const queueIds = parseQueue(row.queue);
    const nextQueue = queueIds.filter((id) => !removed.has(id));
    const currentRemoved = Boolean(row.track_id && removed.has(row.track_id));
    if (nextQueue.length === queueIds.length && !currentRemoved) continue;

    let nextTrackId = row.track_id;
    let nextPosition = row.position;
    let nextPlaying = row.playing;
    if (currentRemoved) {
      const index = row.track_id ? queueIds.indexOf(row.track_id) : -1;
      let picked: string | null = null;
      for (let i = Math.max(index + 1, 0); i < queueIds.length; i += 1) {
        const id = queueIds[i];
        if (id && !removed.has(id)) {
          picked = id;
          break;
        }
      }
      if (!picked) {
        picked = nextQueue[Math.min(Math.max(index, 0), nextQueue.length - 1)] ?? null;
      }
      const freshPlaying = row.playing === 1 && now - row.updated_at <= PLAYBACK_STALE_MS;
      nextTrackId = picked;
      nextPosition = 0;
      nextPlaying = picked && freshPlaying ? 1 : 0;
    }

    musicRepo.savePlayback({
      userId,
      trackId: nextTrackId,
      queue: JSON.stringify(nextQueue),
      position: nextPosition,
      playing: nextPlaying === 1,
      repeat: row.repeat,
      shuffle: row.shuffle === 1,
      deviceId: row.device_id,
      deviceName: row.device_name,
      now,
    });
  }
  return users;
}

function playlistTracksForViewer(playlist: MusicPlaylistRow, viewerId: string) {
  // 超级管理员查看他人歌单时与歌单所有者视图一致，包含其私密曲目
  if (userIsSuperadmin(viewerId) && playlist.user_id !== viewerId) {
    return musicRepo.listPlaylistTracks(playlist.id, playlist.user_id);
  }
  return musicRepo.listPlaylistTracks(playlist.id, viewerId);
}

/** 当前用户复制这些曲目时真正会新增到音乐库的曲目数（已有/回收站里的同音频会复用） */
function countNewTracksForUser(userId: string, tracks: MusicTrackRow[]): number {
  const seenPaths = new Set<string>();
  let additional = 0;
  for (const track of tracks) {
    if (track.user_id === userId) continue;
    if (seenPaths.has(track.path)) continue;
    seenPaths.add(track.path);
    if (musicRepo.findByOwnerAndPath(userId, track.path)) continue;
    // 回收站中的曲目会恢复而不是新建，已计入 countTracksByOwner
    if (musicRepo.findAnyByOwnerAndPath(userId, track.path)) continue;
    additional += 1;
  }
  return additional;
}

/** 复制一首分享歌曲到当前用户音乐库；已有相同音频时复用 */
async function cloneTrackToUser(
  userId: string,
  track: MusicTrackRow,
): Promise<{ id: string; cloned: boolean }> {
  if (track.user_id === userId) return { id: track.id, cloned: false };
  const existing = musicRepo.findByOwnerAndPath(userId, track.path);
  if (existing) return { id: existing.id, cloned: false };

  const trashed = musicRepo.findAnyByOwnerAndPath(userId, track.path);
  if (trashed) {
    musicRepo.restoreTrack(trashed.id, nowMs());
    musicRepo.updateTrack(
      trashed.id,
      {
        title: track.title,
        artist: track.artist,
        album: track.album,
        lyrics: track.lyrics,
        visibility: 'private',
        titleSort: pinyinSortKey(track.title),
        artistSort: pinyinSortKey(track.artist),
        albumSort: pinyinSortKey(track.album),
      },
      nowMs(),
    );
    return { id: trashed.id, cloned: true };
  }

  assertCanCreateTrack(userId);
  const id = ulid();
  await libraryService.setRef('music', id, userId, track.path);
  if (track.cover) {
    await libraryService.setRef('music_cover', id, userId, track.cover);
  }
  if (track.video_path) {
    await libraryService.setRef('music_video', id, userId, track.video_path);
  }
  musicRepo.createTrack({
    id,
    userId,
    title: track.title,
    artist: track.artist,
    album: track.album,
    duration: track.duration,
    path: track.path,
    cover: track.cover,
    videoPath: track.video_path,
    videoSize: track.video_size,
    lyrics: track.lyrics,
    visibility: 'private',
    size: track.size,
    titleSort: pinyinSortKey(track.title),
    artistSort: pinyinSortKey(track.artist),
    albumSort: pinyinSortKey(track.album),
    now: nowMs(),
  });
  return { id, cloned: true };
}

function normalizeUploadPlaylistId(userId: string, playlistId?: string | null): string | null {
  const id = playlistId?.trim();
  if (!id) return null;
  if (!musicRepo.findPlaylist(userId, id)) throw AppError.notFound('歌单不存在');
  return id;
}

/** 把上传/秒传得到的曲目加入所选歌单；已存在时保持幂等 */
function attachTrackToPlaylist(
  userId: string,
  playlistId: string | null,
  trackId: string,
): boolean {
  if (!playlistId) return false;
  const exists = musicRepo.playlistItemOrder(playlistId).some((item) => item.track_id === trackId);
  if (!exists) assertCanAddPlaylistTracks(playlistId, 1);
  const added = musicRepo.addPlaylistTrack(playlistId, trackId);
  if (added) {
    musicRepo.touchPlaylist(playlistId, nowMs());
    publishPlaylists(userId);
  }
  return added;
}

/** 从文件库 blob 创建当前用户的曲目（正常上传完成和秒传共用） */
async function createTrackFromBlob(
  userId: string,
  blob: { hash: string; size: number; mime: string },
  filename: string,
  lyrics: string,
  visibility: MusicVisibility,
  options: { publishLibrary?: boolean; playlistId?: string | null } = {},
) {
  const playlistId = normalizeUploadPlaylistId(userId, options.playlistId);
  const audioExt = extensionFor(filename, blob.mime);
  const safeAudioMime = AUDIO_MIME_BY_EXT[audioExt] ?? 'audio/mpeg';
  // blob 的 MIME 来自首次入库方（可能是聊天附件等），挂成音频前统一规范为音频类型，
  // 避免秒传把 HTML/SVG 等内容按危险 Content-Type 直接内联播放。
  if (libraryService.blobMime(blob.hash) !== safeAudioMime) {
    libraryService.updateBlobMime(blob.hash, safeAudioMime);
  }

  const id = ulid();
  const now = nowMs();

  let meta: Awaited<ReturnType<typeof parseFile>> | null = null;
  try {
    meta = await parseFile(blobPath(blob.hash), { duration: true });
  } catch {
    meta = null;
  }

  const embedded = embeddedLyrics(meta);
  const lyricsText = lyrics.trim() ? lyrics : embedded;
  const title = (meta?.common.title ?? '').trim().slice(0, 200) || filename.replace(/\.[^.]+$/, '');
  const artist = (meta?.common.artist ?? '').trim().slice(0, 200);
  const album = (meta?.common.album ?? '').trim().slice(0, 200);

  const existing = musicRepo.findByOwnerAndPath(userId, blob.hash);
  if (existing) {
    const current = musicRepo.findTrackForViewer(userId, existing.id) ?? existing;
    attachTrackToPlaylist(userId, playlistId, existing.id);
    return { ...toPublic(current, true), duplicate: true, restored: false };
  }

  // 同内容曲目可能还在回收站，恢复旧记录并更新元数据
  const trashed = musicRepo.findAnyByOwnerAndPath(userId, blob.hash);
  if (trashed) {
    musicRepo.restoreTrack(trashed.id, now);
    musicRepo.updateTrack(
      trashed.id,
      {
        title,
        artist,
        album,
        lyrics: lyricsText.slice(0, 200_000),
        visibility,
        titleSort: pinyinSortKey(title),
        artistSort: pinyinSortKey(artist),
        albumSort: pinyinSortKey(album),
      },
      now,
    );
    attachTrackToPlaylist(userId, playlistId, trashed.id);
    // 曲目恢复后原本关联的歌单曲目数也会变化，始终通知刷新
    publishPlaylists(userId);
    if (options.publishLibrary !== false) publishLibrary(userId);
    const row = musicRepo.findTrackForViewer(userId, trashed.id) ?? trashed;
    return { ...toPublic(row, true), duplicate: true, restored: true };
  }

  assertCanCreateTrack(userId);
  if (playlistId) assertCanAddPlaylistTracks(playlistId, 1);

  await libraryService.setRef('music', id, userId, blob.hash);

  let cover = '';
  const picture = meta?.common.picture?.[0];
  if (picture && picture.data.length > 0 && picture.data.length <= 2 * 1024 * 1024) {
    const coverExt = coverExtension(picture.format);
    const coverMime = coverExt === 'jpg' ? 'image/jpeg' : `image/${coverExt}`;
    const coverStored = await libraryService.storeBuffer(Buffer.from(picture.data), coverMime);
    cover = coverStored.hash;
    await libraryService.setRef('music_cover', id, userId, coverStored.hash);
  }

  musicRepo.createTrack({
    id,
    userId,
    title,
    artist,
    album,
    duration: Number(meta?.format.duration ?? 0) || 0,
    path: blob.hash,
    cover,
    lyrics: lyricsText.slice(0, 200_000),
    visibility,
    size: blob.size,
    titleSort: pinyinSortKey(title),
    artistSort: pinyinSortKey(artist),
    albumSort: pinyinSortKey(album),
    now,
  });

  attachTrackToPlaylist(userId, playlistId, id);
  if (options.publishLibrary !== false) publishLibrary(userId);

  const row = musicRepo.findTrackForViewer(userId, id);
  if (!row) throw new Error('保存音乐失败');
  return { ...toPublic(row, true), duplicate: false, restored: false };
}

export const musicService = {
  list(
    userId: string,
    q?: string,
    scope: 'mine' | 'all' | 'favorites' = 'all',
    page = 1,
    pageSize = 100,
    sort: MusicTrackSort = 'recent',
    rawCursor?: string,
    videosOnly = false,
  ) {
    const includeAll = userIsSuperadmin(userId);
    const scopeKey = trackScope(scope, sort, q, videosOnly);

    const options =
      scope === 'mine'
        ? { ownerId: userId, includeAll: true, videosOnly, q, sort }
        : scope === 'favorites'
          ? { includeAll, favoritesOnly: true, videosOnly, q, sort }
          : { includeAll, videosOnly, q, sort };
    const total = musicRepo.countTracks(userId, options);
    const safePageSize = Math.max(1, Math.min(200, Math.trunc(pageSize)));
    const safePage = Math.max(1, Math.trunc(page));

    if (rawCursor) {
      const cursor = readTrackCursor(rawCursor, scopeKey);
      const pageData = toCursorPage(
        musicRepo.listAfter(userId, options, cursor, safePageSize + 1),
        safePageSize,
        (row) => encodeCursor(scopeKey, trackCursorValues(row)),
      );
      return {
        items: pageData.items.map((row) => toPublic(row)),
        total,
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const offset = (safePage - 1) * safePageSize;
    const rows = musicRepo.listTracks(userId, {
      ...options,
      limit: safePageSize,
      offset,
    });
    const last = rows[rows.length - 1];

    return {
      items: rows.map((row) => toPublic(row)),
      total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < total && last
          ? encodeCursor(scopeKey, trackCursorValues(last))
          : null,
    };
  },

  get(userId: string, id: string) {
    return toPublic(requireTrackAccess(userId, id), true);
  },

  counts(userId: string) {
    const includeAll = userIsSuperadmin(userId);
    return {
      mine: musicRepo.countTracks(userId, { ownerId: userId, includeAll: true }),
      all: musicRepo.countTracks(userId, { includeAll }),
      favorites: musicRepo.countTracks(userId, { includeAll, favoritesOnly: true }),
      videos: musicRepo.countTracks(userId, { includeAll, videosOnly: true }),
      favoritePlaylists: musicRepo.countFavoritePlaylists(userId),
      trashTracks: musicRepo.countTrashTracks(userId),
      trashPlaylists: musicRepo.countTrashPlaylists(userId),
    };
  },

  /** 把别人公开的歌曲复制到自己的音乐库 */
  async savePublicTrack(userId: string, id: string) {
    const track = musicRepo.findTrackForViewer(userId, id);
    if (!track || track.visibility !== 'public' || track.user_id === userId) {
      throw AppError.notFound('歌曲不存在');
    }
    const saved = await cloneTrackToUser(userId, track);
    if (saved.cloned) publishLibrary(userId);
    const row = musicRepo.findTrackForViewer(userId, saved.id);
    if (!row) throw AppError.notFound('歌曲不存在');
    return toPublic(row, true);
  },

  setFavorite(userId: string, id: string, favorite: boolean) {
    requireTrackAccess(userId, id);
    if (favorite && musicRepo.favoriteTrackIds(userId, [id]).length === 0) {
      assertCanFavorite(userId, 1);
    }
    musicRepo.setFavorite(userId, id, favorite, nowMs());
    publishFavorite(userId, [id], favorite);
    return this.get(userId, id);
  },

  playback(userId: string) {
    return toPublicPlayback(musicRepo.findPlayback(userId), userId);
  },

  setPlayback(
    userId: string,
    input: {
      trackId?: string | null;
      queue?: string[];
      position?: number;
      playing?: boolean;
      repeat?: MusicRepeat;
      shuffle?: boolean;
      deviceId: string;
      deviceName?: string;
      claim?: boolean;
    },
  ) {
    if (input.trackId) requireTrackAccess(userId, input.trackId);

    const existing = musicRepo.findPlayback(userId);
    const deviceId = input.deviceId.trim().slice(0, 64);

    // 同一时间只允许一个客户端拥有共享播放会话。
    // 非归属设备的心跳不能覆盖当前会话，只有主动操作（claim）才能抢占。
    if (existing?.device_id && existing.device_id !== deviceId && !input.claim) {
      return toPublicPlayback(existing, userId);
    }

    const trackId = input.trackId === undefined ? (existing?.track_id ?? null) : input.trackId;
    const queue = input.queue
      ? Array.from(
          new Set(
            resolveTracksForViewer(
              userId,
              [...new Set(input.queue)].slice(0, MUSIC_LIMITS.queue),
            ).map((track) => track.id),
          ),
        ).slice(0, MUSIC_LIMITS.queue)
      : parseQueue(existing?.queue ?? '[]');

    const row = musicRepo.savePlayback({
      userId,
      trackId,
      queue: JSON.stringify(queue),
      position: Math.max(0, Math.min(input.position ?? existing?.position ?? 0, 86_400)),
      playing: trackId ? (input.playing ?? existing?.playing === 1) : false,
      repeat: input.repeat ?? existing?.repeat ?? 'all',
      shuffle: input.shuffle ?? existing?.shuffle === 1,
      deviceId,
      deviceName: (input.deviceName ?? existing?.device_name ?? '').trim().slice(0, 64),
      now: nowMs(),
    });

    const state = toPublicPlayback(row, userId);
    publishToUser(userId, 'music', { type: 'playback', state });
    return state;
  },

  devices(userId: string) {
    return listUserDevices(userId);
  },

  remote(
    userId: string,
    input: {
      targetDeviceId: string;
      fromDeviceId: string;
      fromDeviceName?: string;
      command: MusicRemoteCommand;
    },
  ) {
    if (!isUserDeviceOnline(userId, input.targetDeviceId)) {
      throw AppError.conflict('目标客户端不在线');
    }

    if (input.command.type === 'playTrack') {
      const current = requireTrackAccess(userId, input.command.trackId);
      if (input.command.queue) {
        const ids = [...new Set(input.command.queue)].slice(0, MUSIC_LIMITS.queue);
        const rows = resolveTracksForViewer(userId, ids);
        // 确保当前曲目在队列里，目标端可以直接按 queueTracks 恢复完整播放列表
        if (!rows.some((row) => row.id === current.id)) rows.unshift(current);
        input.command = {
          ...input.command,
          queue: rows.map((row) => row.id),
          queueTracks: rows.map((row) => toPublic(row)),
        };
      }
    }

    publishToUser(userId, 'music', {
      type: 'remote',
      targetDeviceId: input.targetDeviceId,
      from: { id: input.fromDeviceId, name: input.fromDeviceName ?? '' },
      command: input.command,
    });
    return { ok: true };
  },

  /** 上传：先落盘，再写入当前用户自己的歌曲条目；文件库按哈希复用 */
  async saveUpload(
    userId: string,
    tempPath: string,
    filename: string,
    mime: string,
    _size: number,
    lyrics: string,
    visibility: MusicVisibility = 'private',
    playlistId?: string | null,
  ) {
    const normalizedPlaylistId = normalizeUploadPlaylistId(userId, playlistId);
    const ext = extensionFor(filename, mime);

    const audioMimeMap: Record<string, string> = {
      mp3: 'audio/mpeg',
      flac: 'audio/flac',
      wav: 'audio/wav',
      ogg: 'audio/ogg',
      m4a: 'audio/mp4',
      aac: 'audio/aac',
      opus: 'audio/opus',
      webm: 'audio/webm',
    };
    const audioMime = mime.split(';')[0]?.trim().toLowerCase().startsWith('audio/')
      ? mime.split(';')[0]!.trim().toLowerCase()
      : (audioMimeMap[ext] ?? 'application/octet-stream');
    const stored = await libraryService.storeTemp(tempPath, audioMime);

    return createTrackFromBlob(
      userId,
      { hash: stored.hash, size: stored.size, mime: audioMime },
      filename,
      lyrics,
      visibility,
      { playlistId: normalizedPlaylistId },
    );
  },

  /** 扫描文件管理器时导入音频：复制进文件库后创建曲目 */
  async importFile(
    userId: string,
    absPath: string,
    filename: string,
    mime: string,
    visibility: MusicVisibility = 'private',
    options: { publishLibrary?: boolean } = {},
  ) {
    const stored = await libraryService.storeFile(absPath, mime);
    return createTrackFromBlob(
      userId,
      { hash: stored.hash, size: stored.size, mime },
      filename,
      '',
      visibility,
      options,
    );
  },

  /** 秒传：blob 已在文件库，解析元数据后创建曲目 */
  instantFromBlob(
    userId: string,
    blob: { hash: string; size: number; mime: string },
    filename: string,
    visibility: MusicVisibility = 'private',
    playlistId?: string | null,
  ) {
    return createTrackFromBlob(userId, blob, filename, '', visibility, { playlistId });
  },

  /** 只能修改自己的歌曲 */
  async update(userId: string, id: string, patch: MusicTrackChanges) {
    const track = requireTrack(id);
    if (track.user_id !== userId) throw AppError.forbidden('只能修改自己的歌曲');

    const changes = cleanTrackChanges(userId, patch);
    if (changes.cover) {
      await applyCover(id, 'music_cover', userId, changes.cover);
    }

    musicRepo.updateTrack(
      id,
      {
        ...(changes.title !== undefined ? { title: changes.title } : {}),
        ...(changes.artist !== undefined ? { artist: changes.artist } : {}),
        ...(changes.album !== undefined ? { album: changes.album } : {}),
        ...(changes.lyrics !== undefined ? { lyrics: changes.lyrics } : {}),
        ...(changes.cover !== undefined ? { cover: changes.cover } : {}),
        ...(changes.visibility !== undefined ? { visibility: changes.visibility } : {}),
        titleSort: pinyinSortKey(changes.title ?? track.title),
        artistSort: pinyinSortKey(changes.artist ?? track.artist),
        albumSort: pinyinSortKey(changes.album ?? track.album),
      },
      nowMs(),
    );
    publishLibrary(userId);
    if (changes.visibility !== undefined && changes.visibility !== track.visibility) {
      refreshPlaybackAccessForTracks([id]);
    }
    const updated = musicRepo.findTrackForViewer(userId, id);
    if (!updated) throw AppError.notFound('音乐不存在');
    return toPublic(updated, true);
  },

  /** 自己编辑时如果同时上传了封面文件 */
  async updateWithCover(
    userId: string,
    id: string,
    patch: MusicTrackChanges,
    cover?: { buffer: Buffer; mime: string },
  ) {
    const track = requireTrack(id);
    if (track.user_id !== userId) throw AppError.forbidden('只能修改自己的歌曲');

    const changes = cleanTrackChanges(userId, patch);
    if (cover && cover.buffer.length > 0) {
      assertMusicCoverSize(cover.buffer.length);
      const coverMime = await validateCoverMime(cover.buffer, cover.mime);
      const stored = await libraryService.storeBuffer(cover.buffer, coverMime);
      await applyCover(id, 'music_cover', userId, stored.hash);
      changes.cover = stored.hash;
    }

    if (Object.keys(changes).length === 0) throw AppError.badRequest('没有需要修改的内容');

    musicRepo.updateTrack(
      id,
      {
        ...(changes.title !== undefined ? { title: changes.title } : {}),
        ...(changes.artist !== undefined ? { artist: changes.artist } : {}),
        ...(changes.album !== undefined ? { album: changes.album } : {}),
        ...(changes.lyrics !== undefined ? { lyrics: changes.lyrics } : {}),
        ...(changes.cover !== undefined ? { cover: changes.cover } : {}),
        ...(changes.visibility !== undefined ? { visibility: changes.visibility } : {}),
        titleSort: pinyinSortKey(changes.title ?? track.title),
        artistSort: pinyinSortKey(changes.artist ?? track.artist),
        albumSort: pinyinSortKey(changes.album ?? track.album),
      },
      nowMs(),
    );
    publishLibrary(userId);
    if (changes.visibility !== undefined && changes.visibility !== track.visibility) {
      refreshPlaybackAccessForTracks([id]);
    }
    const updated = musicRepo.findTrackForViewer(userId, id);
    if (!updated) throw AppError.notFound('音乐不存在');
    return toPublic(updated, true);
  },

  async remove(
    userId: string,
    id: string,
    options: { publishLibrary?: boolean } = {},
  ): Promise<string> {
    const row = requireTrack(id);
    if (row.user_id !== userId && !userIsSuperadmin(userId)) {
      throw AppError.forbidden('只能删除自己的歌曲');
    }

    const playbackUsers = removeTracksFromPlayback([id]);
    musicRepo.softDeleteTrack(id, nowMs());

    for (const playbackUserId of playbackUsers) {
      const state = toPublicPlayback(musicRepo.findPlayback(playbackUserId), playbackUserId);
      publishToUser(playbackUserId, 'music', { type: 'playback', state });
    }

    if (options.publishLibrary !== false) {
      publishLibrary(row.user_id);
      if (row.user_id !== userId) publishLibrary(userId);
    }

    return row.user_id;
  },

  audio(userId: string, id: string): { path: string; filename: string; mime?: string } {
    const row = requireTrackAccess(userId, id);
    if (!libraryService.isBlobHash(row.path)) throw AppError.notFound('音频不存在');
    const mime = libraryService.blobMime(row.path).toLowerCase();
    return {
      path: blobPath(row.path),
      filename: row.path,
      mime: SAFE_AUDIO_MIME.has(mime) ? mime : 'application/octet-stream',
    };
  },

  cover(userId: string, id: string): { path: string; filename: string; mime?: string } {
    const row = requireTrackCoverAccess(userId, id);
    if (!row.cover || !libraryService.isBlobHash(row.cover)) {
      throw AppError.notFound('封面不存在');
    }
    return {
      path: blobPath(row.cover),
      filename: row.cover,
      mime: libraryService.blobMime(row.cover),
    };
  },

  async coverThumbnail(userId: string, id: string, size = 320): Promise<string> {
    const row = requireTrackCoverAccess(userId, id);
    if (!row.cover || !libraryService.isBlobHash(row.cover)) {
      throw AppError.notFound('封面不存在');
    }
    return musicCoverThumbnail(row.cover, size);
  },

  video(userId: string, id: string): { path: string; filename: string; mime?: string } {
    const row = requireTrackAccess(userId, id);
    if (!row.video_path || !libraryService.isBlobHash(row.video_path)) {
      throw AppError.notFound('MV 不存在');
    }
    const mime = libraryService.blobMime(row.video_path).toLowerCase();
    const safeMime = mime === 'video/webm' ? 'video/webm' : 'video/mp4';
    return {
      path: blobPath(row.video_path),
      filename: `${row.title || 'mv'}.${safeMime === 'video/webm' ? 'webm' : 'mp4'}`,
      mime: safeMime,
    };
  },

  /** 初始化上传前的元数据校验，权限和编辑歌曲一致 */
  videoUploadSpec(userId: string, id: string, filename: string, mime: string, size: number) {
    const track = requireTrack(id);
    if (track.user_id !== userId) throw AppError.forbidden('只能给自己的歌曲上传 MV');
    assertMusicVideoSize(size);
    return normalizeMusicVideoMeta(filename, mime);
  },

  /** 上传/替换 MV：只有歌曲作者本人可以操作，权限和编辑歌曲一致 */
  async attachVideo(
    userId: string,
    id: string,
    tempPath: string,
    filename: string,
    mime: string,
    declaredSize: number,
  ) {
    const track = requireTrack(id);
    if (track.user_id !== userId) throw AppError.forbidden('只能给自己的歌曲上传 MV');

    assertMusicVideoSize(declaredSize);
    const info = await stat(tempPath);
    const size = Number(info.size);
    assertMusicVideoSize(size);

    const meta = normalizeMusicVideoMeta(filename, mime);
    const detected = await detectMusicVideoMime(tempPath);
    if (detected !== meta.mime) {
      throw AppError.badRequest('MV 扩展名与文件内容不一致');
    }

    const stored = await libraryService.storeTemp(tempPath, detected);
    const previous = track.video_path ? { path: track.video_path, size: track.video_size } : null;
    const now = nowMs();

    // 先更新歌曲行再改引用：这样 setRef 回收旧 blob 时不会因为歌曲仍指向旧文件而跳过
    musicRepo.setTrackVideo(id, { path: stored.hash, size: stored.size }, now);
    try {
      await libraryService.setRef('music_video', id, userId, stored.hash);
    } catch (error) {
      musicRepo.setTrackVideo(id, previous, nowMs());
      throw error;
    }

    publishLibrary(track.user_id);
    const updated = musicRepo.findTrackForViewer(userId, id);
    if (!updated) throw AppError.notFound('音乐不存在');
    return toPublic(updated, true);
  },

  /** 删除 MV：权限和修改歌曲一致 */
  async removeVideo(userId: string, id: string) {
    const track = requireTrack(id);
    if (track.user_id !== userId) throw AppError.forbidden('只能删除自己歌曲的 MV');

    musicRepo.setTrackVideo(id, null, nowMs());
    await libraryService.removeRef('music_video', id);

    publishLibrary(track.user_id);
    const updated = musicRepo.findTrackForViewer(userId, id);
    if (!updated) throw AppError.notFound('音乐不存在');
    return toPublic(updated, true);
  },

  playlists(userId: string, page = 1, pageSize = 100, rawCursor?: string) {
    const safePageSize = Math.max(1, Math.min(500, Math.trunc(pageSize) || 100));
    const safePage = Math.max(1, Math.trunc(page) || 1);
    const total = musicRepo.countActivePlaylists(userId);
    const scope = ownPlaylistScope();
    const view = (row: MusicPlaylistRow) =>
      toPublicPlaylist(row, row.track_count ?? 0, {
        favorite: row.favorite === 1,
        favoriteCount: row.favorite_count ?? 0,
      });

    if (rawCursor) {
      const cursor = readOwnPlaylistCursor(rawCursor);
      const pageData = toCursorPage(
        musicRepo.listPlaylistsAfter(userId, cursor, safePageSize + 1),
        safePageSize,
        (row) => encodeCursor(scope, ownPlaylistCursorValues(row)),
      );
      return {
        items: pageData.items.map(view),
        total,
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const rows = musicRepo.listPlaylists(userId, safePageSize, (safePage - 1) * safePageSize);
    const last = rows[rows.length - 1];

    return {
      items: rows.map(view),
      total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < total && last
          ? encodeCursor(scope, ownPlaylistCursorValues(last))
          : null,
    };
  },

  createPlaylist(userId: string, name: string, visibility: MusicVisibility = 'private') {
    const trimmed = name.trim().slice(0, 100);
    if (!trimmed) throw AppError.badRequest('歌单名称不能为空');
    if (visibility !== 'public' && visibility !== 'private') {
      throw AppError.badRequest('歌单可见性不正确');
    }
    assertCanCreatePlaylist(userId);
    const row = musicRepo.createPlaylist({
      id: ulid(),
      userId,
      name: trimmed,
      visibility,
      sortOrder: musicRepo.maxPlaylistSortOrder(userId) + 1024,
      now: nowMs(),
    });
    publishPlaylists(userId);
    return toPublicPlaylist(row, 0);
  },

  updatePlaylist(
    userId: string,
    id: string,
    patch: { name?: string; visibility?: MusicVisibility },
  ) {
    const playlist = musicRepo.findPlaylist(userId, id);
    if (!playlist) throw AppError.notFound('歌单不存在');

    const next: { name?: string; visibility?: MusicVisibility } = {};
    if (patch.name !== undefined) {
      const trimmed = patch.name.trim().slice(0, 100);
      if (!trimmed) throw AppError.badRequest('歌单名称不能为空');
      next.name = trimmed;
    }
    if (patch.visibility !== undefined) {
      if (patch.visibility !== 'public' && patch.visibility !== 'private') {
        throw AppError.badRequest('歌单可见性不正确');
      }
      next.visibility = patch.visibility;
    }
    if (Object.keys(next).length === 0) throw AppError.badRequest('没有需要修改的内容');

    const row = musicRepo.updatePlaylist(id, next, nowMs());
    const stats = musicRepo.playlistStats(id);
    publishPlaylists(userId);
    return toPublicPlaylist(row, stats.track_count, {
      favorite: musicRepo.isPlaylistFavorite(userId, id),
      favoriteCount: musicRepo.playlistFavoriteCount(id),
      cover: stats.cover,
      firstTrackId: stats.first_track_id,
    });
  },

  positionPlaylist(
    userId: string,
    id: string,
    input: { beforeId?: string | null; afterId?: string | null },
  ) {
    const playlist = musicRepo.findPlaylist(userId, id);
    if (!playlist) throw AppError.notFound('歌单不存在');

    const anchorId = input.beforeId ?? input.afterId ?? null;
    const anchor = anchorId ? musicRepo.findPlaylist(userId, anchorId) : null;
    if (anchor?.id === id) return toPublicPlaylist(playlist, musicRepo.countPlaylistTracks(id));

    let order = musicRepo.playlistOrder(userId).filter((item) => item.id !== id);
    let sortOrder = musicRepo.maxPlaylistSortOrder(userId) + 1024;

    if (anchor) {
      const insertBefore = Boolean(input.beforeId);
      let index = order.findIndex((item) => item.id === anchor.id);
      if (index < 0) index = order.length;
      if (!insertBefore) index += 1;

      const prev = order[index - 1];
      const next = order[index];
      if (prev && next) {
        const gap = next.sort_order - prev.sort_order;
        if (gap > 1) sortOrder = prev.sort_order + Math.floor(gap / 2);
        else {
          order.forEach((item, itemIndex) => {
            const value = (itemIndex + 1) * 1024;
            musicRepo.setPlaylistSortOrder(item.id, userId, value);
            item.sort_order = value;
          });
          const before = order[index - 1];
          const after = order[index];
          sortOrder = before
            ? before.sort_order +
              Math.floor(((after?.sort_order ?? before.sort_order + 2048) - before.sort_order) / 2)
            : (after?.sort_order ?? 1024) - 1024;
        }
      } else if (prev) {
        sortOrder = prev.sort_order + 1024;
      } else if (next) {
        sortOrder = next.sort_order - 1024;
      }
    }

    musicRepo.setPlaylistSortOrder(id, userId, sortOrder);
    const row = musicRepo.findPlaylist(userId, id) ?? playlist;
    const stats = musicRepo.playlistStats(id);
    publishPlaylists(userId);
    return toPublicPlaylist(row, stats.track_count, {
      favorite: musicRepo.isPlaylistFavorite(userId, id),
      favoriteCount: musicRepo.playlistFavoriteCount(id),
      cover: stats.cover,
      firstTrackId: stats.first_track_id,
    });
  },

  removePlaylist(userId: string, id: string): void {
    const playlist = musicRepo.findPlaylist(userId, id);
    if (!playlist) throw AppError.notFound('歌单不存在');
    musicRepo.softDeletePlaylist(userId, id, nowMs());
    revokeSharesForTarget(userId, 'playlist', id);
    publishPlaylists(userId);
  },

  setPlaylistsVisibility(
    userId: string,
    ids: string[],
    visibility: MusicVisibility,
  ): { updated: number; skipped: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    if (visibility !== 'public' && visibility !== 'private') {
      throw AppError.badRequest('歌单可见性不正确');
    }
    const now = nowMs();
    const result = transaction(() => {
      let updated = 0;
      let skipped = 0;
      for (const id of unique) {
        if (!musicRepo.findPlaylist(userId, id)) {
          skipped += 1;
          continue;
        }
        musicRepo.updatePlaylist(id, { visibility }, now);
        updated += 1;
      }
      return { updated, skipped };
    });
    if (result.updated > 0) publishPlaylists(userId);
    return result;
  },

  removePlaylists(userId: string, ids: string[]): { removed: number; skipped: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const result = transaction(() => {
      let removed = 0;
      let skipped = 0;
      for (const id of unique) {
        if (!musicRepo.findPlaylist(userId, id)) {
          skipped += 1;
          continue;
        }
        musicRepo.softDeletePlaylist(userId, id, nowMs());
        revokeSharesForTarget(userId, 'playlist', id);
        removed += 1;
      }
      return { removed, skipped };
    });
    if (result.removed > 0) publishPlaylists(userId);
    return result;
  },

  trashTracks(userId: string, page = 1, pageSize = 100, rawCursor?: string) {
    const safePageSize = Math.max(1, Math.min(200, Math.trunc(pageSize) || 100));
    const safePage = Math.max(1, Math.trunc(page) || 1);
    const view = (row: MusicTrackRow) => ({ ...toPublic(row), streamUrl: '' });

    if (rawCursor) {
      const values = decodeCursor(rawCursor, 'music:trash-tracks');
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        musicRepo.listTrashTracksAfter(
          userId,
          { deletedAt: values[0], id: values[1] },
          safePageSize + 1,
        ),
        safePageSize,
        (row) => encodeCursor('music:trash-tracks', [row.deleted_at, row.id]),
      );
      return {
        items: pageData.items.map(view),
        total: musicRepo.countTrashTracks(userId),
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const result = musicRepo.listTrashTracks(userId, safePageSize, (safePage - 1) * safePageSize);
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(view),
      total: result.total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < result.total && last
          ? encodeCursor('music:trash-tracks', [last.deleted_at, last.id])
          : null,
    };
  },

  restoreTracks(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const owners = new Set<string>();
    const restored = transaction(() => {
      let count = 0;
      for (const id of unique) {
        const row = musicRepo.findAnyTrack(id);
        if (!row || row.deleted_at == null) continue;
        if (row.user_id !== userId && !userIsSuperadmin(userId)) continue;
        count += musicRepo.restoreTrack(id, nowMs());
        owners.add(row.user_id);
      }
      return count;
    });
    if (restored > 0) {
      owners.add(userId);
      for (const owner of owners) publishLibrary(owner);
    }
    return { restored };
  },

  async purgeTracks(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const removed = transaction(() => {
      const rows: MusicTrackRow[] = [];
      for (const id of unique) {
        const row = musicRepo.findAnyTrack(id);
        if (!row || row.deleted_at == null) continue;
        if (row.user_id !== userId && !userIsSuperadmin(userId)) continue;
        rows.push(row);
      }
      const playbackUsers = removeTracksFromPlayback(rows.map((row) => row.id));
      for (const row of rows) musicRepo.removeTrack(row.id);
      return { rows, playbackUsers };
    });
    for (const row of removed.rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('music', row.id);
      }
      if (row.cover && libraryService.isBlobHash(row.cover)) {
        await libraryService.removeRef('music_cover', row.id);
      }
      if (row.video_path && libraryService.isBlobHash(row.video_path)) {
        await libraryService.removeRef('music_video', row.id);
      }
    }
    for (const playbackUserId of removed.playbackUsers) {
      const state = toPublicPlayback(musicRepo.findPlayback(playbackUserId), playbackUserId);
      publishToUser(playbackUserId, 'music', { type: 'playback', state });
    }
    if (removed.rows.length > 0) publishLibrary(userId);
    return { purged: removed.rows.length };
  },

  async emptyTrackTrash(userId: string) {
    const rows = musicRepo.emptyTrackTrash(userId);
    const playbackUsers = removeTracksFromPlayback(rows.map((row) => row.id));
    for (const row of rows) {
      if (libraryService.isBlobHash(row.path)) {
        await libraryService.removeRef('music', row.id);
      }
      if (row.cover && libraryService.isBlobHash(row.cover)) {
        await libraryService.removeRef('music_cover', row.id);
      }
      if (row.video_path && libraryService.isBlobHash(row.video_path)) {
        await libraryService.removeRef('music_video', row.id);
      }
    }
    for (const playbackUserId of playbackUsers) {
      const state = toPublicPlayback(musicRepo.findPlayback(playbackUserId), playbackUserId);
      publishToUser(playbackUserId, 'music', { type: 'playback', state });
    }
    if (rows.length > 0) publishLibrary(userId);
    return { purged: rows.length };
  },

  trashPlaylists(userId: string, page = 1, pageSize = 100, rawCursor?: string) {
    const safePageSize = Math.max(1, Math.min(200, Math.trunc(pageSize) || 100));
    const safePage = Math.max(1, Math.trunc(page) || 1);
    const view = (row: MusicPlaylistRow) =>
      toPublicPlaylist(row, row.track_count ?? 0, {
        favorite: row.favorite === 1,
        favoriteCount: row.favorite_count,
        ownerName: row.owner_name,
        ownerUsername: row.owner_username,
        cover: row.cover,
        firstTrackId: row.first_track_id,
      });

    if (rawCursor) {
      const values = decodeCursor(rawCursor, 'music:trash-playlists');
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        musicRepo.listTrashPlaylistsAfter(
          userId,
          { deletedAt: values[0], id: values[1] },
          safePageSize + 1,
        ),
        safePageSize,
        (row) => encodeCursor('music:trash-playlists', [row.deleted_at, row.id]),
      );
      return {
        items: pageData.items.map(view),
        total: musicRepo.countTrashPlaylists(userId),
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const result = musicRepo.listTrashPlaylists(
      userId,
      safePageSize,
      (safePage - 1) * safePageSize,
    );
    const last = result.items[result.items.length - 1];
    return {
      items: result.items.map(view),
      total: result.total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < result.total && last
          ? encodeCursor('music:trash-playlists', [last.deleted_at, last.id])
          : null,
    };
  },

  restorePlaylists(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const now = nowMs();
    const owners = new Set<string>();
    const restored = transaction(() => {
      let count = 0;
      for (const id of unique) {
        const row = musicRepo.findAnyPlaylistById(id);
        if (!row || row.deleted_at == null) continue;
        if (row.user_id !== userId && !userIsSuperadmin(userId)) continue;
        count += musicRepo.restorePlaylist(row.user_id, id, now);
        owners.add(row.user_id);
      }
      return count;
    });
    if (restored > 0) {
      owners.add(userId);
      for (const owner of owners) publishPlaylists(owner);
    }
    return { restored };
  },

  purgePlaylists(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const result = transaction(() => {
      let purged = 0;
      for (const id of unique) {
        const row = musicRepo.findAnyPlaylistById(id);
        if (!row || row.deleted_at == null) continue;
        if (row.user_id !== userId && !userIsSuperadmin(userId)) continue;
        musicRepo.removePlaylist(row.user_id, id);
        revokeSharesForTarget(row.user_id, 'playlist', id);
        purged += 1;
      }
      return { purged };
    });
    if (result.purged > 0) publishPlaylists(userId);
    return result;
  },

  emptyPlaylistTrash(userId: string) {
    const rows = musicRepo.emptyPlaylistTrash(userId);
    if (rows.length > 0) publishPlaylists(userId);
    return { purged: rows.length };
  },

  playlist(userId: string, id: string) {
    const playlist = musicRepo.findPlaylistById(id);
    if (!playlist) throw AppError.notFound('歌单不存在');
    if (
      playlist.visibility !== 'public' &&
      playlist.user_id !== userId &&
      !userIsSuperadmin(userId)
    ) {
      throw AppError.notFound('歌单不存在');
    }

    const tracks = playlistTracksForViewer(playlist, userId);
    const summary = toPublicPlaylist(playlist, tracks.length, {
      favorite: musicRepo.isPlaylistFavorite(userId, playlist.id),
      favoriteCount: musicRepo.playlistFavoriteCount(playlist.id),
      ownerName: playlist.owner_name,
      ownerUsername: playlist.owner_username,
      cover: tracks[0]?.cover ?? '',
      firstTrackId: tracks[0]?.id ?? null,
    });
    return { playlist: summary, tracks: tracks.map((row) => toPublic(row)) };
  },

  playlistTracks(userId: string, id: string) {
    return this.playlist(userId, id).tracks;
  },

  /** 扫描等批量置顶场景：为按顺序写入的 count 首新歌预留排序键起点 */
  playlistHeadSortStart(playlistId: string, count: number): number {
    const min = musicRepo.minPlaylistItemSortOrder(playlistId);
    return (min ?? 1024) - Math.max(0, count) * 1024;
  },

  addPlaylistTrack(
    userId: string,
    playlistId: string,
    trackId: string,
    options: { publish?: boolean; sortOrder?: number } = {},
  ) {
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    requireTrackAccess(userId, trackId);
    const exists = musicRepo
      .playlistItemOrder(playlistId)
      .some((item) => item.track_id === trackId);
    if (!exists) assertCanAddPlaylistTracks(playlistId, 1);
    const added = musicRepo.addPlaylistTrack(playlistId, trackId, options.sortOrder) ? 1 : 0;
    if (added > 0) musicRepo.touchPlaylist(playlistId, nowMs());
    if (options.publish !== false) publishPlaylists(userId);
    return { added };
  },

  addPlaylistTracks(userId: string, playlistId: string, trackIds: string[]) {
    const ids = [...new Set(trackIds)];
    assertBatchSize(ids.length);
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    const result = transaction(() => {
      for (const id of ids) requireTrackAccess(userId, id);
      const existing = new Set(
        musicRepo.playlistItemOrder(playlistId).map((item) => item.track_id),
      );
      const fresh = ids.filter((id) => !existing.has(id));
      assertCanAddPlaylistTracks(playlistId, fresh.length);
      const added = musicRepo.addPlaylistTracks(playlistId, fresh);
      if (added > 0) musicRepo.touchPlaylist(playlistId, nowMs());
      return { added, skipped: ids.length - added };
    });
    publishPlaylists(userId);
    return result;
  },

  removePlaylistTrack(userId: string, playlistId: string, trackId: string) {
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    musicRepo.removePlaylistTrack(playlistId, trackId);
    musicRepo.touchPlaylist(playlistId, nowMs());
    publishPlaylists(userId);
    return { ok: true };
  },

  removePlaylistTracks(userId: string, playlistId: string, trackIds: string[]) {
    const ids = [...new Set(trackIds)];
    assertBatchSize(ids.length);
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    const removed = transaction(() => {
      const count = musicRepo.removePlaylistTracks(playlistId, ids);
      if (count > 0) musicRepo.touchPlaylist(playlistId, nowMs());
      return count;
    });
    publishPlaylists(userId);
    return { removed };
  },

  positionPlaylistTrack(
    userId: string,
    playlistId: string,
    trackId: string,
    input: { beforeId?: string | null; afterId?: string | null },
  ) {
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    const order = musicRepo.playlistItemOrder(playlistId);
    if (!order.some((item) => item.track_id === trackId)) {
      throw AppError.notFound('歌曲不在歌单中');
    }
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId === trackId) return { ok: true };
    if (anchorId && !order.some((item) => item.track_id === anchorId)) {
      throw AppError.badRequest('目标歌曲不在歌单中');
    }

    let list = order.filter((item) => item.track_id !== trackId);
    let sortOrder = list.length > 0 ? list[list.length - 1]!.sort_order + 1024 : 1024;

    if (anchorId) {
      const insertBefore = Boolean(input.beforeId);
      let index = list.findIndex((item) => item.track_id === anchorId);
      if (index < 0) index = list.length;
      if (!insertBefore) index += 1;

      const prev = list[index - 1];
      const next = list[index];
      if (prev && next) {
        const gap = next.sort_order - prev.sort_order;
        if (gap > 1) sortOrder = prev.sort_order + Math.floor(gap / 2);
        else {
          list.forEach((item, itemIndex) => {
            const value = (itemIndex + 1) * 1024;
            musicRepo.setPlaylistItemSortOrder(playlistId, item.track_id, value);
            item.sort_order = value;
          });
          const before = list[index - 1];
          const after = list[index];
          sortOrder = before
            ? before.sort_order +
              Math.floor(((after?.sort_order ?? before.sort_order + 2048) - before.sort_order) / 2)
            : (after?.sort_order ?? 1024) - 1024;
        }
      } else if (prev) {
        sortOrder = prev.sort_order + 1024;
      } else if (next) {
        sortOrder = next.sort_order - 1024;
      }
    }

    musicRepo.setPlaylistItemSortOrder(playlistId, trackId, sortOrder);
    musicRepo.touchPlaylist(playlistId, nowMs());
    publishPlaylists(userId);
    return { ok: true };
  },

  /** 批量拖动歌单曲目：ids 的顺序即目标顺序，整批一次事务完成 */
  positionPlaylistTracks(
    userId: string,
    playlistId: string,
    trackIds: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ) {
    const unique = [...new Set(trackIds)];
    assertBatchSize(unique.length);
    const playlist = musicRepo.findPlaylist(userId, playlistId);
    if (!playlist) throw AppError.notFound('歌单不存在');
    const order = musicRepo.playlistItemOrder(playlistId);
    const byId = new Map(order.map((item) => [item.track_id, item]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('歌曲不在歌单中');
    }
    const selected = new Set(unique);
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId && selected.has(anchorId)) return { ok: true };
    if (anchorId && !byId.has(anchorId)) {
      throw AppError.badRequest('目标歌曲不在歌单中');
    }

    const moving = unique.map((id) => byId.get(id)!);
    const rest = order.filter((item) => !selected.has(item.track_id));
    let index = anchorId ? rest.findIndex((item) => item.track_id === anchorId) : rest.length;
    if (anchorId && index < 0) index = rest.length;
    if (input.afterId && anchorId) index += 1;
    rest.splice(index, 0, ...moving);

    transaction(() => {
      rest.forEach((item, itemIndex) => {
        const value = (itemIndex + 1) * 1024;
        if (item.sort_order !== value) {
          musicRepo.setPlaylistItemSortOrder(playlistId, item.track_id, value);
        }
      });
      musicRepo.touchPlaylist(playlistId, nowMs());
    });
    publishPlaylists(userId);
    return { ok: true };
  },

  setTracksFavorite(userId: string, ids: string[], favorite: boolean) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    for (const id of unique) requireTrackAccess(userId, id);
    if (favorite) {
      const existing = new Set(musicRepo.favoriteTrackIds(userId, unique));
      assertCanFavorite(userId, unique.filter((id) => !existing.has(id)).length);
    }
    const now = nowMs();
    transaction(() => {
      for (const id of unique) musicRepo.setFavorite(userId, id, favorite, now);
    });
    publishFavorite(userId, unique, favorite);
    return { updated: unique.length };
  },

  setTracksVisibility(userId: string, ids: string[], visibility: MusicVisibility) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    if (visibility !== 'public' && visibility !== 'private') {
      throw AppError.badRequest('歌曲可见性不正确');
    }
    const now = nowMs();
    const updatedIds: string[] = [];
    transaction(() => {
      for (const id of unique) {
        const track = musicRepo.findTrack(id);
        if (!track || track.user_id !== userId) continue;
        musicRepo.updateTrack(id, { visibility }, now);
        updatedIds.push(id);
      }
    });
    if (updatedIds.length > 0) {
      publishLibrary(userId);
      refreshPlaybackAccessForTracks(updatedIds);
    }
    return { updated: updatedIds.length, skipped: unique.length - updatedIds.length };
  },

  async removeTracks(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const owners = new Set<string>([userId]);
    const now = nowMs();
    const { playbackUsers } = transaction(() => {
      const rows: MusicTrackRow[] = [];
      for (const id of unique) {
        const row = requireTrack(id);
        if (row.user_id !== userId && !userIsSuperadmin(userId)) {
          throw AppError.forbidden('只能删除自己的歌曲');
        }
        rows.push(row);
      }
      const playbackUsers = removeTracksFromPlayback(rows.map((row) => row.id));
      for (const row of rows) {
        owners.add(row.user_id);
        musicRepo.softDeleteTrack(row.id, now);
      }
      return { playbackUsers };
    });
    for (const playbackUserId of playbackUsers) {
      const state = toPublicPlayback(musicRepo.findPlayback(playbackUserId), playbackUserId);
      publishToUser(playbackUserId, 'music', { type: 'playback', state });
    }
    for (const owner of owners) publishLibrary(owner);
    return { removed: unique.length };
  },

  publicPlaylists(userId: string, q?: string, page = 1, pageSize = 20, rawCursor?: string) {
    const safePageSize = Math.max(1, Math.min(100, Math.trunc(pageSize)));
    const safePage = Math.max(1, Math.trunc(page));
    const total = musicRepo.countPublicPlaylists(userId, q);
    const scope = playlistCursorScope(q);
    const view = (row: MusicPlaylistRow) =>
      toPublicPlaylist(row, row.track_count ?? 0, {
        favorite: row.favorite === 1,
        favoriteCount: row.favorite_count,
        ownerName: row.owner_name,
        ownerUsername: row.owner_username,
        cover: row.cover,
        firstTrackId: row.first_track_id,
      });

    if (rawCursor) {
      const cursor = readPublicPlaylistCursor(rawCursor, scope);
      const pageData = toCursorPage(
        musicRepo.listPublicAfter(userId, q, cursor, safePageSize + 1),
        safePageSize,
        (row) => encodeCursor(scope, playlistCursorValues(row)),
      );
      return {
        items: pageData.items.map(view),
        total,
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const rows = musicRepo.listPublicPlaylists(
      userId,
      q,
      safePageSize,
      (safePage - 1) * safePageSize,
    );
    const last = rows[rows.length - 1];

    return {
      items: rows.map(view),
      total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < total && last
          ? encodeCursor(scope, playlistCursorValues(last))
          : null,
    };
  },

  favoritePlaylists(userId: string, q?: string, page = 1, pageSize = 50, rawCursor?: string) {
    const safePageSize = Math.max(1, Math.min(500, Math.trunc(pageSize) || 50));
    const safePage = Math.max(1, Math.trunc(page) || 1);
    const total = musicRepo.countFavoritePlaylists(userId, q);
    const scope = favoritePlaylistScope(q);
    const view = (row: MusicPlaylistRow) =>
      toPublicPlaylist(row, row.track_count ?? 0, {
        favorite: row.favorite === 1,
        favoriteCount: row.favorite_count,
        ownerName: row.owner_name,
        ownerUsername: row.owner_username,
        cover: row.cover,
        firstTrackId: row.first_track_id,
      });

    if (rawCursor) {
      const cursor = readFavoritePlaylistCursor(rawCursor, scope);
      const pageData = toCursorPage(
        musicRepo.listFavoritePlaylistsAfter(userId, q, cursor, safePageSize + 1),
        safePageSize,
        (row) => encodeCursor(scope, favoritePlaylistCursorValues(row)),
      );
      return {
        items: pageData.items.map(view),
        total,
        page: 1,
        pageSize: safePageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const rows = musicRepo.listFavoritePlaylists(
      userId,
      q,
      safePageSize,
      (safePage - 1) * safePageSize,
    );
    const last = rows[rows.length - 1];

    return {
      items: rows.map(view),
      total,
      page: safePage,
      pageSize: safePageSize,
      nextCursor:
        safePage * safePageSize < total && last
          ? encodeCursor(scope, favoritePlaylistCursorValues(last))
          : null,
    };
  },

  favoritePlaylist(userId: string, id: string, favorite: boolean) {
    const playlist = musicRepo.findPlaylistById(id);
    if (!playlist) throw AppError.notFound('歌单不存在');
    if (playlist.visibility !== 'public' && playlist.user_id !== userId) {
      throw AppError.notFound('歌单不存在');
    }
    if (favorite && !musicRepo.isPlaylistFavorite(userId, id)) {
      assertCanFavoritePlaylist(userId);
    }
    musicRepo.setPlaylistFavorite(userId, id, favorite, nowMs());
    publishPlaylists(userId);
    return this.playlist(userId, id).playlist;
  },

  copyPlaylist(userId: string, id: string, name?: string) {
    const source = musicRepo.findPlaylistById(id);
    if (!source) throw AppError.notFound('歌单不存在');
    if (source.visibility !== 'public' && source.user_id !== userId) {
      throw AppError.notFound('歌单不存在');
    }

    const tracks = playlistTracksForViewer(source, userId);
    const trimmed = name?.trim().slice(0, 100) || `${source.name}（副本）`;
    assertCanCreatePlaylist(userId);
    if (tracks.length > MUSIC_LIMITS.playlistTracks) {
      throw AppError.badRequest(`单个歌单最多 ${MUSIC_LIMITS.playlistTracks} 首歌曲`);
    }
    const row = musicRepo.createPlaylist({
      id: ulid(),
      userId,
      name: trimmed,
      visibility: 'private',
      sortOrder: musicRepo.maxPlaylistSortOrder(userId) + 1024,
      now: nowMs(),
    });
    musicRepo.addPlaylistTracks(
      row.id,
      tracks.map((track) => track.id),
    );
    publishPlaylists(userId);
    return toPublicPlaylist(row, tracks.length);
  },

  /** 从分享链接复制歌单；分享已授权时可以复制私有歌曲 */
  async copySharedPlaylist(
    userId: string,
    id: string,
    allowPrivate: boolean,
    name?: string,
    targetPlaylistId?: string,
  ) {
    const source = musicRepo.findPlaylistById(id);
    if (!source) throw AppError.notFound('分享的歌单不存在');
    const tracks = allowPrivate
      ? musicRepo.listPlaylistTracks(source.id, source.user_id)
      : musicRepo.listPlaylistTracks(source.id, '');
    const target = targetPlaylistId ? musicRepo.findPlaylist(userId, targetPlaylistId) : null;
    if (targetPlaylistId && !target) throw AppError.notFound('目标歌单不存在');

    const trimmed = name?.trim().slice(0, 100) || `${source.name}（分享）`;
    if (!target) {
      assertCanCreatePlaylist(userId);
      if (tracks.length > MUSIC_LIMITS.playlistTracks) {
        throw AppError.badRequest(`单个歌单最多 ${MUSIC_LIMITS.playlistTracks} 首歌曲`);
      }
    } else {
      // 先校验容量再克隆，避免目标歌单已满时把歌曲复制进用户曲库后才报错
      assertCanAddPlaylistTracks(target.id, tracks.length);
    }
    // 同样先整体校验曲库容量，避免复制到一半超限留下部分孤儿曲目
    assertCanCreateTracks(userId, countNewTracksForUser(userId, tracks));

    const targetIds: string[] = [];
    const seen = new Set<string>();
    let libraryChanged = false;
    for (const track of tracks) {
      const cloned = await cloneTrackToUser(userId, track);
      libraryChanged ||= cloned.cloned;
      if (!seen.has(cloned.id)) {
        seen.add(cloned.id);
        targetIds.push(cloned.id);
      }
    }

    if (target) {
      assertCanAddPlaylistTracks(target.id, targetIds.length);
      musicRepo.addPlaylistTracks(target.id, targetIds);
      if (libraryChanged) publishLibrary(userId);
      publishPlaylists(userId);
      return toPublicPlaylist(target, musicRepo.countPlaylistTracks(target.id));
    }

    const row = musicRepo.createPlaylist({
      id: ulid(),
      userId,
      name: trimmed,
      visibility: 'private',
      sortOrder: musicRepo.maxPlaylistSortOrder(userId) + 1024,
      now: nowMs(),
    });

    musicRepo.addPlaylistTracks(row.id, targetIds);
    if (libraryChanged) publishLibrary(userId);
    publishPlaylists(userId);
    return toPublicPlaylist(row, targetIds.length);
  },

  /** 保存分享歌单中的单曲到自己的音乐库，可同时加入指定歌单 */
  async saveSharedTrack(
    userId: string,
    sourcePlaylistId: string,
    trackId: string,
    allowPrivate: boolean,
    targetPlaylistId?: string,
  ) {
    const source = musicRepo.findPlaylistById(sourcePlaylistId);
    if (!source) throw AppError.notFound('分享的歌单不存在');
    const tracks = allowPrivate
      ? musicRepo.listPlaylistTracks(source.id, source.user_id)
      : musicRepo.listPlaylistTracks(source.id, '');
    const track = tracks.find((item) => item.id === trackId);
    if (!track) throw AppError.notFound('歌曲不存在');

    // 目标歌单与容量必须在复制曲目之前校验，否则失败时曲库已被改动
    let target: MusicPlaylistRow | null = null;
    if (targetPlaylistId) {
      const found = musicRepo.findPlaylist(userId, targetPlaylistId);
      if (!found) throw AppError.notFound('目标歌单不存在');
      target = found;
      const reusable =
        musicRepo.findByOwnerAndPath(userId, track.path) ??
        musicRepo.findAnyByOwnerAndPath(userId, track.path);
      const alreadyInTarget = Boolean(
        reusable &&
        musicRepo.playlistItemOrder(target.id).some((item) => item.track_id === reusable.id),
      );
      if (!alreadyInTarget) assertCanAddPlaylistTracks(target.id, 1);
    }

    const saved = await cloneTrackToUser(userId, track);
    if (saved.cloned) publishLibrary(userId);

    if (target) {
      musicRepo.addPlaylistTrack(target.id, saved.id);
      publishPlaylists(userId);
    }

    const row = musicRepo.findTrackForViewer(userId, saved.id);
    if (!row) throw AppError.notFound('歌曲不存在');
    return toPublic(row, true);
  },
};
