import { Router } from 'express';
import { z } from 'zod';

import { queryLogs, logStats } from './logs.service.js';

export const adminLogRoutes = Router();

const Query = z.object({
  after: z.coerce.number().int().nonnegative().optional(),
  before: z.coerce.number().int().nonnegative().optional(),
  levels: z.string().trim().max(100).optional(),
  q: z.string().trim().max(200).optional(),
  limit: z.coerce.number().int().min(1).max(200).default(100),
});

adminLogRoutes.get('/', (req, res) => {
  const input = Query.parse(req.query);
  const levels = input.levels
    ?.split(',')
    .map((level) => level.trim())
    .filter(Boolean);

  res.json(
    queryLogs({
      after: input.after,
      before: input.before,
      levels,
      q: input.q,
      limit: input.limit,
    }),
  );
});

adminLogRoutes.get('/stats', (_req, res) => {
  res.json(logStats());
});
