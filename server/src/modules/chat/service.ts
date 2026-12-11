import { getConfig } from '../../config/index.js';
import { transaction } from '../../db/client.js';
import {
  chatRepo,
  type ChatContactRow,
  type ChatMessageQuery,
  type ChatMessageRow,
  type ChatMessageType,
} from '../../db/repos/chat.repo.js';
import { friendRepo } from '../../db/repos/friend.repo.js';
import { libraryBlobRepo } from '../../db/repos/library.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { onlineUserIds, publishToUser } from '../../realtime/hub.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { isUlid, ulid } from '../../utils/id.js';
import { normalizeImageMime } from '../../utils/imageMeta.js';
import { nowMs } from '../../utils/time.js';
import { blobPath, libraryService } from '../library/service.js';
import { notificationService } from '../notifications/service.js';
import { avatarUrl } from '../user/types.js';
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
  if (type === 'text') return content;
  if (type === 'image') return '[图片]';
  if (type === 'voice') return '[语音]';
  return `[文件] ${name || '附件'}`;
}

export interface ChatAttachmentSpec {
  ext: string;
  mime: string;
  name: string;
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

function toPublic(row: ChatMessageRow, viewerId: string) {
  const isFile = row.type !== 'text';
  const blob = isFile ? libraryBlobRepo.findByHash(row.content) : null;
  const fileUrl = isFile ? `/api/chat/file/${row.content}` : '';
  const size = blob?.size ?? 0;
  return {
    id: row.id,
    fromId: row.from_id,
    toId: row.to_id,
    type: row.type,
    content: isFile ? '' : row.content,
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
    createdAt: row.created_at,
    mine: row.from_id === viewerId,
  };
}

function toContact(row: ChatContactRow, viewerId: string, online: Set<string>, draft: string) {
  const nickname = row.display_name || row.username;
  const message: ChatMessageRow | null = row.m_id
    ? {
        id: row.m_id,
        from_id: row.m_from_id ?? '',
        to_id: row.m_to_id ?? '',
        type: row.m_type ?? 'text',
        content: row.m_content ?? '',
        meta: row.m_meta ?? '',
        duration: row.m_duration ?? 0,
        created_at: row.m_created_at ?? 0,
        read_at: null,
      }
    : null;

  const lastMessage = message
    ? toPublic(message, viewerId)
    : row.last_message_kind
      ? {
          id: `thread:${row.last_message_kind}`,
          fromId: row.last_message_from,
          toId: viewerId,
          type: 'text' as const,
          content: row.last_message_preview,
          fileUrl: '',
          thumbUrl: '',
          size: 0,
          name: '',
          duration: 0,
          createdAt: row.last_message_at,
          mine: row.last_message_from === viewerId,
        }
      : null;

  return {
    id: row.peer_id,
    username: row.username,
    displayName: row.remark || nickname,
    nickname,
    remark: row.remark,
    avatar: avatarUrl({ id: row.peer_id, avatar: row.avatar, updated_at: row.user_updated_at }),
    // 隐身用户对别人显示离线
    online: online.has(row.peer_id) && row.stealth !== 1,
    self: false,
    muted: row.muted === 1,
    lastMessage,
    unread: row.unread,
    draft,
  };
}

export interface SendMessageInput {
  /** 上传会话 id 可作为消息 id，保证 complete 重试幂等 */
  id?: string;
  peerId: string;
  type: ChatMessageType;
  text?: string;
  key?: string;
  name?: string;
  duration?: number;
}

/** 只有朋友之间才能收发消息；自己给自己（文件传输助手）始终允许 */
function requireChatPeer(userId: string, peerId: string) {
  const peer = userRepo.findById(peerId);
  if (!peer || peer.status !== 'active') throw AppError.notFound('联系人不存在');
  if (peerId !== userId && !friendRepo.isFriend(userId, peerId)) {
    throw AppError.forbidden('你们还不是朋友，请先发送好友申请');
  }
  return peer;
}

/** 消息删除/撤回后，清掉不再被任何消息引用的聊天附件 */
async function dropUnusedAttachments(keys: string[]): Promise<void> {
  await Promise.all(
    [...new Set(keys)].map(async (key) => {
      if (!libraryService.isBlobHash(key)) return;
      if (chatRepo.countByContent(key) > 0) return;
      await libraryService.removeRef('chat', key).catch(() => undefined);
    }),
  );
}

/** 取一批消息，只保留属于指定会话的那些 */
function messagesInConversation(ids: string[], userId: string, peerId: string): ChatMessageRow[] {
  return [...new Set(ids)]
    .map((id) => chatRepo.findById(id))
    .filter((row): row is ChatMessageRow => row !== null)
    .filter(
      (row) =>
        (row.from_id === userId && row.to_id === peerId) ||
        (row.from_id === peerId && row.to_id === userId),
    );
}

export const chatService = {
  contacts(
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
    const scope = `chat:contacts:${keyword}`;

    const self = keyword ? null : userRepo.findById(userId);
    const includeSelf = self !== null;
    const total = chatRepo.countContacts(userId, keyword) + (includeSelf ? 1 : 0);

    const selfContact = () => {
      if (!self) return null;
      const selfLast = chatRepo.lastBetween(userId, userId);
      return {
        id: userId,
        username: self.username,
        displayName: '文件传输助手',
        nickname: self.display_name || self.username,
        remark: '',
        avatar: avatarUrl(self),
        online: true,
        self: true,
        muted: false,
        lastMessage: selfLast ? toPublic(selfLast, userId) : null,
        unread: 0,
        draft: chatRepo.getDraft(userId, userId)?.content ?? '',
      };
    };

    const mapRows = (rows: ChatContactRow[]) => {
      const drafts = new Map(
        chatRepo
          .draftsFor(
            userId,
            rows.map((row) => row.peer_id),
          )
          .map((row) => [row.peer_id, row.content]),
      );
      return rows.map((row) => toContact(row, userId, online, drafts.get(row.peer_id) ?? ''));
    };

    if (options.cursor) {
      const values = decodeCursor(options.cursor, scope);
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        chatRepo.listContactsAfter(userId, {
          limit: pageSize + 1,
          keyword,
          lastMessageAt: values[0],
          peerId: values[1],
        }),
        pageSize,
        (row) => encodeCursor(scope, [row.last_message_at, row.peer_id]),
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

    // 文件传输助手固定在第一页最上面；第一页实际只查 pageSize - 1 个好友
    const offset = includeSelf ? Math.max(0, (page - 1) * pageSize - 1) : (page - 1) * pageSize;
    const limit = includeSelf && page === 1 ? Math.max(0, pageSize - 1) : pageSize;
    const rows = limit > 0 ? chatRepo.listContacts(userId, { limit, offset, keyword }) : [];

    const items = mapRows(rows);
    const contact = selfContact();
    if (includeSelf && page === 1 && contact) items.unshift(contact);
    const last = rows[rows.length - 1];

    return {
      items,
      total,
      page,
      pageSize,
      nextCursor:
        page * pageSize < total && last
          ? encodeCursor(scope, [last.last_message_at, last.peer_id])
          : null,
    };
  },

  contact(userId: string, peerId: string) {
    const online = new Set(onlineUserIds());

    if (peerId === userId) {
      const self = userRepo.findById(userId);
      if (!self) throw AppError.notFound('联系人不存在');
      const last = chatRepo.lastBetween(userId, userId);
      return {
        id: userId,
        username: self.username,
        displayName: '文件传输助手',
        nickname: self.display_name || self.username,
        remark: '',
        avatar: avatarUrl(self),
        online: true,
        self: true,
        muted: false,
        lastMessage: last ? toPublic(last, userId) : null,
        unread: 0,
        draft: chatRepo.getDraft(userId, userId)?.content ?? '',
      };
    }

    const row = chatRepo.findContact(userId, peerId);
    if (!row) throw AppError.notFound('联系人不存在');
    return toContact(row, userId, online, chatRepo.getDraft(userId, peerId)?.content ?? '');
  },

  totalUnread(userId: string): number {
    return chatRepo.totalUnread(userId);
  },

  messages(userId: string, peerId: string, query: ChatMessageQuery) {
    requireChatPeer(userId, peerId);

    // 向下翻页：after 之后最早的一批，本身就是正序
    if (query.after != null) {
      return chatRepo
        .listBetweenAfter(userId, peerId, query.after, query.limit)
        .map((row) => toPublic(row, userId));
    }

    return chatRepo
      .listBetween(userId, peerId, query)
      .reverse()
      .map((row) => toPublic(row, userId));
  },

  /** 撤回自己发的消息；别人的消息会被跳过，返回撤回结果 */
  recall(userId: string, peerId: string, ids: string[]) {
    requireChatPeer(userId, peerId);

    const rows = [...new Set(ids)]
      .map((id) => chatRepo.findById(id))
      .filter((row): row is ChatMessageRow => row !== null)
      .filter((row) => row.from_id === userId && row.to_id === peerId);

    if (rows.length === 0) {
      return { recalled: [] as string[], skipped: new Set(ids).size };
    }

    const attachments = rows.filter((row) => row.type !== 'text').map((row) => row.content);
    const now = nowMs();
    const recalledIds = new Set(rows.map((row) => row.id));
    const myThread = chatRepo.findThread(userId, peerId);
    const peerThread = peerId !== userId ? chatRepo.findThread(peerId, userId) : null;
    const myLastRecalled =
      myThread?.last_message_id != null && recalledIds.has(myThread.last_message_id);
    const peerLastRecalled =
      peerThread?.last_message_id != null && recalledIds.has(peerThread.last_message_id);
    const preview = '消息已撤回';

    transaction(() => {
      for (const row of rows) chatRepo.deleteById(row.id);

      chatRepo.ensureThread(userId, peerId, now);
      if (myLastRecalled) {
        chatRepo.markThreadRecalled(userId, peerId, userId, preview, now);
      } else {
        chatRepo.recomputeThread(userId, peerId, now);
      }

      if (peerId !== userId) {
        chatRepo.ensureThread(peerId, userId, now);
        if (peerLastRecalled) {
          chatRepo.markThreadRecalled(peerId, userId, userId, preview, now);
        } else {
          chatRepo.recomputeThread(peerId, userId, now);
        }
      }
    });

    const recalled = rows.map((row) => row.id);
    publishToUser(userId, 'chat', {
      kind: 'messages-recalled',
      peerId,
      ids: recalled,
    });
    if (peerId !== userId) {
      publishToUser(peerId, 'chat', {
        kind: 'messages-recalled',
        peerId: userId,
        ids: recalled,
      });

      const me = userRepo.findById(userId);
      if (me) {
        notificationService.push({
          userId: peerId,
          kind: 'chat',
          title: friendRepo.getRemark(peerId, userId) || me.display_name || me.username,
          body: rows.length === 1 ? '撤回了一条消息' : `撤回了 ${rows.length} 条消息`,
          app: 'chat',
          payload: { peerId: userId, avatar: avatarUrl(me) },
          dedupeKey: `chat:${userId}`,
          refType: 'chat',
          refId: userId,
        });
      }
    }

    void dropUnusedAttachments(attachments);

    return { recalled, skipped: new Set(ids).size - recalled.length };
  },

  /** 清空当前会话，双方都会删除 */
  async clear(userId: string, peerId: string) {
    requireChatPeer(userId, peerId);

    const attachments = chatRepo.fileContentsBetween(userId, peerId);
    const now = nowMs();
    const preview = '聊天记录已清空';
    const removed = transaction(() => {
      const count = chatRepo.deleteBetween(userId, peerId);
      chatRepo.deleteDraftBetween(userId, peerId);
      // 保留 last_message_at，好友不会因为清空被排到列表最后
      chatRepo.markThreadCleared(userId, peerId, userId, preview, now);
      chatRepo.markThreadCleared(peerId, userId, userId, preview, now);
      return count;
    });
    await dropUnusedAttachments(attachments);

    publishToUser(userId, 'chat', { kind: 'conversation-cleared', peerId });
    if (peerId !== userId) {
      publishToUser(peerId, 'chat', { kind: 'conversation-cleared', peerId: userId });

      const me = userRepo.findById(userId);
      if (me) {
        notificationService.push({
          userId: peerId,
          kind: 'chat',
          title: friendRepo.getRemark(peerId, userId) || me.display_name || me.username,
          body: preview,
          app: 'chat',
          payload: { peerId: userId, avatar: avatarUrl(me) },
          dedupeKey: `chat:${userId}`,
          refType: 'chat',
          refId: userId,
        });
      }
    }

    return { removed };
  },

  /** 把当前会话里的消息转发给另一个联系人（或文件传输助手） */
  forward(userId: string, peerId: string, ids: string[], toPeerId: string) {
    requireChatPeer(userId, peerId);
    const target = requireChatPeer(userId, toPeerId);

    const rows = messagesInConversation(ids, userId, peerId).sort(
      (a, b) => a.created_at - b.created_at || a.id.localeCompare(b.id),
    );
    if (rows.length === 0) throw AppError.badRequest('没有可转发的消息');

    const now = nowMs();
    const created = transaction(() => {
      const list = rows.map((row) =>
        chatRepo.insert({
          id: ulid(),
          fromId: userId,
          toId: toPeerId,
          type: row.type,
          content: row.content,
          meta: row.meta,
          duration: row.duration,
          now,
        }),
      );

      const last = list[list.length - 1];
      if (last) {
        chatRepo.touchThread({
          userId,
          peerId: toPeerId,
          messageId: last.id,
          at: last.created_at,
          unreadDelta: 0,
        });
        if (toPeerId !== userId) {
          chatRepo.touchThread({
            userId: toPeerId,
            peerId: userId,
            messageId: last.id,
            at: last.created_at,
            unreadDelta: list.length,
          });
        }
      }

      return list;
    });

    const sender = toPeerId !== userId ? userRepo.findById(userId) : null;
    if (sender) {
      const remark = friendRepo.getRemark(toPeerId, userId);
      const silent = friendRepo.isMuted(toPeerId, userId);
      const first = rows[0] as ChatMessageRow;
      const body =
        rows.length === 1
          ? notificationPreview(first.type, first.content, first.meta)
          : `[转发] ${rows.length} 条消息`;
      notificationService.push({
        userId: toPeerId,
        kind: 'chat',
        title: remark || sender.display_name || sender.username,
        body,
        app: 'chat',
        payload: { peerId: userId, avatar: avatarUrl(sender), ...(silent ? { silent: true } : {}) },
        dedupeKey: `chat:${userId}`,
        refType: 'chat',
        refId: userId,
      });
    }

    for (const row of created) {
      publishToUser(userId, 'chat', { message: toPublic(row, userId) });
      if (target.id !== userId) {
        publishToUser(target.id, 'chat', { message: toPublic(row, target.id) });
      }
    }

    return {
      forwarded: created.length,
      messages: created.map((row) => toPublic(row, userId)),
    };
  },

  send(userId: string, input: SendMessageInput) {
    if (input.id) {
      const existing = chatRepo.findById(input.id);
      if (existing) {
        if (existing.from_id === userId && existing.to_id === input.peerId) {
          return toPublic(existing, userId);
        }
        throw AppError.conflict('消息 ID 冲突');
      }
    }

    requireChatPeer(userId, input.peerId);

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
    const row = transaction(() => {
      const inserted = chatRepo.insert({
        id: input.id ?? ulid(),
        fromId: userId,
        toId: input.peerId,
        type: input.type,
        content,
        meta,
        duration,
        now,
      });
      chatRepo.deleteDraft(userId, input.peerId);
      chatRepo.touchThread({
        userId,
        peerId: input.peerId,
        messageId: inserted.id,
        at: inserted.created_at,
        unreadDelta: 0,
      });
      if (input.peerId !== userId) {
        chatRepo.touchThread({
          userId: input.peerId,
          peerId: userId,
          messageId: inserted.id,
          at: inserted.created_at,
          unreadDelta: 1,
        });
      }
      return inserted;
    });

    const message = toPublic(row, userId);
    const peerMessage = toPublic(row, input.peerId);

    // 先写通知再推消息：接收方正在聊天时会马上回读，通知不会残留
    const sender = input.peerId !== userId ? userRepo.findById(userId) : null;
    if (sender) {
      const remark = friendRepo.getRemark(input.peerId, userId);
      const silent = friendRepo.isMuted(input.peerId, userId);
      notificationService.push({
        userId: input.peerId,
        kind: 'chat',
        title: remark || sender.display_name || sender.username,
        body: notificationPreview(input.type, content, meta),
        app: 'chat',
        payload: { peerId: userId, avatar: avatarUrl(sender), ...(silent ? { silent: true } : {}) },
        dedupeKey: `chat:${userId}`,
        refType: 'chat',
        refId: userId,
      });
    }

    // mine 是按查看者计算的：发送方和接收方必须收到各自的投影
    publishToUser(userId, 'chat', { message });
    if (input.peerId !== userId) {
      publishToUser(input.peerId, 'chat', { message: peerMessage });
    }

    return message;
  },

  /**
   * 抖一抖：对方在线且未隐身时发一条消息，并推送窗口抖动事件。
   * 同一对好友 30 秒内只能成功一次；对方勿扰时降级为普通消息，不抖动、不暴露勿扰状态。
   */
  nudge(userId: string, peerId: string) {
    if (peerId === userId) throw AppError.badRequest('不能抖自己');

    const peer = requireChatPeer(userId, peerId);
    const online = new Set(onlineUserIds());
    if (peer.stealth === 1 || !online.has(peerId)) {
      return { online: false as const };
    }

    const slot = takeNudgeSlot(userId, peerId);
    if (!slot.allowed) {
      return { online: true as const, limited: true as const, retryAfterMs: slot.retryAfterMs };
    }

    const muted = Boolean(friendRepo.isMuted(peerId, userId));
    const message = this.send(userId, { peerId, type: 'text', text: '抖一抖' });
    if (!muted) {
      publishToUser(peerId, 'chat', { kind: 'nudge', peerId: userId });
    }

    return { online: true as const, message };
  },

  /**
   * complete 重试：消息已经用上传会话 id 建好时，直接返回它和附件信息，
   * 不再重新入库、也不会重复建消息。
   */
  replayUpload(userId: string, id: string) {
    if (!isUlid(id)) return null;
    const row = chatRepo.findById(id);
    if (!row || row.type === 'text') return null;
    if (row.from_id !== userId && row.to_id !== userId) return null;

    const message = toPublic(row, userId);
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

  markRead(userId: string, peerId: string): number {
    const now = nowMs();
    const read = chatRepo.markRead(userId, peerId, now);
    chatRepo.markThreadRead(userId, peerId, now);
    publishToUser(userId, 'chat', { kind: 'conversation-read', peerId });
    return read;
  },

  /** 批量已读：一次最多 200 个会话，事务内逐条清理 */
  markReadMany(userId: string, peerIds: string[]): { read: number; conversations: number } {
    const ids = [...new Set(peerIds)];
    if (ids.length === 0) return { read: 0, conversations: 0 };

    const now = nowMs();
    let read = 0;
    transaction(() => {
      for (const peerId of ids) {
        read += chatRepo.markRead(userId, peerId, now);
        chatRepo.markThreadRead(userId, peerId, now);
      }
    });

    publishToUser(userId, 'chat', { kind: 'conversation-read', peerIds: ids });
    return { read, conversations: ids.length };
  },

  /** 一键全部已读：所有会话的未读数清零 */
  markAllRead(userId: string): { read: number } {
    const now = nowMs();
    const read = transaction(() => {
      chatRepo.markAllThreadsRead(userId, now);
      return chatRepo.markAllRead(userId, now);
    });
    publishToUser(userId, 'chat', { kind: 'all-read' });
    return { read };
  },

  getDraft(userId: string, peerId: string) {
    requireChatPeer(userId, peerId);
    const draft = chatRepo.getDraft(userId, peerId);
    return { content: draft?.content ?? '', updatedAt: draft?.updated_at ?? null };
  },

  saveDraft(userId: string, peerId: string, content: string) {
    requireChatPeer(userId, peerId);
    const value = content.slice(0, 4000);

    if (!value.trim()) {
      chatRepo.deleteDraft(userId, peerId);
      return { content: '', updatedAt: null };
    }

    const now = nowMs();
    chatRepo.saveDraft(userId, peerId, value, now);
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
    await libraryService.setRef('chat', stored.hash, userId, stored.hash);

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

    await libraryService.setRef('chat', blob.hash, userId, blob.hash);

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
