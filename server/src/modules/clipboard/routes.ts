import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { clipboardService } from './service.js';

export const clipboardRoutes = Router();
clipboardRoutes.use(requireAuth);

clipboardRoutes.get('/', (req, res) => {
  res.json(clipboardService.get(req.user!.id));
});

clipboardRoutes.post('/', (req, res) => {
  const input = z
    .object({
      text: z.string(),
      source: z.string().trim().max(80).default(''),
      clientConnId: z.string().trim().max(64).default(''),
    })
    .parse(req.body ?? {});

  res.json(clipboardService.save(req.user!.id, input));
});
