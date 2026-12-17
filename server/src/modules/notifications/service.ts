import { getConfig } from '../../config/index.js';
import { notificationRepo, type NotificationRow } from '../../db/repos/notification.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { isUlid, ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { nowMs } from '../../utils/time.js';
import { forwardNotification } from './forward.js';

/** 每个用户最多保留的通知条数，超出后先删最旧的已读通知 */
function notificationLimit(): number {
  return getConfig().limits.notifications.max;
}

export interface NotificationInput {
  userId: string;
  kind: string;
  title: string;
  body?: string;
  app?: string;
  payload?: Record<string, unknown>;
  /** 未读期间相同 key 的通知合并成一条，避免连续消息刷屏 */
  dedupeKey?: string;
  refType?: string;
  refId?: string;
  /** 实时推送时跳过这条连接（发送方自己的连接不需要再收一遍） */
  excludeConnId?: string;
  /** 跨实例转发跳数（仅收信接口内部使用，不落库） */
  forwardHop?: number;
}

export interface NotificationPublic {
  id: string;
  kind: string;
  title: string;
  body: string;
  app: string;
  payload: Record<string, unknown>;
  refType: string;
  refId: string;
  readAt: number | null;
  createdAt: number;
  updatedAt: number;
}

function parsePayload(value: string): Record<string, unknown> {
  try {
    const parsed = JSON.parse(value) as unknown;
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {};
  }
}

function toPublic(row: NotificationRow): NotificationPublic {
  return {
    id: row.id,
    kind: row.kind,
    title: row.title,
    body: row.body,
    app: row.app,
    payload: parsePayload(row.payload),
    refType: row.ref_type,
    refId: row.ref_id,
    readAt: row.read_at,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

interface NotificationCursor {
  phase: 'unread' | 'read';
  updatedAt: number | null;
  id: string;
}

function decodeCursor(raw?: string): NotificationCursor | null {
  if (!raw) return null;
  const [phase = '', updatedAtRaw = '', id = ''] = raw.split(':');
  if (phase !== 'unread' && phase !== 'read') return null;
  if (!updatedAtRaw) return { phase, updatedAt: null, id: '' };

  const updatedAt = Number(updatedAtRaw);
  if (!Number.isFinite(updatedAt) || !isUlid(id)) return null;
  return { phase, updatedAt, id };
}

function encodeCursor(phase: 'unread' | 'read', row?: NotificationRow): string {
  if (!row) return `${phase}:`;
  return `${phase}:${row.updated_at}:${row.id}`;
}

export const notificationService = {
  /**
   * 写入通知并实时推送。
   * 任何模块都可以调用：聊天、好友、系统任务等。
   */
  push(input: NotificationInput): NotificationPublic {
    const now = nowMs();
    const payload = JSON.stringify(input.payload ?? {});
    const dedupeKey = input.dedupeKey ?? '';
    const existing = notificationRepo.findUnreadByDedupe(input.userId, dedupeKey);

    const row = existing
      ? notificationRepo.updateUnread({
          id: existing.id,
          kind: input.kind,
          title: input.title,
          body: input.body ?? '',
          app: input.app ?? '',
          payload,
          refType: input.refType ?? '',
          refId: input.refId ?? '',
          now,
        })
      : notificationRepo.insert({
          id: ulid(),
          userId: input.userId,
          kind: input.kind,
          title: input.title,
          body: input.body ?? '',
          app: input.app ?? '',
          payload,
          dedupeKey,
          refType: input.refType ?? '',
          refId: input.refId ?? '',
          now,
        });

    const notification = toPublic(row);
    publishToUser(input.userId, 'notify', { notification }, input.excludeConnId);

    if (!existing) {
      try {
        notificationRepo.trim(input.userId, notificationLimit());
      } catch (error) {
        logger.warn({ err: error, userId: input.userId }, '通知裁剪失败');
      }
    }

    // 聊天/待办通知按用户配置转发到外部；失败只记日志，不影响站内通知
    try {
      const target = userRepo.findById(input.userId);
      if (target) {
        forwardNotification(
          input.forwardHop !== undefined
            ? { ...notification, forwardHop: input.forwardHop }
            : notification,
          target,
        );
      }
    } catch (error) {
      logger.debug({ err: error, userId: input.userId }, '外部通知转发准备失败');
    }

    return notification;
  },

  list(userId: string, limit: number, rawCursor?: string) {
    const cursor = decodeCursor(rawCursor);
    const collected: NotificationRow[] = [];
    let hasMore = false;
    let lastPhase: 'unread' | 'read' = 'unread';
    let nextCursor: string | null = null;

    if (!cursor || cursor.phase === 'unread') {
      const unreadCursor =
        cursor && cursor.updatedAt !== null
          ? { updatedAt: cursor.updatedAt, id: cursor.id }
          : undefined;
      const unread = notificationRepo.listUnread(userId, limit + 1, unreadCursor);

      if (unread.length > limit) {
        collected.push(...unread.slice(0, limit));
        lastPhase = 'unread';
        hasMore = true;
      } else {
        collected.push(...unread);
        if (unread.length > 0) lastPhase = 'unread';

        const remaining = limit - collected.length;
        if (remaining > 0) {
          const read = notificationRepo.listRead(userId, remaining + 1);
          if (read.length > remaining) hasMore = true;
          const taken = read.slice(0, remaining);
          collected.push(...taken);
          if (taken.length > 0) lastPhase = 'read';
        } else {
          // 未读刚好填满一页，检查后面是否还有已读通知
          const readProbe = notificationRepo.listRead(userId, 1);
          if (readProbe.length > 0) {
            hasMore = true;
            nextCursor = encodeCursor('read');
          }
        }
      }
    } else {
      const readCursor =
        cursor.updatedAt !== null ? { updatedAt: cursor.updatedAt, id: cursor.id } : undefined;
      const read = notificationRepo.listRead(userId, limit + 1, readCursor);
      if (read.length > limit) hasMore = true;
      const taken = read.slice(0, limit);
      collected.push(...taken);
      if (taken.length > 0) lastPhase = 'read';
    }

    if (!nextCursor && hasMore && collected.length > 0) {
      nextCursor = encodeCursor(lastPhase, collected[collected.length - 1]);
    }

    return {
      items: collected.map(toPublic),
      unread: notificationRepo.unreadCount(userId),
      hasMore,
      nextCursor,
    };
  },

  unread(userId: string): number {
    return notificationRepo.unreadCount(userId);
  },

  markRead(userId: string, id: string): number {
    return notificationRepo.markRead(id, userId, nowMs());
  },

  markAll(userId: string): number {
    return notificationRepo.markAll(userId, nowMs());
  },

  markKind(userId: string, kind: string): number {
    return notificationRepo.markKind(userId, kind, nowMs());
  },

  markRef(userId: string, kind: string, refId: string): number {
    return notificationRepo.markRef(userId, kind, refId, nowMs());
  },

  remove(userId: string, id: string): number {
    return notificationRepo.remove(id, userId);
  },

  clear(userId: string): number {
    return notificationRepo.clear(userId);
  },
};
