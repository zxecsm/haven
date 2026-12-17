import { randomBytes } from 'node:crypto';
import { mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { z } from 'zod';

import { appConfigDir, appConfigFile } from './paths.js';

const MB = 1024 * 1024;
const GB = 1024 * MB;
/** 配置结构版本，用于一次性迁移旧默认值 */
const CONFIG_VERSION = 2;

const UPLOAD_DEFAULTS = {
  fileManager: 10 * GB,
  chatImage: 20 * MB,
  chatVoice: 10 * MB,
  chatFile: 10 * GB,
  imageHost: 20 * MB,
  wallpaper: 20 * MB,
  avatar: 5 * MB,
  music: 50 * MB,
  musicCover: 5 * MB,
  musicVideo: 200 * MB,
};

const UploadSchema = z.object({
  fileManager: z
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
    .default(10 * MB),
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
    .default(50 * MB),
  musicCover: z
    .number()
    .int()
    .positive()
    .max(100 * MB)
    .default(5 * MB),
  /** MV 大小和其他上传项一样由管理后台自由配置，默认 200MB */
  musicVideo: z
    .number()
    .int()
    .positive()
    .default(200 * MB),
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

function limitedInt(min: number, max: number, fallback: number) {
  return z.number().int().min(min).max(max).default(fallback);
}

const LIMIT_DEFAULTS = {
  batch: 200,
  pageSize: 200,
  notes: { count: 10_000, folders: 1_000, depth: 8, direct: 1_000 },
  bookmarks: { count: 20_000, groups: 1_000, depth: 8 },
  images: { count: 10_000 },
  wallpapers: { count: 10_000 },
  music: {
    tracks: 10_000,
    playlists: 500,
    playlistTracks: 2_000,
    favorites: 2_000,
    favoritePlaylists: 2_000,
  },
  reminders: { pending: 5_000, total: 20_000 },
  ssh: {
    hosts: 1_000,
    groups: 200,
    groupDepth: 4,
    quickGroups: 100,
    quickCommandsPerGroup: 200,
    quickCommandsTotal: 2_000,
  },
  friends: { max: 5_000 },
  chat: {
    /** 单个群聊的成员上限（含群主） */
    groupMembers: 200,
    /** 每个用户作为群主可拥有的群数量；0 表示不限制 */
    groups: 0,
  },
  search: { engines: 20, history: 100 },
  files: {
    favorites: 200,
    history: 100,
    textFileMb: 10,
    offlineDownloadGb: 10,
    scanFiles: 5_000,
    scanErrors: 12,
    /** 搜索快照最多扫描多少个条目；0 表示不限制 */
    searchEntries: 200_000,
    /** 深度搜索最大层级；0 表示不限制 */
    searchDepth: 0,
    /** 搜索快照保留秒数 */
    searchSnapshotTtlSec: 300,
    /** 每个用户最多保留几个搜索快照 */
    searchSnapshotsPerUser: 4,
  },
  shares: { maxExpireDays: 365 },
  clipboard: { maxMb: 2 },
  notifications: { max: 1_000 },
  tasks: { history: 100 },
} as const;

const RATE_LIMIT_DEFAULTS = {
  apiPerMinute: 600,
  authPasswordlessPerMinute: 20,
  bookmarkMetadataPerMinute: 20,
  bookmarkIconPerMinute: 60,
  searchIconPerMinute: 20,
  shareUnlockPerMinute: 10,
  sshTestPerMinute: 5,
  forwardTestPerMinute: 5,
} as const;

export const ConfigFileSchema = z.object({
  /** 配置结构版本，仅内部使用 */
  configVersion: z.number().int().default(CONFIG_VERSION),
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
      maxFileMb: z.number().int().min(1).max(1024).default(10),
    })
    .default({ retentionDays: 14, maxFileMb: 10 }),
  notifications: z
    .object({
      /** 外部转发失败后的全局重试次数（不含首次请求） */
      forwardRetries: z.number().int().min(0).max(5).default(1),
    })
    .default({ forwardRetries: 1 }),
  /** 用户内容配额与文件/接口限制 */
  limits: z
    .object({
      batch: limitedInt(1, 1_000, LIMIT_DEFAULTS.batch),
      pageSize: limitedInt(1, 500, LIMIT_DEFAULTS.pageSize),
      notes: z
        .object({
          count: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.notes.count),
          folders: limitedInt(1, 100_000, LIMIT_DEFAULTS.notes.folders),
          depth: limitedInt(1, 32, LIMIT_DEFAULTS.notes.depth),
          direct: limitedInt(1, 100_000, LIMIT_DEFAULTS.notes.direct),
        })
        .default(LIMIT_DEFAULTS.notes),
      bookmarks: z
        .object({
          count: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.bookmarks.count),
          groups: limitedInt(1, 100_000, LIMIT_DEFAULTS.bookmarks.groups),
          depth: limitedInt(1, 32, LIMIT_DEFAULTS.bookmarks.depth),
        })
        .default(LIMIT_DEFAULTS.bookmarks),
      images: z
        .object({ count: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.images.count) })
        .default(LIMIT_DEFAULTS.images),
      wallpapers: z
        .object({ count: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.wallpapers.count) })
        .default(LIMIT_DEFAULTS.wallpapers),
      music: z
        .object({
          tracks: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.music.tracks),
          playlists: limitedInt(1, 100_000, LIMIT_DEFAULTS.music.playlists),
          playlistTracks: limitedInt(1, 100_000, LIMIT_DEFAULTS.music.playlistTracks),
          favorites: limitedInt(1, 100_000, LIMIT_DEFAULTS.music.favorites),
          favoritePlaylists: limitedInt(1, 100_000, LIMIT_DEFAULTS.music.favoritePlaylists),
        })
        .default(LIMIT_DEFAULTS.music),
      reminders: z
        .object({
          pending: limitedInt(1, 100_000, LIMIT_DEFAULTS.reminders.pending),
          total: limitedInt(1, 1_000_000, LIMIT_DEFAULTS.reminders.total),
        })
        .default(LIMIT_DEFAULTS.reminders),
      ssh: z
        .object({
          hosts: limitedInt(1, 100_000, LIMIT_DEFAULTS.ssh.hosts),
          groups: limitedInt(1, 10_000, LIMIT_DEFAULTS.ssh.groups),
          groupDepth: limitedInt(1, 32, LIMIT_DEFAULTS.ssh.groupDepth),
          quickGroups: limitedInt(1, 10_000, LIMIT_DEFAULTS.ssh.quickGroups),
          quickCommandsPerGroup: limitedInt(1, 10_000, LIMIT_DEFAULTS.ssh.quickCommandsPerGroup),
          quickCommandsTotal: limitedInt(1, 100_000, LIMIT_DEFAULTS.ssh.quickCommandsTotal),
        })
        .default(LIMIT_DEFAULTS.ssh),
      friends: z
        .object({ max: limitedInt(1, 100_000, LIMIT_DEFAULTS.friends.max) })
        .default(LIMIT_DEFAULTS.friends),
      chat: z
        .object({
          groupMembers: limitedInt(1, 10_000, LIMIT_DEFAULTS.chat.groupMembers),
          groups: limitedInt(0, 100_000, LIMIT_DEFAULTS.chat.groups),
        })
        .default(LIMIT_DEFAULTS.chat),
      search: z
        .object({
          engines: limitedInt(1, 1_000, LIMIT_DEFAULTS.search.engines),
          history: limitedInt(1, 10_000, LIMIT_DEFAULTS.search.history),
        })
        .default(LIMIT_DEFAULTS.search),
      files: z
        .object({
          favorites: limitedInt(1, 100_000, LIMIT_DEFAULTS.files.favorites),
          history: limitedInt(1, 10_000, LIMIT_DEFAULTS.files.history),
          textFileMb: limitedInt(1, 100, LIMIT_DEFAULTS.files.textFileMb),
          offlineDownloadGb: limitedInt(1, 10_240, LIMIT_DEFAULTS.files.offlineDownloadGb),
          scanFiles: limitedInt(1, 100_000, LIMIT_DEFAULTS.files.scanFiles),
          scanErrors: limitedInt(1, 1_000, LIMIT_DEFAULTS.files.scanErrors),
          searchEntries: z
            .number()
            .int()
            .min(0)
            .max(10_000_000)
            .default(LIMIT_DEFAULTS.files.searchEntries),
          searchDepth: limitedInt(0, 1_024, LIMIT_DEFAULTS.files.searchDepth),
          searchSnapshotTtlSec: limitedInt(30, 86_400, LIMIT_DEFAULTS.files.searchSnapshotTtlSec),
          searchSnapshotsPerUser: limitedInt(1, 32, LIMIT_DEFAULTS.files.searchSnapshotsPerUser),
        })
        .default(LIMIT_DEFAULTS.files),
      shares: z
        .object({ maxExpireDays: limitedInt(1, 3_650, LIMIT_DEFAULTS.shares.maxExpireDays) })
        .default(LIMIT_DEFAULTS.shares),
      clipboard: z
        .object({ maxMb: limitedInt(1, 100, LIMIT_DEFAULTS.clipboard.maxMb) })
        .default(LIMIT_DEFAULTS.clipboard),
      notifications: z
        .object({ max: limitedInt(1, 100_000, LIMIT_DEFAULTS.notifications.max) })
        .default(LIMIT_DEFAULTS.notifications),
      tasks: z
        .object({ history: limitedInt(1, 10_000, LIMIT_DEFAULTS.tasks.history) })
        .default(LIMIT_DEFAULTS.tasks),
    })
    .default(LIMIT_DEFAULTS),
  /** 接口限流，单位：次/分钟 */
  rateLimits: z
    .object({
      apiPerMinute: limitedInt(1, 100_000, RATE_LIMIT_DEFAULTS.apiPerMinute),
      authPasswordlessPerMinute: limitedInt(
        1,
        100_000,
        RATE_LIMIT_DEFAULTS.authPasswordlessPerMinute,
      ),
      bookmarkMetadataPerMinute: limitedInt(
        1,
        100_000,
        RATE_LIMIT_DEFAULTS.bookmarkMetadataPerMinute,
      ),
      bookmarkIconPerMinute: limitedInt(
        1,
        100_000,
        RATE_LIMIT_DEFAULTS.bookmarkIconPerMinute,
      ),
      searchIconPerMinute: limitedInt(1, 100_000, RATE_LIMIT_DEFAULTS.searchIconPerMinute),
      shareUnlockPerMinute: limitedInt(1, 100_000, RATE_LIMIT_DEFAULTS.shareUnlockPerMinute),
      sshTestPerMinute: limitedInt(1, 100_000, RATE_LIMIT_DEFAULTS.sshTestPerMinute),
      forwardTestPerMinute: limitedInt(1, 100_000, RATE_LIMIT_DEFAULTS.forwardTestPerMinute),
    })
    .default(RATE_LIMIT_DEFAULTS),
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

