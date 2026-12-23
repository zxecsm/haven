import { open } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
import { chatRepo, type ChatConversationRow } from '../../db/repos/chat.repo.js';
import { friendRepo } from '../../db/repos/friend.repo.js';
import { libraryBlobRepo, libraryRefRepo } from '../../db/repos/library.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { onlineUserIds, publishToUser, publishToUsers } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { sniffImageType } from '../../utils/imageSniff.js';
import { nowMs } from '../../utils/time.js';
import { blobPath } from '../library/service.js';
import { avatarUrl, type UserRow } from '../user/types.js';
import {
  chatService,
  chatUploadOwnerId,
  dropUnusedAttachments,
  pickDisplayName,
  publishConversationEvent,
  requireConversationMember,
} from './service.js';

const AVATAR_PATTERN = /^[a-f0-9]{64}$/;
const EMPTY_AVATAR = '';
/** 群头像只允许常见位图格式，明确拒绝 SVG / HTML 等可执行脚本的内容 */
const SAFE_AVATAR_MIME = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  'image/avif',
  'image/bmp',
]);

const GROUP_AVATAR_LIMIT = () => getConfig().uploads.chatImage;

/** 群成员上限（含群主），支持管理后台动态配置 */
function maxGroupMembers(): number {
  return getConfig().limits.chat.groupMembers;
}

/** 每个用户作为群主可拥有的群数量；0 表示不限制 */
function maxOwnedGroups(): number {
  return getConfig().limits.chat.groups;
}

export interface GroupMemberPublic {
  userId: string;
  username: string;
  displayName: string;
  nickname: string;
  avatar: string;
  online: boolean;
  role: 'owner' | 'admin' | 'member';
  joinedAt: number;
}

function requireGroup(userId: string, conversationId: string) {
  const context = requireConversationMember(userId, conversationId);
  if (context.conversation.type !== 'group') throw AppError.notFound('群聊不存在');
  return context;
}

function validName(value: string): string {
  const name = value.trim();
  if (!name) throw AppError.badRequest('群名称不能为空');
  if (name.length > 30) throw AppError.badRequest('群名称不能超过 30 个字符');
  return name;
}

function validAnnouncement(value: string): string {
  const text = value.trim();
  if (text.length > 500) throw AppError.badRequest('群公告不能超过 500 个字符');
  return text;
}

async function validAvatar(userId: string, value: string, currentAvatar = ''): Promise<string> {
  const key = value.trim();
  if (!key) return EMPTY_AVATAR;
  if (!AVATAR_PATTERN.test(key)) throw AppError.badRequest('群头像无效');
  const blob = libraryBlobRepo.findByHash(key);
  if (!blob) throw AppError.badRequest('群头像不存在');

  // 只能使用自己通过聊天上传的图片作为群头像（保留当前头像时除外）
  if (key !== currentAvatar) {
    const ref = libraryRefRepo.find('chat', chatUploadOwnerId(userId, key));
    if (!ref || ref.user_id !== userId || ref.blob_hash !== key) {
      throw AppError.badRequest('群头像无效');
    }
  }

  // 按真实文件内容校验图片类型，明确拒绝 SVG / HTML 等伪装内容
  let head: Buffer;
  try {
    const handle = await open(blobPath(key), 'r');
    try {
      const buffer = Buffer.alloc(4096);
      const { bytesRead } = await handle.read(buffer, 0, buffer.length, 0);
      head = buffer.subarray(0, bytesRead);
    } finally {
      await handle.close();
    }
  } catch {
    throw AppError.badRequest('群头像不存在');
  }
  const sniffed = sniffImageType(head);
  if (!sniffed || !SAFE_AVATAR_MIME.has(sniffed.mime)) {
    throw AppError.badRequest('群头像只支持常见图片格式');
  }
  return key;
}

function groupMemberName(conversationId: string, userId: string): string {
  const nickname = chatRepo.findMemberNickname(conversationId, userId);
  const user = userRepo.findById(userId);
  return nickname || (user ? user.display_name || user.username : '某位成员');
}

function publishGroupUpdated(conversationId: string, extra: Record<string, unknown> = {}): void {
  publishConversationEvent(conversationId, { kind: 'group-updated', ...extra });
}

