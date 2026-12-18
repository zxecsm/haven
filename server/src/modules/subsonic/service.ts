import { musicRepo, type MusicPlaylistRow, type MusicTrackRow } from '../../db/repos/music.repo.js';
import {
  subsonicRepo,
  type SubsonicAlbumRow,
  type SubsonicArtistRow,
} from '../../db/repos/subsonic.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { libraryService } from '../library/service.js';
import { musicService } from '../music/service.js';
import { MUSIC_LIMITS } from '../music/limits.js';
import type { SubsonicSession } from './auth.js';
import { SUBSONIC_ERROR, SubsonicError } from './envelope.js';
import {
  ROOT_ID,
  albumId,
  artistId,
  parseAlbumId,
  parseArtistId,
  parsePlaylistId,
  parseTrackId,
  playlistId,
  trackId,
} from './ids.js';
import type { SubsonicParams } from './params.js';
import { parseLyrics } from './lyrics.js';

interface Viewer {
  id: string;
  includeAll: boolean;
}

interface FavoriteInfo {
  times: Map<string, number>;
  albums: Map<string, number>;
  artists: Map<string, number>;
}

function viewerOf(session: SubsonicSession): Viewer {
  return { id: session.userId, includeAll: session.includeAll };
}

function notFound(message = '资源不存在'): SubsonicError {
  return new SubsonicError(SUBSONIC_ERROR.notFound, message);
}

function iso(value: number | null | undefined): string | undefined {
  if (!value) return undefined;
  return new Date(value).toISOString();
}

function displayArtist(value: string): string {
  return value.trim() || '未知艺术家';
}

function displayAlbum(value: string): string {
  return value.trim() || '未知专辑';
}

function displayTitle(value: string): string {
  return value.trim() || '(未命名)';
}

function albumKey(artist: string, album: string): string {
  return `${artist}\u0000${album}`;
}