/** 深层可选，用于管理员增量更新嵌套配置 */
export type DeepPartial<T> = {
  [K in keyof T]?: T[K] extends object ? DeepPartial<T[K]> : T[K];
};

function optionalPatchField(schema: z.ZodType): z.ZodType {
  let base = schema;
  while (base instanceof z.ZodDefault) base = base.unwrap() as z.ZodType;
  if (base instanceof z.ZodObject) {
    base = z.object(patchShapeOf(base));
  }
  return base.optional();
}

function patchShapeOf(schema: z.ZodType): z.ZodRawShape {
  let base = schema;
  while (base instanceof z.ZodDefault) base = base.unwrap() as z.ZodType;
  const shape = (base as z.ZodObject<z.ZodRawShape>).shape;
  return Object.fromEntries(
    Object.entries(shape).map(([key, field]) => [key, optionalPatchField(field as z.ZodType)]),
  );
}

/** 只校验、不填默认值，避免增量更新把未提交的字段重置为默认值 */
export const LimitsPatchSchema = z.object(patchShapeOf(ConfigFileSchema.shape.limits));
export const RateLimitsPatchSchema = z.object(patchShapeOf(ConfigFileSchema.shape.rateLimits));

const configPath = appConfigFile();

/** 旧默认值：只升级仍然等于这些值的配置，避免覆盖管理员手动设置 */
const LEGACY_DEFAULTS = {
  chatVoice: 50 * MB,
  music: 200 * MB,
  logsMaxFileMb: 20,
  textFileMb: 2,
  offlineDownloadGb: 4,
  clipboardMaxMb: 1,
};

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function migrateConfig(raw: unknown): unknown {
  const root = asRecord(raw);
  if (!root) return raw;
  const version = typeof root.configVersion === 'number' ? root.configVersion : 0;
  if (version >= CONFIG_VERSION) return raw;

  const uploads = asRecord(root.uploads);
  if (uploads) {
    if (uploads.chatVoice === LEGACY_DEFAULTS.chatVoice) uploads.chatVoice = 10 * MB;
    if (uploads.music === LEGACY_DEFAULTS.music) uploads.music = 50 * MB;
    // 文件库不再是独立配置，内部统一取各上传类型的最大上限
    delete uploads.library;
  }

  const logs = asRecord(root.logs);
  if (logs && logs.maxFileMb === LEGACY_DEFAULTS.logsMaxFileMb) logs.maxFileMb = 10;

  const limits = asRecord(root.limits);
  const files = asRecord(limits?.files);
  if (files) {
    if (files.textFileMb === LEGACY_DEFAULTS.textFileMb) files.textFileMb = 10;
    if (files.offlineDownloadGb === LEGACY_DEFAULTS.offlineDownloadGb) files.offlineDownloadGb = 10;
  }
  const clipboard = asRecord(limits?.clipboard);
  if (clipboard && clipboard.maxMb === LEGACY_DEFAULTS.clipboardMaxMb) clipboard.maxMb = 2;

  root.configVersion = CONFIG_VERSION;
  return root;
}

function load(): AppConfig {
  mkdirSync(appConfigDir(), { recursive: true });

  let raw: unknown = {};
  try {
    raw = JSON.parse(readFileSync(configPath, 'utf8'));
  } catch {
    // 不存在或损坏时使用默认值，下面会写回一份
  }
  raw = migrateConfig(raw);

  const parsed = ConfigFileSchema.safeParse(raw);
  if (!parsed.success) {
    throw new Error(`config.json 校验失败：${parsed.error.issues[0]?.message ?? '未知错误'}`);
  }

  if (JSON.stringify(raw) !== JSON.stringify(parsed.data)) save(parsed.data);
  return Object.freeze(parsed.data);
}

let current: AppConfig = load();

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
