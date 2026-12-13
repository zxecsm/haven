import { del, get, patch, post } from './http';
import { uploadWithResume, type UploadProgress } from './uploads';
import type {
  ChatContact,
  ChatMessage,
  FriendRequest,
  FriendRequests,
  FriendSearchUser,
  ChatUser,
} from '@/types/api';

export interface SendChatInput {
  peerId: string;
  type: 'text' | 'image' | 'file' | 'voice';
  text?: string;
  key?: string;
  name?: string;
  duration?: number;
}

export interface ChatUploadResult {
  key: string;
  url: string;
  name: string;
  size: number;
  mime: string;
  type?: 'image' | 'voice' | 'file';
  /** 服务端在 complete 时直接创建的消息 */
  message?: ChatMessage;
}

export interface ChatMessageQuery {
  before?: number;
  /** 向下翻页：取这个时间之后的消息 */
  after?: number;
  /** 关键词，只搜文本消息 */
  q?: string;
  /** 起始时间（毫秒，含） */
  from?: number;
  /** 结束时间（毫秒，含） */
  to?: number;
  limit?: number;
}

export interface ChatRecallResult {
  recalled: string[];
  skipped: number;
}

export interface ChatContactPage {
  items: ChatContact[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface FriendSearchPage {
  items: FriendSearchUser[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export interface ChatContactsQuery {
  page?: number;
  pageSize?: number;
  q?: string;
  cursor?: string;
}

export const chatApi = {
  contacts(query: ChatContactsQuery = {}): Promise<ChatContactPage> {
    const params: Record<string, string | number | undefined> = {
      page: query.page,
      pageSize: query.pageSize,
      cursor: query.cursor,
    };
    if (query.q) params.q = query.q;
    return get<ChatContactPage>('/chat/contacts', params);
  },

  contact(peerId: string): Promise<ChatContact> {
    return get<ChatContact>(`/chat/contacts/${peerId}`);
  },

  unread(): Promise<number> {
    return get<{ count: number }>('/chat/unread').then((result) => result.count);
  },

  messages(peerId: string, query: ChatMessageQuery = {}): Promise<ChatMessage[]> {
    return get<{ items: ChatMessage[] }>('/chat/messages', { peerId, ...query }).then(
      (result) => result.items,
    );
  },

  /** 撤回自己发的消息，返回真正撤回的 id 和被跳过的数量 */
  recall(peerId: string, ids: string[]): Promise<ChatRecallResult> {
    return post<ChatRecallResult>('/chat/messages/recall', { peerId, ids });
  },

  /** 清空当前会话（双方） */
  clear(peerId: string): Promise<{ removed: number }> {
    return post<{ removed: number }>('/chat/messages/clear', { peerId });
  },

  /** 把当前会话的消息转发给另一个联系人 */
  forward(
    peerId: string,
    toPeerId: string,
    ids: string[],
  ): Promise<{ forwarded: number; messages: ChatMessage[] }> {
    return post('/chat/messages/forward', { peerId, toPeerId, ids });
  },

  send(input: SendChatInput): Promise<ChatMessage> {
    return post<ChatMessage>('/chat/messages', input as unknown as Record<string, unknown>);
  },

  read(peerId: string): Promise<{ read: number }> {
    return post<{ read: number }>('/chat/read', { peerId }, { silent: true });
  },

  markReadBatch(peerIds: string[]): Promise<{ read: number; conversations: number }> {
    return post<{ read: number; conversations: number }>(
      '/chat/read/batch',
      { peerIds },
      { silent: true },
    );
  },

  nudge(peerId: string): Promise<{ online: boolean; limited?: boolean; retryAfterMs?: number }> {
    return post<{ online: boolean; limited?: boolean; retryAfterMs?: number }>('/chat/nudge', {
      peerId,
    });
  },

  markAllRead(): Promise<{ read: number }> {
    return post<{ read: number }>('/chat/read/all', {}, { silent: true });
  },

  setFriendMuted(peerId: string, muted: boolean): Promise<{ friendId: string; muted: boolean }> {
    return patch(`/chat/friends/${peerId}/muted`, { muted });
  },

  draft(peerId: string): Promise<{ content: string; updatedAt: number | null }> {
    return get(`/chat/drafts/${peerId}`);
  },

  saveDraft(
    peerId: string,
    content: string,
  ): Promise<{ content: string; updatedAt: number | null }> {
    return patch(`/chat/drafts/${peerId}`, { content }, { silent: true });
  },

  searchFriends(query: string, page = 1, limit = 20, cursor?: string): Promise<FriendSearchPage> {
    return get<FriendSearchPage>('/chat/friends/search', { q: query, page, limit, cursor });
  },

  friendRequests(): Promise<FriendRequests> {
    return get<FriendRequests>('/chat/friends/requests');
  },

  sendFriendRequest(userId: string): Promise<{
    accepted: boolean;
    request: FriendRequest | null;
    friend: ChatUser | null;
  }> {
    return post('/chat/friends/requests', { userId });
  },

  acceptFriendRequest(requestId: string): Promise<{ friend: ChatUser }> {
    return post(`/chat/friends/requests/${requestId}/accept`);
  },

  rejectFriendRequest(requestId: string): Promise<{ rejected: boolean }> {
    return post(`/chat/friends/requests/${requestId}/reject`);
  },

  cancelFriendRequest(requestId: string): Promise<void> {
    return del(`/chat/friends/requests/${requestId}`);
  },

  removeFriend(userId: string): Promise<void> {
    return del(`/chat/friends/${userId}`);
  },

  removeFriendsBatch(friendIds: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/chat/friends/batch-delete', { friendIds });
  },

  setFriendsMutedBatch(
    friendIds: string[],
    muted: boolean,
  ): Promise<{ updated: number; muted: boolean }> {
    return post<{ updated: number; muted: boolean }>('/chat/friends/batch-mute', {
      friendIds,
      muted,
    });
  },

  remarkFriend(userId: string, remark: string): Promise<{ friendId: string; remark: string }> {
    return patch(`/chat/friends/${userId}`, { remark });
  },

  async upload(
    file: File,
    kind: 'image' | 'voice' | 'file',
    onProgress?: (progress: UploadProgress) => void,
    signal?: AbortSignal,
    message?: { peerId: string; duration?: number },
  ): Promise<ChatUploadResult> {
    return uploadWithResume<ChatUploadResult>(
      file,
      {
        purpose: 'chat',
        kind,
        name: file.name || `${kind}.bin`,
        mime: file.type,
        ...(message?.peerId ? { peerId: message.peerId } : {}),
        ...(message?.duration ? { duration: message.duration } : {}),
      },
      onProgress,
      signal,
    );
  },
};

/** 附件下载/预览地址：带上文件名，下载时不会是一串 hash */
export function chatFileUrl(message: ChatMessage): string {
  if (!message.fileUrl) return '';
  if (!message.name) return message.fileUrl;
  return `${message.fileUrl}?name=${encodeURIComponent(message.name)}`;
}

/** 附件下载地址：download=1 让服务端返回 attachment，不会被浏览器直接播放 */
export function chatFileDownloadUrl(message: ChatMessage): string {
  const url = chatFileUrl(message);
  if (!url) return '';
  return `${url}${url.includes('?') ? '&' : '?'}download=1`;
}

export function chatPreview(message: ChatMessage | null): string {
  if (!message) return '';
  if (message.type === 'text') return message.content;
  if (message.type === 'image') return '[图片]';
  if (message.type === 'voice') return '[语音]';
  return `[文件] ${message.name || ''}`;
}
