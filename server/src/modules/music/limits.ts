import { getConfig } from '../../config/index.js';
import { musicRepo } from '../../db/repos/music.repo.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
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
    return BATCH_LIMIT;
  },
};

export function assertCanCreateTrack(userId: string): void {
  if (musicRepo.countTracksByOwner(userId) >= MUSIC_LIMITS.tracks) {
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
  if (count > MUSIC_LIMITS.batch) {
    throw AppError.badRequest(`一次最多操作 ${MUSIC_LIMITS.batch} 首歌曲`);
  }
}
