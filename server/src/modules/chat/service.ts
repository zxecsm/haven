import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
import {
  chatRepo,
  directKey,
  type ChatConversationListRow,
  type ChatConversationRow,
  type ChatMemberRow,
  type ChatMessageQuery,
  type ChatMessageRow,
  type ChatMessageType,
  type ChatWatermark,
} from '../../db/repos/chat.repo.js';
import { friendRepo } from '../../db/repos/friend.repo.js';
import { libraryBlobRepo, libraryRefRepo } from '../../db/repos/library.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { onlineUserIds, publishToUser, publishToUsers } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { isUlid, ulid } from '../../utils/id.js';
import { normalizeImageMime } from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { notificationService } from '../notifications/service.js';
import { avatarUrl, type UserRow } from '../user/types.js';
import { takeNudgeSlot } from './nudgeGuard.js';

const KEY_PATTERN = /^[a-f0-9]{64}$/;

export type ChatUploadKind = 'image' | 'voice' | 'file';

/** 聊天附件大小上限，上传初始化和秒传共用；读取动态配置 */
export function chatUploadLimits(): Record<ChatUploadKind, number> {
  const uploads = getConfig().uploads;
  return {
    image: uploads.chatImage,
    voice: uploads.chatVoice,
    file: uploads.chatFile,
  };
}

const IMAGE_MIME: Record<string, string> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/avif': 'avif',
};

const VOICE_MIME: Record<string, string> = {
  'audio/webm': 'webm',
  'audio/ogg': 'ogg',
  'audio/mpeg': 'mp3',
  'audio/wav': 'wav',
  'audio/mp4': 'm4a',
};

const EXT_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  avif: 'image/avif',
  webm: 'audio/webm',
  ogg: 'audio/ogg',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  m4a: 'audio/mp4',
};

