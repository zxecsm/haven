import { Router } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { FORWARD_CONTENT_TYPES, FORWARD_KINDS, FORWARD_METHODS } from './forward.js';
import { notificationSettingsService, type NotificationSettingsInput } from './settings.js';
import { notificationService } from './service.js';

export const notificationRoutes = Router();
notificationRoutes.use(requireAuth);

/** 转发测试会主动请求外部地址，和 SSH 主机测试一样按用户限流 */
const forwardTestLimiter = rateLimit({
  windowMs: 60_000,
  limit: () => getConfig().rateLimits.forwardTestPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => req.user?.id ?? ipKeyGenerator(req.ip ?? ''),
  handler: (req, res) => {
    res.status(429).type('application/problem+json').json({
      type: 'about:blank',
      title: '请求过于频繁',
      status: 429,
      detail: `转发测试每分钟最多 ${getConfig().rateLimits.forwardTestPerMinute} 次，请稍后再试`,
      code: 'RATE_LIMITED',
      instance: req.originalUrl,
      requestId: req.requestId,
    });
  },
});

const idString = z.string().refine(isUlid, 'ID 格式不正确');

const ForwardInput = z.object({
  enabled: z.boolean().optional(),
  method: z.enum(FORWARD_METHODS as [string, ...string[]]).optional(),
  url: z.string().max(2000).optional(),
  headers: z.record(z.string(), z.string()).optional(),
  body: z.string().max(20_000).optional(),
  contentType: z.enum(FORWARD_CONTENT_TYPES as [string, ...string[]]).optional(),
  kinds: z
    .array(z.enum(FORWARD_KINDS as [string, ...string[]]))
    .max(20)
    .optional(),
});

const SettingsInput = z.object({
  forward: ForwardInput.optional(),
  receive: z.object({ enabled: z.boolean().optional() }).optional(),
});

notificationRoutes.get('/settings', (req, res) => {
  res.json(notificationSettingsService.get(req.user!.id));
});

notificationRoutes.put('/settings', (req, res) => {
  const input = SettingsInput.parse(req.body ?? {}) as unknown as NotificationSettingsInput;
  res.json(notificationSettingsService.update(req.user!.id, input));
});

notificationRoutes.post('/settings/receive/rotate', (req, res) => {
  res.json(notificationSettingsService.rotateReceiveToken(req.user!.id));
});

notificationRoutes.post('/forward/test', forwardTestLimiter, async (req, res) => {
  const input = ForwardInput.parse(req.body ?? {});
  try {
    res.json(
      await notificationSettingsService.test(
        req.user!.id,
        input as Parameters<typeof notificationSettingsService.test>[1],
      ),
    );
  } catch (error) {
    if (error instanceof AppError) throw error;
    throw AppError.badRequest(`测试发送失败：${(error as Error).message}`);
  }
});

notificationRoutes.get('/', (req, res) => {
  const { limit, cursor } = z
    .object({
      limit: z.coerce.number().int().min(1).max(100).default(30),
      cursor: z.string().trim().max(160).optional(),
    })
    .parse(req.query);
  res.json(notificationService.list(req.user!.id, limit, cursor));
});

notificationRoutes.get('/unread', (req, res) => {
  res.json({ count: notificationService.unread(req.user!.id) });
});

notificationRoutes.post('/:id/read', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json({ updated: notificationService.markRead(req.user!.id, id) });
});

notificationRoutes.post('/read-all', (req, res) => {
  res.json({ updated: notificationService.markAll(req.user!.id) });
});

notificationRoutes.post('/read-kind', (req, res) => {
  const { kind } = z.object({ kind: z.string().trim().min(1).max(32) }).parse(req.body ?? {});
  res.json({ updated: notificationService.markKind(req.user!.id, kind) });
});

notificationRoutes.post('/read-ref', (req, res) => {
  const { kind, refId } = z
    .object({
      kind: z.string().trim().min(1).max(32),
      refId: z.string().trim().min(1).max(64),
    })
    .parse(req.body ?? {});
  res.json({ updated: notificationService.markRef(req.user!.id, kind, refId) });
});

notificationRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  notificationService.remove(req.user!.id, id);
  res.status(204).end();
});

notificationRoutes.delete('/', (req, res) => {
  notificationService.clear(req.user!.id);
  res.status(204).end();
});
