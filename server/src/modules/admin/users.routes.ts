import { Router } from 'express';
import { z } from 'zod';

import { isUlid } from '../../utils/id.js';
import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';
import { adminUserService } from './users.service.js';

export const adminUserRoutes = Router();

const idString = z.string().refine(isUlid, '用户标识不正确');
const PageQuery = z.object({
  q: z.string().trim().max(100).optional(),
  status: z.enum(['active', 'disabled']).optional(),
  role: z.enum(['superadmin', 'admin', 'member']).optional(),
  page: z.coerce.number().int().min(1).default(1),
  pageSize: z.coerce.number().int().min(1).max(100).default(20),
  limit: z.coerce.number().int().min(1).max(100).optional(),
  cursor: z.string().max(4096).optional(),
});

adminUserRoutes.get('/', (req, res) => {
  const query = PageQuery.parse(req.query);
  res.json(
    adminUserService.list(
      {
        q: query.q,
        status: query.status,
        role: query.role,
        limit: query.limit ?? query.pageSize,
        offset: (query.page - 1) * (query.limit ?? query.pageSize),
      },
      query.cursor,
    ),
  );
});

const CreateInput = z.object({
  username: z.string().trim().min(2).max(32).regex(USERNAME_PATTERN, USERNAME_RULE),
  displayName: z.string().trim().max(32).optional(),
  password: z.string().min(6).max(128),
  role: z.enum(['admin', 'member']).optional(),
});

adminUserRoutes.post('/', async (req, res) => {
  const input = CreateInput.parse(req.body ?? {});
  res.status(201).json(await adminUserService.create(req.user!.id, input));
});

adminUserRoutes.post('/batch', async (req, res) => {
  const input = z
    .object({
      action: z.enum(['disable', 'enable', 'reset2fa', 'delete']),
      ids: z.array(idString).min(1).max(200),
    })
    .parse(req.body ?? {});
  res.json(await adminUserService.batch(req.user!.id, input.action, input.ids));
});

adminUserRoutes.patch('/:id/status', (req, res) => {
  const id = idString.parse(req.params.id);
  const { status } = z.object({ status: z.enum(['active', 'disabled']) }).parse(req.body ?? {});
  adminUserService.setStatus(req.user!.id, id, status);
  res.json({ ok: true });
});

adminUserRoutes.patch('/:id/role', (req, res) => {
  const id = idString.parse(req.params.id);
  const { role } = z.object({ role: z.enum(['admin', 'member']) }).parse(req.body ?? {});
  res.json(adminUserService.setRole(req.user!.id, id, role));
});

adminUserRoutes.post('/:id/transfer-superadmin', async (req, res) => {
  const id = idString.parse(req.params.id);
  const input = z
    .object({
      password: z.string().min(1).max(128),
      code: z
        .string()
        .regex(/^\d{6}$/)
        .optional(),
    })
    .parse(req.body ?? {});
  await adminUserService.transferSuperadmin(req.user!.id, id, input.password, input.code);
  res.json({ ok: true });
});

adminUserRoutes.post('/:id/password', async (req, res) => {
  const id = idString.parse(req.params.id);
  const { password } = z.object({ password: z.string().min(6).max(128) }).parse(req.body ?? {});
  await adminUserService.resetPassword(req.user!.id, id, password);
  res.json({ ok: true });
});

adminUserRoutes.post('/:id/2fa/reset', (req, res) => {
  const id = idString.parse(req.params.id);
  adminUserService.resetTwoFactor(req.user!.id, id);
  res.json({ ok: true });
});

adminUserRoutes.get('/:id/sessions', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json({ items: adminUserService.listSessions(req.user!.id, id) });
});

adminUserRoutes.delete('/:id/sessions', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json({ revoked: adminUserService.revokeSessions(req.user!.id, id) });
});

adminUserRoutes.delete('/:id/sessions/:sessionId', (req, res) => {
  const id = idString.parse(req.params.id);
  const sessionId = idString.parse(req.params.sessionId);
  adminUserService.revokeSession(req.user!.id, id, sessionId);
  res.status(204).end();
});

adminUserRoutes.delete('/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  await adminUserService.remove(req.user!.id, id);
  res.status(204).end();
});
