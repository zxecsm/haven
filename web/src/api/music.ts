import { del, get, patch as httpPatch, post, rawClient } from './http';
import { xhrUpload } from '@/uploads/xhr';
import type {
  MusicDevice,
  MusicPlaybackState,
  MusicPlaylist,
  MusicRemoteCommand,
  MusicRepeat,
  MusicTrack,
  MusicVisibility,
} from '@/types/api';

export interface MusicUpdateInput {
  title?: string;
  artist?: string;
  album?: string;
  lyrics?: string;
  cover?: string;
  visibility?: MusicVisibility;
}

export interface MusicPlaylistDetail {
  playlist: MusicPlaylist;
  tracks: MusicTrack[];
}

export interface MusicPlaybackInput {
  trackId?: string | null;
  queue?: string[];
  position?: number;
  playing?: boolean;
  repeat?: MusicRepeat;
  shuffle?: boolean;
  deviceId: string;
  deviceName?: string;
  claim?: boolean;
}

export interface SubsonicAccountStatus {
  enabled: boolean;
  hasPassword: boolean;
  username: string;
  serverPath: string;
  /** 只有生成/重新生成时返回一次，之后服务端不再保存明文 */
  password?: string;
}

export interface MusicTrackPage {
  items: MusicTrack[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface MusicPlaylistPage {
  items: MusicPlaylist[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export type MusicTrackSort = 'recent' | 'created' | 'title' | 'artist' | 'album';

/**
 * 拉取全部歌单：列表本身分页，但选择器（加入歌单、公开分享）需要完整候选。
 * 歌单数量有服务端上限，正常最多几页。
 */
async function fetchAllPlaylists(): Promise<MusicPlaylist[]> {
  const items: MusicPlaylist[] = [];
  let cursor: string | undefined;
  for (let page = 0; page < 200; page += 1) {
    const result = await get<MusicPlaylistPage>('/music/playlists', {
      pageSize: 500,
      cursor,
    });
    items.push(...result.items);
    if (!result.nextCursor) break;
    cursor = result.nextCursor;
  }
  return items;
}

export const musicApi = {
  list(
    scope: 'mine' | 'all' | 'favorites' = 'all',
    options: {
      q?: string;
      page?: number;
      pageSize?: number;
      sort?: MusicTrackSort;
      cursor?: string;
      /** 只看带 MV 的歌曲 */
      hasVideo?: boolean;
    } = {},
  ): Promise<MusicTrackPage> {
    return get<MusicTrackPage>('/music/tracks', {
      scope,
      q: options.q,
      page: options.page,
      pageSize: options.pageSize,
      sort: options.sort,
      cursor: options.cursor,
      hasVideo: options.hasVideo,
    });
  },

  get(id: string): Promise<MusicTrack> {
    return get<MusicTrack>(`/music/tracks/${id}`);
  },

  counts(): Promise<{
    mine: number;
    all: number;
    favorites: number;
    videos: number;
    favoritePlaylists: number;
    trashTracks: number;
    trashPlaylists: number;
  }> {
    return get<{
      mine: number;
      all: number;
      favorites: number;
      videos: number;
      favoritePlaylists: number;
      trashTracks: number;
      trashPlaylists: number;
    }>('/music/tracks/counts');
  },

  update(id: string, input: MusicUpdateInput): Promise<MusicTrack> {
    return httpPatch<MusicTrack>(`/music/tracks/${id}`, input as Record<string, unknown>);
  },

  saveTrack(id: string): Promise<MusicTrack> {
    return post<MusicTrack>(`/music/tracks/${id}/save`);
  },

  updateWithCover(id: string, input: MusicUpdateInput, cover?: File | null): Promise<MusicTrack> {
    const form = new FormData();
    for (const [key, value] of Object.entries(input)) {
      if (value !== undefined) form.append(key, value);
    }
    if (cover) form.append('cover', cover, cover.name);

    return rawClient<MusicTrack>(`/music/tracks/${id}/edit`, {
      method: 'POST',
      body: form,
    });
  },

  setFavorite(id: string, favorite: boolean): Promise<MusicTrack> {
    return httpPatch<MusicTrack>(`/music/tracks/${id}/favorite`, { favorite });
  },

  playback(): Promise<MusicPlaybackState> {
    // 播放状态属于后台同步，不点亮窗口进度条
    return get<MusicPlaybackState>('/music/playback', undefined, { silent: true });
  },

  setPlayback(input: MusicPlaybackInput): Promise<MusicPlaybackState> {
    return rawClient<MusicPlaybackState>(
      '/music/playback',
      {
        method: 'PUT',
        body: input,
      },
      { silent: true },
    );
  },

  devices(): Promise<MusicDevice[]> {
    // 设备列表随 WebSocket 重连刷新，属于后台同步
    return get<{ items: MusicDevice[] }>('/music/devices', undefined, { silent: true }).then(
      (result) => result.items,
    );
  },

  remote(input: {
    targetDeviceId: string;
    fromDeviceId: string;
    fromDeviceName: string;
    command: MusicRemoteCommand;
  }): Promise<{ ok: boolean }> {
    return rawClient<{ ok: boolean }>(
      '/music/remote',
      {
        method: 'POST',
        body: input,
      },
      { silent: true },
    );
  },

  remove(id: string): Promise<void> {
    return del(`/music/tracks/${id}`);
  },

  removeVideo(id: string): Promise<MusicTrack> {
    return del<MusicTrack>(`/music/tracks/${id}/video`);
  },

  videoLimit(): Promise<{ maxBytes: number }> {
    return get<{ maxBytes: number }>('/music/video-limit');
  },

  playlistPage(
    options: { page?: number; pageSize?: number; cursor?: string } = {},
  ): Promise<MusicPlaylistPage> {
    return get<MusicPlaylistPage>('/music/playlists', {
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
    });
  },

  /** 全量歌单，供「加入歌单」等选择器使用；列表浏览请用 playlistPage 分页 */
  playlists(): Promise<MusicPlaylist[]> {
    return fetchAllPlaylists();
  },

  publicPlaylists(
    options: { q?: string; page?: number; pageSize?: number; cursor?: string } = {},
  ): Promise<MusicPlaylistPage> {
    return get<MusicPlaylistPage>('/music/playlists/public', {
      q: options.q,
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
    });
  },

  favoritePlaylistPage(
    options: { q?: string; page?: number; pageSize?: number; cursor?: string } = {},
  ): Promise<MusicPlaylistPage> {
    return get<MusicPlaylistPage>('/music/playlists/favorites', {
      q: options.q,
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
    });
  },

  createPlaylist(name: string, visibility: MusicVisibility = 'private'): Promise<MusicPlaylist> {
    return post<MusicPlaylist>('/music/playlists', { name, visibility });
  },

  updatePlaylist(
    id: string,
    input: { name?: string; visibility?: MusicVisibility },
  ): Promise<MusicPlaylist> {
    return httpPatch<MusicPlaylist>(`/music/playlists/${id}`, input);
  },

  removePlaylist(id: string): Promise<void> {
    return del(`/music/playlists/${id}`);
  },

  trashPlaylists(page = 1, pageSize = 100, cursor?: string): Promise<MusicPlaylistPage> {
    return get<MusicPlaylistPage>('/music/playlists/trash', { page, pageSize, cursor });
  },

  restorePlaylists(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/music/playlists/trash/restore', { ids });
  },

  purgePlaylists(ids: string[]): Promise<{ purged: number }> {
    return post<{ purged: number }>('/music/playlists/trash/purge', { ids });
  },

  emptyPlaylistTrash(): Promise<{ purged: number }> {
    return del<{ purged: number }>('/music/playlists/trash');
  },

  batchPlaylistVisibility(
    ids: string[],
    visibility: MusicVisibility,
  ): Promise<{ updated: number; skipped: number }> {
    return post<{ updated: number; skipped: number }>('/music/playlists/batch/visibility', {
      ids,
      visibility,
    });
  },

  batchRemovePlaylists(ids: string[]): Promise<{ removed: number; skipped: number }> {
    return post<{ removed: number; skipped: number }>('/music/playlists/batch/delete', { ids });
  },

  playlist(id: string): Promise<MusicPlaylistDetail> {
    return get<MusicPlaylistDetail>(`/music/playlists/${id}`);
  },

  playlistTracks(id: string): Promise<MusicTrack[]> {
    return get<{ items: MusicTrack[] }>(`/music/playlists/${id}/tracks`).then(
      (result) => result.items,
    );
  },

  favoritePlaylist(id: string, favorite: boolean): Promise<MusicPlaylist> {
    return post<MusicPlaylist>(`/music/playlists/${id}/favorite`, { favorite });
  },

  copyPlaylist(id: string, name?: string): Promise<MusicPlaylist> {
    return post<MusicPlaylist>(`/music/playlists/${id}/copy`, { name });
  },

  addToPlaylist(playlistId: string, trackId: string): Promise<{ added: number }> {
    return post<{ added: number }>(`/music/playlists/${playlistId}/tracks`, { trackId });
  },

  addToPlaylistBatch(
    playlistId: string,
    ids: string[],
  ): Promise<{ added: number; skipped: number }> {
    return post<{ added: number; skipped: number }>(`/music/playlists/${playlistId}/tracks/batch`, {
      ids,
    });
  },

  removeFromPlaylist(playlistId: string, trackId: string): Promise<{ ok: boolean }> {
    return del(`/music/playlists/${playlistId}/tracks/${trackId}`).then(() => ({ ok: true }));
  },

  removeFromPlaylistBatch(playlistId: string, ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>(`/music/playlists/${playlistId}/tracks/batch-remove`, {
      ids,
    });
  },

  positionPlaylistTrack(
    playlistId: string,
    trackId: string,
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return httpPatch<{ ok: boolean }>(`/music/playlists/${playlistId}/tracks/${trackId}/position`, {
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  positionPlaylistTracks(
    playlistId: string,
    ids: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return httpPatch<{ ok: boolean }>(`/music/playlists/${playlistId}/tracks/position`, {
      ids,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  positionPlaylist(
    id: string,
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<MusicPlaylist> {
    return httpPatch<MusicPlaylist>(`/music/playlists/${id}/position`, {
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  setTracksFavorite(ids: string[], favorite: boolean): Promise<{ updated: number }> {
    return post<{ updated: number }>('/music/tracks/batch/favorite', { ids, favorite });
  },

  batchTrackVisibility(
    ids: string[],
    visibility: MusicVisibility,
  ): Promise<{ updated: number; skipped: number }> {
    return post<{ updated: number; skipped: number }>('/music/tracks/batch/visibility', {
      ids,
      visibility,
    });
  },

  removeTracks(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/music/tracks/batch/delete', { ids });
  },

  trashTracks(page = 1, pageSize = 100, cursor?: string): Promise<MusicTrackPage> {
    return get<MusicTrackPage>('/music/tracks/trash', { page, pageSize, cursor });
  },

  restoreTracks(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/music/tracks/trash/restore', { ids });
  },

  purgeTracks(ids: string[]): Promise<{ purged: number }> {
    return post<{ purged: number }>('/music/tracks/trash/purge', { ids });
  },

  emptyTrackTrash(): Promise<{ purged: number }> {
    return del<{ purged: number }>('/music/tracks/trash');
  },

  subsonicStatus(): Promise<SubsonicAccountStatus> {
    return get<SubsonicAccountStatus>('/music/subsonic');
  },

  /** 生成或重新生成 Subsonic 密码；明文只在这次响应里返回 */
  createSubsonicPassword(): Promise<SubsonicAccountStatus> {
    return post<SubsonicAccountStatus>('/music/subsonic');
  },

  setSubsonicEnabled(enabled: boolean): Promise<SubsonicAccountStatus> {
    return httpPatch<SubsonicAccountStatus>('/music/subsonic', { enabled });
  },

  removeSubsonicPassword(): Promise<SubsonicAccountStatus> {
    return del<SubsonicAccountStatus>('/music/subsonic');
  },

  /** 上传单个音频；返回上传成功的曲目 */
  upload(
    file: File,
    visibility: MusicVisibility = 'private',
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
    playlistId?: string | null,
  ): Promise<MusicTrack> {
    const form = new FormData();
    form.append('file', file, file.name);
    form.append('visibility', visibility);
    if (playlistId) form.append('playlistId', playlistId);
    return xhrUpload<MusicTrack>('/api/music/upload', form, { signal, onProgress });
  },
};

export interface LyricLine {
  time: number;
  text: string;
  translation: string;
}

/**
 * 解析 LRC，并把相同时间标签的多行归为一句：
 * 第一行是原文，后面的行是翻译。支持一行多个时间标签。
 */
export function parseLyrics(raw: string): LyricLine[] {
  const groups = new Map<string, { time: number; texts: string[] }>();
  const order: string[] = [];
  const linePattern = /\[(\d{1,2}):(\d{2})(?:[.:](\d{1,3}))?\]/g;

  for (const line of raw.split('\n')) {
    const stamps: number[] = [];
    let match: RegExpExecArray | null;
    linePattern.lastIndex = 0;

    while ((match = linePattern.exec(line)) !== null) {
      const minutes = Number(match[1]);
      const seconds = Number(match[2]);
      const fraction = Number((match[3] ?? '0').padEnd(3, '0'));
      stamps.push(minutes * 60 + seconds + fraction / 1000);
    }

    const text = line.replace(linePattern, '').trim();
    if (!text) continue;

    for (const time of stamps) {
      const key = time.toFixed(3);
      let group = groups.get(key);
      if (!group) {
        group = { time, texts: [] };
        groups.set(key, group);
        order.push(key);
      }
      group.texts.push(text);
    }
  }

  return order
    .map((key) => {
      const group = groups.get(key)!;
      return {
        time: group.time,
        text: group.texts[0] as string,
        translation: group.texts.slice(1).join(' '),
      };
    })
    .sort((a, b) => a.time - b.time);
}

export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '0:00';
  const total = Math.floor(seconds);
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, '0')}`;
}