function sanitizeName(value: string, fallback: string): string {
  const name = value
    .replace(/[\\/:*?"<>|\u0000-\u001f]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 120);
  return name || fallback;
}

/** 通知中心里展示的消息摘要 */
function notificationPreview(type: ChatMessageType, content: string, name: string): string {
  if (type === 'text' || type === 'system') return content;
  if (type === 'image') return '[图片]';
  if (type === 'voice') return '[语音]';
  return `[文件] ${name || '附件'}`;
}

export interface ChatAttachmentSpec {
  ext: string;
  mime: string;
  name: string;
}

/**
 * 聊天附件上传归属引用 ID。
 * library_ref 的主键是 (owner_type, owner_id)，这里把 userId 拼进 owner_id，
 * 让同一份内容被不同用户上传时各自保留上传归属，而不是互相覆盖。
 */
export function chatUploadOwnerId(userId: string, blobHash: string): string {
  return `${userId}:${blobHash}`;
}

/** 根据附件类型校验 MIME 并推导扩展名，供上传初始化和完成时共用 */
export function attachmentSpec(
  kind: ChatUploadKind,
  mime: string,
  originalName: string,
): ChatAttachmentSpec {
  const type = normalizeImageMime(mime);
  let ext = '';

  if (kind === 'image') {
    ext = IMAGE_MIME[type] ?? '';
    if (!ext) throw AppError.badRequest('只支持 PNG/JPG/GIF/WebP/AVIF 图片');
  } else if (kind === 'voice') {
    ext = VOICE_MIME[type] ?? '';
    if (!ext) throw AppError.badRequest('不支持的语音格式');
  } else {
    ext =
      originalName
        .split('.')
        .pop()
        ?.toLowerCase()
        .replace(/[^a-z0-9]/g, '')
        .slice(0, 10) || 'bin';
  }

  return {
    ext,
    mime: EXT_MIME[ext] ?? 'application/octet-stream',
    name: sanitizeName(originalName, kind === 'image' ? '图片' : '文件'),
  };
}

type UserCache = Map<string, UserRow | null>;

interface ChatDisplayCache {
  users: UserCache;
  remarks: Map<string, string>;
  groupNicknames: Map<string, string>;
  sharedGroupNicknames: Map<string, string>;
  messages: Map<string, ChatMessageRow | null>;
  watermarks: Map<string, ChatWatermark>;
  joinedRowids: Map<string, number>;
}

function createDisplayCache(): ChatDisplayCache {
  return {
    users: new Map(),
    remarks: new Map(),
    groupNicknames: new Map(),
    sharedGroupNicknames: new Map(),
    messages: new Map(),
    watermarks: new Map(),
    joinedRowids: new Map(),
  };
}

/** 当前查看者在该会话里的入群消息边界，用于隐藏入群前历史 */
function cachedJoinedRowid(
  cache: ChatDisplayCache,
  userId: string,
  conversationId: string,
): number {
  const key = `${userId}:${conversationId}`;
  if (cache.joinedRowids.has(key)) return cache.joinedRowids.get(key) ?? 0;
  const rowid = chatRepo.findActiveMember(conversationId, userId)?.joined_rowid ?? 0;
  cache.joinedRowids.set(key, rowid);
  return rowid;
}

function cachedMessage(
  cache: ChatDisplayCache,
  id: string | null | undefined,
): ChatMessageRow | null {
  if (!id) return null;
  if (cache.messages.has(id)) return cache.messages.get(id) ?? null;
  const row = chatRepo.findMessage(id);
  cache.messages.set(id, row);
  return row;
}

/** 批量预加载回复目标，避免消息列表逐条查库 */
function preloadReplyTargets(
  cache: ChatDisplayCache,
  rows: Array<{ reply_to_id?: string | null }>,
): void {
  const ids = rows
    .map((row) => row.reply_to_id)
    .filter((id): id is string => typeof id === 'string' && id !== '' && !cache.messages.has(id));
  if (ids.length === 0) return;
  for (const row of chatRepo.findMessagesByIds(ids)) cache.messages.set(row.id, row);
  for (const id of ids) if (!cache.messages.has(id)) cache.messages.set(id, null);
}

function cachedWatermark(
  cache: ChatDisplayCache,
  userId: string,
  conversationId: string,
): ChatWatermark {
  const key = `${userId}:${conversationId}`;
  const existing = cache.watermarks.get(key);
  if (existing) return existing;
  const watermark = watermarkFor(userId, conversationId);
  cache.watermarks.set(key, watermark);
  return watermark;
}

function isVisibleAfterWatermark(
  row: Pick<ChatMessageRow, 'created_at' | 'id'>,
  watermark: ChatWatermark,
): boolean {
  if (watermark.at == null) return true;
  return (
    row.created_at > watermark.at ||
    (row.created_at === watermark.at && row.id > (watermark.id ?? ''))
  );
}

/** 消息对当前查看者是否可见：必须晚于入群边界，且在清空水位之后 */
function isMessageVisibleToMember(
  row: Pick<ChatMessageRow, 'created_at' | 'id' | 'rowid'>,
  watermark: ChatWatermark,
  joinedRowid: number,
): boolean {
  if (joinedRowid > 0 && row.rowid <= joinedRowid) return false;
  return isVisibleAfterWatermark(row, watermark);
}

const REPLY_PREVIEW_MAX = 120;

function replyPreviewFor(row: ChatMessageRow): string {
  if (row.type === 'system') return '消息已撤回';
  if (row.type === 'image') return '[图片]';
  if (row.type === 'voice') return '[语音]';
  if (row.type === 'file') return `[文件] ${row.meta || '附件'}`;
  const text = row.content.replace(/\s+/g, ' ').trim();
  return text.length > REPLY_PREVIEW_MAX ? `${text.slice(0, REPLY_PREVIEW_MAX)}…` : text;
}

function toPublicReply(
  row: ChatMessageRow,
  viewerId: string,
  cache: ChatDisplayCache,
  conversation?: Pick<ChatConversationRow, 'id' | 'type'>,
) {
  if (!row.reply_to_id) return null;
  const target = cachedMessage(cache, row.reply_to_id);
  if (!target) {
    return {
      id: row.reply_to_id,
      fromId: '',
      fromName: '',
      fromAvatar: '',
      type: 'system' as const,
      preview: '消息已撤回',
      recalled: true,
      available: false,
      createdAt: 0,
    };
  }
  // 入群前的历史消息即使被新消息引用，也不能把内容泄露给新成员
  const joinedRowid = cachedJoinedRowid(cache, viewerId, row.conversation_id);
  if (joinedRowid > 0 && target.rowid <= joinedRowid) {
    return {
      id: row.reply_to_id,
      fromId: '',
      fromName: '',
      fromAvatar: '',
      type: 'system' as const,
      preview: '消息不可见',
      recalled: false,
      available: false,
      createdAt: 0,
    };
  }
  const recalled = target.type === 'system';
  const available = isVisibleAfterWatermark(
    target,
    cachedWatermark(cache, viewerId, row.conversation_id),
  );
  const sender = cachedUser(cache, target.from_id);
  const fromName = target.from_id
    ? displayNameForUser(cache, viewerId, target.from_id, conversation)
    : '系统';
  return {
    id: target.id,
    fromId: target.from_id ?? '',
    fromName,
    fromAvatar: target.from_id && sender ? avatarUrl(sender) : '',
    type: target.type,
    preview: replyPreviewFor(target),
    recalled,
    available,
    createdAt: target.created_at,
  };
}

export interface DisplayNameParts {
  remark?: string | null;
  groupNickname?: string | null;
  displayName?: string | null;
  username?: string | null;
}

/** 聊天展示名优先级：好友备注 > 群昵称 > 用户昵称 > 用户名 */
export function pickDisplayName(parts: DisplayNameParts): string {
  for (const value of [parts.remark, parts.groupNickname, parts.displayName, parts.username]) {
    const text = (value ?? '').trim();
    if (text) return text;
  }
  return '';
}

function cachedUser(cache: ChatDisplayCache, id: string | null | undefined): UserRow | null {
  if (!id) return null;
  if (cache.users.has(id)) return cache.users.get(id) ?? null;
  const user = userRepo.findById(id);
  cache.users.set(id, user);
  return user;
}

function cachedRemark(cache: ChatDisplayCache, viewerId: string, targetId: string): string {
  if (!viewerId || !targetId || viewerId === targetId) return '';
  const key = `${viewerId}:${targetId}`;
  if (cache.remarks.has(key)) return cache.remarks.get(key) ?? '';
  const remark = friendRepo.getRemark(viewerId, targetId);
  cache.remarks.set(key, remark);
  return remark;
}

function cachedGroupNickname(
  cache: ChatDisplayCache,
  conversationId: string,
  userId: string,
): string {
  if (!conversationId || !userId) return '';
  const key = `${conversationId}:${userId}`;
  if (cache.groupNicknames.has(key)) return cache.groupNicknames.get(key) ?? '';
  const nickname = chatRepo.findMemberNickname(conversationId, userId);
  cache.groupNicknames.set(key, nickname);
  return nickname;
}

function cachedSharedGroupNickname(
  cache: ChatDisplayCache,
  viewerId: string,
  targetId: string,
): string {
  if (!viewerId || !targetId || viewerId === targetId) return '';
  const key = `${viewerId}:${targetId}`;
  if (cache.sharedGroupNicknames.has(key)) {
    return cache.sharedGroupNicknames.get(key) ?? '';
  }
  const nickname = chatRepo.sharedGroupNickname(viewerId, targetId);
  cache.sharedGroupNicknames.set(key, nickname);
  return nickname;
}

function displayNameForUser(
  cache: ChatDisplayCache,
  viewerId: string,
  targetId: string | null | undefined,
  conversation?: Pick<ChatConversationRow, 'id' | 'type'>,
  fallback = '系统',
): string {
  if (!targetId) return fallback;
  const user = cachedUser(cache, targetId);
  const remark = cachedRemark(cache, viewerId, targetId);
  let groupNickname = '';
  if (conversation?.type === 'group') {
    groupNickname = cachedGroupNickname(cache, conversation.id, targetId);
  } else if (conversation?.type === 'direct' && targetId !== viewerId) {
    groupNickname = cachedSharedGroupNickname(cache, viewerId, targetId);
  }
  return (
    pickDisplayName({
      remark,
      groupNickname,
      displayName: user?.display_name,
      username: user?.username,
    }) || fallback
  );
}

/** 供群聊模块复用：按当前查看者解析某个成员在本群里的展示名 */
export function resolveChatDisplayName(input: {
  viewerId: string;
  targetId: string;
  conversationId?: string;
  conversationType?: 'direct' | 'group';
  groupNickname?: string;
}): string {
  const cache = createDisplayCache();
  const user = cachedUser(cache, input.targetId);
  const remark = cachedRemark(cache, input.viewerId, input.targetId);
  const groupNickname =
    input.groupNickname ??
    (input.conversationId && input.conversationType === 'group'
      ? cachedGroupNickname(cache, input.conversationId, input.targetId)
      : input.conversationType === 'direct'
        ? cachedSharedGroupNickname(cache, input.viewerId, input.targetId)
        : '');
  return (
    pickDisplayName({
      remark,
      groupNickname,
      displayName: user?.display_name,
      username: user?.username,
    }) || '某位成员'
  );
}

function toPublicMessage(
  row: ChatMessageRow,
  viewerId: string,
  cache: ChatDisplayCache,
  conversation?: Pick<ChatConversationRow, 'id' | 'type'>,
) {
  const hasFile = row.type === 'image' || row.type === 'file' || row.type === 'voice';
  const blob = hasFile ? libraryBlobRepo.findByHash(row.content) : null;
  const fileUrl = hasFile ? `/api/chat/file/${row.content}` : '';
  const size = blob?.size ?? 0;
  const sender = cachedUser(cache, row.from_id);
  const isSystem = row.type === 'system';
  const senderName = row.from_id
    ? displayNameForUser(cache, viewerId, row.from_id, conversation)
    : '系统';
  // 撤回消息保留原行并原地改成系统提示；存储内容使用基础昵称兜底，
  // 展示时再按当前查看者的备注 / 群昵称动态解析。
  const content =
    isSystem && row.from_id ? `${senderName} 撤回了一条消息` : hasFile ? '' : row.content;

  return {
    id: row.id,
    conversationId: row.conversation_id,
    fromId: isSystem ? '' : (row.from_id ?? ''),
    fromName: isSystem ? '系统' : sender ? senderName : '系统',
    fromAvatar: isSystem || !sender ? '' : avatarUrl(sender),
    type: row.type,
    content,
    fileUrl,
    // 大图先走缩略图，小图直接原图，点开再加载原图
    thumbUrl:
      row.type === 'image' && fileUrl
        ? size >= 100 * 1024
          ? `/api/chat/thumb/${row.content}`
          : fileUrl
        : '',
    size,
    name: row.meta,
    duration: row.duration,
    replyTo: toPublicReply(row, viewerId, cache, conversation),
    createdAt: row.created_at,
    mine: !isSystem && row.from_id === viewerId,
  };
}

function toPublicConversation(
  row: ChatConversationListRow,
  viewerId: string,
  online: Set<string>,
  draft: string,
  cache: ChatDisplayCache,
) {
  const direct = row.conversation_type === 'direct';
  const peerId = row.peer_id ?? '';
  const self = direct && peerId === viewerId;
  const nickname = row.peer_display_name || row.peer_username || '';
  const groupNickname = row.peer_group_nickname ?? '';
  const remark = row.remark;
  const displayName = self
    ? '文件传输助手'
    : direct
      ? pickDisplayName({
          remark,
          groupNickname,
          displayName: row.peer_display_name,
          username: row.peer_username,
        })
      : row.conversation_name;

  let lastMessage = null;
  if (row.m_id) {
    const message: ChatMessageRow = {
      rowid: 0,
      id: row.m_id,
      conversation_id: row.conversation_id,
      from_id: row.m_from_id,
      type: row.m_type ?? 'text',
      content: row.m_content ?? '',
      meta: row.m_meta ?? '',
      duration: row.m_duration ?? 0,
      reply_to_id: row.m_reply_to_id ?? null,
      created_at: row.m_created_at ?? 0,
      read_at: null,
    };
    const sender: UserRow | null = row.m_from_id
      ? (cachedUser(cache, row.m_from_id) ?? {
          id: row.m_from_id,
          username: row.m_from_username ?? row.m_from_name ?? '',
          display_name: row.m_from_name ?? '',
          password_hash: '',
          role: 'member',
          status: 'active',
          avatar: row.m_from_avatar ?? '',
          stealth: 0,
          allow_remote_login: 1,
          twofa_secret: '',
          twofa_enabled: 0,
          forward_enabled: 0,
          forward_url: '',
          forward_method: 'POST',
          forward_headers: '{}',
          forward_body: '',
          forward_content_type: '',
          forward_kinds: '',
          receive_enabled: 0,
          receive_token: '',
          is_superadmin: 0,
          desktop_wallpaper_id: null,
          mobile_wallpaper_id: null,
          created_at: 0,
          updated_at: row.m_from_updated_at ?? 0,
        })
      : null;
    const hasFile = message.type === 'image' || message.type === 'file' || message.type === 'voice';
    const blob = hasFile ? libraryBlobRepo.findByHash(message.content) : null;
    const fileUrl = hasFile ? `/api/chat/file/${message.content}` : '';
    const size = blob?.size ?? 0;
    const isSystem = message.type === 'system';
    const lastSenderName = pickDisplayName({
      remark: row.m_from_remark ?? '',
      groupNickname:
        direct && row.m_from_id === peerId ? groupNickname : (row.m_from_nickname ?? ''),
      displayName: sender?.display_name || row.m_from_name || '',
      username: sender?.username || row.m_from_username || '',
    });
    const content =
      isSystem && message.from_id
        ? `${lastSenderName || '某位成员'} 撤回了一条消息`
        : hasFile
          ? ''
          : message.content;
    lastMessage = {
      id: message.id,
      conversationId: row.conversation_id,
      fromId: isSystem ? '' : (row.m_from_id ?? ''),
      fromName: isSystem ? '系统' : lastSenderName || '系统',
      fromAvatar: isSystem || !sender ? '' : avatarUrl(sender),
      type: message.type,
      content,
      fileUrl,
      thumbUrl:
        message.type === 'image' && fileUrl
          ? size >= 100 * 1024
            ? `/api/chat/thumb/${message.content}`
            : fileUrl
          : '',
      size,
      name: message.meta,
      duration: message.duration,
      replyTo: toPublicReply(message, viewerId, cache, {
        id: row.conversation_id,
        type: row.conversation_type,
      }),
      createdAt: message.created_at,
      mine: !isSystem && message.from_id === viewerId,
    };
  } else if (row.last_message_kind) {
    const fromUser = cachedUser(cache, row.last_message_from);
    const fromName = row.last_message_from
      ? displayNameForUser(
          cache,
          viewerId,
          row.last_message_from,
          {
            id: row.conversation_id,
            type: row.conversation_type,
          },
          '',
        )
      : '';
    lastMessage = {
      id: `thread:${row.last_message_kind}`,
      conversationId: row.conversation_id,
      fromId: row.last_message_from,
      fromName: fromUser ? fromName : '',
      fromAvatar: fromUser ? avatarUrl(fromUser) : '',
      type: 'text' as const,
      content: row.last_message_preview,
      fileUrl: '',
      thumbUrl: '',
      size: 0,
      name: '',
      duration: 0,
      replyTo: null,
      createdAt: row.last_message_at,
      mine: row.last_message_from === viewerId,
    };
  }

  const avatar = direct
    ? avatarUrl({ id: peerId, avatar: row.peer_avatar ?? '', updated_at: row.peer_updated_at ?? 0 })
    : row.conversation_avatar
      ? `/api/chat/avatar/${row.conversation_avatar}`
      : '';

  return {
    id: row.conversation_id,
    type: row.conversation_type,
    name: displayName,
    displayName,
    nickname: self ? '文件传输助手' : nickname,
    groupNickname: self ? '' : groupNickname,
    remark,
    username: row.peer_username ?? '',
    avatar,
    peerId: direct ? peerId : '',
    self,
    online: direct && !self && online.has(peerId) && row.peer_stealth !== 1,
    muted: row.muted === 1,
    pinned: row.pinned_at !== null,
    unread: row.unread,
    draft,
    lastMessage,
    memberCount: row.member_count,
    role: row.role,
    announcement: row.announcement,
    ownerId: row.owner_id ?? '',
    createdAt: row.conversation_created_at,
    updatedAt: row.conversation_updated_at,
  };
}

export interface SendMessageInput {
  /** 上传会话 id 可作为消息 id，保证 complete 重试幂等 */
  id?: string;
  conversationId: string;
  type: Exclude<ChatMessageType, 'system'>;
  text?: string;
  key?: string;
  name?: string;
  duration?: number;
  /** 回复的消息 ID */
  replyToId?: string;
}

/** 校验回复目标：必须存在、属于同一会话、未撤回且对发送者可见 */
function resolveReplyTarget(
  userId: string,
  conversationId: string,
  joinedRowid: number,
  replyToId?: string,
): ChatMessageRow | null {
  if (!replyToId) return null;
  const target = chatRepo.findMessage(replyToId);
  if (!target || target.conversation_id !== conversationId) {
    throw AppError.badRequest('回复的消息不存在');
  }
  if (target.type === 'system') {
    throw AppError.badRequest('该消息不支持回复');
  }
  const watermark = watermarkFor(userId, conversationId);
  if (!isMessageVisibleToMember(target, watermark, joinedRowid)) {
    throw AppError.badRequest('回复的消息不存在');
  }
  return target;
}

export interface ConversationMemberContext {
  conversation: ChatConversationRow;
  member: ChatMemberRow;
}

/** 校验会话存在且当前用户是有效成员 */
export function requireConversationMember(
  userId: string,
  conversationId: string,
): ConversationMemberContext {
  const conversation = chatRepo.findConversation(conversationId);
  if (!conversation) throw AppError.notFound('会话不存在');
  const member = chatRepo.findActiveMember(conversationId, userId);
  if (!member) throw AppError.notFound('会话不存在');
  return { conversation, member };
}

/** 单聊的对方用户 ID（自己和自己时就是自己） */
export function directPeerId(conversationId: string, viewerId: string): string {
  const ids = chatRepo.listActiveMemberIds(conversationId);
  return ids.find((id) => id !== viewerId) ?? viewerId;
}

/** 单聊必须仍是好友（自己和自己的文件传输助手除外） */
function assertCanChatDirect(conversation: ChatConversationRow, userId: string): void {
  if (conversation.type !== 'direct') return;
  const peerId = directPeerId(conversation.id, userId);
  if (peerId === userId) return;
  if (!friendRepo.isFriend(userId, peerId)) {
    throw AppError.forbidden('你们还不是朋友，请先发送好友申请');
  }
}

/**
 * 消息删除/撤回后，释放不再被任何消息或群头像引用的聊天附件引用。
 * 只删除引用行，文件库里的 blob 与磁盘文件保留，供之后秒传复用或由超管手动清理。
 */
export async function dropUnusedAttachments(keys: string[]): Promise<void> {
  await Promise.all(
    [...new Set(keys)].map(async (key) => {
      if (!libraryService.isBlobHash(key)) return;
      if (chatRepo.countByContent(key) > 0 || chatRepo.countByAvatar(key) > 0) return;
      // 聊天上传引用按用户拆分，清理时删除该 blob 的全部聊天上传引用
      libraryRefRepo.removeByBlob('chat', key);
    }),
  );
}

const SWEEP_BATCH_SIZE = 500;

export interface ChatSweepResult {
  removedMessages: number;
  conversations: number;
  attachments: number;
}

/**
 * 回收不再对任何有效成员可见的聊天消息（例如双方 / 全体成员都清空了会话）。
 * 这只是存储回收，不改变「清空只影响自己视图」的语义；附件按引用计数清理。
 */
export async function sweepClearedMessages(conversationId?: string): Promise<ChatSweepResult> {
  const conversationIds = conversationId
    ? [conversationId]
    : chatRepo.listConversationIdsWithMessages();
  const attachments = new Set<string>();
  let removedMessages = 0;
  let touched = 0;

  for (const id of conversationIds) {
    let removedHere = false;
    for (;;) {
      const batch = transaction(() => {
        const rows = chatRepo.listFullyClearedMessages(id, SWEEP_BATCH_SIZE);
        if (rows.length === 0) return [];
        chatRepo.deleteMessagesByIds(rows.map((row) => row.id));
        return rows;
      });
      if (batch.length === 0) break;
      removedHere = true;
      removedMessages += batch.length;
      for (const row of batch) {
        if (row.type !== 'text' && row.type !== 'system' && row.content) {
          attachments.add(row.content);
        }
      }
      if (batch.length < SWEEP_BATCH_SIZE) break;
    }
    if (removedHere) touched += 1;
  }

  if (attachments.size > 0) await dropUnusedAttachments([...attachments]);
  return { removedMessages, conversations: touched, attachments: attachments.size };
}

/** 确保文件传输助手会话存在 */
export function ensureSelfConversation(userId: string): ChatConversationRow {
  const now = nowMs();
  let conversation = chatRepo.findDirectConversation(userId, userId);
  if (!conversation) {
    conversation = chatRepo.insertConversation({
      id: ulid(),
      type: 'direct',
      name: '',
      avatar: '',
      announcement: '',
      ownerId: null,
      directKey: directKey(userId, userId),
      memberCount: 1,
      now,
    });
  }
  if (!chatRepo.findActiveMember(conversation.id, userId)) {
    chatRepo.insertMember({
      conversationId: conversation.id,
      userId,
      role: 'member',
      now,
    });
  }
  chatRepo.ensureThread({
    userId,
    conversationId: conversation.id,
    peerId: userId,
    now,
  });
  return conversation;
}

/** 确保两个用户之间的单聊会话存在（好友通过时调用） */
export function ensureDirectConversation(userA: string, userB: string): ChatConversationRow {
  const now = nowMs();
  let conversation = chatRepo.findDirectConversation(userA, userB);
  if (!conversation) {
    conversation = chatRepo.insertConversation({
      id: ulid(),
      type: 'direct',
      name: '',
      avatar: '',
      announcement: '',
      ownerId: null,
      directKey: directKey(userA, userB),
      memberCount: userA === userB ? 1 : 2,
      now,
    });
  }
  const members = userA === userB ? [userA] : [userA, userB];
  for (const memberId of members) {
    // 已存在的活跃成员不重写 joined_at / joined_rowid，否则会误隐藏历史消息
    if (!chatRepo.findActiveMember(conversation.id, memberId)) {
      chatRepo.insertMember({
        conversationId: conversation.id,
        userId: memberId,
        role: 'member',
        now,
      });
    }
    chatRepo.ensureThread({
      userId: memberId,
      conversationId: conversation.id,
      peerId: userA === userB ? memberId : memberId === userA ? userB : userA,
      now,
    });
  }
  return conversation;
}

function watermarkFor(userId: string, conversationId: string): ChatWatermark {
  const thread = chatRepo.findThread(userId, conversationId);
  return { at: thread?.cleared_at ?? null, id: thread?.cleared_id ?? null };
}

/** 向会话里的其他成员推送通知 */
function notifyMessage(params: {
  conversation: ChatConversationRow;
  sender: UserRow;
  preview: string;
  silentFor?: Set<string>;
  kind?: string;
}): void {
  const { conversation, sender, preview } = params;
  const members = chatRepo.listMembers(conversation.id);
  const silentFor = params.silentFor ?? new Set<string>();
  const cache = createDisplayCache();

  for (const member of members) {
    if (member.user_id === sender.id) continue;
    const direct = conversation.type === 'direct';
    const muted =
      member.muted === 1 ||
      silentFor.has(member.user_id) ||
      (direct && friendRepo.isMuted(member.user_id, sender.id));
    const senderName = displayNameForUser(
      cache,
      member.user_id,
      sender.id,
      conversation,
      sender.display_name || sender.username,
    );
    const title = direct ? senderName : conversation.name || '群聊';
    const body = direct ? preview : `${senderName}：${preview}`;

    notificationService.push({
      userId: member.user_id,
      kind: 'chat',
      title,
      body,
      app: 'chat',
      payload: {
        conversationId: conversation.id,
        kind: params.kind ?? 'message',
        avatar: avatarUrl(sender),
        ...(muted ? { silent: true } : {}),
      },
      dedupeKey: `chat:${conversation.id}`,
      refType: 'chat',
      refId: conversation.id,
    });
  }
}

/** 把消息投影逐个推给会话成员（mine 按查看者计算） */
function publishMessageToConversation(
  conversationId: string,
  row: ChatMessageRow,
  cache: ChatDisplayCache,
  conversation?: ChatConversationRow,
): void {
  const ctx = conversation ?? chatRepo.findConversation(conversationId) ?? undefined;
  const memberIds = chatRepo.listActiveMemberIds(conversationId);
  for (const memberId of memberIds) {
    publishToUser(memberId, 'chat', {
      conversationId,
      message: toPublicMessage(row, memberId, cache, ctx),
    });
  }
}

/** 向群成员推送非消息类事件 */
export function publishConversationEvent(
  conversationId: string,
  data: Record<string, unknown>,
  excludeUserId?: string,
): void {
  const memberIds = chatRepo
    .listActiveMemberIds(conversationId)
    .filter((id) => id !== excludeUserId);
  if (memberIds.length === 0) return;
  publishToUsers(memberIds, 'chat', { conversationId, ...data });
}

export const chatService = {
  conversations(
    userId: string,
    options: {
      page?: number;
      pageSize?: number;
      q?: string;
      cursor?: string;
    } = {},
  ) {
    const online = new Set(onlineUserIds());
    const keyword = options.q?.trim() ?? '';
    const pageSize = Math.min(200, Math.max(1, Math.trunc(options.pageSize ?? 200) || 200));
    const scope = `chat:conversations:${keyword}`;
    ensureSelfConversation(userId);

    const total = chatRepo.countThreads(userId, keyword);
    const cache = createDisplayCache();

    const mapRows = (rows: ChatConversationListRow[]) => {
      preloadReplyTargets(
        cache,
        rows.map((row) => ({ reply_to_id: row.m_reply_to_id })),
      );
      const drafts = new Map(
        chatRepo
          .draftsFor(
            userId,
            rows.map((row) => row.conversation_id),
          )
          .map((row) => [row.conversation_id, row.content]),
      );
      return rows.map((row) =>
        toPublicConversation(row, userId, online, drafts.get(row.conversation_id) ?? '', cache),
      );
    };

    if (options.cursor) {
      const values = decodeCursor(options.cursor, scope);
      if (
        !values ||
        typeof values[0] !== 'number' ||
        typeof values[1] !== 'number' ||
        typeof values[2] !== 'string'
      ) {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        chatRepo.listThreadsAfter(userId, {
          limit: pageSize + 1,
          keyword,
          rank: values[0],
          lastMessageAt: values[1],
          conversationId: values[2],
        }),
        pageSize,
        (row) => encodeCursor(scope, [row.sort_rank, row.last_message_at, row.conversation_id]),
      );
      return {
        items: mapRows(pageData.items),
        total,
        page: 1,
        pageSize,
        nextCursor: pageData.nextCursor,
      };
    }

    const pageCount = Math.max(1, Math.ceil(total / pageSize));
    const page = Math.min(Math.max(1, Math.trunc(options.page ?? 1) || 1), pageCount);
    const offset = (page - 1) * pageSize;
    const rows = chatRepo.listThreads(userId, { limit: pageSize, offset, keyword });
    const last = rows[rows.length - 1];

    return {
      items: mapRows(rows),
      total,
      page,
      pageSize,
      nextCursor:
        page * pageSize < total && last
          ? encodeCursor(scope, [last.sort_rank, last.last_message_at, last.conversation_id])
          : null,
    };
  },

  conversation(userId: string, conversationId: string) {
    ensureSelfConversation(userId);
    requireConversationMember(userId, conversationId);
    let row = chatRepo.findThreadRow(userId, conversationId);
    if (!row) {
      const conversation = chatRepo.findConversation(conversationId)!;
      const peerId = conversation.type === 'direct' ? directPeerId(conversationId, userId) : null;
      chatRepo.ensureThread({
        userId,
        conversationId,
        peerId,
        now: nowMs(),
      });
      row = chatRepo.findThreadRow(userId, conversationId);
    }
    if (!row) throw AppError.notFound('会话不存在');
    const online = new Set(onlineUserIds());
    return toPublicConversation(
      row,
      userId,
      online,
      chatRepo.getDraft(userId, conversationId)?.content ?? '',
      createDisplayCache(),
    );
  },

  totalUnread(userId: string): number {
    return chatRepo.totalUnread(userId);
  },

  messages(userId: string, conversationId: string, query: ChatMessageQuery) {
    const { conversation, member } = requireConversationMember(userId, conversationId);
    const watermark = watermarkFor(userId, conversationId);
    const cache = createDisplayCache();
    cache.watermarks.set(`${userId}:${conversationId}`, watermark);
    cache.joinedRowids.set(`${userId}:${conversationId}`, member.joined_rowid);

    // 向下翻页：after 之后最早的一批，本身就是正序
    if (query.after != null) {
      const rows = chatRepo.listMessagesAfter(
        conversationId,
        watermark,
        query.after,
        query.afterId ?? '',
        query.limit,
        member.joined_rowid,
      );
      preloadReplyTargets(cache, rows);
      return rows.map((row) => toPublicMessage(row, userId, cache, conversation));
    }

    const rows = chatRepo
      .listMessages(conversationId, watermark, query, member.joined_rowid)
      .reverse();
    preloadReplyTargets(cache, rows);
    return rows.map((row) => toPublicMessage(row, userId, cache, conversation));
  },

  /** 撤回自己发的消息：原地改成加入群聊样式的系统提示；别人的消息会被跳过 */
  recall(userId: string, conversationId: string, ids: string[]) {
    const { conversation, member } = requireConversationMember(userId, conversationId);

    const rows = [...new Set(ids)]
      .map((id) => chatRepo.findMessage(id))
      .filter((row): row is ChatMessageRow => row !== null)
      .filter(
        (row) =>
          row.conversation_id === conversationId &&
          row.from_id === userId &&
          row.type !== 'system' &&
          (member.joined_rowid <= 0 || row.rowid > member.joined_rowid),
      );

    if (rows.length === 0) {
      return { recalled: [] as string[], skipped: new Set(ids).size, messages: [] };
    }

    const attachments = rows
      .filter((row) => row.type !== 'text' && row.type !== 'system')
      .map((row) => row.content);
    const now = nowMs();
    const recalled = rows.map((row) => row.id);
    const memberIds = chatRepo.listActiveMemberIds(conversationId);
    const sender = cachedUser(createDisplayCache(), userId);
    const baseName =
      conversation.type === 'group'
        ? pickDisplayName({
            groupNickname: chatRepo.findMemberNickname(conversationId, userId),
            displayName: sender?.display_name,
            username: sender?.username,
          }) || '某位成员'
        : sender?.display_name || sender?.username || '某位成员';
    const notice = `${baseName} 撤回了一条消息`;

    const updatedRows = transaction(() => {
      for (const row of rows) chatRepo.recallMessage(row.id, notice);
      for (const memberId of memberIds) {
        chatRepo.recomputeThread(memberId, conversationId, now);
      }
      const originals = rows
        .map((row) => chatRepo.findMessage(row.id))
        .filter((row): row is ChatMessageRow => row !== null);
      // 引用了被撤回消息的回复也要重新投影，让引用块变成「消息已撤回」
      const replies = chatRepo.findRepliesTo(recalled);
      return [...new Map([...originals, ...replies].map((row) => [row.id, row])).values()];
    });

    const cache = createDisplayCache();
    preloadReplyTargets(cache, updatedRows);
    cache.watermarks.set(`${userId}:${conversationId}`, watermarkFor(userId, conversationId));
    for (const memberId of memberIds) {
      publishToUser(memberId, 'chat', {
        kind: 'messages-recalled',
        conversationId,
        ids: recalled,
        messages: updatedRows.map((row) => toPublicMessage(row, memberId, cache, conversation)),
      });
    }

    void dropUnusedAttachments(attachments);

    return {
      recalled,
      skipped: new Set(ids).size - recalled.length,
      messages: updatedRows.map((row) => toPublicMessage(row, userId, cache, conversation)),
    };
  },

  /** 清空当前用户自己的聊天视图：只移动游标水位，消息保留 */
  clear(userId: string, conversationId: string) {
    requireConversationMember(userId, conversationId);

    const latest = chatRepo.latestVisibleMessage(userId, conversationId);
    const now = nowMs();
    const clearedAt = latest?.created_at ?? now;
    const clearedId = latest?.id ?? '';
    const preview = '聊天记录已清空';

    transaction(() => {
      chatRepo.ensureThread({
        userId,
        conversationId,
        peerId:
          chatRepo.findConversation(conversationId)?.type === 'direct'
            ? directPeerId(conversationId, userId)
            : null,
        now,
      });
      chatRepo.clearThread({
        userId,
        conversationId,
        clearedAt,
        clearedId,
        preview,
        now,
      });
      chatRepo.deleteDraft(userId, conversationId);
    });

    publishToUser(userId, 'chat', { kind: 'conversation-cleared', conversationId });
    // 如果所有成员都已清空，这些消息不再对任何人可见，顺手回收消息与附件
    void sweepClearedMessages(conversationId).catch(() => undefined);

    return { cleared: true, clearedAt };
  },

  /** 把当前会话里的消息转发到另一个会话 */
  forward(userId: string, conversationId: string, ids: string[], toConversationId: string) {
    const { member } = requireConversationMember(userId, conversationId);
    const { conversation: target } = requireConversationMember(userId, toConversationId);
    assertCanChatDirect(target, userId);

    const watermark = watermarkFor(userId, conversationId);
    const sourceRows = [...new Set(ids)]
      .map((id) => chatRepo.findMessage(id))
      .filter((row): row is ChatMessageRow => row !== null)
      .filter((row) => row.conversation_id === conversationId)
      .filter((row) => isMessageVisibleToMember(row, watermark, member.joined_rowid))
      .filter((row) => row.type !== 'system')
      .sort((a, b) => a.created_at - b.created_at || a.id.localeCompare(b.id));
    if (sourceRows.length === 0) throw AppError.badRequest('没有可转发的消息');

    const now = nowMs();
    const memberIds = chatRepo.listActiveMemberIds(toConversationId);
    const created = transaction(() => {
      const list = sourceRows.map((row) =>
        chatRepo.insertMessage({
          id: ulid(),
          conversationId: toConversationId,
          fromId: userId,
          type: row.type,
          content: row.content,
          meta: row.meta,
          duration: row.duration,
          now,
        }),
      );

      const last = list[list.length - 1];
      if (last) {
        for (const memberId of memberIds) {
          chatRepo.touchThread({
            userId: memberId,
            conversationId: toConversationId,
            peerId: target.type === 'direct' ? directPeerId(toConversationId, memberId) : null,
            messageId: last.id,
            at: last.created_at,
            unreadDelta: memberId === userId ? 0 : 1,
          });
        }
        chatRepo.updateConversation(toConversationId, { now });
      }
      return list;
    });

    const cache = createDisplayCache();
    const sender = userRepo.findById(userId);
    const first = sourceRows[0] as ChatMessageRow;
    if (sender) {
      const body =
        sourceRows.length === 1
          ? notificationPreview(first.type, first.content, first.meta)
          : `[转发] ${sourceRows.length} 条消息`;
      notifyMessage({ conversation: target, sender, preview: body, kind: 'message' });
    }

    for (const row of created) {
      publishMessageToConversation(toConversationId, row, cache, target);
    }

    return {
      forwarded: created.length,
      messages: created.map((row) => toPublicMessage(row, userId, cache, target)),
    };
  },

  send(userId: string, input: SendMessageInput) {
    // 先完成会话成员与单聊权限校验，不能让幂等快路径绕过鉴权
    const { conversation, member } = requireConversationMember(userId, input.conversationId);
    assertCanChatDirect(conversation, userId);

    if (input.id) {
      const existing = chatRepo.findMessage(input.id);
      if (existing) {
        if (
          existing.from_id === userId &&
          existing.conversation_id === input.conversationId &&
          (member.joined_rowid <= 0 || existing.rowid > member.joined_rowid)
        ) {
          return toPublicMessage(existing, userId, createDisplayCache(), conversation);
        }
        throw AppError.conflict('消息 ID 冲突');
      }
    }

    const replyTarget = resolveReplyTarget(
      userId,
      input.conversationId,
      member.joined_rowid,
      input.replyToId,
    );

    let content = '';
    let meta = '';
    let duration = 0;

    if (input.type === 'text') {
      content = (input.text ?? '').trim();
      if (!content) throw AppError.badRequest('消息不能为空');
      if (content.length > 4000) throw AppError.badRequest('消息过长');
    } else {
      if (!input.key || !KEY_PATTERN.test(input.key)) throw AppError.badRequest('附件无效');
      const blob = libraryBlobRepo.findByHash(input.key);
      if (!blob) throw AppError.badRequest('附件不存在');
      // 只能引用自己通过聊天上传 / 秒传登记过的附件，不能拿任意 blob hash 越权引用
      const ref = libraryRefRepo.find('chat', chatUploadOwnerId(userId, input.key));
      if (!ref || ref.user_id !== userId || ref.blob_hash !== input.key) {
        throw AppError.badRequest('附件不存在');
      }
      const limit = chatUploadLimits()[input.type];
      if (blob.size > limit) throw AppError.badRequest('附件大小超过限制');

      const mime = blob.mime.toLowerCase();
      if (input.type === 'image' && !(mime in IMAGE_MIME)) {
        throw AppError.badRequest('只支持 PNG/JPG/GIF/WebP/AVIF 图片');
      }
      if (input.type === 'voice' && !(mime in VOICE_MIME)) {
        throw AppError.badRequest('不支持的语音格式');
      }

      content = input.key;
      meta = sanitizeName(input.name ?? '', input.type === 'image' ? '图片' : '文件');
      duration = Number(input.duration ?? 0);
      if (!Number.isFinite(duration) || duration < 0 || duration > 3600) duration = 0;
    }

    const now = nowMs();
    const memberIds = chatRepo.listActiveMemberIds(input.conversationId);
    const row = transaction(() => {
      const inserted = chatRepo.insertMessage({
        id: input.id ?? ulid(),
        conversationId: input.conversationId,
        fromId: userId,
        type: input.type,
        content,
        meta,
        duration,
        replyToId: replyTarget?.id ?? null,
        now,
      });
      chatRepo.deleteDraft(userId, input.conversationId);
      for (const memberId of memberIds) {
        chatRepo.touchThread({
          userId: memberId,
          conversationId: input.conversationId,
          peerId:
            conversation.type === 'direct' ? directPeerId(input.conversationId, memberId) : null,
          messageId: inserted.id,
          at: inserted.created_at,
          unreadDelta: memberId === userId ? 0 : 1,
        });
      }
      chatRepo.updateConversation(input.conversationId, { now });
      return inserted;
    });

    const cache = createDisplayCache();
    const sender = userRepo.findById(userId);
    if (sender) {
      notifyMessage({
        conversation,
        sender,
        preview: notificationPreview(input.type, content, meta),
        kind: 'message',
      });
    }

    publishMessageToConversation(input.conversationId, row, cache, conversation);

    return toPublicMessage(row, userId, cache, conversation);
  },

  /** 插入群系统消息（入群 / 退群 / 改名等） */
  postSystemMessage(conversationId: string, text: string): void {
    const conversation = chatRepo.findConversation(conversationId);
    if (!conversation) return;
    const now = nowMs();
    const memberIds = chatRepo.listActiveMemberIds(conversationId);
    const row = transaction(() => {
      const inserted = chatRepo.insertMessage({
        id: ulid(),
        conversationId,
        fromId: null,
        type: 'system',
        content: text,
        meta: '',
        duration: 0,
        now,
      });
      for (const memberId of memberIds) {
        chatRepo.touchThread({
          userId: memberId,
          conversationId,
          peerId: conversation.type === 'direct' ? directPeerId(conversationId, memberId) : null,
          messageId: inserted.id,
          at: inserted.created_at,
          unreadDelta: 0,
        });
      }
      chatRepo.updateConversation(conversationId, { now });
      return inserted;
    });
    publishMessageToConversation(conversationId, row, createDisplayCache(), conversation);
  },

  /**
   * 抖一抖：仅支持单聊。对方在线且未隐身时发一条消息，并推送窗口抖动事件。
   * 同一对好友 30 秒内只能成功一次；对方勿扰时降级为普通消息。
   */
  nudge(userId: string, conversationId: string) {
    const { conversation } = requireConversationMember(userId, conversationId);
    if (conversation.type !== 'direct') {
      throw AppError.badRequest('群聊不支持抖一抖');
    }
    const peerId = directPeerId(conversationId, userId);
    if (peerId === userId) throw AppError.badRequest('不能抖自己');
    assertCanChatDirect(conversation, userId);

    const peer = userRepo.findById(peerId);
    if (!peer || peer.status !== 'active') throw AppError.notFound('联系人不存在');
    const online = new Set(onlineUserIds());
    if (peer.stealth === 1 || !online.has(peerId)) {
      return { online: false as const };
    }

    const slot = takeNudgeSlot(userId, peerId);
    if (!slot.allowed) {
      return { online: true as const, limited: true as const, retryAfterMs: slot.retryAfterMs };
    }

    const muted = Boolean(friendRepo.isMuted(peerId, userId));
    const message = this.send(userId, { conversationId, type: 'text', text: '抖一抖' });
    if (!muted) {
      publishToUser(peerId, 'chat', { kind: 'nudge', conversationId, peerId: userId });
    }

    return { online: true as const, message };
  },

  /**
   * complete 重试：消息已经用上传会话 id 建好时，直接返回它和附件信息，
   * 不再重新入库、也不会重复建消息。
   */
  replayUpload(userId: string, id: string) {
    if (!isUlid(id)) return null;
    const row = chatRepo.findMessage(id);
    if (!row || row.type === 'text' || row.type === 'system') return null;
    if (row.from_id !== userId) return null;
    const member = chatRepo.findActiveMember(row.conversation_id, userId);
    if (!member) return null;
    if (member.joined_rowid > 0 && row.rowid <= member.joined_rowid) return null;

    const message = toPublicMessage(
      row,
      userId,
      createDisplayCache(),
      chatRepo.findConversation(row.conversation_id) ?? undefined,
    );
    const blob = libraryBlobRepo.findByHash(row.content);
    return {
      key: row.content,
      url: message.fileUrl,
      name: message.name,
      size: blob?.size ?? 0,
      mime: blob?.mime ?? '',
      type: message.type,
      message,
    };
  },

  markRead(userId: string, conversationId: string): number {
    requireConversationMember(userId, conversationId);
    const now = nowMs();
    const thread = chatRepo.findThread(userId, conversationId);
    const previous = thread?.unread ?? 0;
    chatRepo.ensureThread({
      userId,
      conversationId,
      peerId:
        chatRepo.findConversation(conversationId)?.type === 'direct'
          ? directPeerId(conversationId, userId)
          : null,
      now,
    });
    chatRepo.markThreadRead(userId, conversationId, now);
    publishToUser(userId, 'chat', { kind: 'conversation-read', conversationId });
    return previous;
  },

  /** 批量已读：一次最多 500 个会话，事务内逐条清理 */
  markReadMany(userId: string, conversationIds: string[]): { read: number; conversations: number } {
    const ids = [...new Set(conversationIds)];
    if (ids.length === 0) return { read: 0, conversations: 0 };

    const now = nowMs();
    let read = 0;
    let count = 0;
    transaction(() => {
      for (const conversationId of ids) {
        const conversation = chatRepo.findConversation(conversationId);
        if (!conversation) continue;
        if (!chatRepo.findActiveMember(conversationId, userId)) continue;
        const thread = chatRepo.findThread(userId, conversationId);
        read += thread?.unread ?? 0;
        chatRepo.ensureThread({
          userId,
          conversationId,
          peerId: conversation.type === 'direct' ? directPeerId(conversationId, userId) : null,
          now,
        });
        chatRepo.markThreadRead(userId, conversationId, now);
        count += 1;
      }
    });

    publishToUser(userId, 'chat', { kind: 'conversation-read', conversationIds: ids });
    return { read, conversations: count };
  },

  /** 单会话置顶 / 取消置顶：只影响当前用户自己的会话列表 */
  setPinned(
    userId: string,
    conversationId: string,
    pinned: boolean,
  ): { conversationId: string; pinned: boolean } {
    const { conversation } = requireConversationMember(userId, conversationId);
    const peerId = conversation.type === 'direct' ? directPeerId(conversationId, userId) : null;
    if (peerId === userId) throw AppError.badRequest('文件传输助手不支持置顶');

    const now = nowMs();
    transaction(() => {
      chatRepo.ensureThread({ userId, conversationId, peerId, now });
      chatRepo.setThreadPinned(userId, conversationId, pinned ? now : null);
    });
    publishToUser(userId, 'chat', {
      kind: 'conversation-pinned',
      conversationId,
      conversationIds: [conversationId],
      pinned,
    });
    return { conversationId, pinned };
  },

  /** 批量置顶 / 取消置顶：只影响当前用户自己的会话列表 */
  setPinnedMany(
    userId: string,
    conversationIds: string[],
    pinned: boolean,
  ): { updated: number; pinned: boolean } {
    const ids = [...new Set(conversationIds)];
    const now = nowMs();
    const updatedIds: string[] = [];
    transaction(() => {
      for (const conversationId of ids) {
        const conversation = chatRepo.findConversation(conversationId);
        if (!conversation) continue;
        if (!chatRepo.findActiveMember(conversationId, userId)) continue;
        const peerId = conversation.type === 'direct' ? directPeerId(conversationId, userId) : null;
        if (peerId === userId) continue;
        chatRepo.ensureThread({ userId, conversationId, peerId, now });
        if (chatRepo.setThreadPinned(userId, conversationId, pinned ? now : null) > 0) {
          updatedIds.push(conversationId);
        }
      }
    });
    if (updatedIds.length > 0) {
      publishToUser(userId, 'chat', {
        kind: 'conversation-pinned',
        conversationIds: updatedIds,
        pinned,
      });
    }
    return { updated: updatedIds.length, pinned };
  },

  /** 批量免打扰：按会话类型复用好友 / 群聊现有的免打扰存储 */
  setMutedMany(
    userId: string,
    conversationIds: string[],
    muted: boolean,
  ): { updated: number; muted: boolean } {
    const ids = [...new Set(conversationIds)];
    const friendIds: string[] = [];
    const groupIds: string[] = [];
    transaction(() => {
      for (const conversationId of ids) {
        const conversation = chatRepo.findConversation(conversationId);
        if (!conversation) continue;
        if (!chatRepo.findActiveMember(conversationId, userId)) continue;
        if (conversation.type === 'group') {
          chatRepo.setMemberMuted(conversationId, userId, muted);
          groupIds.push(conversationId);
          continue;
        }
        const peerId = directPeerId(conversationId, userId);
        if (!peerId || peerId === userId) continue;
        if (!friendRepo.isFriend(userId, peerId)) continue;
        friendRepo.setMuted(userId, peerId, muted);
        friendIds.push(peerId);
      }
    });
    if (friendIds.length > 0) {
      publishToUser(userId, 'chat', { kind: 'friend-muted', friendIds, muted });
    }
    for (const conversationId of groupIds) {
      publishToUser(userId, 'chat', { kind: 'group-muted', conversationId, muted });
    }
    return { updated: friendIds.length + groupIds.length, muted };
  },

  /** 一键全部已读：所有会话的未读数清零 */
  markAllRead(userId: string): { read: number } {
    const now = nowMs();
    const read = chatRepo.totalUnread(userId);
    transaction(() => {
      chatRepo.markAllThreadsRead(userId, now);
    });
    publishToUser(userId, 'chat', { kind: 'all-read' });
    return { read };
  },

  getDraft(userId: string, conversationId: string) {
    requireConversationMember(userId, conversationId);
    const draft = chatRepo.getDraft(userId, conversationId);
    return { content: draft?.content ?? '', updatedAt: draft?.updated_at ?? null };
  },

  saveDraft(userId: string, conversationId: string, content: string) {
    requireConversationMember(userId, conversationId);
    const value = content.slice(0, 4000);

    if (!value.trim()) {
      chatRepo.deleteDraft(userId, conversationId);
      return { content: '', updatedAt: null };
    }

    const now = nowMs();
    chatRepo.saveDraft(userId, conversationId, value, now);
    return { content: value, updatedAt: now };
  },

  /** 断点续传完成后：进入文件库，key 使用完整 BLAKE3 */
  async saveUploadedFile(
    userId: string,
    partPath: string,
    input: { kind: ChatUploadKind; mime: string; name: string },
    hashes?: { fullHash: string; quickHash: string },
  ) {
    const spec = attachmentSpec(input.kind, input.mime, input.name);
    const stored = hashes
      ? await libraryService.storeTempWithHash(
          partPath,
          spec.mime,
          hashes.fullHash,
          hashes.quickHash,
        )
      : await libraryService.storeTemp(partPath, spec.mime);
    await libraryService.setRef('chat', chatUploadOwnerId(userId, stored.hash), userId, stored.hash);

    return {
      key: stored.hash,
      url: `/api/chat/file/${stored.hash}`,
      name: spec.name,
      size: stored.size,
      mime: spec.mime,
      type: input.kind,
    };
  },

  /** 秒传：文件库已有该内容，只建立引用并返回附件信息 */
  async instantFromBlob(
    userId: string,
    blob: { hash: string; size: number; mime: string },
    input: { kind: ChatUploadKind; name: string; mime?: string },
  ) {
    const spec = attachmentSpec(input.kind, input.mime || blob.mime, input.name);
    const limit = chatUploadLimits()[input.kind];
    if (blob.size > limit) {
      throw AppError.badRequest(
        input.kind === 'image'
          ? '图片不能超过 20MB'
          : input.kind === 'voice'
            ? '语音不能超过 50MB'
            : '文件不能超过 10GB',
      );
    }

    await libraryService.setRef('chat', chatUploadOwnerId(userId, blob.hash), userId, blob.hash);

    return {
      key: blob.hash,
      url: `/api/chat/file/${blob.hash}`,
      name: spec.name,
      size: blob.size,
      mime: spec.mime,
      type: input.kind,
    };
  },

  attachmentSpec,

  filePath(key: string): { path: string; mime: string } {
    if (!KEY_PATTERN.test(key)) throw AppError.badRequest('附件名称不合法');
    return {
      path: blobPath(key),
      mime: libraryService.blobMime(key),
    };
  },
};
