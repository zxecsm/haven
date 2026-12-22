import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { BATCH_LIMIT } from '../../utils/batch.js';
import { isUlid } from '../../utils/id.js';
import { reminderService } from './service.js';

export const reminderRoutes = Router();
reminderRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');

const CreateInput = z.object({
  title: z.string().trim().min(1).max(200),
  note: z.string().max(2000).optional(),
  dueAt: z.number().int().nonnegative().nullable().optional(),
  remindAt: z.number().int().nonnegative().nullable().optional(),
  pinned: z.boolean().optional(),
});

const UpdateInput = CreateInput.partial();

const PageQuery = z.object({
  scope: z.enum(['pending', 'done']).default('pending'),
  /** 未完成视图：有期限 / 无期限 */
  group: z.enum(['due', 'plain']).optional(),
  limit: z.coerce.number().int().min(1).max(100).default(50),
  cursor: z.string().max(2048).optional(),
  /** 直接跳到第几页（与 cursor 二选一） */
  page: z.coerce.number().int().min(1).optional(),
});

const BatchInput = z.object({
  action: z.enum(['complete', 'uncomplete', 'pin', 'unpin', 'delete']),
  ids: z.array(idString).min(1).max(BATCH_LIMIT),
});

reminderRoutes.get('/', (req, res) => {
  const query = PageQuery.parse(req.query);
  res.json(
    reminderService.page(req.user!.id, query.scope, query.limit, {
      cursor: query.cursor,
      group: query.group,
      page: query.page,
    }),
  );
});

reminderRoutes.get('/summary', (req, res) => {
  res.json(reminderService.summary(req.user!.id));
});

reminderRoutes.delete('/completed', (req, res) => {
  res.json(reminderService.clearDone(req.user!.id));
});

reminderRoutes.post('/batch', (req, res) => {
  const input = BatchInput.parse(req.body ?? {});
  res.json(reminderService.batch(req.user!.id, input.action, input.ids));
});

reminderRoutes.post('/', (req, res) => {
  const input = CreateInput.parse(req.body ?? {});
  res.status(201).json(reminderService.create(req.user!.id, input));
});

reminderRoutes.patch('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = UpdateInput.parse(req.body ?? {});
  res.json(reminderService.update(req.user!.id, id, input));
});

reminderRoutes.post('/:id/toggle', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(reminderService.toggle(req.user!.id, id));
});

reminderRoutes.delete('/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  reminderService.remove(req.user!.id, id);
  res.status(204).end();
});
