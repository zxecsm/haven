import { randomBytes } from 'node:crypto';
import { mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { z } from 'zod';

import { appConfigDir, appConfigFile } from './paths.js';

const MB = 1024 * 1024;
const GB = 1024 * MB;

const UPLOAD_DEFAULTS = {
  fileManager: 10 * GB,
  library: 10 * GB,
  chatImage: 20 * MB,
  chatVoice: 50 * MB,
  chatFile: 10 * GB,
  imageHost: 20 * MB,
  wallpaper: 20 * MB,
  avatar: 5 * MB,
  music: 200 * MB,
  musicCover: 5 * MB,
};

const UploadSchema = z.object({
  fileManager: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(10 * GB),
  library: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(10 * GB),
  chatImage: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(20 * MB),
  chatVoice: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(50 * MB),
  chatFile: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(10 * GB),
  imageHost: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(20 * MB),
  wallpaper: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(20 * MB),
  avatar: z
    .number()
    .int()
    .positive()
    .max(100 * MB)
    .default(5 * MB),
  music: z
    .number()
    .int()
    .positive()
    .max(100 * GB)
    .default(200 * MB),
  musicCover: z
    .number()
    .int()
    .positive()
    .max(100 * MB)
    .default(5 * MB),
});

const SecretKeysSchema = z.object({
  current: z.string().min(1).max(64),
  keys: z.record(z.string().min(1).max(64), z.string().min(32).max(256)),
});

const LOG_LEVELS = ['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'silent'] as const;

function defaultLogLevel(): (typeof LOG_LEVELS)[number] {
  const value = (process.env.LOG_LEVEL ?? '').trim().toLowerCase();
  return (LOG_LEVELS as readonly string[]).includes(value)
    ? (value as (typeof LOG_LEVELS)[number])
    : process.env.NODE_ENV === 'production'
      ? 'info'
      : 'debug';
}

function defaultCookieSecure(): 'auto' | 'always' | 'never' {
  const value = (process.env.COOKIE_SECURE ?? '').trim().toLowerCase();
  if (['1', 'true', 'on', 'yes', 'always'].includes(value)) return 'always';
  if (['0', 'false', 'off', 'no', 'never'].includes(value)) return 'never';
  return 'auto';
}

const ConfigFileSchema = z.object({
  /** 是否开放注册；默认关闭，首次创建管理员后由超级管理员按需开启 */
  allowRegister: z.boolean().default(false),
  /** 文件管理器行为 */
  files: z
    .object({
      /** 是否允许超级管理员在文件管理器中访问 .h_config（配置、数据库、日志） */
      allowConfigDir: z.boolean().default(false),
    })
    .default({ allowConfigDir: false }),
  uploads: UploadSchema.default(UPLOAD_DEFAULTS),
  sessions: z
    .object({
      ttlDays: z.number().int().min(1).max(365).default(7),
      maxPerUser: z.number().int().min(1).max(1000).default(100),
      maxLifetimeDays: z.number().int().min(1).max(365).default(60),
    })
    .default({ ttlDays: 7, maxPerUser: 100, maxLifetimeDays: 60 }),
  security: z
    .object({
      /** 登录失败限流窗口（分钟） */
      loginWindowMinutes: z.number().int().min(1).max(1440).default(30),
      /** 窗口内最多失败次数 */
      loginMaxAttempts: z.number().int().min(1).max(1000).default(30),
    })
    .default({ loginWindowMinutes: 30, loginMaxAttempts: 30 }),
  shares: z
    .object({
      /** 每用户每个自然月最多创建的分享数，0 表示不限制 */
      monthlyLimit: z.number().int().min(0).max(10000).default(100),
    })
    .default({ monthlyLimit: 100 }),
  logs: z
    .object({
      retentionDays: z.number().int().min(1).max(365).default(14),
      maxFileMb: z.number().int().min(1).max(1024).default(20),
    })
    .default({ retentionDays: 14, maxFileMb: 20 }),
  libraryTrash: z
    .object({
      retentionDays: z.number().int().min(1).max(365).default(7),
    })
    .default({ retentionDays: 7 }),
  notifications: z
    .object({
      /** 外部转发失败后的全局重试次数（不含首次请求） */
      forwardRetries: z.number().int().min(0).max(5).default(1),
    })
    .default({ forwardRetries: 1 }),
  /** 运行环境配置；与启动环境变量分离，页面可修改其中一部分 */
  runtime: z
    .object({
      logLevel: z.enum(LOG_LEVELS).default(defaultLogLevel),
      cookieSecure: z.enum(['auto', 'always', 'never']).default(defaultCookieSecure),
      /** 传给 Express trust proxy；修改后需重启 */
      trustProxy: z
        .string()
        .max(200)
        .default(process.env.TRUST_PROXY ?? 'off'),
    })
    .default({
      logLevel: defaultLogLevel(),
      cookieSecure: defaultCookieSecure(),
      trustProxy: process.env.TRUST_PROXY ?? 'off',
    }),
  /** 管理员自定义代码；仅注入页面，不做净化，等价于授予管理员页面脚本权限 */
  customHead: z.string().max(100_000).default(''),
  customBody: z.string().max(100_000).default(''),
  /** 对外公开的只读接口：随机壁纸、网站图标 */
  publicApi: z
    .object({
      enabled: z.boolean().default(false),
      tokenHash: z.string().max(128).default(''),
      tokenPrefix: z.string().max(16).default(''),
      allowAnonymous: z.boolean().default(false),
      rateLimitPerMinute: z.number().int().min(1).max(6000).default(60),
      randomWallpaper: z.boolean().default(true),
      favicon: z.boolean().default(true),
    })
    .default({
      enabled: false,
      tokenHash: '',
      tokenPrefix: '',
      allowAnonymous: false,
      rateLimitPerMinute: 60,
      randomWallpaper: true,
      favicon: true,
    }),
  /** 密钥环：current 指向当前加密密钥；轮换时旧 key 可暂时保留以解密历史密文 */
  secretKeys: SecretKeysSchema.default(() => ({
    current: 'default',
    keys: { default: randomBytes(32).toString('base64url') },
  })),
});

export type AppConfig = z.infer<typeof ConfigFileSchema>;
export type UploadConfig = AppConfig['uploads'];

const configPath = appConfigFile();

let current: AppConfig = load();

function load(): AppConfig {
  mkdirSync(appConfigDir(), { recursive: true });

  let raw: unknown = {};
  try {
    raw = JSON.parse(readFileSync(configPath, 'utf8'));
  } catch {
    // 不存在或损坏时使用默认值，下面会写回一份
  }

  const parsed = ConfigFileSchema.safeParse(raw);
  if (!parsed.success) {
    throw new Error(`config.json 校验失败：${parsed.error.issues[0]?.message ?? '未知错误'}`);
  }

  if (JSON.stringify(raw) !== JSON.stringify(parsed.data)) save(parsed.data);
  return Object.freeze(parsed.data);
}

function save(config: AppConfig): void {
  const tmp = `${configPath}.tmp`;
  writeFileSync(tmp, `${JSON.stringify(config, null, 2)}\n`, 'utf8');
  renameSync(tmp, configPath);
}

export function getConfig(): AppConfig {
  return current;
}

export function updateConfig(patch: Partial<AppConfig>): AppConfig {
  current = Object.freeze(ConfigFileSchema.parse({ ...current, ...patch }));
  save(current);
  return current;
}

export { MB, GB };
