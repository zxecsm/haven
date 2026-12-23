import { isIP } from 'node:net';

import { Router } from 'express';
import { z } from 'zod';

import { vacuumDatabase } from '../../db/client.js';
import { LimitsPatchSchema, RateLimitsPatchSchema } from '../../config/index.js';
import { env } from '../../config/env.js';
import { requireAdmin, requireAuth, requireSuperadmin } from '../../middleware/auth.js';
import { AppError } from '../../utils/errors.js';
import { logger } from '../../utils/logger.js';
import { requestRestart, restartAvailable } from '../../runtime/restart.js';
import type { PublicUser } from '../user/types.js';
import { isSuperadmin } from '../user/roles.js';
import { adminConfigService } from './config.service.js';
import { adminLogRoutes } from './logs.routes.js';
import { overview } from './overview.service.js';
import { adminUserRoutes } from './users.routes.js';

export const adminRoutes = Router();
adminRoutes.use(requireAuth, requireAdmin);

const size = z
  .number()
  .int()
  .positive()
  .max(100 * 1024 * 1024 * 1024);

/** Trust Proxy 只接受预设关键字、跳数或 IP/CIDR 列表，避免写出无法启动的配置 */
function isValidTrustProxy(value: string): boolean {
  const normalized = value.trim().toLowerCase();
  if (!normalized) return false;
  const presets = [
    'off',
    '0',
    'false',
    'no',
    'on',
    'true',
    'yes',
    'all',
    'proxy',
    'loopback',
    'linklocal',
    'uniquelocal',
  ];
  if (presets.includes(normalized)) return true;
  if (/^\d+$/.test(normalized)) return Number(normalized) <= 100;
  return normalized.split(',').every((raw) => {
    const part = raw.trim();
    if (!part) return false;
    const [address, prefix, ...rest] = part.split('/');
    if (rest.length > 0 || !address) return false;
    const family = isIP(address);
    if (family === 0) return false;
    if (prefix === undefined) return true;
    if (!/^\d+$/.test(prefix)) return false;
    const max = family === 6 ? 128 : 32;
    const bits = Number(prefix);
    return bits >= 0 && bits <= max;
  });
}
const ConfigPatchSchema = z
  .object({
    allowRegister: z.boolean().optional(),
    files: z
      .object({
        allowConfigDir: z.boolean().optional(),
      })
      .optional(),
    uploads: z
      .object({
        fileManager: size.optional(),
        chatImage: size.optional(),
        chatVoice: size.optional(),
        chatFile: size.optional(),
        imageHost: size.optional(),
        wallpaper: size.optional(),
        avatar: size.optional(),
        music: size.optional(),
        musicCover: size.optional(),
        musicVideo: z.number().int().positive().optional(),
      })
      .optional(),
    sessions: z
      .object({
        ttlDays: z.number().int().min(1).max(365).optional(),
        maxPerUser: z.number().int().min(1).max(1000).optional(),
        maxLifetimeDays: z.number().int().min(1).max(365).optional(),
      })
      .optional(),
    security: z
      .object({
        loginWindowMinutes: z.number().int().min(1).max(1440).optional(),
        loginMaxAttempts: z.number().int().min(1).max(1000).optional(),
      })
      .optional(),
    shares: z.object({ monthlyLimit: z.number().int().min(0).max(10000).optional() }).optional(),
    logs: z
      .object({
        retentionDays: z.number().int().min(1).max(365).optional(),
        maxFileMb: z.number().int().min(1).max(1024).optional(),
      })
      .optional(),
    notifications: z
      .object({ forwardRetries: z.number().int().min(0).max(5).optional() })
      .optional(),
    limits: LimitsPatchSchema.optional(),
    rateLimits: RateLimitsPatchSchema.optional(),
    runtime: z
      .object({
        logLevel: z.enum(['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'silent']).optional(),
        cookieSecure: z.enum(['auto', 'always', 'never']).optional(),
        trustProxy: z
          .string()
          .max(200)
          .refine(isValidTrustProxy, 'Trust Proxy 配置不合法')
          .optional(),
      })
      .optional(),
    customHead: z.string().max(100_000).optional(),
    customBody: z.string().max(100_000).optional(),
    publicApi: z
      .object({
        enabled: z.boolean().optional(),
        allowAnonymous: z.boolean().optional(),
        rateLimitPerMinute: z.number().int().min(1).max(6000).optional(),
        randomWallpaper: z.boolean().optional(),
        favicon: z.boolean().optional(),
      })
      .optional(),
  })
  .refine((value) => Object.keys(value).length > 0, '至少提供一个配置项');

function configForUser(
  user: PublicUser | undefined,
  config: ReturnType<typeof adminConfigService.get>,
): ReturnType<typeof adminConfigService.get> {
  if (isSuperadmin(user)) return config;
  config.customHead = '';
  config.customBody = '';
  config.files = { allowConfigDir: false };
  config.publicApi = {
    ...config.publicApi,
    enabled: false,
    tokenPrefix: '',
    hasToken: false,
  };
  return config;
}

adminRoutes.get('/overview', async (req, res) => {
  const result = await overview();
  if (!isSuperadmin(req.user)) {
    result.server.dataDir = '';
    if (result.disk) result.disk.path = '';
  }
  res.json(result);
});

adminRoutes.get('/config', (req, res) => {
  res.json(configForUser(req.user, adminConfigService.get()));
});

adminRoutes.put('/config', (req, res) => {
  const input = ConfigPatchSchema.parse(req.body ?? {});
  if (!isSuperadmin(req.user)) {
    const adminKeys = new Set(['shares', 'runtime']);
    const forbidden = Object.entries(input).some(([key, value]) => {
      if (!adminKeys.has(key)) return true;
      if (key === 'runtime') {
        return Object.keys((value ?? {}) as Record<string, unknown>).some(
          (item) => item !== 'logLevel',
        );
      }
      return false;
    });
    if (forbidden) {
      throw AppError.forbidden('只有超级管理员可以修改日志、配额、限流、安全和上传配置');
    }
  }
  const updated = adminConfigService.update(
    req.user!.id,
    input as unknown as Parameters<typeof adminConfigService.update>[1],
  );
  res.json(configForUser(req.user, updated));
});

adminRoutes.get('/runtime', (req, res) => {
  const uptime = Math.round(process.uptime());
  res.json({
    node: process.version,
    nodeEnv: env.nodeEnv,
    host: env.host,
    port: env.port,
    ...(isSuperadmin(req.user) ? { dataDir: env.dataDir } : {}),
    publicDir: env.publicDir,
    pid: process.pid,
    uptime,
    startedAt: Date.now() - uptime * 1000,
    restartEnabled: restartAvailable(),
  });
});

adminRoutes.post('/server/restart', requireSuperadmin, (req, res) => {
  requestRestart(req.user!.id);
  res.status(202).json({ ok: true, restarting: true });
});

adminRoutes.post('/secret-key/rotate', requireSuperadmin, (req, res) => {
  res.json(adminConfigService.rotateSecretKey(req.user!.id));
});

adminRoutes.post('/public-api/rotate', requireSuperadmin, (req, res) => {
  res.json(adminConfigService.rotatePublicToken(req.user!.id));
});

adminRoutes.post('/vacuum', requireSuperadmin, (req, res) => {
  const result = vacuumDatabase();
  logger.info(
    { adminId: req.user!.id, freedBytes: result.freedBytes, durationMs: result.durationMs },
    '数据库 VACUUM 完成',
  );
  res.json(result);
});

adminRoutes.use('/users', adminUserRoutes);
adminRoutes.use('/logs', adminLogRoutes);
