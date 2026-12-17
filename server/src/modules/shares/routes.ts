import { createHmac, timingSafeEqual } from 'node:crypto';

import { Router, type Request } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { verifyPassword } from '../../auth/password.js';
import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { sendFileResponse } from '../files/serve.js';
import { avatarService } from '../user/avatar.js';
import { shareService } from './service.js';

const shareToken = z.string().regex(/^[A-Za-z0-9_-]{16,64}$/, '分享码不正确');
const idString = z.string().refine(isUlid, '分享 ID 不正确');

const SHARE_KINDS = ['file', 'dir', 'note', 'bookmark_group', 'playlist', 'notebook'] as const;
type ShareKindQuery = (typeof SHARE_KINDS)[number];

const CreateShareInput = z.object({
  kind: z.enum(['file', 'note', 'bookmark_group', 'playlist', 'notebook']),
  target: z.string().trim().min(1).max(2048),
  expiresHours: z
    .number()
    .int()
    .positive()
    .max(24 * 365)
    .nullable()
    .optional(),
  password: z.string().max(128).optional(),
  allowPrivateTracks: z.boolean().optional(),
});

const UpdateShareInput = z.object({
  expiresHours: z
    .number()
    .int()
    .positive()
    .max(24 * 365)
    .nullable()
    .optional(),
  password: z.string().max(128).optional(),
  allowPrivateTracks: z.boolean().optional(),
});

const BatchShareInput = z.object({
  ids: z.array(idString).min(1).max(200),
});

export const shareRoutes = Router();
shareRoutes.use(requireAuth);

shareRoutes.get('/', (req, res) => {
  const query = z
    .object({
      kind: z.enum(['file', 'note', 'bookmark_group', 'playlist', 'notebook']).optional(),
      /** 多选过滤，逗号分隔，例如 note,notebook */
      kinds: z.string().max(200).optional(),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(100).default(20),
      limit: z.coerce.number().int().min(1).max(100).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);

  let kinds: ShareKindQuery[] | undefined;
  if (query.kinds) {
    const requested = query.kinds
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);
    const invalid = requested.find((item) => !SHARE_KINDS.includes(item as ShareKindQuery));
    if (invalid) throw AppError.badRequest(`分享类型不正确：${invalid}`);
    kinds = requested as ShareKindQuery[];
  } else if (query.kind) {
    kinds = query.kind === 'file' ? ['file', 'dir'] : [query.kind];
  }

  res.json(
    shareService.list(req.user!.id, kinds, query.page, query.limit ?? query.pageSize, query.cursor),
  );
});

shareRoutes.get('/limits', (_req, res) => {
  res.json(shareService.options());
});

shareRoutes.post('/', async (req, res) => {
  const input = CreateShareInput.parse(req.body ?? {});
  res.status(201).json(await shareService.create(req.user!.id, input));
});

shareRoutes.delete('/batch', (req, res) => {
  const { ids } = BatchShareInput.parse(req.body ?? {});
  res.json({ revoked: shareService.revokeMany(req.user!.id, ids) });
});

shareRoutes.patch('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  const input = UpdateShareInput.parse(req.body ?? {});
  res.json(await shareService.update(req.user!.id, id, input));
});

shareRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  shareService.revoke(req.user!.id, id);
  res.status(204).end();
});

/* ------------------------------ 公开访问 ------------------------------ */

function unlockCookieName(token: string): string {
  return `haven_share_${token}`;
}

function unlockValue(token: string, passwordHash: string): string {
  const config = getConfig();
  const secret = config.secretKeys.keys[config.secretKeys.current] ?? '';
  return createHmac('sha256', secret).update(`${token}:${passwordHash}`).digest('base64url');
}

function isUnlocked(
  req: { cookies?: Record<string, unknown> },
  token: string,
  hash: string,
): boolean {
  if (!hash) return true;
  const value = req.cookies?.[unlockCookieName(token)];
  if (typeof value !== 'string') return false;
  const expected = unlockValue(token, hash);
  const left = Buffer.from(value);
  const right = Buffer.from(expected);
  return left.length === right.length && timingSafeEqual(left, right);
}

const passwordHeader = (req: { get(name: string): string | undefined }) =>
  req.get('x-share-password') || undefined;

/**
 * 公开分享的统一解锁判断：优先复用 Cookie，其次校验 X-Share-Password 请求头。
 * 使用请求头校验的接口都必须挂 shareUnlockLimiter，限制失败尝试次数。
 */
