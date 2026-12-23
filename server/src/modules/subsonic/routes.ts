import { Router, type Request, type Response } from 'express';
import { rateLimit } from 'express-rate-limit';

import { getConfig } from '../../config/index.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { logger } from '../../utils/logger.js';
import { avatarService } from '../user/avatar.js';
import { authenticate, type SubsonicSession } from './auth.js';
import {
  SUBSONIC_ERROR,
  SubsonicError,
  failed,
  ok,
  parseFormat,
  render,
  type SubsonicFormat,
} from './envelope.js';
import { SubsonicParams } from './params.js';
import { subsonicService } from './service.js';

type Handler = (session: SubsonicSession, params: SubsonicParams) => Record<string, unknown>;

const handlers: Record<string, Handler> = {
  ping: () => subsonicService.ping(),
  getlicense: () => subsonicService.getLicense(),
  getmusicfolders: () => subsonicService.getMusicFolders(),

  getartists: (session) => subsonicService.getArtists(session),
  getindexes: (session) => subsonicService.getIndexes(session),
  getartist: (session, params) => subsonicService.getArtist(session, params),
  getalbum: (session, params) => subsonicService.getAlbum(session, params),
  getalbumlist: (session, params) => subsonicService.getAlbumList(session, params),
  getalbumlist2: (session, params) => subsonicService.getAlbumList2(session, params),
  getmusicdirectory: (session, params) => subsonicService.getMusicDirectory(session, params),
  getsong: (session, params) => subsonicService.getSong(session, params),

  search: (session, params) => subsonicService.search(session, params, 'search'),
  search2: (session, params) => subsonicService.search(session, params, 'search2'),
  search3: (session, params) => subsonicService.search(session, params, 'search3'),

  getrandomsongs: (session, params) => subsonicService.getRandomSongs(session, params),
  getstarred: (session, params) => subsonicService.getStarred(session, params),
  getstarred2: (session, params) => subsonicService.getStarred2(session, params),
  star: (session, params) => subsonicService.setStar(session, params, true),
  unstar: (session, params) => subsonicService.setStar(session, params, false),
  setrating: () => subsonicService.setRating(),
  scrobble: () => subsonicService.scrobble(),

  getplaylists: (session) => subsonicService.getPlaylists(session),
  getplaylist: (session, params) => subsonicService.getPlaylist(session, params),
  createplaylist: (session, params) => subsonicService.createPlaylist(session, params),
  updateplaylist: (session, params) => subsonicService.updatePlaylist(session, params),
  deleteplaylist: (session, params) => subsonicService.deletePlaylist(session, params),

  getlyrics: (session, params) => subsonicService.getLyrics(session, params),
  getlyricsbysongid: (session, params) => subsonicService.getLyricsBySongId(session, params),
  getscanstatus: (session) => subsonicService.getScanStatus(session),
  startscan: (session) => subsonicService.startScan(session),

  getgenres: () => subsonicService.getGenres(),
  getsongsbygenre: () => subsonicService.getSongsByGenre(),
  getnowplaying: () => subsonicService.getNowPlaying(),
  getplayqueue: () => subsonicService.getPlayQueue(),
  saveplayqueue: () => subsonicService.savePlayQueue(),
  getbookmarks: () => subsonicService.getBookmarks(),
  createbookmark: () => subsonicService.createBookmark(),
  deletebookmark: () => subsonicService.deleteBookmark(),

  getuser: (session) => subsonicService.getUser(session),
  getusers: (session) => subsonicService.getUsers(session),
  getopensubsonicextensions: () => subsonicService.getOpenSubsonicExtensions(),

  // 客户端可选接口：Haven 没有这些数据，返回结构完整的空对象而不是报错。
  getartistinfo: () => ({
    artistInfo: {
      biography: '',
      musicBrainzId: '',
      lastFmUrl: '',
      smallImageUrl: '',
      mediumImageUrl: '',
      largeImageUrl: '',
      similarArtist: [],
    },
  }),
  getartistinfo2: () => ({
    artistInfo2: {
      biography: '',
      musicBrainzId: '',
      lastFmUrl: '',
      smallImageUrl: '',
      mediumImageUrl: '',
      largeImageUrl: '',
      similarArtist: [],
    },
  }),
  getalbuminfo: () => ({
    albumInfo: {
      notes: '',
      musicBrainzId: '',
      lastFmUrl: '',
      smallImageUrl: '',
      mediumImageUrl: '',
      largeImageUrl: '',
    },
  }),
  getalbuminfo2: () => ({
    albumInfo: {
      notes: '',
      musicBrainzId: '',
      lastFmUrl: '',
      smallImageUrl: '',
      mediumImageUrl: '',
      largeImageUrl: '',
    },
  }),
  getsimilarsongs: () => ({ similarSongs: { song: [] } }),
  getsimilarsongs2: () => ({ similarSongs2: { song: [] } }),
  gettopsongs: () => ({ topSongs: { song: [] } }),
  getpodcasts: () => ({ podcasts: { channel: [] } }),
  getnewestpodcasts: () => ({ newestPodcasts: { episode: [] } }),
  getinternetradiostations: () => ({ internetRadioStations: { internetRadioStation: [] } }),
  getchatmessages: () => ({ chatMessages: { chatMessage: [] } }),
  getvideos: () => ({ videos: { video: [] } }),
  getcaptions: () => ({ captions: { caption: [] } }),
  getshares: () => ({ shares: { share: [] } }),
  createshare: () => ({}),
  updateshare: () => ({}),
  deleteshare: () => ({}),
  jukeboxcontrol: () => ({
    jukeboxStatus: { currentIndex: -1, playing: false, gain: 1, position: 0 },
  }),
  gettranscodedecision: () => ({}),
};