function suffixOf(mime: string): string {
  const value = mime.split(';')[0]?.trim().toLowerCase() ?? '';
  const map: Record<string, string> = {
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
  return map[value] ?? 'mp3';
}

function canView(row: MusicTrackRow, viewer: Viewer): boolean {
  return viewer.includeAll || row.user_id === viewer.id || row.visibility === 'public';
}

function requireTrack(viewer: Viewer, rawId: string): MusicTrackRow {
  const id = parseTrackId(rawId);
  if (!id) throw notFound('歌曲不存在');
  const row = musicRepo.findTrackForViewer(viewer.id, id);
  if (!row || !canView(row, viewer)) throw notFound('歌曲不存在');
  return row;
}

function favoriteInfo(viewer: Viewer): FavoriteInfo {
  const times = subsonicRepo.favoriteTrackTimes(viewer.id);
  const rows = musicRepo.listTracks(viewer.id, {
    includeAll: viewer.includeAll,
    favoritesOnly: true,
  });

  const albums = new Map<string, number>();
  const artists = new Map<string, number>();
  for (const row of rows) {
    const at = times.get(row.id) ?? row.created_at;
    const key = albumKey(row.artist, row.album);
    const current = albums.get(key);
    if (current === undefined || at < current) albums.set(key, at);
    const currentArtist = artists.get(row.artist);
    if (currentArtist === undefined || at < currentArtist) artists.set(row.artist, at);
  }

  return { times, albums, artists };
}

function songPayload(row: MusicTrackRow, favorites: FavoriteInfo): Record<string, unknown> {
  const mime = libraryService.blobMime(row.path);
  const album = albumId(row.artist, row.album);
  const artist = artistId(row.artist);
  const suffix = suffixOf(mime);
  const starred = favorites.times.get(row.id);

  return {
    id: trackId(row.id),
    parent: album,
    isDir: false,
    title: displayTitle(row.title),
    album: displayAlbum(row.album),
    artist: displayArtist(row.artist),
    albumArtist: displayArtist(row.artist),
    coverArt: row.cover ? trackId(row.id) : album,
    size: row.size,
    contentType: mime,
    suffix,
    duration: Math.round(row.duration),
    ...(row.duration > 0
      ? { bitRate: Math.max(1, Math.round((row.size * 8) / row.duration / 1000)) }
      : {}),
    path: `${displayArtist(row.artist)}/${displayAlbum(row.album)}/${displayTitle(row.title)}.${suffix}`,
    playCount: 0,
    created: iso(row.created_at),
    albumId: album,
    artistId: artist,
    type: 'music',
    isVideo: false,
    ...(starred ? { starred: iso(starred) } : {}),
  };
}

function albumPayload(row: SubsonicAlbumRow, favorites: FavoriteInfo): Record<string, unknown> {
  const id = albumId(row.artist, row.album);
  const starred = favorites.albums.get(albumKey(row.artist, row.album));

  return {
    id,
    name: displayAlbum(row.album),
    coverArt: row.cover_track_id ? trackId(row.cover_track_id) : id,
    artist: displayArtist(row.artist),
    artistId: artistId(row.artist),
    songCount: row.song_count,
    duration: Math.round(row.duration),
    created: iso(row.created_at),
    playCount: 0,
    ...(starred ? { starred: iso(starred) } : {}),
  };
}

function albumChildPayload(
  row: SubsonicAlbumRow,
  parent: string,
  favorites: FavoriteInfo,
): Record<string, unknown> {
  const payload = albumPayload(row, favorites);
  return {
    ...payload,
    parent,
    isDir: true,
    title: payload.name,
  };
}

function artistPayload(row: SubsonicArtistRow, favorites: FavoriteInfo): Record<string, unknown> {
  const id = artistId(row.artist);
  const starred = favorites.artists.get(row.artist);
  return {
    id,
    name: displayArtist(row.artist),
    coverArt: row.cover_track_id ? trackId(row.cover_track_id) : id,
    albumCount: row.album_count,
    ...(starred ? { starred: iso(starred) } : {}),
  };
}

function artistChildPayload(row: SubsonicArtistRow, parent: string): Record<string, unknown> {
  return {
    id: artistId(row.artist),
    parent,
    isDir: true,
    title: displayArtist(row.artist),
    albumCount: row.album_count,
    coverArt: row.cover_track_id ? trackId(row.cover_track_id) : artistId(row.artist),
  };
}

function initialOf(sort: string): string {
  const first = [...(sort || '#')][0] ?? '#';
  return /[A-Z0-9]/i.test(first) ? first.toUpperCase() : '#';
}

function indexGroups(
  rows: SubsonicArtistRow[],
  favorites: FavoriteInfo,
): Array<{ name: string; artist: Record<string, unknown>[] }> {
  const groups = new Map<string, Record<string, unknown>[]>();
  for (const row of rows) {
    const letter = initialOf(row.artist_sort || row.artist);
    const list = groups.get(letter) ?? [];
    list.push(artistPayload(row, favorites));
    groups.set(letter, list);
  }
  return [...groups]
    .sort(([a], [b]) => (a === '#' ? 1 : b === '#' ? -1 : a.localeCompare(b)))
    .map(([name, artist]) => ({ name, artist }));
}

function albumSortOf(type: string | null): {
  sort:
    | 'newest'
    | 'recent'
    | 'alphabeticalByName'
    | 'alphabeticalByArtist'
    | 'random'
    | 'starred'
    | 'frequent'
    | 'highest';
  starredOnly: boolean;
  empty: boolean;
} {
  switch (type) {
    case 'alphabeticalByName':
      return { sort: 'alphabeticalByName', starredOnly: false, empty: false };
    case 'alphabeticalByArtist':
      return { sort: 'alphabeticalByArtist', starredOnly: false, empty: false };
    case 'random':
      return { sort: 'random', starredOnly: false, empty: false };
    case 'starred':
      return { sort: 'starred', starredOnly: true, empty: false };
    case 'frequent':
      return { sort: 'frequent', starredOnly: false, empty: false };
    case 'highest':
      return { sort: 'highest', starredOnly: false, empty: false };
    case 'byYear':
    case 'byGenre':
      return { sort: 'newest', starredOnly: false, empty: true };
    default:
      return { sort: 'newest', starredOnly: false, empty: false };
  }
}

function playlistPayload(row: MusicPlaylistRow): Record<string, unknown> {
  const owner = userRepo.findById(row.user_id);
  return {
    id: playlistId(row.id),
    name: row.name,
    comment: '',
    owner: owner?.username ?? '',
    public: row.visibility === 'public',
    songCount: row.track_count ?? 0,
    duration: 0,
    created: iso(row.created_at),
    changed: iso(row.updated_at),
    coverArt: row.first_track_id ? trackId(row.first_track_id) : playlistId(row.id),
  };
}

function playlistTracks(viewer: Viewer, row: MusicPlaylistRow): MusicTrackRow[] {
  if (row.visibility !== 'public' && row.user_id !== viewer.id && !viewer.includeAll) {
    throw notFound('歌单不存在');
  }
  return musicRepo.listPlaylistTracks(row.id, viewer.id);
}

function playlistDetail(
  viewer: Viewer,
  row: MusicPlaylistRow,
  tracks: MusicTrackRow[],
  favorites: FavoriteInfo,
): Record<string, unknown> {
  const owner = userRepo.findById(row.user_id);
  const coverTrack = tracks.find((track) => track.cover);
  return {
    id: playlistId(row.id),
    name: row.name,
    comment: '',
    owner: owner?.username ?? '',
    public: row.visibility === 'public',
    songCount: tracks.length,
    duration: Math.round(tracks.reduce((sum, track) => sum + track.duration, 0)),
    created: iso(row.created_at),
    changed: iso(row.updated_at),
    coverArt: coverTrack ? trackId(coverTrack.id) : playlistId(row.id),
    entry: tracks.map((track) => songPayload(track, favorites)),
  };
}

function requirePlaylist(viewer: Viewer, rawId: string): MusicPlaylistRow {
  const id = parsePlaylistId(rawId);
  if (!id) throw notFound('歌单不存在');
  const row = musicRepo.findPlaylistById(id);
  if (!row) throw notFound('歌单不存在');
  if (row.visibility !== 'public' && row.user_id !== viewer.id && !viewer.includeAll) {
    throw notFound('歌单不存在');
  }
  return row;
}

function addTracksInBatches(userId: string, playlistId: string, ids: string[]): void {
  const batch = MUSIC_LIMITS.batch;
  const unique = [...new Set(ids)];
  // 每次批量添加会整体置顶，从后往前写批次才能保持客户端传入的歌曲顺序
  for (let end = unique.length; end > 0; end -= batch) {
    const start = Math.max(0, end - batch);
    musicService.addPlaylistTracks(userId, playlistId, unique.slice(start, end));
  }
}

function removeTracksInBatches(userId: string, playlistId: string, ids: string[]): void {
  for (let index = 0; index < ids.length; index += MUSIC_LIMITS.batch) {
    musicService.removePlaylistTracks(
      userId,
      playlistId,
      ids.slice(index, index + MUSIC_LIMITS.batch),
    );
  }
}

function collectTrackIds(params: SubsonicParams, viewer: Viewer): string[] {
  const ids = new Set<string>();

  for (const raw of params.getAll('id')) {
    const id = parseTrackId(raw);
    if (id) ids.add(id);
  }

  for (const raw of params.getAll('albumId')) {
    const parsed = parseAlbumId(raw);
    if (!parsed) continue;
    for (const row of musicRepo.listTracks(viewer.id, {
      includeAll: viewer.includeAll,
      artist: parsed.artist,
      album: parsed.album,
      limit: 200,
    })) {
      ids.add(row.id);
    }
  }

  for (const raw of params.getAll('artistId')) {
    const artist = parseArtistId(raw);
    if (!artist) continue;
    for (const row of musicRepo.listTracks(viewer.id, {
      includeAll: viewer.includeAll,
      artist,
      limit: 200,
    })) {
      ids.add(row.id);
    }
  }

  return [...ids].slice(0, MUSIC_LIMITS.batch);
}

function coverTrackForId(viewer: Viewer, rawId: string): MusicTrackRow {
  const track = parseTrackId(rawId);
  if (track) return requireTrack(viewer, rawId);

  const album = parseAlbumId(rawId);
  if (album) {
    const rows = musicRepo.listTracks(viewer.id, {
      includeAll: viewer.includeAll,
      artist: album.artist,
      album: album.album,
    });
    const withCover = rows.find((row) => row.cover);
    if (!withCover) throw notFound('封面不存在');
    return withCover;
  }

  const artist = parseArtistId(rawId);
  if (artist !== null) {
    const rows = musicRepo.listTracks(viewer.id, {
      includeAll: viewer.includeAll,
      artist,
    });
    const withCover = rows.find((row) => row.cover);
    if (!withCover) throw notFound('封面不存在');
    return withCover;
  }

  const playlist = parsePlaylistId(rawId);
  if (playlist) {
    const row = requirePlaylist(viewer, rawId);
    const rows = playlistTracks(viewer, row);
    const withCover = rows.find((track) => track.cover);
    if (!withCover) throw notFound('封面不存在');
    return withCover;
  }

  throw notFound('封面不存在');
}

export const subsonicService = {
  ping(): Record<string, unknown> {
    return {};
  },

  getLicense(): Record<string, unknown> {
    return { license: { valid: true, email: '', licenseExpires: '' } };
  },

  getMusicFolders(): Record<string, unknown> {
    return {
      musicFolders: {
        musicFolder: [{ id: ROOT_ID, name: '音乐库' }],
      },
    };
  },

  getArtists(session: SubsonicSession): Record<string, unknown> {
    const viewer = viewerOf(session);
    const favorites = favoriteInfo(viewer);
    const rows = subsonicRepo.listArtists(viewer.id, { includeAll: viewer.includeAll });
    return {
      artists: {
        ignoredArticles: '',
        index: indexGroups(rows, favorites),
      },
    };
  },

  getIndexes(session: SubsonicSession): Record<string, unknown> {
    const viewer = viewerOf(session);
    const favorites = favoriteInfo(viewer);
    const rows = subsonicRepo.listArtists(viewer.id, { includeAll: viewer.includeAll });
    return {
      indexes: {
        ignoredArticles: '',
        index: indexGroups(rows, favorites),
      },
    };
  },

  getArtist(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const artist = parseArtistId(raw);
    if (artist === null) throw notFound('艺人不存在');

    const viewer = viewerOf(session);
    const row = subsonicRepo.findArtist(viewer.id, artist, viewer.includeAll);
    if (!row) throw notFound('艺人不存在');

    const favorites = favoriteInfo(viewer);
    const albums = subsonicRepo.listAlbums(viewer.id, {
      includeAll: viewer.includeAll,
      artist,
      limit: 10_000,
    });

    return {
      artist: {
        ...artistPayload(row, favorites),
        album: albums.map((album) => albumPayload(album, favorites)),
      },
    };
  },

  getAlbum(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const parsed = parseAlbumId(raw);
    if (!parsed) throw notFound('专辑不存在');

    const viewer = viewerOf(session);
    const row = subsonicRepo.findAlbum(viewer.id, parsed.artist, parsed.album, viewer.includeAll);
    if (!row) throw notFound('专辑不存在');

    const favorites = favoriteInfo(viewer);
    const tracks = musicRepo.listAlbumTracks(viewer.id, {
      includeAll: viewer.includeAll,
      artist: parsed.artist,
      album: parsed.album,
    });

    return {
      album: {
        ...albumPayload(row, favorites),
        song: tracks.map((track) => songPayload(track, favorites)),
      },
    };
  },

  getAlbumList(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const type = params.get('type');
    const { sort, starredOnly, empty } = albumSortOf(type);
    if (empty) return { albumList: { album: [] } };

    const size = params.int('size', 10, 1, 500);
    const offset = params.int('offset', 0, 0, 100_000);
    const rows = subsonicRepo.listAlbums(viewer.id, {
      includeAll: viewer.includeAll,
      sort,
      starredOnly,
      limit: size,
      offset,
    });
    const favorites = favoriteInfo(viewer);

    return {
      albumList: {
        album: rows.map((row) => albumChildPayload(row, ROOT_ID, favorites)),
      },
    };
  },

  getAlbumList2(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const type = params.get('type');
    const { sort, starredOnly, empty } = albumSortOf(type);
    if (empty) return { albumList2: { album: [] } };

    const size = params.int('size', 10, 1, 500);
    const offset = params.int('offset', 0, 0, 100_000);
    const rows = subsonicRepo.listAlbums(viewer.id, {
      includeAll: viewer.includeAll,
      sort,
      starredOnly,
      limit: size,
      offset,
    });
    const favorites = favoriteInfo(viewer);

    return {
      albumList2: {
        album: rows.map((row) => albumPayload(row, favorites)),
      },
    };
  },

  getMusicDirectory(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id') ?? ROOT_ID;
    const viewer = viewerOf(session);
    const favorites = favoriteInfo(viewer);

    if (raw === ROOT_ID || raw === '1' || raw === '') {
      const artists = subsonicRepo.listArtists(viewer.id, { includeAll: viewer.includeAll });
      return {
        directory: {
          id: ROOT_ID,
          name: '音乐库',
          child: artists.map((row) => artistChildPayload(row, ROOT_ID)),
        },
      };
    }

    const artist = parseArtistId(raw);
    if (artist !== null) {
      const row = subsonicRepo.findArtist(viewer.id, artist, viewer.includeAll);
      if (!row) throw notFound('艺人不存在');
      const albums = subsonicRepo.listAlbums(viewer.id, {
        includeAll: viewer.includeAll,
        artist,
        limit: 10_000,
      });
      return {
        directory: {
          id: artistId(artist),
          parent: ROOT_ID,
          name: displayArtist(artist),
          child: albums.map((album) => albumChildPayload(album, artistId(artist), favorites)),
        },
      };
    }

    const album = parseAlbumId(raw);
    if (album) {
      const row = subsonicRepo.findAlbum(viewer.id, album.artist, album.album, viewer.includeAll);
      if (!row) throw notFound('专辑不存在');
      const tracks = musicRepo.listAlbumTracks(viewer.id, {
        includeAll: viewer.includeAll,
        artist: album.artist,
        album: album.album,
      });
      return {
        directory: {
          id: albumId(album.artist, album.album),
          parent: artistId(album.artist),
          name: displayAlbum(album.album),
          child: tracks.map((track) => songPayload(track, favorites)),
        },
      };
    }

    throw notFound('目录不存在');
  },

  getSong(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const viewer = viewerOf(session);
    const track = requireTrack(viewer, raw);
    const favorites = favoriteInfo(viewer);
    return { song: songPayload(track, favorites) };
  },

  search(
    session: SubsonicSession,
    params: SubsonicParams,
    shape: 'search' | 'search2' | 'search3',
  ): Record<string, unknown> {
    const viewer = viewerOf(session);
    const query = (params.get('query') ?? '').trim();
    if (!query) {
      const empty = { artist: [], album: [], song: [] };
      return {
        [shape === 'search3'
          ? 'searchResult3'
          : shape === 'search2'
            ? 'searchResult2'
            : 'searchResult']: empty,
      };
    }

    const songCount = params.int('songCount', 20, 0, 500);
    const songOffset = params.int('songOffset', 0, 0, 100_000);
    const albumCount = params.int('albumCount', 20, 0, 500);
    const albumOffset = params.int('albumOffset', 0, 0, 100_000);
    const artistCount = params.int('artistCount', 20, 0, 500);
    const artistOffset = params.int('artistOffset', 0, 0, 100_000);

    const favorites = favoriteInfo(viewer);
    const tracks =
      songCount > 0
        ? musicRepo.listTracks(viewer.id, {
            includeAll: viewer.includeAll,
            q: query,
            limit: songCount,
            offset: songOffset,
          })
        : [];
    const albums =
      albumCount > 0
        ? subsonicRepo.listAlbums(viewer.id, {
            includeAll: viewer.includeAll,
            q: query,
            sort: 'alphabeticalByName',
            limit: albumCount,
            offset: albumOffset,
          })
        : [];
    const artists =
      artistCount > 0
        ? subsonicRepo
            .listArtists(viewer.id, { includeAll: viewer.includeAll, q: query })
            .slice(artistOffset, artistOffset + artistCount)
        : [];

    const payload = {
      artist: artists.map((row) => artistPayload(row, favorites)),
      album: albums.map((row) => albumPayload(row, favorites)),
      song: tracks.map((track) => songPayload(track, favorites)),
    };

    const key =
      shape === 'search3'
        ? 'searchResult3'
        : shape === 'search2'
          ? 'searchResult2'
          : 'searchResult';
    return { [key]: payload };
  },

  getRandomSongs(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const size = params.int('size', 10, 1, 500);
    const favorites = favoriteInfo(viewer);
    const tracks = musicRepo.randomTracks(viewer.id, { includeAll: viewer.includeAll }, size);
    return { randomSongs: { song: tracks.map((track) => songPayload(track, favorites)) } };
  },

  getStarred(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    return subsonicService.getStarred2(session, params, 'starred');
  },

  getStarred2(
    session: SubsonicSession,
    _params: SubsonicParams,
    key = 'starred2',
  ): Record<string, unknown> {
    const viewer = viewerOf(session);
    const favorites = favoriteInfo(viewer);
    const tracks = musicRepo.listTracks(viewer.id, {
      includeAll: viewer.includeAll,
      favoritesOnly: true,
    });
    const albums = subsonicRepo.listAlbums(viewer.id, {
      includeAll: viewer.includeAll,
      starredOnly: true,
      limit: 500,
    });
    const artists = subsonicRepo
      .listArtists(viewer.id, { includeAll: viewer.includeAll })
      .filter((row) => favorites.artists.has(row.artist));

    return {
      [key]: {
        artist: artists.map((row) => artistPayload(row, favorites)),
        album: albums.map((row) => albumPayload(row, favorites)),
        song: tracks.map((track) => songPayload(track, favorites)),
      },
    };
  },

  setStar(
    session: SubsonicSession,
    params: SubsonicParams,
    favorite: boolean,
  ): Record<string, unknown> {
    const viewer = viewerOf(session);
    const ids = collectTrackIds(params, viewer);
    for (const id of ids) {
      try {
        musicService.setFavorite(viewer.id, id, favorite);
      } catch {
        // 单曲不可见或收藏已达上限时跳过，其余 id 继续处理。
      }
    }
    return {};
  },

  setRating(): Record<string, unknown> {
    return {};
  },

  scrobble(): Record<string, unknown> {
    return {};
  },

  getPlaylists(session: SubsonicSession): Record<string, unknown> {
    const viewer = viewerOf(session);
    const rows = musicRepo.listPlaylists(viewer.id, 500);
    return { playlists: { playlist: rows.map(playlistPayload) } };
  },

  getPlaylist(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const viewer = viewerOf(session);
    const row = requirePlaylist(viewer, raw);
    const tracks = playlistTracks(viewer, row);
    const favorites = favoriteInfo(viewer);
    return { playlist: playlistDetail(viewer, row, tracks, favorites) };
  },

  createPlaylist(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const existing = params.get('playlistId');
    const name = (params.get('name') ?? '').trim();
    const visibility: 'public' | 'private' = params.bool('public', false) ? 'public' : 'private';
    const songIds = params
      .getAll('songId')
      .map((raw) => parseTrackId(raw))
      .filter((id): id is string => id !== null);

    let playlist: MusicPlaylistRow;
    if (existing) {
      const row = requirePlaylist(viewer, existing);
      if (row.user_id !== viewer.id) throw notFound('歌单不存在');
      if (name || params.has('public')) {
        musicService.updatePlaylist(viewer.id, row.id, {
          ...(name ? { name } : {}),
          ...(params.has('public') ? { visibility } : {}),
        });
      }
      if (songIds.length > 0) addTracksInBatches(viewer.id, row.id, songIds);
      const refreshed = musicRepo.findPlaylistById(row.id);
      if (!refreshed) throw notFound('歌单不存在');
      playlist = refreshed;
    } else {
      if (!name) {
        throw new SubsonicError(
          SUBSONIC_ERROR.missingParameter,
          'Required parameter is missing: name',
        );
      }
      const created = musicService.createPlaylist(viewer.id, name, visibility);
      if (songIds.length > 0) addTracksInBatches(viewer.id, created.id, songIds);
      const refreshed = musicRepo.findPlaylistById(created.id);
      if (!refreshed) throw notFound('歌单不存在');
      playlist = refreshed;
    }

    const tracks = musicRepo.listPlaylistTracks(playlist.id, viewer.id);
    const favorites = favoriteInfo(viewer);
    return { playlist: playlistDetail(viewer, playlist, tracks, favorites) };
  },

  updatePlaylist(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const raw = params.get('playlistId');
    if (!raw)
      throw new SubsonicError(
        SUBSONIC_ERROR.missingParameter,
        'Required parameter is missing: playlistId',
      );
    const row = requirePlaylist(viewer, raw);
    if (row.user_id !== viewer.id) throw notFound('歌单不存在');

    const name = (params.get('name') ?? '').trim();
    const patch: { name?: string; visibility?: 'public' | 'private' } = {};
    if (name) patch.name = name;
    if (params.has('public'))
      patch.visibility = params.bool('public', false) ? 'public' : 'private';
    if (Object.keys(patch).length > 0) {
      musicService.updatePlaylist(viewer.id, row.id, patch);
    }

    const add = params
      .getAll('songIdToAdd')
      .map((item) => parseTrackId(item))
      .filter((id): id is string => id !== null);
    if (add.length > 0) addTracksInBatches(viewer.id, row.id, add);

    const removeIndexes = params
      .getAll('songIndexToRemove')
      .map((item) => Number(item))
      .filter((value) => Number.isInteger(value) && value >= 0)
      .sort((a, b) => b - a);
    if (removeIndexes.length > 0) {
      const order = musicRepo.playlistItemOrder(row.id);
      const removeIds = [
        ...new Set(
          removeIndexes
            .map((index) => order[index]?.track_id)
            .filter((id): id is string => typeof id === 'string'),
        ),
      ];
      if (removeIds.length > 0) removeTracksInBatches(viewer.id, row.id, removeIds);
    }

    return {};
  },

  deletePlaylist(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const viewer = viewerOf(session);
    const row = requirePlaylist(viewer, raw);
    if (row.user_id !== viewer.id) throw notFound('歌单不存在');
    musicService.removePlaylist(viewer.id, row.id);
    return {};
  },

  getLyrics(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const rawId = params.get('id');
    let row: MusicTrackRow | null = null;

    if (rawId) {
      row = requireTrack(viewer, rawId);
    } else {
      const artist = params.get('artist') ?? '';
      const title = params.get('title') ?? '';
      if (!artist && !title) {
        throw new SubsonicError(
          SUBSONIC_ERROR.missingParameter,
          'Required parameter is missing: artist or title',
        );
      }
      const rows = musicRepo.listTracks(viewer.id, {
        includeAll: viewer.includeAll,
        artist: artist || undefined,
        q: !artist && title ? title : undefined,
        limit: 200,
      });
      row = rows.find((item) => !title || item.title.toLowerCase() === title.toLowerCase()) ?? null;
    }

    if (!row || !row.lyrics.trim()) throw notFound('歌词不存在');
    return {
      lyrics: {
        artist: displayArtist(row.artist),
        title: displayTitle(row.title),
        value: row.lyrics,
      },
    };
  },

  getLyricsBySongId(session: SubsonicSession, params: SubsonicParams): Record<string, unknown> {
    const viewer = viewerOf(session);
    const raw = params.get('id');
    if (!raw)
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    const row = requireTrack(viewer, raw);
    if (!row.lyrics.trim()) throw notFound('歌词不存在');

    const parsed = parseLyrics(row.lyrics);
    return {
      lyricsList: {
        structuredLyrics: [
          {
            displayArtist: displayArtist(row.artist),
            displayTitle: displayTitle(row.title),
            lang: 'und',
            synced: parsed.synced,
            line: parsed.lines.map((line) =>
              parsed.synced ? { start: line.start ?? 0, value: line.value } : { value: line.value },
            ),
          },
        ],
      },
    };
  },

  getScanStatus(session: SubsonicSession): Record<string, unknown> {
    const viewer = viewerOf(session);
    return {
      scanStatus: {
        scanning: false,
        count: musicRepo.countTracks(viewer.id, { includeAll: viewer.includeAll }),
      },
    };
  },

  startScan(session: SubsonicSession): Record<string, unknown> {
    return subsonicService.getScanStatus(session);
  },

  getGenres(): Record<string, unknown> {
    return { genres: { genre: [] } };
  },

  getSongsByGenre(): Record<string, unknown> {
    return { songsByGenre: { song: [] } };
  },

  getNowPlaying(): Record<string, unknown> {
    return { nowPlaying: { entry: [] } };
  },

  getPlayQueue(): Record<string, unknown> {
    return { playQueue: { entry: [], current: '', position: 0 } };
  },

  savePlayQueue(): Record<string, unknown> {
    return {};
  },

  getBookmarks(): Record<string, unknown> {
    return { bookmarks: { bookmark: [] } };
  },

  createBookmark(): Record<string, unknown> {
    return {};
  },

  deleteBookmark(): Record<string, unknown> {
    return {};
  },

  getUser(session: SubsonicSession): Record<string, unknown> {
    const admin = session.row.is_superadmin === 1 || session.row.role === 'admin';
    return {
      user: {
        username: session.username,
        email: '',
        scrobblingEnabled: false,
        adminRole: admin,
        settingsRole: admin,
        downloadRole: true,
        uploadRole: true,
        playlistRole: true,
        coverArtRole: true,
        commentRole: false,
        podcastRole: false,
        shareRole: false,
        videoConversionRole: false,
        avatarVersion: 0,
      },
    };
  },

  getUsers(session: SubsonicSession): Record<string, unknown> {
    return { users: { user: [subsonicService.getUser(session).user] } };
  },

  getOpenSubsonicExtensions(): Record<string, unknown> {
    // 声明 songLyrics 后，Symfonium / Feishin 等客户端才会调用
    // getLyricsBySongId 拿带时间轴的逐行歌词，而不是退回纯文本的 getLyrics。
    return {
      openSubsonicExtensions: [{ name: 'songLyrics', versions: [1] }],
    };
  },

  streamFile(
    session: SubsonicSession,
    rawId: string,
  ): { path: string; filename: string; mime?: string; downloadName: string } {
    const viewer = viewerOf(session);
    const row = requireTrack(viewer, rawId);
    const file = musicService.audio(session.userId, row.id);
    const mime = file.mime ?? libraryService.blobMime(row.path);
    return {
      ...file,
      mime,
      downloadName: `${displayTitle(row.title)}.${suffixOf(mime)}`,
    };
  },

  coverFile(
    session: SubsonicSession,
    rawId: string,
  ): { path: string; filename: string; mime?: string } {
    const viewer = viewerOf(session);
    const row = coverTrackForId(viewer, rawId);
    return musicService.cover(session.userId, row.id);
  },

  /**
   * 图片加载器经常不会带 u/t/s（尤其客户端内置的封面组件）。
   * 匿名只允许访问公开歌曲的封面：私有歌曲、私有歌单仍然会 404。
   */
  coverFileAnon(rawId: string): { path: string; filename: string; mime?: string } {
    const viewer: Viewer = { id: '', includeAll: false };
    const row = coverTrackForId(viewer, rawId);
    return musicService.cover('', row.id);
  },

  requireTrack,
  coverTrackForId,
};