async function hasUnlockedAccess(req: Request, token: string, row: { password_hash: string }) {
  if (isUnlocked(req, token, row.password_hash)) return true;
  if (!row.password_hash) return true;
  const password = passwordHeader(req);
  if (!password) return false;
  return verifyPassword(password, row.password_hash).catch(() => false);
}

/**
 * 分享密码尝试限流。
 * Argon2 每次约 19MiB 内存，不能只靠全局 600/min；这里按 token + IP 限制错误尝试。
 * GET 没带 X-Share-Password 时只是打开页面，不消耗密码校验，跳过计数。
 */
const shareUnlockLimiter = rateLimit({
  windowMs: 60_000,
  limit: () => getConfig().rateLimits.shareUnlockPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  skipSuccessfulRequests: true,
  skip: (req) => req.method === 'GET' && !req.get('x-share-password'),
  keyGenerator: (req) => `${String(req.params.token ?? '')}:${ipKeyGenerator(req.ip ?? '')}`,
  handler: (req, res) => {
    res
      .status(429)
      .type('application/problem+json')
      .json({
        type: 'about:blank',
        title: '请求过于频繁',
        status: 429,
        detail: '分享密码尝试次数过多，请稍后再试',
        code: 'RATE_LIMITED',
        instance: req.originalUrl,
        requestId: (req as { requestId?: string }).requestId,
      });
  },
});

export const publicShareRoutes = Router();

