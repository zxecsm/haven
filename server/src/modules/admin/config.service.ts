import { createHash, randomBytes } from 'node:crypto';

import { getConfig, updateConfig, type AppConfig, type DeepPartial } from '../../config/index.js';
import { db } from '../../db/client.js';
import { AppError } from '../../utils/errors.js';
import { timedToken, tokenStamp } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { decryptSecret, encryptSecretWithKey } from '../../utils/security/secret.js';

export interface PublicConfig {
  allowRegister: boolean;
  files: AppConfig['files'];
  uploads: AppConfig['uploads'];
  sessions: AppConfig['sessions'];
  security: AppConfig['security'];
  shares: AppConfig['shares'];
  logs: AppConfig['logs'];
  notifications: AppConfig['notifications'];
  limits: AppConfig['limits'];
  rateLimits: AppConfig['rateLimits'];
  runtime: AppConfig['runtime'];
  customHead: string;
  customBody: string;
  publicApi: {
    enabled: boolean;
    tokenPrefix: string;
    hasToken: boolean;
    allowAnonymous: boolean;
    rateLimitPerMinute: number;
    randomWallpaper: boolean;
    favicon: boolean;
  };
  secretKeyId: string;
}

export interface ConfigPatch {
  allowRegister?: boolean;
  files?: Partial<AppConfig['files']>;
  uploads?: Partial<AppConfig['uploads']>;
  sessions?: Partial<AppConfig['sessions']>;
  security?: Partial<AppConfig['security']>;
  shares?: Partial<AppConfig['shares']>;
  logs?: Partial<AppConfig['logs']>;
  notifications?: Partial<AppConfig['notifications']>;
  limits?: DeepPartial<AppConfig['limits']>;
  rateLimits?: Partial<AppConfig['rateLimits']>;
  runtime?: Partial<AppConfig['runtime']>;
  customHead?: string;
  customBody?: string;
  publicApi?: Partial<Omit<AppConfig['publicApi'], 'tokenHash' | 'tokenPrefix'>>;
}

function publicConfig(config = getConfig()): PublicConfig {
  // 深拷贝返回，避免调用方（例如按角色裁剪字段的管理接口）误改全局配置对象
  return structuredClone({
    allowRegister: config.allowRegister,
    files: config.files,
    uploads: config.uploads,
    sessions: config.sessions,
    security: config.security,
    shares: config.shares,
    logs: config.logs,
    notifications: config.notifications,
    limits: config.limits,
    rateLimits: config.rateLimits,
    runtime: config.runtime,
    customHead: config.customHead,
    customBody: config.customBody,
    publicApi: {
      enabled: config.publicApi.enabled,
      tokenPrefix: config.publicApi.tokenPrefix,
      hasToken: Boolean(config.publicApi.tokenHash),
      allowAnonymous: config.publicApi.allowAnonymous,
      rateLimitPerMinute: config.publicApi.rateLimitPerMinute,
      randomWallpaper: config.publicApi.randomWallpaper,
      favicon: config.publicApi.favicon,
    },
    secretKeyId: config.secretKeys.current,
  });
}

function mergeLimits(
  current: AppConfig['limits'],
  input: DeepPartial<AppConfig['limits']> | undefined,
): AppConfig['limits'] {
  if (!input) return current;
  const nested = <K extends Exclude<keyof AppConfig['limits'], 'batch' | 'pageSize'>>(key: K) => ({
    ...current[key],
    ...((input[key] as Partial<AppConfig['limits'][K]> | undefined) ?? {}),
  });
  return {
    batch: input.batch ?? current.batch,
    pageSize: input.pageSize ?? current.pageSize,
    notes: nested('notes'),
    bookmarks: nested('bookmarks'),
    images: nested('images'),
    wallpapers: nested('wallpapers'),
    music: nested('music'),
    reminders: nested('reminders'),
    ssh: nested('ssh'),
    friends: nested('friends'),
    chat: nested('chat'),
    search: nested('search'),
    files: nested('files'),
    shares: nested('shares'),
    clipboard: nested('clipboard'),
    notifications: nested('notifications'),
    tasks: nested('tasks'),
  };
}

