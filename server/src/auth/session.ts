import { createHash, randomBytes } from 'node:crypto';

import { getConfig } from '../config/index.js';
import { sessionRepo, type SessionRow } from '../db/repos/session.repo.js';
import { closeAllSessionConnections } from '../realtime/closeUser.js';
import { userRepo } from '../db/repos/user.repo.js';
import { TOUCH_INTERVAL_MS, nowMs } from '../utils/time.js';
import { ulid } from '../utils/id.js';
import type { PublicUser } from '../modules/user/types.js';
import { toPublicUser } from '../modules/user/types.js';

export interface SessionUser {
  sessionId: string;
  user: PublicUser;
  expiresAt: number;
  /** 本次请求触发了滑动续期，调用方可以顺便刷新 Cookie 的 Max-Age */
  renewed: boolean;
}

export interface CreateSessionMeta {
  userAgent: string;
  ip: string;
}

/**
 * Cookie 里只放随机 token，数据库只存 sha256(token)。
 * 这样即使数据库泄漏，攻击者也无法反推出可用的 Cookie。
 */
export function hashToken(token: string): string {
  return createHash('sha256').update(token).digest('hex');
}

function newToken(): string {
  return randomBytes(32).toString('base64url');
}

/** 会话有效期、设备数量和最长生命周期都以毫秒计算 */
const DAY_MS = 24 * 60 * 60 * 1000;

function sessionLimits(): { ttlMs: number; maxLifetimeMs: number; maxPerUser: number } {
  const config = getConfig().sessions;
  return {
    ttlMs: config.ttlDays * DAY_MS,
    maxLifetimeMs: config.maxLifetimeDays * DAY_MS,
    maxPerUser: config.maxPerUser,
  };
}

export function createSession(
  userId: string,
  meta: CreateSessionMeta,
  now = nowMs(),
): { token: string; expiresAt: number; sessionId: string } {
  const token = newToken();
  const sessionId = ulid();
  const limits = sessionLimits();
  const expiresAt = Math.min(now + limits.ttlMs, now + limits.maxLifetimeMs);

  sessionRepo.insert({
    id: sessionId,
    userId,
    tokenHash: hashToken(token),
    expiresAt,
    userAgent: meta.userAgent.slice(0, 255),
    ip: meta.ip.slice(0, 64),
  });

  const trimmed = sessionRepo.trim(userId, limits.maxPerUser, now);
  for (const sessionId of trimmed) closeAllSessionConnections(sessionId, 'session limit');

  return { token, expiresAt, sessionId };
}

/**
 * 校验 token 并解析出用户。
 *
 * 滑动续期做了节流：同一会话 1 小时内只写一次库，
 * 避免每个请求都产生一次 UPDATE（WAL 下写放大很明显）。
 */
export function resolveSession(token: string): SessionUser | null {
  const tokenHash = hashToken(token);
  const session: SessionRow | null = sessionRepo.findByTokenHash(tokenHash);
  if (!session) return null;

  const now = nowMs();
  const limits = sessionLimits();
  const maxExpiresAt = session.created_at + limits.maxLifetimeMs;
  if (session.expires_at <= now || maxExpiresAt <= now) {
    sessionRepo.deleteByTokenHash(tokenHash);
    return null;
  }

  const row = userRepo.findById(session.user_id);
  if (!row || row.status !== 'active') {
    sessionRepo.deleteByTokenHash(tokenHash);
    return null;
  }

  let renewed = false;
  if (now - session.last_seen_at > TOUCH_INTERVAL_MS) {
    sessionRepo.touch(session.id, now, Math.min(now + limits.ttlMs, maxExpiresAt));
    renewed = true;
  }

  return {
    sessionId: session.id,
    user: toPublicUser(row),
    expiresAt: Math.min(session.expires_at, maxExpiresAt),
    renewed,
  };
}

/** 实时连接校验：会话仍存在、未过期且账号仍为可用状态时返回截止时间，否则返回 null */
export function sessionDeadline(sessionId: string, now = nowMs()): number | null {
  const session = sessionRepo.findById(sessionId);
  if (!session) return null;
  const limits = sessionLimits();
  const deadline = Math.min(session.expires_at, session.created_at + limits.maxLifetimeMs);
  if (deadline <= now) return null;
  const user = userRepo.findById(session.user_id);
  if (!user || user.status !== 'active') return null;
  return deadline;
}

export function destroySession(token: string): void {
  const tokenHash = hashToken(token);
  const session = sessionRepo.findByTokenHash(tokenHash);
  sessionRepo.deleteByTokenHash(tokenHash);
  // 登出时同步关闭该会话对应的实时连接、SSH 终端与 SFTP 会话
  if (session) closeAllSessionConnections(session.id, 'logout');
}

export function purgeExpiredSessions(): number {
  const now = nowMs();
  const { maxLifetimeMs } = sessionLimits();
  return sessionRepo.purgeExpired(now) + sessionRepo.purgeOlderThan(now - maxLifetimeMs);
}
