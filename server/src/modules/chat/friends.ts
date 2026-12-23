import { transaction } from '../../db/client.js';
import { getConfig } from '../../config/index.js';
import { chatRepo } from '../../db/repos/chat.repo.js';
import {
  friendRepo,
  type FriendRequestRow,
  type FriendRequestStatus,
} from '../../db/repos/friend.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { onlineUserIds, publishToUser } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { notificationService } from '../notifications/service.js';
import { avatarUrl, type UserRow } from '../user/types.js';
import {
  chatService,
  dropUnusedAttachments,
  ensureDirectConversation,
  pickDisplayName,
} from './service.js';

export type FriendRelation = 'friend' | 'pending_out' | 'pending_in' | 'none';

const DAY_MS = 24 * 60 * 60 * 1000;

/** 待处理好友申请超过该天数后静默过期，允许重新发起申请 */
export const FRIEND_REQUEST_TTL_DAYS = 30;
/** 已处理（同意 / 拒绝 / 取消）的好友申请记录保留天数 */
export const FRIEND_REQUEST_RETENTION_DAYS = 90;
export const FRIEND_REQUEST_TTL_MS = FRIEND_REQUEST_TTL_DAYS * DAY_MS;
const FRIEND_REQUEST_RETENTION_MS = FRIEND_REQUEST_RETENTION_DAYS * DAY_MS;

/** 好友数量上限 */
function maxFriends(): number {
  return getConfig().limits.friends.max;
}

/** 早于该时间创建的待处理申请视为已过期 */
function pendingCutoff(now = nowMs()): number {
  return now - FRIEND_REQUEST_TTL_MS;
}

/** 定时清理：过期未处理的申请静默取消，并删除保留期满的已处理申请记录 */
export function cleanupFriendRequests(now = nowMs()): { expired: number; removed: number } {
  const expired = friendRepo.expirePendingBefore(pendingCutoff(now), now);
  const removed = friendRepo.deleteFinishedBefore(now - FRIEND_REQUEST_RETENTION_MS);
  return { expired, removed };
}

export interface FriendUser {
  id: string;
  username: string;
  displayName: string;
  avatar: string;
  online: boolean;
}

export interface FriendRequestPublic {
  id: string;
  user: FriendUser;
  createdAt: number;
}

function toFriendUser(
  row: UserRow,
  online: Set<string>,
  viewerId?: string,
  showOnline = false,
): FriendUser {
  const remark = viewerId && viewerId !== row.id ? friendRepo.getRemark(viewerId, row.id) : '';
  const groupNickname =
    viewerId && viewerId !== row.id ? chatRepo.sharedGroupNickname(viewerId, row.id) : '';
  const displayName =
    pickDisplayName({
      remark,
      groupNickname,
      displayName: row.display_name,
      username: row.username,
    }) || row.username;
  return {
    id: row.id,
    username: row.username,
    displayName,
    avatar: avatarUrl(row),
    // 在线状态只对本人 / 好友展示，避免向陌生人泄露在线情况；隐身用户对别人显示离线
    online: showOnline && online.has(row.id) && row.stealth !== 1,
  };
}

function toRequest(
  row: FriendRequestRow,
  user: UserRow,
  online: Set<string>,
  viewerId?: string,
): FriendRequestPublic {
  return {
    id: row.id,
    user: toFriendUser(user, online, viewerId, false),
    createdAt: row.created_at,
  };
}

function requireActiveUser(id: string, message: string): UserRow {
  const user = userRepo.findById(id);
  if (!user || user.status !== 'active') throw AppError.notFound(message);
  return user;
}

function updateStatus(id: string, status: FriendRequestStatus): void {
  friendRepo.updateRequestStatus(id, status, nowMs());
}