function mergeConfig(input: ConfigPatch, current: AppConfig): AppConfig {
  return {
    ...current,
    ...(input.allowRegister !== undefined ? { allowRegister: input.allowRegister } : {}),
    files: { ...current.files, ...(input.files ?? {}) },
    uploads: { ...current.uploads, ...(input.uploads ?? {}) },
    sessions: { ...current.sessions, ...(input.sessions ?? {}) },
    security: { ...current.security, ...(input.security ?? {}) },
    shares: { ...current.shares, ...(input.shares ?? {}) },
    logs: { ...current.logs, ...(input.logs ?? {}) },
    notifications: { ...current.notifications, ...(input.notifications ?? {}) },
    limits: mergeLimits(current.limits, input.limits),
    rateLimits: { ...current.rateLimits, ...(input.rateLimits ?? {}) },
    runtime: { ...current.runtime, ...(input.runtime ?? {}) },
    ...(input.customHead !== undefined ? { customHead: input.customHead } : {}),
    ...(input.customBody !== undefined ? { customBody: input.customBody } : {}),
    publicApi: {
      ...current.publicApi,
      ...(input.publicApi ?? {}),
    },
    // 密钥环只能通过专门的轮换接口修改
    secretKeys: current.secretKeys,
  };
}

function publicTokenHash(token: string): string {
  return createHash('sha256').update(token).digest('hex');
}

export const adminConfigService = {
  get(): PublicConfig {
    return publicConfig();
  },

  update(actorId: string, input: ConfigPatch): PublicConfig {
    const next = mergeConfig(input, getConfig());
    const saved = updateConfig(next);
    if (input.runtime?.logLevel !== undefined) {
      logger.level = saved.runtime.logLevel;
    }
    logger.warn({ adminId: actorId, fields: Object.keys(input) }, '管理员更新系统配置');
    return publicConfig(saved);
  },

  /** 生成新的公开接口 Key；明文只在此处返回一次 */
  rotatePublicToken(actorId: string): { token: string; prefix: string } {
    // 形如 `hapi_<10 位时间戳>_<随机串>`；展示前缀只取随机段，避免不同 Key 前缀撞成一样
    const { token, hint: prefix } = timedToken('hapi', 24);
    const current = getConfig();
    updateConfig({
      publicApi: {
        ...current.publicApi,
        tokenHash: publicTokenHash(token),
        tokenPrefix: prefix,
      },
    });
    logger.warn({ adminId: actorId, prefix }, '管理员轮换公开接口 Key');
    return { token, prefix };
  },

  rotateSecretKey(actorId: string): { keyId: string; reencrypted: number } {
    const current = getConfig();
    const oldKeys = current.secretKeys;
    const keyId = `key_${tokenStamp()}_${randomBytes(4).toString('hex')}`;
    const secret = randomBytes(32).toString('base64url');

    // 先把新 key 放进密钥环，旧数据仍能解密；即使后面失败，也能回滚/重试
    updateConfig({
      secretKeys: {
        current: oldKeys.current,
        keys: { ...oldKeys.keys, [keyId]: secret },
      },
    });

    const rows = db.prepare('SELECT id, secret FROM ssh_host').all() as Array<{
      id: string;
      secret: string;
    }>;

    let reencrypted = 0;
    const update = db.prepare('UPDATE ssh_host SET secret = ? WHERE id = ?');
    for (const row of rows) {
      if (!row.secret) continue;
      const value = decryptSecret<unknown>(row.secret);
      update.run(encryptSecretWithKey(value, keyId, secret), row.id);
      reencrypted += 1;
    }

    const subsonicRows = db
      .prepare('SELECT user_id, password_enc FROM music_subsonic_account')
      .all() as Array<{ user_id: string; password_enc: string }>;
    const updateSubsonic = db.prepare(
      'UPDATE music_subsonic_account SET password_enc = ?, updated_at = ? WHERE user_id = ?',
    );
    for (const row of subsonicRows) {
      if (!row.password_enc) continue;
      const value = decryptSecret<unknown>(row.password_enc);
      updateSubsonic.run(encryptSecretWithKey(value, keyId, secret), Date.now(), row.user_id);
      reencrypted += 1;
    }

    // 全部迁移成功后才切换 current，并清理旧 key
    const saved = updateConfig({
      secretKeys: { current: keyId, keys: { [keyId]: secret } },
    });
    logger.warn({ adminId: actorId, keyId, reencrypted }, '管理员轮换敏感字段加密密钥');
    if (saved.secretKeys.current !== keyId) {
      throw new AppError('SECRET_ROTATE_FAILED', '密钥轮换失败', 500);
    }
    return { keyId, reencrypted };
  },
};
