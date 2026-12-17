import { Router } from 'express';
import { z } from 'zod';

import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { SELF_FORWARD_HEADER, selfForwardMarker } from './selfForward.js';
import { notificationService } from './service.js';

export const notifyReceiveRoutes = Router();

const tokenSchema = z
  .string()
  .trim()
  .regex(/^[A-Za-z0-9_-]{16,128}$/, '收信地址不正确');

function firstString(value: unknown): string {
  if (Array.isArray(value)) return typeof value[0] === 'string' ? value[0] : '';
  return typeof value === 'string' ? value : '';
}

/**
 * 外部通知收信接口：/api/s/:token
 * - GET / POST 都支持，text 必填，title 可选；
 * - token 关闭或不存在时统一返回 403，不暴露账号是否存在；
 * - 转发请求会带上当前实例的随机标记头，命中时直接忽略，避免本实例自己给自己循环；
 *   其他实例的请求头名称不同，不会被误判。
 */
notifyReceiveRoutes.all('/:token', (req, res) => {
  const token = tokenSchema.parse(req.params.token);
  const user = userRepo.findByReceiveToken(token);

  if (!user || user.status !== 'active' || user.receive_enabled !== 1) {
    throw AppError.forbidden('收信接口未开启');
  }

  if (req.get(SELF_FORWARD_HEADER) === selfForwardMarker(user.receive_token)) {
    res.json({ ok: true, ignored: true });
    return;
  }

  const body = req.body as unknown;
  const bodyText =
    typeof body === 'string'
      ? body
      : body && typeof body === 'object'
        ? firstString(
            (body as Record<string, unknown>).text ??
              (body as Record<string, unknown>).message ??
              (body as Record<string, unknown>).body ??
              (body as Record<string, unknown>).content,
          )
        : '';

  const text = (
    bodyText ||
    firstString(req.query.text) ||
    firstString(req.query.message) ||
    firstString(req.query.body)
  )
    .trim()
    .slice(0, 4000);

  if (!text) throw AppError.badRequest('text 不能为空');

  const rawTitle =
    (body && typeof body === 'object'
      ? firstString((body as Record<string, unknown>).title)
      : '') || firstString(req.query.title);
  const title = (rawTitle.trim() || '外部通知').slice(0, 200);

  const silent =
    (body && typeof body === 'object' && (body as Record<string, unknown>).silent === true) ||
    firstString(req.query.silent) === '1' ||
    firstString(req.query.silent) === 'true';

  const notification = notificationService.push({
    userId: user.id,
    kind: 'external',
    title,
    body: text,
    app: '',
    payload: { external: true, source: 'api', ...(silent ? { silent: true } : {}) },
    refType: 'external',
    refId: '',
  });

  res.json({ ok: true, id: notification.id });
});