const BINARY = new Set(['stream', 'download', 'getcoverart', 'getavatar']);

function setCors(res: Response): void {
  res.setHeader('Access-Control-Allow-Origin', '*');
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization');
  res.setHeader(
    'Access-Control-Expose-Headers',
    'Content-Range, Content-Length, Accept-Ranges, Content-Disposition',
  );
  res.setHeader('Cross-Origin-Resource-Policy', 'cross-origin');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.setHeader('Referrer-Policy', 'no-referrer');
}

function sendEnvelope(
  res: Response,
  envelope: ReturnType<typeof ok> | ReturnType<typeof failed>,
  format: SubsonicFormat,
  status = 200,
): void {
  const { contentType, body } = render(envelope, format);
  res.status(status);
  res.setHeader('Content-Type', contentType);
  res.setHeader('Cache-Control', 'no-store');
  res.send(body);
}

function errorPayload(error: unknown): { code: number; message: string } {
  if (error instanceof SubsonicError) {
    return { code: error.code, message: error.message };
  }
  if (error instanceof AppError) {
    const code =
      error.status === 404
        ? SUBSONIC_ERROR.notFound
        : error.status === 403
          ? SUBSONIC_ERROR.notAuthorized
          : SUBSONIC_ERROR.generic;
    return { code, message: error.detail ?? error.title };
  }
  logger.warn({ err: error }, 'subsonic 请求失败');
  return { code: SUBSONIC_ERROR.generic, message: 'Internal error' };
}

function binaryError(res: Response, error: unknown): void {
  if (error instanceof SubsonicError) {
    const status =
      error.code === SUBSONIC_ERROR.wrongCredentials
        ? 401
        : error.code === SUBSONIC_ERROR.notFound
          ? 404
          : 400;
    res.status(status).type('text/plain').send(error.message);
    return;
  }
  if (error instanceof AppError) {
    res
      .status(error.status >= 400 && error.status < 600 ? error.status : 500)
      .type('text/plain')
      .send(error.detail ?? error.title);
    return;
  }
  logger.warn({ err: error }, 'subsonic 二进制请求失败');
  res.status(500).type('text/plain').send('Internal error');
}

