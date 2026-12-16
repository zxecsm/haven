import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { isUlid } from '../../utils/id.js';
import { getTask, startTask } from '../tasks/service.js';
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
    withOffsetHeader(error, res);
    next(error);
  }
});

uploadRoutes.post('/:id/complete', async (req, res, next) => {
  const id = idString.parse(req.params.id);
  const userId = req.user!.id;

  try {
    const plan = await uploadService.planComplete(userId, id);

    // 跨设备落盘 = 大文件复制：交给后台任务，避免请求长时间阻塞甚至超时
    if (plan.async) {
      // 响应丢失后重试：仅在任务仍在排队 / 运行时复用，失败后允许重新落盘
      const existing = plan.taskId ? getTask(userId, plan.taskId) : null;
      if (existing && (existing.status === 'queued' || existing.status === 'running')) {
        res.status(202).json({ task: existing });
        return;
      }

      const task = startTask(
        userId,
        { app: 'files', type: 'upload-complete', title: `上传落盘：${plan.name}` },
        (context) => uploadService.complete(userId, id, context),
      );
      await uploadService.bindCompleteTask(userId, id, task.id).catch(() => undefined);
      res.status(202).json({ task });
      return;
    }

    res.json(await uploadService.complete(userId, id));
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