/** 群相关操作会改变成员列表/会话资料，通知所有相关成员刷新 */
function publishGroupEvent(
  conversationId: string,
  data: Record<string, unknown>,
  extraUserIds: string[] = [],
): void {
  const ids = new Set([...chatRepo.listActiveMemberIds(conversationId), ...extraUserIds]);
  if (ids.size === 0) return;
  publishToUsers([...ids], 'chat', { conversationId, ...data });
}

function toMemberPublic(
  row: ReturnType<typeof chatRepo.listMembers>[number],
  online: Set<string>,
  viewerId: string,
  friendships: Map<string, { remark: string; muted: boolean }>,
): GroupMemberPublic {
  const relation = friendships.get(row.user_id);
  const remark = row.user_id === viewerId ? '' : (relation?.remark ?? '');
  const displayName =
    pickDisplayName({
      remark,
      groupNickname: row.nickname,
      displayName: row.display_name,
      username: row.username,
    }) || row.username;
  return {
    userId: row.user_id,
    username: row.username,
    displayName,
    nickname: row.nickname ?? '',
    avatar: avatarUrl({
      id: row.user_id,
      avatar: row.avatar,
      updated_at: row.user_updated_at,
    }),
    // 在线状态只对本人和好友展示，避免向非好友泄露
    online:
      (row.user_id === viewerId || Boolean(relation)) &&
      online.has(row.user_id) &&
      row.stealth !== 1,
    role: row.role,
    joinedAt: row.joined_at,
  };
}

/**
 * 群聊用户选择列表的分页实现，语义与「添加朋友」搜索保持一致：
 * 去掉末页限制的 offset 查询 + 基于 username/id 的 keyset 游标。
 */