publicShareRoutes.get('/:token', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const query = z
    .object({
      path: z.string().max(2048).optional(),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(100),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  const rel = query.path;
  const password = passwordHeader(req);
  const row = shareService.resolve(token);
  const unlocked = isUnlocked(req, token, row.password_hash);

  const payload = await shareService.publicView(
    token,
    password,
    rel,
    unlocked,
    query.page,
    query.limit ?? query.pageSize,
    query.cursor,
    req.user?.id,
  );
  if (password && row.password_hash) {
    res.cookie(unlockCookieName(token), unlockValue(token, row.password_hash), {
      httpOnly: true,
      sameSite: 'lax',
      secure: req.secure,
      path: `/api/public/shares/${token}`,
      maxAge: 12 * 3600 * 1000,
    });
  }
  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.post('/:token/unlock', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const { password } = z.object({ password: z.string().max(128) }).parse(req.body ?? {});
  const row = shareService.resolve(token);
  const payload = await shareService.publicView(
    token,
    password,
    undefined,
    false,
    1,
    100,
    req.user?.id,
  );
  if (row.password_hash) {
    res.cookie(unlockCookieName(token), unlockValue(token, row.password_hash), {
      httpOnly: true,
      sameSite: 'lax',
      secure: req.secure,
      path: `/api/public/shares/${token}`,
      maxAge: 12 * 3600 * 1000,
    });
  }
  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.get('/:token/owner/avatar', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const row = shareService.resolve(token);
  if (row.password_hash && !(await hasUnlockedAccess(req, token, row))) {
    throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
  }

  const thumb = await avatarService.thumbnail(row.user_id);
  res.setHeader('Cache-Control', 'private, max-age=3600');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.type('image/webp');
  res.sendFile(thumb, { dotfiles: 'allow' });
});

publicShareRoutes.get('/:token/notebook/children', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const { folderId, cursor } = z
    .object({
      folderId: idString.optional(),
      cursor: z.string().max(200).optional(),
    })
    .parse(req.query);

  const row = shareService.resolve(token);
  const payload = await shareService.publicNotebookChildren(
    token,
    folderId,
    cursor,
    passwordHeader(req),
    isUnlocked(req, token, row.password_hash),
  );

  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.get('/:token/bookmarks', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const { page, pageSize, limit, cursor } = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(50),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);

  const row = shareService.resolve(token);
  const payload = await shareService.publicBookmarkPage(
    token,
    page,
    limit ?? pageSize,
    passwordHeader(req),
    isUnlocked(req, token, row.password_hash),
    cursor,
  );

  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.post('/:token/save', requireAuth, shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const input = z
    .object({
      name: z.string().trim().max(100).optional(),
      bookmarkId: idString.optional(),
      trackId: idString.optional(),
      playlistId: idString.optional(),
      entryPath: z.string().max(2048).optional(),
      destPath: z.string().max(2048).optional(),
    })
    .parse(req.body ?? {});
  const row = shareService.resolve(token);
  const payload = await shareService.saveShared(
    token,
    req.user!.id,
    input,
    passwordHeader(req),
    isUnlocked(req, token, row.password_hash),
  );

  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.get('/:token/notebook/notes/:noteId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const noteId = idString.parse(req.params.noteId);
  const row = shareService.resolve(token);

  if (row.kind !== 'notebook') throw AppError.notFound('分享不是笔记分类');
  const unlocked = await hasUnlockedAccess(req, token, row);
  if (row.password_hash && !unlocked) {
    throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
  }

  const payload = shareService.publicNotebookNote(token, noteId, unlocked);
  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.get('/:token/download', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const rel = typeof req.query.path === 'string' ? req.query.path : undefined;
  const row = shareService.resolve(token);
  const unlocked = await hasUnlockedAccess(req, token, row);
  const file = await shareService.publicDownload(token, rel, unlocked);

  // 无密码分享可作为公开直链：允许跨站引用并短时缓存；有密码的分享保持同源、不缓存
  const needsPassword = Boolean(row.password_hash);
  const versioned = typeof req.query.v === 'string' && req.query.v.length > 0;
  res.setHeader('X-Content-Type-Options', 'nosniff');
  if (!needsPassword) {
    res.setHeader('Access-Control-Allow-Origin', '*');
    res.setHeader('Cross-Origin-Resource-Policy', 'cross-origin');
  }

  // HTML / SVG / XML / JS 等危险类型会强制 attachment，见 sendFileResponse
  sendFileResponse(res, file.abs, file.name, {
    inline: req.query.inline === '1',
    cacheControl: needsPassword
      ? 'private, no-store'
      : versioned
        ? 'public, max-age=31536000, immutable'
        : 'public, max-age=300',
  });
});

publicShareRoutes.get('/:token/lyrics/:trackId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const trackId = idString.parse(req.params.trackId);
  const row = shareService.resolve(token);
  const payload = shareService.publicTrackLyrics(
    token,
    trackId,
    await hasUnlockedAccess(req, token, row),
  );
  res.setHeader('Cache-Control', 'no-store');
  res.setHeader('X-Robots-Tag', 'noindex');
  res.json(payload);
});

publicShareRoutes.get('/:token/stream/:trackId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const trackId = idString.parse(req.params.trackId);
  const row = shareService.resolve(token);
  const file = shareService.publicAudio(token, trackId, await hasUnlockedAccess(req, token, row));

  res.setHeader('Cache-Control', 'private, max-age=3600');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(file.mime ?? 'application/octet-stream');
  res.sendFile(file.path, { dotfiles: 'allow' });
});

publicShareRoutes.get('/:token/video/:trackId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const trackId = idString.parse(req.params.trackId);
  const row = shareService.resolve(token);
  const file = shareService.publicVideo(token, trackId, await hasUnlockedAccess(req, token, row));

  res.setHeader('Cache-Control', 'private, max-age=3600');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Accept-Ranges', 'bytes');
  res.type(file.mime ?? 'video/mp4');
  res.sendFile(file.path, { dotfiles: 'allow', acceptRanges: true });
});

publicShareRoutes.get('/:token/cover/:trackId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const trackId = idString.parse(req.params.trackId);
  const { size } = z
    .object({ size: z.coerce.number().int().min(32).max(1024).optional() })
    .parse(req.query);
  const row = shareService.resolve(token);
  const unlocked = await hasUnlockedAccess(req, token, row);

  if (size) {
    const file = await shareService.publicCoverThumbnail(token, trackId, unlocked);
    res.setHeader('Cache-Control', 'private, max-age=86400');
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.type('image/webp');
    res.sendFile(file, { dotfiles: 'allow' });
    return;
  }

  const file = shareService.publicCover(token, trackId, unlocked);

  sendFileResponse(res, file.path, trackId, {
    inline: true,
    mime: file.mime,
    cacheControl: 'private, max-age=86400',
  });
});

publicShareRoutes.get('/:token/icon/:bookmarkId', shareUnlockLimiter, async (req, res) => {
  const token = shareToken.parse(req.params.token);
  const bookmarkId = idString.parse(req.params.bookmarkId);
  const row = shareService.resolve(token);
  const path = shareService.publicBookmarkIcon(
    token,
    bookmarkId,
    await hasUnlockedAccess(req, token, row),
  );

  const ext = path.split('.').pop()?.toLowerCase() ?? 'png';
  res.setHeader('Cache-Control', 'private, max-age=86400');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Content-Security-Policy', "default-src 'none'; style-src 'unsafe-inline'");
  res.type(ext === 'jpg' ? 'jpeg' : ext);
  res.sendFile(path, { dotfiles: 'allow' });
});

export const sharePasswordRequired = (error: unknown): error is AppError =>
  error instanceof AppError && error.code === 'SHARE_PASSWORD';
