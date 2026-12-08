import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { cancelTask, clearFinishedTasks, getTask, listTasks, removeTask } from './service.js';

export const taskRoutes = Router();
taskRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, '任务 ID 不正确');

taskRoutes.get('/', (req, res) => {
  const items = listTasks(req.user!.id);
  res.json({
    items,
    active: items.filter((item) => item.status === 'queued' || item.status === 'running').length,
  });
});

taskRoutes.delete('/finished', (req, res) => {
  res.json({ removed: clearFinishedTasks(req.user!.id) });
});

taskRoutes.get('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const task = getTask(req.user!.id, id);
  if (!task) throw AppError.notFound('任务不存在或已过期');
  res.json(task);
});

taskRoutes.post('/:id/cancel', (req, res) => {
  const id = idString.parse(req.params.id);
  const task = cancelTask(req.user!.id, id);
  if (!task) throw AppError.notFound('任务不存在或已结束');
  res.json(task);
});

taskRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const removed = removeTask(req.user!.id, id);
  if (!removed) throw AppError.notFound('任务不存在或仍在运行');
  res.status(204).end();
});
