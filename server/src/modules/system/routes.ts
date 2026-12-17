import { Router } from 'express';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { adminConfigService } from '../admin/config.service.js';
import { isAdmin, isSuperadmin } from '../user/roles.js';

export const systemRoutes = Router();
systemRoutes.use(requireAuth);

function requireAdmin(user: Parameters<typeof isAdmin>[0]): void {
  if (!isAdmin(user)) throw AppError.forbidden('只有管理员可以修改系统设置');
}

systemRoutes.get('/settings', (req, res) => {
  requireAdmin(req.user);
  const config = getConfig();
  res.json({ allowRegister: config.allowRegister });
});

const SettingsInput = z.object({
  allowRegister: z.boolean().optional(),
});

systemRoutes.patch('/settings', (req, res) => {
  requireAdmin(req.user);
  const input = SettingsInput.parse(req.body ?? {});
  if (input.allowRegister !== undefined && !isSuperadmin(req.user)) {
    throw AppError.forbidden('只有超级管理员可以修改注册开关');
  }
  const config = adminConfigService.update(req.user!.id, input);
  res.json({ allowRegister: config.allowRegister });
});
