import { getConfig } from '../../config/index.js';
import { musicRepo } from '../../db/repos/music.repo.js';
import { assertBulkSize, getBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';

export const MUSIC_LIMITS = {
  get tracks() {
    return getConfig().limits.music.tracks;
  },
  get playlists() {
    return getConfig().limits.music.playlists;
  },
  get playlistTracks() {
    return getConfig().limits.music.playlistTracks;
  },
  /** 播放队列上限跟随单歌单上限：从歌单播放时队列最多就是整个歌单 */
  get queue() {
    return getConfig().limits.music.playlistTracks;
  },
  get favorites() {
    return getConfig().limits.music.favorites;
  },
  get favoritePlaylists() {
    return getConfig().limits.music.favoritePlaylists;
  },
  get batch() {
    return getBulkLimit();
  },
};

export function assertCanCreateTrack(userId: string): void {
  assertCanCreateTracks(userId, 1);
}

/** 一次操作会新增多首曲目时先整体校验，避免中途超限留下部分已复制曲目 */
export function assertCanCreateTracks(userId: string, additional: number): void {
  if (additional <= 0) return;
  if (musicRepo.countTracksByOwner(userId) + additional > MUSIC_LIMITS.tracks) {
    throw AppError.badRequest(`音乐数量已达上限（${MUSIC_LIMITS.tracks} 首），请先删除旧歌曲`);
  }
}

export function assertCanCreatePlaylist(userId: string): void {
  if (musicRepo.countPlaylists(userId) >= MUSIC_LIMITS.playlists) {
    throw AppError.badRequest(`歌单数量已达上限（${MUSIC_LIMITS.playlists} 个）`);
  }
}

export function assertCanAddPlaylistTracks(playlistId: string, count: number): void {
  if (count <= 0) return;
  if (musicRepo.countPlaylistTracks(playlistId) + count > MUSIC_LIMITS.playlistTracks) {
    throw AppError.badRequest(`单个歌单最多 ${MUSIC_LIMITS.playlistTracks} 首歌曲`);
  }
}

export function assertCanFavorite(userId: string, additional: number): void {
  if (additional <= 0) return;
  const current = musicRepo.countFavorites(userId);
  if (current + additional > MUSIC_LIMITS.favorites) {
    throw AppError.badRequest(
      `收藏最多 ${MUSIC_LIMITS.favorites} 首歌曲，还可收藏 ${Math.max(
        0,
        MUSIC_LIMITS.favorites - current,
      )} 首`,
    );
  }
}

export function assertCanFavoritePlaylist(userId: string): void {
  const current = musicRepo.countFavoritePlaylists(userId);
  if (current + 1 > MUSIC_LIMITS.favoritePlaylists) {
    throw AppError.badRequest(
      `收藏歌单最多 ${MUSIC_LIMITS.favoritePlaylists} 个，还可收藏 ${Math.max(
        0,
        MUSIC_LIMITS.favoritePlaylists - current,
      )} 个`,
    );
  }
}

export function assertBatchSize(count: number): void {
  assertBulkSize(count, '首歌曲');
}

/** 封面大小上限跟随 uploads.musicCover 动态配置 */
export function musicCoverLimit(): number {
  return getConfig().uploads.musicCover;
}

function formatMb(value: number): string {
  if (value >= 1024 * 1024 * 1024) {
    const gb = value / (1024 * 1024 * 1024);
    return `${Number.isInteger(gb) ? gb : gb.toFixed(1)}GB`;
  }
  const mb = value / (1024 * 1024);
  return `${Number.isInteger(mb) ? mb : mb.toFixed(1)}MB`;
}

export function assertMusicCoverSize(size: number): void {
  const limit = musicCoverLimit();
  if (size > limit) throw AppError.badRequest(`封面不能超过 ${formatMb(limit)}`);
}
