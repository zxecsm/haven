import { getConfig } from '../../config/index.js';
import { sessionRepo, type SessionRow } from '../../db/repos/session.repo.js';
import {
  closeAllSessionConnections,
  closeAllUserConnections,
  closeOtherUserConnections,
} from '../../realtime/closeUser.js';
import { AppError } from '../../utils/errors.js';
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

function parseUserAgent(ua: string): { browser: string; os: string; mobile: boolean } {
  const browser = /MicroMessenger/i.test(ua)
    ? '微信'
    : /Edg\//i.test(ua)
      ? 'Edge'
      : /OPR\//i.test(ua)
        ? 'Opera'
        : /Firefox\//i.test(ua)
          ? 'Firefox'
          : /Chrome\//i.test(ua)
            ? 'Chrome'
            : /Safari\//i.test(ua)
              ? 'Safari'
              : '未知浏览器';

  const mobile = /Android|iPhone|iPad|iPod|Mobile/i.test(ua);
  const os = /Windows NT/i.test(ua)
    ? 'Windows'
    : /Android/i.test(ua)
      ? 'Android'
      : /iPhone|iPad|iPod/i.test(ua)
        ? 'iOS'
        : /Mac OS X/i.test(ua)
          ? 'macOS'
          : /Linux/i.test(ua)
            ? 'Linux'
            : '未知系统';

  return { browser, os, mobile };
}

function toPublic(row: SessionRow, currentSessionId: string): UserSessionPublic {
  const parsed = parseUserAgent(row.user_agent);
  return {
    id: row.id,
    current: row.id === currentSessionId,
    browser: parsed.browser,
    os: parsed.os,
    device: `${parsed.browser} · ${parsed.os}`,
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
    let removed = 0;
    for (const sessionId of unique) {
      if (!sessionRepo.findOwned(userId, sessionId)) continue;
      sessionRepo.deleteOwned(userId, sessionId);
      closeAllSessionConnections(sessionId);
      removed += 1;
    }
    return removed;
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
