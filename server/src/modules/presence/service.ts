import { chatRepo } from '../../db/repos/chat.repo.js';
import { friendRepo } from '../../db/repos/friend.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { onlineUserIds, publishToUser } from '../../realtime/hub.js';
import { onPresenceChange } from '../../realtime/presence.js';
import { notificationService } from '../notifications/service.js';
import { avatarUrl } from '../user/types.js';

const DEFAULT_OFFLINE_DELAY_MS = 15_000;

let initialized = false;
const knownOnline = new Set<string>();
const offlineTimers = new Map<string, ReturnType<typeof setTimeout>>();

/**
 * 给好友发送上线/离线通知。
 * - 隐身用户不触发
 * - 只给好友发，非好友看不到在线状态
 * - 同一好友的未读上线/离线通知会合并成最新一条
 */
export function notifyPresence(userId: string, online: boolean): void {
  const user = userRepo.findById(userId);
  if (!user || user.status !== 'active' || user.stealth === 1) return;

  const name = user.display_name || user.username;
  const friends = friendRepo.listFriends(userId);
  const incoming = friendRepo.listIncomingFriendships(userId);

  for (const friend of friends) {
    const relation = incoming.get(friend.id);
    const remark = relation?.remark ?? '';
    // 注意方向：查接收方是否勿扰了上线用户
    const silent = relation?.muted === true;
    const conversation = chatRepo.findDirectConversation(userId, friend.id);
    notificationService.push({
      userId: friend.id,
      kind: 'presence',
      title: `${remark || name} ${online ? '上线了' : '离线了'}`,
      body: '',
      app: 'chat',
      payload: {
        conversationId: conversation?.id ?? '',
        peerId: userId,
        online,
        avatar: avatarUrl(user),
        ...(silent ? { silent: true } : {}),
      },
      dedupeKey: `presence:${userId}`,
      refType: 'presence',
      refId: userId,
    });

    // 通知之外再推一个状态事件，聊天窗口可以立即更新在线圆点
    publishToUser(friend.id, 'chat', { kind: 'presence', userId, online });
  }
}

/**
 * 监听账号级别的连接变化：
 * - 第一台设备连上 -> 上线通知
 * - 最后一台设备断开 -> 延迟确认后发离线通知，避免刷新页面时闪断
 */
export function initPresenceNotifications(offlineDelayMs = DEFAULT_OFFLINE_DELAY_MS): void {
  if (initialized) return;
  initialized = true;

  onPresenceChange((userId, online) => {
    const pending = offlineTimers.get(userId);

    if (online) {
      if (pending) {
        // 刷新页面 / 短暂断网后重新连上：账号从未真正离线，不重复通知
        clearTimeout(pending);
        offlineTimers.delete(userId);
        return;
      }
      if (knownOnline.has(userId)) return;
      knownOnline.add(userId);
      notifyPresence(userId, true);
      return;
    }

    if (pending) clearTimeout(pending);
    const timer = setTimeout(() => {
      offlineTimers.delete(userId);
      if (onlineUserIds().includes(userId)) return;
      knownOnline.delete(userId);
      notifyPresence(userId, false);
    }, offlineDelayMs);

    timer.unref();
    offlineTimers.set(userId, timer);
  });
}
