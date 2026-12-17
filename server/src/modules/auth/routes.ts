import { Router } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { SESSION_COOKIE, sessionCookieOptions } from '../../auth/cookie.js';
import { destroySession } from '../../auth/session.js';
import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { loginLimiter } from '../../middleware/rateLimit.js';
import { passwordlessService } from './passwordless.js';
import { LoginInput, RegisterInput } from './schema.js';
import { authService } from './service.js';

export const authRoutes = Router();

/** 登录页需要的公开配置（不暴露敏感项） */
authRoutes.get('/bootstrap', (_req, res) => {
  const config = getConfig();
  res.json({
    allowRegister: config.allowRegister,
    customHead: config.customHead,
    customBody: config.customBody,
  });
});

/** 关于页已移除，不再对外暴露服务端运行信息 */

// 登录：成功后下发 HttpOnly 会话 Cookie
authRoutes.post('/login', loginLimiter, async (req, res) => {
  const input = LoginInput.parse(req.body ?? {});

  const result = await authService.login(input.username, input.password, input.code, {
    userAgent: req.get('user-agent') ?? '',
    ip: req.ip ?? '',
  });

  res.cookie(SESSION_COOKIE, result.token, sessionCookieOptions(req));
  res.json({ user: result.user, expiresAt: result.expiresAt });
});

// 注册：注册即登录
authRoutes.post('/register', loginLimiter, async (req, res) => {
  const input = RegisterInput.parse(req.body ?? {});

  const result = await authService.register(input.username, input.password, {
    userAgent: req.get('user-agent') ?? '',
    ip: req.ip ?? '',
  });

  res.cookie(SESSION_COOKIE, result.token, sessionCookieOptions(req));
  res.status(201).json({ user: result.user, expiresAt: result.expiresAt });
});

// 退出登录：删除当前会话并清 Cookie，幂等（未登录也返回 204）
authRoutes.post('/logout', (req, res) => {
  const token = req.cookies?.[SESSION_COOKIE] as string | undefined;
  if (token) destroySession(token);

  res.clearCookie(SESSION_COOKIE, { ...sessionCookieOptions(req), maxAge: undefined });
  res.status(204).end();
});

/* ------------------------------ 免密登录 ------------------------------ */

const RemoteRequest = z.object({
  username: z.string().trim().min(1).max(32),
});

authRoutes.post('/passwordless/request', loginLimiter, (req, res) => {
  const input = RemoteRequest.parse(req.body ?? {});
  const result = passwordlessService.request(input.username, {
    userAgent: req.get('user-agent') ?? '',
    ip: req.ip ?? '',
  });
  res.json({
    requestId: result.requestId,
    number: result.number,
    expiresAt: result.expiresAt,
  });
});

const passwordlessStatusLimiter = rateLimit({
  windowMs: 60_000,
  limit: () => getConfig().rateLimits.authPasswordlessPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  // 轮询 pending/approved 的 200 不计入；只限制错误的请求尝试
  skipSuccessfulRequests: true,
  keyGenerator: (req) => {
    const body = (req.body ?? {}) as { username?: unknown };
    const username = typeof body.username === 'string' ? body.username.trim().toLowerCase() : '';
    return `${username}:${ipKeyGenerator(req.ip ?? '')}`;
  },
  handler: (req, res) => {
    res
      .status(429)
      .type('application/problem+json')
      .json({
        type: 'about:blank',
        title: '请求过于频繁',
        status: 429,
        detail: '免密登录请求尝试次数过多，请稍后再试',
        code: 'RATE_LIMITED',
        instance: req.originalUrl,
        requestId: (req as { requestId?: string }).requestId,
      });
  },
});

const RequestId = z.string().regex(/^[A-Za-z0-9_-]{22}$/);

const RemoteStatus = z.object({
  username: z.string().trim().min(1).max(32),
  requestId: RequestId,
});

authRoutes.post('/passwordless/status', passwordlessStatusLimiter, (req, res) => {
  const input = RemoteStatus.parse(req.body ?? {});
  const result = passwordlessService.status(input.username, input.requestId);

  if (result.status === 'approved') {
    res.cookie(SESSION_COOKIE, result.token, sessionCookieOptions(req));
  }
  res.json(result);
});

const RemoteRequestId = z.object({ requestId: RequestId });
const RemoteApprove = RemoteRequestId.extend({ number: z.string().regex(/^\d{2}$/) });

authRoutes.post('/passwordless/approve', requireAuth, (req, res) => {
  const { requestId, number } = RemoteApprove.parse(req.body ?? {});
  res.json(passwordlessService.approve(req.user!.id, requestId, number));
});

authRoutes.post('/passwordless/deny', requireAuth, (req, res) => {
  const { requestId } = RemoteRequestId.parse(req.body ?? {});
  res.json(passwordlessService.deny(req.user!.id, requestId));
});
