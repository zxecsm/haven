import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { isUlid } from '../../utils/id.js';
import { UploadOffsetError, uploadService } from './service.js';

export const uploadRoutes = Router();
uploadRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, '上传会话 ID 不正确');

const InitInput = z.object({
  purpose: z.enum(['file', 'chat', 'music-video']),
  name: z.string().trim().min(1).max(255),
  size: z
    .number()
    .int()
    .nonnegative()
    .max(10 * 1024 * 1024 * 1024),
  mime: z.string().max(200).optional(),
  kind: z.enum(['image', 'voice', 'file']).optional(),
  path: z.string().max(1024).optional(),
  conflict: z.enum(['error', 'overwrite', 'rename', 'skip']).optional(),
  conversationId: z.string().max(64).optional(),
  replyToId: z.string().max(64).optional(),
  trackId: z.string().max(64).optional(),
  duration: z.number().int().nonnegative().max(3600).optional(),
});

/** 409 时把服务器偏移放进响应头，前端不用再发一次状态请求 */
function withOffsetHeader(error: unknown, res: import('express').Response): void {
  if (error instanceof UploadOffsetError) {
    res.setHeader('X-Upload-Offset', String(error.offset));
  }
}

uploadRoutes.post('/', async (req, res) => {
  const input = InitInput.parse(req.body ?? {});
  res.status(201).json(await uploadService.init(req.user!.id, input));
});

uploadRoutes.get('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(await uploadService.status(req.user!.id, id));
});

uploadRoutes.patch('/:id', async (req, res, next) => {
  const id = idString.parse(req.params.id);
  const offset = z.coerce.number().int().nonnegative().parse(req.query.offset);

  try {
    res.json(await uploadService.append(req.user!.id, id, offset, req));
  } catch (error) {
    if (!req.readableEnded) req.resume();
    withOffsetHeader(error, res);
    next(error);
  }
});

uploadRoutes.post('/:id/complete', async (req, res, next) => {
  const id = idString.parse(req.params.id);
  const userId = req.user!.id;

  try {
    const outcome = await uploadService.completeRequest(userId, id);
    if (outcome.kind === 'task') {
      res.status(202).json({ task: outcome.task });
      return;
    }
    res.json(outcome.result);
  } catch (error) {
    withOffsetHeader(error, res);
    next(error);
  }
});

uploadRoutes.delete('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  await uploadService.abort(req.user!.id, id);
  res.status(204).end();
});