function pageGroupCandidates(
  userId: string,
  conversationId: string | null,
  scope: string,
  keyword: string,
  page: number,
  limit: number,
  rawCursor?: string,
) {
  const online = new Set(onlineUserIds());
  const text = keyword.trim();
  const pageSize = Math.min(50, Math.max(1, Math.trunc(limit) || 20));
  const total = userRepo.countGroupCandidates(userId, conversationId, text);

  const mapRows = (rows: UserRow[]) => {
    return rows.map((user) => ({
      id: user.id,
      username: user.username,
      displayName: user.display_name || user.username,
      avatar: avatarUrl(user),
      online:
        (user.id === userId || friendRepo.isFriend(userId, user.id)) &&
        online.has(user.id) &&
        user.stealth !== 1,
    }));
  };

  if (rawCursor) {
    const values = decodeCursor(rawCursor, scope);
    if (!values || typeof values[0] !== 'string' || typeof values[1] !== 'string') {
      throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
    }
    const pageData = toCursorPage(
      userRepo.listGroupCandidatesAfter(
        userId,
        conversationId,
        text,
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
      : userRepo.listGroupCandidates(
          userId,
          conversationId,
          text,
          pageSize,
          (current - 1) * pageSize,
        );
  const last = rows[rows.length - 1];

  return {
    items: mapRows(rows),
    total,
    page: current,
    pageSize,
    nextCursor:
      current * pageSize < total && last ? encodeCursor(scope, [last.username, last.id]) : null,
  };
}

export const groupService = {
  async create(userId: string, input: { name: string; memberIds?: string[]; avatar?: string }) {
    const name = validName(input.name);
    const avatar = await validAvatar(userId, input.avatar ?? '');
    const creator = userRepo.findById(userId);
    if (!creator || creator.status !== 'active') throw AppError.notFound('用户不存在');

    const groupLimit = maxOwnedGroups();
    if (groupLimit > 0 && chatRepo.countOwnedGroups(userId) >= groupLimit) {
      throw AppError.badRequest(`建群数量已达上限（${groupLimit}）`);
    }

    const memberIds = [
      ...new Set((input.memberIds ?? []).filter((id) => id !== userId && id !== '')),
    ];
    const memberLimit = maxGroupMembers();
    if (memberIds.length + 1 > memberLimit) {
      throw AppError.badRequest(`群成员不能超过 ${memberLimit} 人`);
    }
    for (const memberId of memberIds) {
      const user = userRepo.findById(memberId);
      if (!user || user.status !== 'active') {
        throw AppError.badRequest('部分成员不存在或已被禁用');
      }
    }

    const now = nowMs();
    const conversation = transaction(() => {
      const created = chatRepo.insertConversation({
        id: ulid(),
        type: 'group',
        name,
        avatar,
        announcement: '',
        ownerId: userId,
        directKey: '',
        memberCount: memberIds.length + 1,
        now,
      });
      chatRepo.insertMember({
        conversationId: created.id,
        userId,
        role: 'owner',
        now,
      });
      chatRepo.ensureThread({
        userId,
        conversationId: created.id,
        peerId: null,
        now,
      });
      for (const memberId of memberIds) {
        chatRepo.insertMember({
          conversationId: created.id,
          userId: memberId,
          role: 'member',
          now,
        });
        chatRepo.ensureThread({
          userId: memberId,
          conversationId: created.id,
          peerId: null,
          now,
        });
      }
      return created;
    });

    publishGroupEvent(conversation.id, { kind: 'group-updated' });
    return chatService.conversation(userId, conversation.id);
  },

  detail(userId: string, conversationId: string) {
    requireGroup(userId, conversationId);
    const online = new Set(onlineUserIds());
    const friendships = friendRepo.listFriendships(userId);
    const conversation = chatService.conversation(userId, conversationId);
    const members = chatRepo
      .listMembers(conversationId)
      .map((row) => toMemberPublic(row, online, userId, friendships));
    return { conversation, members, maxMembers: maxGroupMembers() };
  },

  members(userId: string, conversationId: string, keyword = '') {
    requireGroup(userId, conversationId);
    const online = new Set(onlineUserIds());
    const friendships = friendRepo.listFriendships(userId);
    const q = keyword.trim().toLowerCase();
    const members = chatRepo
      .listMembers(conversationId)
      .map((row) => toMemberPublic(row, online, userId, friendships))
      .filter(
        (member) =>
          !q ||
          member.username.toLowerCase().includes(q) ||
          member.displayName.toLowerCase().includes(q) ||
          member.nickname.toLowerCase().includes(q),
      );
    return { members, maxMembers: maxGroupMembers() };
  },

  async update(
    userId: string,
    conversationId: string,
    input: { name?: string; announcement?: string; avatar?: string },
  ) {
    const { conversation, member } = requireGroup(userId, conversationId);
    if (member.role !== 'owner') throw AppError.forbidden('只有群主可以修改群资料');

    const patch: {
      name?: string;
      announcement?: string;
      avatar?: string;
      now: number;
    } = { now: nowMs() };
    let systemText = '';
    let removedAvatar = '';

    if (input.name !== undefined) {
      const name = validName(input.name);
      if (name !== conversation.name) {
        patch.name = name;
        systemText = `${groupMemberName(conversationId, userId)} 将群名修改为「${name}」`;
      }
    }
    if (input.announcement !== undefined) {
      patch.announcement = validAnnouncement(input.announcement);
    }
    if (input.avatar !== undefined) {
      const avatar = await validAvatar(userId, input.avatar, conversation.avatar);
      if (avatar !== conversation.avatar) {
        patch.avatar = avatar;
        if (conversation.avatar) removedAvatar = conversation.avatar;
      }
    }

    transaction(() => {
      chatRepo.updateConversation(conversationId, patch);
    });
    if (removedAvatar) {
      void dropUnusedAttachments([removedAvatar]).catch((error) => {
        logger.warn({ err: error }, '清理群头像附件引用失败');
      });
    }
    if (systemText) chatService.postSystemMessage(conversationId, systemText);

    publishGroupEvent(conversationId, { kind: 'group-updated' });
    return chatService.conversation(userId, conversationId);
  },

  addMembers(userId: string, conversationId: string, userIds: string[]) {
    const { member } = requireGroup(userId, conversationId);
    if (member.role !== 'owner' && member.role !== 'admin') {
      throw AppError.forbidden('只有群主或管理员可以邀请成员');
    }
    const now = nowMs();
    const uniqueIds = [...new Set(userIds)].filter((id) => id !== '');
    if (uniqueIds.length === 0) throw AppError.badRequest('请选择要邀请的成员');

    const existing = new Set(chatRepo.listActiveMemberIds(conversationId));
    const toAdd = uniqueIds.filter((id) => !existing.has(id));
    if (toAdd.length === 0) throw AppError.badRequest('这些用户已经在群里了');
    const memberLimit = maxGroupMembers();
    if (existing.size + toAdd.length > memberLimit) {
      throw AppError.badRequest(`群成员不能超过 ${memberLimit} 人`);
    }

    const names: string[] = [];
    for (const id of toAdd) {
      const user = userRepo.findById(id);
      if (!user || user.status !== 'active') {
        throw AppError.badRequest('部分用户不存在或已被禁用');
      }
      names.push(user.display_name || user.username);
    }

    transaction(() => {
      for (const id of toAdd) {
        chatRepo.insertMember({
          conversationId,
          userId: id,
          role: 'member',
          now,
        });
        chatRepo.ensureThread({
          userId: id,
          conversationId,
          peerId: null,
          now,
        });
      }
      chatRepo.updateConversation(conversationId, {
        memberCount: chatRepo.countActiveMembers(conversationId),
        now,
      });
    });

    const conversation = chatRepo.findConversation(conversationId) as ChatConversationRow;
    if (conversation.name) {
      chatService.postSystemMessage(conversationId, `${names.join('、')} 加入了群聊`);
    }

    publishGroupEvent(conversationId, {
      kind: 'group-members-changed',
      added: toAdd,
      removed: [],
    });
    return { added: toAdd.length, conversation: chatService.conversation(userId, conversationId) };
  },

  removeMember(userId: string, conversationId: string, targetUserId: string) {
    const { conversation, member } = requireGroup(userId, conversationId);
    if (targetUserId === userId) {
      throw AppError.badRequest('请使用退出群聊');
    }
    if (member.role !== 'owner') throw AppError.forbidden('只有群主可以移出成员');
    const target = chatRepo.findActiveMember(conversationId, targetUserId);
    if (!target) throw AppError.notFound('该成员不在群里');
    if (target.role === 'owner') throw AppError.badRequest('不能移出群主');

    const now = nowMs();
    const targetName = groupMemberName(conversationId, targetUserId);
    transaction(() => {
      chatRepo.markMemberLeft(conversationId, targetUserId, now);
      chatRepo.deleteThread(targetUserId, conversationId);
      chatRepo.deleteDraft(targetUserId, conversationId);
      chatRepo.updateConversation(conversationId, {
        memberCount: chatRepo.countActiveMembers(conversationId),
        now,
      });
    });

    // 被移出的成员本地直接移除会话
    publishToUser(targetUserId, 'chat', { kind: 'group-removed', conversationId });

    if (conversation.name) {
      chatService.postSystemMessage(conversationId, `${targetName} 被移出群聊`);
    }

    publishGroupEvent(conversationId, {
      kind: 'group-members-changed',
      added: [],
      removed: [targetUserId],
    });
    return { removed: true, conversation: chatService.conversation(userId, conversationId) };
  },

  leave(userId: string, conversationId: string) {
    const { conversation, member } = requireGroup(userId, conversationId);
    if (member.role === 'owner') {
      throw AppError.badRequest('群主需要先转让群主或解散群聊');
    }
    const now = nowMs();
    const selfName = groupMemberName(conversationId, userId);
    transaction(() => {
      chatRepo.markMemberLeft(conversationId, userId, now);
      chatRepo.deleteThread(userId, conversationId);
      chatRepo.deleteDraft(userId, conversationId);
      chatRepo.updateConversation(conversationId, {
        memberCount: chatRepo.countActiveMembers(conversationId),
        now,
      });
    });

    if (conversation.name) {
      chatService.postSystemMessage(conversationId, `${selfName} 退出了群聊`);
    }

    publishGroupEvent(
      conversationId,
      { kind: 'group-members-changed', added: [], removed: [userId] },
      [],
    );
    publishToUser(userId, 'chat', { kind: 'group-removed', conversationId });
    return { left: true };
  },

  transfer(userId: string, conversationId: string, toUserId: string) {
    const { conversation } = requireGroup(userId, conversationId);
    const me = chatRepo.findActiveMember(conversationId, userId);
    if (!me || me.role !== 'owner') throw AppError.forbidden('只有群主可以转让群主');
    if (toUserId === userId) throw AppError.badRequest('不能转让给自己');
    const target = chatRepo.findActiveMember(conversationId, toUserId);
    if (!target) throw AppError.notFound('该成员不在群里');

    const now = nowMs();
    transaction(() => {
      chatRepo.updateConversation(conversationId, { ownerId: toUserId, now });
      chatRepo.setMemberRole(conversationId, userId, 'member');
      chatRepo.setMemberRole(conversationId, toUserId, 'owner');
    });

    if (conversation.name) {
      chatService.postSystemMessage(
        conversationId,
        `${groupMemberName(conversationId, toUserId)} 成为了新群主`,
      );
    }

    publishGroupEvent(conversationId, { kind: 'group-updated' });
    return chatService.conversation(userId, conversationId);
  },

  async dissolve(userId: string, conversationId: string) {
    const { conversation, member } = requireGroup(userId, conversationId);
    if (member.role !== 'owner') throw AppError.forbidden('只有群主可以解散群聊');

    const activeIds = chatRepo.listActiveMemberIds(conversationId);
    const attachments = chatRepo.fileContentsInConversation(conversationId);
    if (conversation.avatar) attachments.push(conversation.avatar);
    chatRepo.deleteConversation(conversationId);

    publishToUsers(activeIds, 'chat', { kind: 'group-removed', conversationId });
    await dropUnusedAttachments(attachments);
    return { dissolved: true };
  },

  setMuted(userId: string, conversationId: string, muted: boolean) {
    requireGroup(userId, conversationId);
    chatRepo.setMemberMuted(conversationId, userId, muted);
    publishToUser(userId, 'chat', { kind: 'group-muted', conversationId, muted });
    return { conversationId, muted };
  },

  /** 修改群昵称：自己可改自己，群主 / 管理员可改其他成员；留空清除 */
  setMemberNickname(
    userId: string,
    conversationId: string,
    targetUserId: string,
    rawNickname: string,
  ) {
    const { member } = requireGroup(userId, conversationId);
    const target = chatRepo.findActiveMember(conversationId, targetUserId);
    if (!target) throw AppError.notFound('该成员不在群里');
    if (targetUserId !== userId && member.role !== 'owner' && member.role !== 'admin') {
      throw AppError.forbidden('只有群主或管理员可以修改其他成员的群昵称');
    }

    const nickname = rawNickname.trim();
    if (nickname.length > 32) throw AppError.badRequest('群昵称不能超过 32 个字符');
    chatRepo.setMemberNickname(conversationId, targetUserId, nickname);

    const targetUser = userRepo.findById(targetUserId);
    const remark = targetUserId === userId ? '' : friendRepo.getRemark(userId, targetUserId);
    const displayName =
      pickDisplayName({
        remark,
        groupNickname: nickname,
        displayName: targetUser?.display_name,
        username: targetUser?.username,
      }) ||
      targetUser?.username ||
      '';

    publishGroupEvent(conversationId, {
      kind: 'group-members-changed',
      added: [],
      removed: [],
      updated: [targetUserId],
    });

    return { conversationId, userId: targetUserId, nickname, displayName };
  },

  /** 可邀请的用户列表：所有启用用户（排除当前成员） */
  candidates(
    userId: string,
    conversationId: string,
    keyword = '',
    page = 1,
    limit = 20,
    rawCursor?: string,
  ) {
    requireGroup(userId, conversationId);
    return {
      ...pageGroupCandidates(
        userId,
        conversationId,
        `chat:group-candidates:${conversationId}:${keyword.trim()}`,
        keyword,
        page,
        limit,
        rawCursor,
      ),
      maxMembers: maxGroupMembers(),
    };
  },

  /** 建群时可搜索的用户（不受群成员限制） */
  searchUsers(userId: string, keyword = '', page = 1, limit = 20, rawCursor?: string) {
    return {
      ...pageGroupCandidates(
        userId,
        null,
        `chat:group-users:${keyword.trim()}`,
        keyword,
        page,
        limit,
        rawCursor,
      ),
      maxMembers: maxGroupMembers(),
    };
  },

  avatarLimit(): number {
    return GROUP_AVATAR_LIMIT();
  },
};
