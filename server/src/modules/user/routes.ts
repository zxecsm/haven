import { Router } from 'express';
import busboy from 'busboy';
import { z } from 'zod';

import { SESSION_COOKIE, sessionCookieOptions } from '../../auth/cookie.js';
import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';
import { avatarService } from './avatar.js';
import { userService } from './service.js';
import { userSessionService } from './sessions.js';

export const userRoutes = Router();
userRoutes.use(requireAuth);

// 当前登录用户
userRoutes.get('/me', (req, res) => {
  res.json(userService.me(req.user!.id));
});

/** 前端批量操作需要感知的运行时上限，避免调小配置后提交才收到 400 */
userRoutes.get('/limits', (_req, res) => {
  res.json({ bulk: getConfig().limits.bulk });
});

const ProfileInput = z
  .object({
    username: z.string().trim().min(2).max(32).regex(USERNAME_PATTERN, USERNAME_RULE).optional(),
    displayName: z.string().trim().min(1).max(32).optional(),
    stealth: z.boolean().optional(),
    allowRemoteLogin: z.boolean().optional(),
  })
  .refine((value) => Object.keys(value).length > 0, '至少提供一个字段');

userRoutes.patch('/me', (req, res) => {
  const input = ProfileInput.parse(req.body ?? {});
  res.json(userService.updateProfile(req.user!.id, input));
});

const PasswordInput = z.object({
  currentPassword: z.string().min(1).max(128),
  newPassword: z.string().min(6).max(128),
});

userRoutes.post('/password', async (req, res) => {
  const input = PasswordInput.parse(req.body ?? {});
  await userService.changePassword(
    req.user!.id,
    req.sessionId!,
    input.currentPassword,
    input.newPassword,
  );
  res.json({ ok: true });
});

const DeleteAccountInput = z.object({
  password: z.string().min(1).max(128),
  code: z
    .string()
    .regex(/^\d{6}$/)
    .optional(),
});

userRoutes.post('/delete-account', async (req, res) => {
  const input = DeleteAccountInput.parse(req.body ?? {});
  await userService.deleteAccount(req.user!.id, input.password, input.code);
  res.clearCookie(SESSION_COOKIE, { ...sessionCookieOptions(req), maxAge: undefined });
  res.status(204).end();
});

const CodeInput = z.object({ code: z.string().regex(/^\d{6}$/, '请输入 6 位验证码') });
const TwoFactorPasswordInput = z.object({ password: z.string().min(1).max(128) });

userRoutes.post('/2fa/setup', async (req, res) => {
  const { password } = TwoFactorPasswordInput.parse(req.body ?? {});
  res.json(await userService.setupTwoFactor(req.user!.id, password));
});

userRoutes.post('/2fa/enable', (req, res) => {
  const { code } = CodeInput.parse(req.body ?? {});
  res.json(userService.enableTwoFactor(req.user!.id, code));
});

userRoutes.post('/2fa/disable', async (req, res) => {
  const { password } = TwoFactorPasswordInput.parse(req.body ?? {});
  res.json(await userService.disableTwoFactor(req.user!.id, password));
});

/* ------------------------------- 登录设备 ------------------------------- */

userRoutes.get('/sessions', (req, res) => {
  res.json({ items: userSessionService.list(req.user!.id, req.sessionId ?? '') });
});

userRoutes.delete('/sessions/batch', (req, res) => {
  const { ids } = z
    .object({ ids: withBulkLimit(z.array(z.string().min(1)).min(1)) })
    .parse(req.body ?? {});
  const revoked = userSessionService.revokeMany(req.user!.id, ids);
  res.json({ revoked });
});

userRoutes.delete('/sessions', (req, res) => {
  const exceptCurrent = req.query.exceptCurrent === '1' || req.query.exceptCurrent === 'true';
  if (exceptCurrent) {
    const revoked = userSessionService.revokeOthers(req.user!.id, req.sessionId ?? '');
    res.json({ revoked });
    return;
  }

  const revoked = userSessionService.revokeAll(req.user!.id);
  res.clearCookie(SESSION_COOKIE, { ...sessionCookieOptions(req), maxAge: undefined });
  res.json({ revoked });
});

userRoutes.delete('/sessions/:id', (req, res) => {
  const id = z.string().refine(isUlid, '设备标识不正确').parse(req.params.id);
  userSessionService.revoke(req.user!.id, id);
  if (id === req.sessionId) {
    res.clearCookie(SESSION_COOKIE, { ...sessionCookieOptions(req), maxAge: undefined });
  }
  res.status(204).end();
});

/* --------------------------------- 头像 --------------------------------- */

userRoutes.post('/avatar', (req, res, next) => {
  const parser = busboy({
    headers: req.headers,
    limits: { files: 1, fileSize: getConfig().uploads.avatar, fields: 2 },
  });

  let mime = '';
  let buffer: Buffer | null = null;
  let exceeded = false;
  let aborted = false;

  req.on('aborted', () => {
    aborted = true;
  });
  res.on('close', () => {
    if (!res.writableEnded) aborted = true;
  });

  parser.on('file', (_name, stream, info) => {
    mime = info.mimeType ?? '';
    const chunks: Buffer[] = [];
    stream.on('data', (chunk: Buffer) => chunks.push(chunk));
    stream.on('limit', () => {
      exceeded = true;
    });
    stream.on('end', () => {
      if (!exceeded) buffer = Buffer.concat(chunks);
    });
  });

  parser.on('error', (error) => next(error));

  parser.on('close', () => {
    void (async () => {
      if (aborted) return;
      try {
        if (exceeded) throw AppError.badRequest('头像大小超过系统限制');
        if (!buffer) throw AppError.badRequest('请选择图片');
        res.status(201).json(await avatarService.save(req.user!.id, buffer, mime));
      } catch (error) {
        next(error);
      }
    })();
  });

  req.pipe(parser);
});

userRoutes.delete('/avatar', async (req, res) => {
  res.json(await avatarService.remove(req.user!.id));
});
userRoutes.get('/avatar/:userId', async (req, res) => {
  const userId = z.string().refine(isUlid, '用户标识不正确').parse(req.params.userId);
  const query = z
    .object({
      original: z.enum(['1', 'true']).optional(),
    })
    .parse(req.query);

  if (query.original) {
    const file = avatarService.file(userId);
    res.setHeader('Cache-Control', 'private, max-age=86400');
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.setHeader('Content-Security-Policy', "default-src 'none'; sandbox");
    if (file.mime) res.type(file.mime);
    res.sendFile(file.path, { dotfiles: 'allow' });
    return;
  }

  try {
    const thumb = await avatarService.thumbnail(userId);
    res.setHeader('Cache-Control', 'private, max-age=86400');
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.type('image/webp');
    res.sendFile(thumb, { dotfiles: 'allow' });
    return;
  } catch {
    // 缩略图生成失败时回退原图（例如 SVG 或旧格式）
  }

  const file = avatarService.file(userId);
  res.setHeader('Cache-Control', 'private, max-age=86400');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.setHeader('Content-Security-Policy', "default-src 'none'; sandbox");
  if (file.mime) res.type(file.mime);
  res.sendFile(file.path, { dotfiles: 'allow' });
});
