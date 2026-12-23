import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
import { sessionRepo, type SessionRow } from '../../db/repos/session.repo.js';
import {
  closeAllSessionConnections,
  closeAllUserConnections,
  closeOtherUserConnections,
} from '../../realtime/closeUser.js';
import { AppError } from '../../utils/errors.js';
import { describeClientDevice } from '../../utils/device.js';
import { nowMs } from '../../utils/time.js';

export interface UserSessionPublic {
  id: string;
  current: boolean;
  browser: string;
  os: string;
  device: string;
  mobile: boolean;
  ip: string;
  createdAt: number;
  lastSeenAt: number;
  expiresAt: number;
}

function toPublic(row: SessionRow, currentSessionId: string): UserSessionPublic {
  const parsed = describeClientDevice(row.user_agent);
  return {
    id: row.id,
    current: row.id === currentSessionId,
    browser: parsed.browser,
    os: parsed.os,
    device: parsed.label,
    mobile: parsed.mobile,
    ip: row.ip,
    createdAt: row.created_at,
    lastSeenAt: row.last_seen_at,
    expiresAt: row.expires_at,
  };
}

export const userSessionService = {
  list(userId: string, currentSessionId = ''): UserSessionPublic[] {
    const now = nowMs();
    const oldestAllowed = now - getConfig().sessions.maxLifetimeDays * 24 * 60 * 60 * 1000;
    return sessionRepo
      .listByUser(userId, now)
      .filter((row) => row.created_at > oldestAllowed)
      .map((row) => toPublic(row, currentSessionId))
      .sort((a, b) => Number(b.current) - Number(a.current) || b.lastSeenAt - a.lastSeenAt);
  },

  revoke(userId: string, sessionId: string): void {
    const row = sessionRepo.findOwned(userId, sessionId);
    if (!row) throw AppError.notFound('登录设备不存在');
    sessionRepo.deleteOwned(userId, sessionId);
    closeAllSessionConnections(sessionId);
  },

  revokeMany(userId: string, sessionIds: string[]): number {
    const unique = [...new Set(sessionIds)];
    const revoked: string[] = [];
    transaction(() => {
      for (const sessionId of unique) {
        if (!sessionRepo.findOwned(userId, sessionId)) continue;
        sessionRepo.deleteOwned(userId, sessionId);
        revoked.push(sessionId);
      }
    });
    for (const sessionId of revoked) closeAllSessionConnections(sessionId);
    return revoked.length;
  },

  revokeOthers(userId: string, currentSessionId: string): number {
    const removed = sessionRepo.deleteByUserExcept(userId, currentSessionId);
    closeOtherUserConnections(userId, currentSessionId);
    return removed;
  },

  revokeAll(userId: string): number {
    const removed = sessionRepo.deleteByUser(userId);
    closeAllUserConnections(userId, 'sessions revoked');
    return removed;
  },
};
