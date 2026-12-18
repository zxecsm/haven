import { randomBytes, randomInt } from 'node:crypto';

import { createSession, type CreateSessionMeta } from '../../auth/session.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { nowMs } from '../../utils/time.js';
import { toPublicUser } from '../user/types.js';
import { notifyLogin } from './loginNotice.js';

/**
 * 免密登录（类似旧版「已登录设备批准」）：
 * - 未登录设备输入用户名，生成随机请求令牌和 2 位匹配数字
 * - 匹配数字显示在登录页，3 个候选数字通过 WebSocket 推给该用户所有已登录设备
 * - 已登录设备只能选择一次，选对才批准；选错则本次请求立即作废
 * 待批准记录只放内存，2 分钟过期；服务重启后重新发起即可。
 */
interface PendingLogin {
  userId: string;
  username: string;
  requestId: string;
  matchNumber: string;
  ip: string;
  userAgent: string;
  expiresAt: number;
  status: 'pending' | 'approved';
}

const pending = new Map<string, PendingLogin>();
const TTL_MS = 2 * 60 * 1000;
/** 单用户同时最多保留的待批准请求数，避免被恶意刷屏推送 */
const MAX_PENDING_PER_USER = 3;

function keyOf(userId: string, requestId: string): string {
  return `${userId}:${requestId}`;
}

function cleanup(): void {
  const now = nowMs();
  for (const [key, item] of pending) {
    if (item.expiresAt <= now) pending.delete(key);
  }
}

function newRequestId(userId: string): string {
  for (let attempt = 0; attempt < 10; attempt += 1) {
    const requestId = randomBytes(16).toString('base64url');
    if (!pending.has(keyOf(userId, requestId))) return requestId;
  }
  throw AppError.badRequest('登录请求生成失败，请重试');
}

/** 生成 2 位匹配数字以及包含正确答案的 3 个打乱候选数字 */
function newChallenge(): { number: string; choices: string[] } {
  const number = String(randomInt(10, 100));
  const choices = [number];
  while (choices.length < 3) {
    const candidate = String(randomInt(10, 100));
    if (!choices.includes(candidate)) choices.push(candidate);
  }
  for (let i = choices.length - 1; i > 0; i -= 1) {
    const j = randomInt(0, i + 1);
    const current = choices[i];
    const target = choices[j];
    if (current === undefined || target === undefined) continue;
    choices[i] = target;
    choices[j] = current;
  }
  return { number, choices };
}

export const passwordlessService = {
  request(username: string, meta: CreateSessionMeta) {
    cleanup();
    const row = userRepo.findByUsername(username);
    if (!row || row.status !== 'active' || row.allow_remote_login !== 1) {
      throw AppError.forbidden('该账号未开启免密登录');
    }

    const now = nowMs();
    const userAgent = meta.userAgent.slice(0, 255);
    let activeForUser = 0;
    for (const item of pending.values()) {
      if (item.userId !== row.id) continue;
      if (item.expiresAt <= now) continue;
      // 同一设备重复发起时复用已有请求，不重复推送刷屏
      if (item.status === 'pending' && item.ip === meta.ip && item.userAgent === userAgent) {
        return { requestId: item.requestId, number: item.matchNumber, expiresAt: item.expiresAt };
      }
      activeForUser += 1;
    }
    if (activeForUser >= MAX_PENDING_PER_USER) {
      throw new AppError('RATE_LIMITED', '请求过于频繁', 429, '等待批准的登录请求过多，请稍后再试');
    }

    const requestId = newRequestId(row.id);
    const expiresAt = now + TTL_MS;
    const { number, choices } = newChallenge();

    pending.set(keyOf(row.id, requestId), {
      userId: row.id,
      username: row.username,
      requestId,
      matchNumber: number,
      ip: meta.ip,
      userAgent,
      expiresAt,
      status: 'pending',
    });

    publishToUser(row.id, 'auth', {
      kind: 'login-request',
      requestId,
      choices,
      ip: meta.ip,
      userAgent,
      expiresAt,
    });

    return { requestId, number, expiresAt };
  },

  /** 请求端轮询：pending 继续等，approved 直接下发会话 */
  status(username: string, requestId: string) {
    cleanup();
    const row = userRepo.findByUsername(username);
    if (!row || row.status !== 'active' || row.allow_remote_login !== 1) {
      throw AppError.notFound('登录请求已过期，请重新发起');
    }

    const item = pending.get(keyOf(row.id, requestId));
    if (!item) throw AppError.notFound('登录请求已过期，请重新发起');

    if (item.status === 'pending') {
      return { status: 'pending' as const };
    }

    const meta = { ip: item.ip, userAgent: item.userAgent };
    const { token, expiresAt, sessionId } = createSession(row.id, meta);
    pending.delete(keyOf(row.id, requestId));
    notifyLogin(row.id, sessionId, 'passwordless', meta);

    return {
      status: 'approved' as const,
      token,
      expiresAt,
      user: toPublicUser(row),
    };
  },

  approve(userId: string, requestId: string, number: string) {
    cleanup();
    const key = keyOf(userId, requestId);
    const item = pending.get(key);
    if (!item) throw AppError.notFound('登录请求不存在或已过期');
    if (item.expiresAt <= nowMs()) {
      pending.delete(key);
      throw AppError.notFound('登录请求已过期');
    }
    if (item.status !== 'pending') {
      throw AppError.notFound('登录请求已处理');
    }
    if (item.matchNumber !== number) {
      pending.delete(key);
      throw AppError.badRequest(
        '数字不匹配，本次登录请求已作废，请重新发起登录',
        'PASSWORDLESS_MISMATCH',
      );
    }

    item.status = 'approved';
    return { ok: true };
  },

  deny(userId: string, requestId: string) {
    cleanup();
    pending.delete(keyOf(userId, requestId));
    return { ok: true };
  },
};