export const friendService = {
  /** 查看某个用户的公开资料，附带与我的好友关系和单聊会话（聊天头像点开用） */
  profile(userId: string, targetId: string) {
    const target = requireActiveUser(targetId, '用户不存在');
    const online = new Set(onlineUserIds());
    const self = userId === targetId;
    let relation: FriendRelation = 'none';
    let requestId: string | null = null;

    if (!self) {
      if (friendRepo.isFriend(userId, targetId)) {
        relation = 'friend';
      } else {
        const pending = friendRepo.findPendingBetween(userId, targetId, pendingCutoff());
        if (pending) {
          relation = pending.from_id === userId ? 'pending_out' : 'pending_in';
          requestId = pending.id;
        }
      }
    }

    const conversation = self ? null : chatRepo.findDirectConversation(userId, targetId);
    return {
      ...toFriendUser(target, online, userId, self || relation === 'friend'),
      relation,
      requestId,
      self,
      conversationId: conversation?.id ?? null,
    };
  },

  /** 添加好友：默认列出所有还不是好友的用户，支持按用户名 / 昵称搜索，游标分页 */
  search(userId: string, query: string, page: number, limit: number, rawCursor?: string) {
    const online = new Set(onlineUserIds());
    const keyword = query.trim();
    const pageSize = Math.min(50, Math.max(1, Math.trunc(limit) || 20));
    const total = userRepo.countNonFriends(userId, keyword);
    const scope = `chat:friend-search:${keyword}`;

    const mapRows = (rows: UserRow[]) => {
      const ids = rows.map((user) => user.id);
      const pendingMap = new Map<string, FriendRequestRow>();
      for (const request of friendRepo.pendingAmong(userId, ids, pendingCutoff())) {
        const peerId = request.from_id === userId ? request.to_id : request.from_id;
        if (!pendingMap.has(peerId)) pendingMap.set(peerId, request);
      }

      return rows.map((user) => {
        let relation: FriendRelation = 'none';
        let requestId: string | null = null;

        const pending = pendingMap.get(user.id);
        if (pending) {
          relation = pending.from_id === userId ? 'pending_out' : 'pending_in';
          requestId = pending.id;
        }

        return { ...toFriendUser(user, online, userId, false), relation, requestId };
      });
    };

    if (rawCursor) {
      const values = decodeCursor(rawCursor, scope);
      if (!values || typeof values[0] !== 'string' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        userRepo.listNonFriendsAfter(
          userId,
          keyword,
          { username: values[0], id: values[1] },
          pageSize + 1,
        ),
        pageSize,
        (user) => encodeCursor(scope, [user.username, user.id]),
      );
      return {
        items: mapRows(pageData.items),
        total,
        page: 1,
        pageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const lastPage = Math.max(1, Math.ceil(total / pageSize));
    const current = Math.min(Math.max(1, Math.trunc(page) || 1), lastPage);
    const rows =
      total === 0
        ? []
        : userRepo.listNonFriends(userId, keyword, pageSize, (current - 1) * pageSize);
    const last = rows[rows.length - 1];

    return {
      items: mapRows(rows),
      total,
      page: current,
      pageSize,
      nextCursor:
        current * pageSize < total && last ? encodeCursor(scope, [last.username, last.id]) : null,
    };
  },

  listRequests(userId: string): {
    incoming: FriendRequestPublic[];
    outgoing: FriendRequestPublic[];
  } {
    const online = new Set(onlineUserIds());
    const cutoff = pendingCutoff();

    const incoming = friendRepo
      .listIncoming(userId, cutoff)
      .map((request) => {
        const user = userRepo.findById(request.from_id);
        return user && user.status === 'active' ? toRequest(request, user, online, userId) : null;
      })
      .filter((item): item is FriendRequestPublic => item !== null);

    const outgoing = friendRepo
      .listOutgoing(userId, cutoff)
      .map((request) => {
        const user = userRepo.findById(request.to_id);
        return user && user.status === 'active' ? toRequest(request, user, online, userId) : null;
      })
      .filter((item): item is FriendRequestPublic => item !== null);

    return { incoming, outgoing };
  },

  sendRequest(userId: string, targetId: string) {
    if (targetId === userId) throw AppError.badRequest('不能添加自己为朋友');
    if (friendRepo.countFriends(userId) >= maxFriends()) {
      throw AppError.badRequest(`好友数量已达上限（${maxFriends()}）`);
    }

    requireActiveUser(targetId, '用户不存在');
    if (friendRepo.isFriend(userId, targetId)) {
      throw AppError.conflict('你们已经是朋友了');
    }

    const pending = friendRepo.findPendingBetween(userId, targetId, pendingCutoff());
    if (pending) {
      if (pending.from_id === userId) {
        throw AppError.conflict('好友申请已发送，等待对方确认');
      }
      // 对方已经申请过：这次点击“添加”相当于直接同意
      const result = this.accept(userId, pending.id);
      return {
        accepted: true,
        request: null,
        friend: result.friend,
        conversation: result.conversation,
      };
    }

    const row = friendRepo.createRequest({
      id: ulid(),
      fromId: userId,
      toId: targetId,
      now: nowMs(),
    });

    const sender = requireActiveUser(userId, '用户不存在');
    const online = new Set(onlineUserIds());
    const senderPublic = toFriendUser(sender, online, targetId, false);
    const request = toRequest(row, sender, online, targetId);

    notificationService.push({
      userId: targetId,
      kind: 'friend',
      title: `${senderPublic.displayName} 请求添加你为朋友`,
      body: '打开聊天，在「新的朋友」里确认是否同意',
      app: 'chat',
      payload: { tab: 'requests', avatar: senderPublic.avatar },
      dedupeKey: `friend-request:${sender.id}`,
      refType: 'friend',
      refId: sender.id,
    });
    publishToUser(targetId, 'chat', { kind: 'friend-request', request });

    return { accepted: false, request, friend: null };
  },

  accept(userId: string, requestId: string) {
    const request = friendRepo.findRequestById(requestId);
    if (!request || request.to_id !== userId || request.status !== 'pending') {
      throw AppError.notFound('好友申请不存在或已处理');
    }
    if (request.created_at <= pendingCutoff()) {
      updateStatus(request.id, 'cancelled');
      throw AppError.notFound('好友申请不存在或已处理');
    }

    const requester = requireActiveUser(request.from_id, '申请人不存在');
    const me = requireActiveUser(userId, '用户不存在');

    if (
      friendRepo.countFriends(userId) >= maxFriends() ||
      friendRepo.countFriends(requester.id) >= maxFriends()
    ) {
      throw AppError.badRequest(`好友数量已达上限（${maxFriends()}）`);
    }

    let conversationId = '';
    transaction(() => {
      const now = nowMs();
      updateStatus(request.id, 'accepted');
      friendRepo.addFriend(userId, requester.id, now);
      friendRepo.addFriend(requester.id, userId, now);
      friendRepo.closePendingBetween(userId, requester.id, now);
      conversationId = ensureDirectConversation(userId, requester.id).id;
    });

    const online = new Set(onlineUserIds());
    const myConversation = chatService.conversation(userId, conversationId);
    const requesterConversation = chatService.conversation(requester.id, conversationId);
    const meForRequester = toFriendUser(me, online, requester.id, true);
    const requesterForMe = toFriendUser(requester, online, userId, true);
    notificationService.markRef(userId, 'friend', requester.id);
    notificationService.push({
      userId: requester.id,
      kind: 'friend',
      title: `${meForRequester.displayName} 已同意你的好友申请`,
      body: '你们现在可以聊天了',
      app: 'chat',
      payload: { conversationId, avatar: avatarUrl(me) },
      dedupeKey: `friend-accepted:${me.id}`,
      refType: 'friend',
      refId: me.id,
    });
    publishToUser(requester.id, 'chat', {
      kind: 'friend-accepted',
      friend: meForRequester,
      conversation: requesterConversation,
    });
    publishToUser(userId, 'chat', {
      kind: 'friend-accepted',
      friend: requesterForMe,
      conversation: myConversation,
    });

    return { friend: requesterForMe, conversation: myConversation };
  },

  reject(userId: string, requestId: string) {
    const request = friendRepo.findRequestById(requestId);
    if (!request || request.to_id !== userId || request.status !== 'pending') {
      throw AppError.notFound('好友申请不存在或已处理');
    }
    if (request.created_at <= pendingCutoff()) {
      updateStatus(request.id, 'cancelled');
      throw AppError.notFound('好友申请不存在或已处理');
    }

    updateStatus(request.id, 'rejected');
    const me = requireActiveUser(userId, '用户不存在');
    const meForRequester = toFriendUser(me, new Set(onlineUserIds()), request.from_id, false);
    notificationService.markRef(userId, 'friend', request.from_id);
    notificationService.push({
      userId: request.from_id,
      kind: 'friend',
      title: `${meForRequester.displayName} 拒绝了你的好友申请`,
      body: '',
      app: 'chat',
      payload: { tab: 'requests', avatar: avatarUrl(me) },
      dedupeKey: `friend-rejected:${me.id}`,
      refType: 'friend',
      refId: me.id,
    });
    publishToUser(request.from_id, 'chat', {
      kind: 'friend-request-rejected',
      requestId: request.id,
    });

    return { rejected: true };
  },

  cancel(userId: string, requestId: string) {
    const request = friendRepo.findRequestById(requestId);
    if (!request || request.from_id !== userId || request.status !== 'pending') {
      throw AppError.notFound('好友申请不存在或已处理');
    }
    if (request.created_at <= pendingCutoff()) {
      updateStatus(request.id, 'cancelled');
      throw AppError.notFound('好友申请不存在或已处理');
    }

    updateStatus(request.id, 'cancelled');
    const sender = requireActiveUser(userId, '用户不存在');
    const senderForTarget = toFriendUser(sender, new Set(onlineUserIds()), request.to_id, false);
    notificationService.markRef(request.to_id, 'friend', sender.id);
    notificationService.push({
      userId: request.to_id,
      kind: 'friend',
      title: `${senderForTarget.displayName} 撤回了好友申请`,
      body: '',
      app: 'chat',
      payload: { tab: 'requests', avatar: avatarUrl(sender) },
      dedupeKey: `friend-cancelled:${sender.id}`,
      refType: 'friend',
      refId: sender.id,
    });
    publishToUser(request.to_id, 'chat', {
      kind: 'friend-request-cancelled',
      requestId: request.id,
    });

    return { cancelled: true };
  },

  setRemark(userId: string, friendId: string, remark: string) {
    if (!friendRepo.isFriend(userId, friendId)) {
      throw AppError.notFound('你们还不是朋友');
    }

    const value = remark.trim().slice(0, 32);
    friendRepo.updateRemark(userId, friendId, value);
    publishToUser(userId, 'chat', { kind: 'friend-remark', friendId, remark: value });

    return { friendId, remark: value };
  },

  setMuted(userId: string, friendId: string, muted: boolean) {
    if (!friendRepo.isFriend(userId, friendId)) {
      throw AppError.notFound('你们还不是朋友');
    }

    friendRepo.setMuted(userId, friendId, muted);
    publishToUser(userId, 'chat', { kind: 'friend-muted', friendId, muted });

    return { friendId, muted };
  },

  /** 批量开启 / 关闭勿扰，单次上限由 limits.bulk 动态控制 */
  setMutedMany(userId: string, friendIds: string[], muted: boolean) {
    const ids = friendRepo.friendIdsAmong(userId, [...new Set(friendIds)]);
    transaction(() => {
      for (const friendId of ids) friendRepo.setMuted(userId, friendId, muted);
    });
    if (ids.length > 0) {
      publishToUser(userId, 'chat', { kind: 'friend-muted', friendIds: ids, muted });
    }
    return { updated: ids.length, muted };
  },

  async remove(userId: string, friendId: string) {
    if (!friendRepo.isFriend(userId, friendId)) {
      throw AppError.notFound('你们还不是朋友');
    }

    const conversation = chatRepo.findDirectConversation(userId, friendId);
    const conversationId = conversation?.id ?? '';
    const attachments = conversation ? chatRepo.fileContentsInConversation(conversation.id) : [];
    const myRemark = friendRepo.getRemark(friendId, userId);

    transaction(() => {
      friendRepo.removeFriend(userId, friendId);
      friendRepo.removeFriend(friendId, userId);
      friendRepo.closePendingBetween(userId, friendId, nowMs());
      if (conversation) chatRepo.deleteConversation(conversation.id);
    });

    // 聊天记录清空后，仅清理不再被任何消息引用的聊天附件
    await dropUnusedAttachments(attachments);

    publishToUser(userId, 'chat', {
      kind: 'conversation-removed',
      conversationId,
      peerId: friendId,
    });
    publishToUser(friendId, 'chat', {
      kind: 'conversation-removed',
      conversationId,
      peerId: userId,
    });
    publishToUser(userId, 'chat', { kind: 'friend-removed', friendId });
    publishToUser(friendId, 'chat', { kind: 'friend-removed', friendId: userId });

    const me = userRepo.findById(userId);
    if (me) {
      const myTitleName =
        pickDisplayName({
          remark: myRemark,
          groupNickname: chatRepo.sharedGroupNickname(friendId, userId),
          displayName: me.display_name,
          username: me.username,
        }) || me.username;
      notificationService.push({
        userId: friendId,
        kind: 'friend',
        title: `${myTitleName} 已将你从好友中删除`,
        body: '好友关系和聊天记录已清空',
        app: '',
        payload: { avatar: avatarUrl(me) },
        dedupeKey: `friend-removed:${me.id}`,
        refType: 'friend',
        refId: me.id,
      });
    }

    return { removed: true };
  },

  /** 批量删除好友：逐个复用单删逻辑，自动跳过不存在的关系 */
  async removeMany(userId: string, friendIds: string[]) {
    const ids = [...new Set(friendIds)].filter((id) => id !== userId);
    if (ids.length === 0) return { removed: 0 };

    const existing = friendRepo.friendIdsAmong(userId, ids);
    if (existing.length === 0) return { removed: 0 };

    const attachments = new Set<string>();
    const remarks = new Map<string, string>();
    const conversations = new Map<string, string>();
    for (const friendId of existing) {
      const conversation = chatRepo.findDirectConversation(userId, friendId);
      if (conversation) {
        conversations.set(friendId, conversation.id);
        for (const key of chatRepo.fileContentsInConversation(conversation.id)) {
          attachments.add(key);
        }
      }
      remarks.set(friendId, friendRepo.getRemark(friendId, userId));
    }

    const now = nowMs();
    transaction(() => {
      for (const friendId of existing) {
        friendRepo.removeFriend(userId, friendId);
        friendRepo.removeFriend(friendId, userId);
        friendRepo.closePendingBetween(userId, friendId, now);
        const conversation = chatRepo.findDirectConversation(userId, friendId);
        if (conversation) chatRepo.deleteConversation(conversation.id);
      }
    });

    // 批量删除后统一清理一次附件，避免每个好友都单独开事务和扫文件库
    await dropUnusedAttachments([...attachments]);

    const me = userRepo.findById(userId);
    for (const friendId of existing) {
      const conversationId = conversations.get(friendId) ?? '';
      publishToUser(friendId, 'chat', {
        kind: 'conversation-removed',
        conversationId,
        peerId: userId,
      });
      publishToUser(friendId, 'chat', { kind: 'friend-removed', friendId: userId });
      if (!me) continue;
      const myRemark = remarks.get(friendId) ?? '';
      const myTitleName =
        pickDisplayName({
          remark: myRemark,
          groupNickname: chatRepo.sharedGroupNickname(friendId, userId),
          displayName: me.display_name,
          username: me.username,
        }) || me.username;
      notificationService.push({
        userId: friendId,
        kind: 'friend',
        title: `${myTitleName} 已将你从好友中删除`,
        body: '好友关系和聊天记录已清空',
        app: '',
        payload: { avatar: avatarUrl(me) },
        dedupeKey: `friend-removed:${me.id}`,
        refType: 'friend',
        refId: me.id,
      });
    }

    // 删除方只收一条批量事件，避免 200 条事件各刷新一次好友申请
    publishToUser(userId, 'chat', {
      kind: 'conversation-removed',
      conversationIds: [...conversations.values()],
      peerIds: existing,
    });
    publishToUser(userId, 'chat', { kind: 'friend-removed', friendIds: existing });
    return { removed: existing.length };
  },
};
