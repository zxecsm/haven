import { randomInt } from 'node:crypto';

import { createSession, type CreateSessionMeta } from '../../auth/session.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { nowMs } from '../../utils/time.js';
import { toPublicUser } from '../user/types.js';

/**
 * 免密登录（类似旧版「已登录设备批准」）：
 * - 未登录设备输入用户名，生成 6 位码
 * - 码通过 WebSocket 推给该用户所有已登录设备
 * - 已登录设备点「批准」后，未登录设备轮询到 approved 并拿到会话
 * 待批准记录只放内存，2 分钟过期；服务重启后重新发起即可。
 */
interface PendingLogin {
  userId: string;
  username: string;
  code: string;
  ip: string;
  userAgent: string;
  expiresAt: number;
  status: 'pending' | 'approved';
}

const pending = new Map<string, PendingLogin>();
const TTL_MS = 2 * 60 * 1000;

function keyOf(userId: string, code: string): string {
  return `${userId}:${code}`;
}

function cleanup(): void {
  const now = nowMs();
  for (const [key, item] of pending) {
    if (item.expiresAt <= now) pending.delete(key);
  }
}

function newCode(userId: string): string {
  for (let attempt = 0; attempt < 10; attempt += 1) {
    const code = String(randomInt(0, 100_000_000)).padStart(8, '0');
    if (!pending.has(keyOf(userId, code))) return code;
  }
  throw AppError.badRequest('登录码生成失败，请重试');
}

export const passwordlessService = {
  request(username: string, meta: CreateSessionMeta) {
    cleanup();
    const row = userRepo.findByUsername(username);
    if (!row || row.status !== 'active' || row.allow_remote_login !== 1) {
      throw AppError.forbidden('该账号未开启免密登录');
    }

    const code = newCode(row.id);
    const expiresAt = nowMs() + TTL_MS;

    pending.set(keyOf(row.id, code), {
      userId: row.id,
      username: row.username,
      code,
      ip: meta.ip,
      userAgent: meta.userAgent.slice(0, 255),
      expiresAt,
      status: 'pending',
    });

    publishToUser(row.id, 'auth', {
      kind: 'login-request',
      code,
      ip: meta.ip,
      userAgent: meta.userAgent.slice(0, 255),
      expiresAt,
    });

    return { code, expiresAt };
  },

  /** 请求端轮询：pending 继续等，approved 直接下发会话 */
  status(username: string, code: string) {
    cleanup();
    const row = userRepo.findByUsername(username);
    if (!row) throw AppError.notFound('登录请求不存在');
    if (row.status !== 'active' || row.allow_remote_login !== 1) {
      throw AppError.forbidden('该账号未开启免密登录');
    }

    const item = pending.get(keyOf(row.id, code));
    if (!item) throw AppError.notFound('登录请求已过期，请重新发起');

    if (item.status === 'pending') {
      return { status: 'pending' as const };
    }

    const { token, expiresAt } = createSession(row.id, {
      ip: item.ip,
      userAgent: item.userAgent,
    });
    pending.delete(keyOf(row.id, code));

    return {
      status: 'approved' as const,
      token,
      expiresAt,
      user: toPublicUser(row),
    };
  },

  approve(userId: string, code: string) {
    cleanup();
    const item = pending.get(keyOf(userId, code));
    if (!item) throw AppError.notFound('登录请求不存在或已过期');
    if (item.expiresAt <= nowMs()) {
      pending.delete(keyOf(userId, code));
      throw AppError.notFound('登录请求已过期');
    }

    item.status = 'approved';
    return { ok: true };
  },

  deny(userId: string, code: string) {
    cleanup();
    pending.delete(keyOf(userId, code));
    return { ok: true };
  },
};