function sendFile(
  res: Response,
  file: { path: string; mime?: string; downloadName?: string },
  disposition: 'inline' | 'attachment',
): void {
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Accept-Ranges', 'bytes');
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  if (file.mime) res.setHeader('Content-Type', file.mime);
  if (disposition === 'attachment' && file.downloadName) {
    res.setHeader(
      'Content-Disposition',
      `attachment; filename*=UTF-8''${encodeURIComponent(file.downloadName)}`,
    );
  }

  res.sendFile(file.path, { dotfiles: 'allow', acceptRanges: true }, (error) => {
    if (!error) return;
    if (res.headersSent) {
      logger.error({ err: error, path: file.path }, 'Subsonic 媒体流响应中断');
      res.destroy();
      return;
    }
    const code = (error as NodeJS.ErrnoException).code;
    if (code === 'ENOENT' || code === 'ENOTDIR') {
      res.status(404).end();
    } else {
      logger.error({ err: error, path: file.path }, 'Subsonic 媒体发送失败');
      res.status(500).end();
    }
  });
}

function handleBinary(req: Request, res: Response, method: string, params: SubsonicParams): void {
  try {
    // 图片加载器经常不带密码；封面允许匿名，但只能看到公开歌曲的封面。
    if (method === 'getcoverart' && !params.has('p') && !params.has('t')) {
      const id = params.get('id');
      if (!id) {
        throw new SubsonicError(
          SUBSONIC_ERROR.missingParameter,
          'Required parameter is missing: id',
        );
      }
      sendFile(res, subsonicService.coverFileAnon(id), 'inline');
      return;
    }

    const session = authenticate(params, req.ip ?? '');

    if (method === 'getavatar') {
      const username = params.get('username') ?? session.username;
      // 只允许读取自己的头像，避免通过用户名枚举账号或越权查看他人头像
      if (username.toLowerCase() !== session.username.toLowerCase()) {
        throw new SubsonicError(SUBSONIC_ERROR.notFound, 'User not found');
      }
      const row = userRepo.findById(session.userId);
      if (!row) throw new SubsonicError(SUBSONIC_ERROR.notFound, 'User not found');
      sendFile(res, avatarService.file(row.id), 'inline');
      return;
    }

    const id = params.get('id');
    if (!id) {
      throw new SubsonicError(SUBSONIC_ERROR.missingParameter, 'Required parameter is missing: id');
    }

    if (method === 'getcoverart') {
      sendFile(res, subsonicService.coverFile(session, id), 'inline');
      return;
    }

    const file = subsonicService.streamFile(session, id);
    sendFile(res, file, method === 'download' ? 'attachment' : 'inline');
  } catch (error) {
    binaryError(res, error);
  }
}

export const subsonicRoutes = Router();

subsonicRoutes.use((req, res, next) => {
  setCors(res);
  if (req.method === 'OPTIONS') {
    res.status(204).end();
    return;
  }
  next();
});

const subsonicLimiter = rateLimit({
  windowMs: 60 * 1000,
  limit: () => getConfig().rateLimits.apiPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  handler: (req, res) => {
    const params = new SubsonicParams(req.query, req.body);
    sendEnvelope(
      res,
      failed(SUBSONIC_ERROR.generic, '请求过于频繁，请稍后再试'),
      parseFormat(params.get('f')),
    );
  },
});

subsonicRoutes.use(subsonicLimiter);

subsonicRoutes.all('/:method', (req, res) => {
  const rawMethod = req.params.method ?? '';
  const method = rawMethod.replace(/\.view$/i, '').toLowerCase();
  const params = new SubsonicParams(req.query, req.body);
  const format = parseFormat(params.get('f'));

  if (BINARY.has(method)) {
    handleBinary(req, res, method, params);
    return;
  }

  try {
    const session = authenticate(params, req.ip ?? '');
    const handler = handlers[method];
    if (handler) {
      sendEnvelope(res, ok(handler(session, params)), format);
      return;
    }
    throw new SubsonicError(SUBSONIC_ERROR.generic, `Unknown method: ${rawMethod}`);
  } catch (error) {
    const payload = errorPayload(error);
    sendEnvelope(res, failed(payload.code, payload.message), format);
  }
});
