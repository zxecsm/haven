import { del, get, patch, post } from './http';
import { uploadWithResume, type UploadProgress } from './uploads';
import type {
  ChatConversation,
  ChatMember,
  ChatMemberUser,
  ChatMessage,
  FriendRequest,
  FriendRequests,
  FriendSearchUser,
  ChatUser,
  ChatUserProfile,
  GroupDetail,
  GroupMemberCandidate,
} from '@/types/api';

export interface SendChatInput {
  conversationId: string;
  type: 'text' | 'image' | 'file' | 'voice';
  text?: string;
  key?: string;
  name?: string;
  duration?: number;
  replyToId?: string;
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
  beforeId?: string;
  /** 向下翻页：取这个时间之后的消息 */
  after?: number;
  afterId?: string;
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
  /** 原地替换后的消息对象（撤回后变为系统提示） */
  messages?: ChatMessage[];
}

export interface GroupNicknameResult {
  conversationId: string;
  userId: string;
  nickname: string;
  displayName: string;
}

export interface ChatConversationPage {
  items: ChatConversation[];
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

export interface ChatConversationsQuery {
  page?: number;
  pageSize?: number;
  q?: string;
  cursor?: string;
}

export interface GroupUpdateInput {
  name?: string;
  announcement?: string;
  avatar?: string;
}

export interface GroupUsersResult {
  items: GroupMemberCandidate[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  /** 当前配置的群成员上限（含群主） */
  maxMembers: number;
}

export const chatApi = {
  conversations(query: ChatConversationsQuery = {}): Promise<ChatConversationPage> {
    const params: Record<string, string | number | undefined> = {
      page: query.page,
      pageSize: query.pageSize,
      cursor: query.cursor,
    };
    if (query.q) params.q = query.q;
    return get<ChatConversationPage>('/chat/conversations', params);
  },

  conversation(conversationId: string): Promise<ChatConversation> {
    return get<ChatConversation>(`/chat/conversations/${conversationId}`);
  },

  unread(): Promise<number> {
    return get<{ count: number }>('/chat/unread').then((result) => result.count);
  },

  messages(conversationId: string, query: ChatMessageQuery = {}): Promise<ChatMessage[]> {
    return get<{ items: ChatMessage[] }>(
      `/chat/conversations/${conversationId}/messages`,
      query as Record<string, string | number | undefined>,
    ).then((result) => result.items);
  },

  /** 撤回自己发的消息，返回真正撤回的 id 和被跳过的数量 */
  recall(conversationId: string, ids: string[]): Promise<ChatRecallResult> {
    return post<ChatRecallResult>(`/chat/conversations/${conversationId}/messages/recall`, { ids });
  },

  /** 清空当前用户自己的会话视图 */
  clear(conversationId: string): Promise<{ cleared: boolean; clearedAt: number }> {
    return post<{ cleared: boolean; clearedAt: number }>(
      `/chat/conversations/${conversationId}/messages/clear`,
      {},
    );
  },

  /** 把当前会话的消息转发到另一个会话 */
  forward(
    conversationId: string,
    toConversationId: string,
    ids: string[],
  ): Promise<{ forwarded: number; messages: ChatMessage[] }> {
    return post(`/chat/conversations/${conversationId}/messages/forward`, {
      toConversationId,
      ids,
    });
  },

  send(input: SendChatInput): Promise<ChatMessage> {
    const { conversationId, ...body } = input;
    return post<ChatMessage>(
      `/chat/conversations/${conversationId}/messages`,
      body as unknown as Record<string, unknown>,
    );
  },

  read(conversationId: string): Promise<{ read: number }> {
    return post<{ read: number }>(
      `/chat/conversations/${conversationId}/read`,
      {},
      { silent: true },
    );
  },

  markReadBatch(conversationIds: string[]): Promise<{ read: number; conversations: number }> {
    return post<{ read: number; conversations: number }>(
      '/chat/read/batch',
      { conversationIds },
      { silent: true },
    );
  },

  nudge(
    conversationId: string,
  ): Promise<{ online: boolean; limited?: boolean; retryAfterMs?: number }> {
    return post<{ online: boolean; limited?: boolean; retryAfterMs?: number }>(
      `/chat/conversations/${conversationId}/nudge`,
      {},
    );
  },

  markAllRead(): Promise<{ read: number }> {
    return post<{ read: number }>('/chat/read/all', {}, { silent: true });
  },

  setConversationPinned(
    conversationId: string,
    pinned: boolean,
  ): Promise<{ conversationId: string; pinned: boolean }> {
    return patch(`/chat/conversations/${conversationId}/pinned`, { pinned });
  },

  setConversationsPinnedBatch(
    conversationIds: string[],
    pinned: boolean,
  ): Promise<{ updated: number; pinned: boolean }> {
    return post('/chat/conversations/batch/pin', { conversationIds, pinned });
  },

  setConversationsMutedBatch(
    conversationIds: string[],
    muted: boolean,
  ): Promise<{ updated: number; muted: boolean }> {
    return post('/chat/conversations/batch/mute', { conversationIds, muted });
  },

  setFriendMuted(peerId: string, muted: boolean): Promise<{ friendId: string; muted: boolean }> {
    return patch(`/chat/friends/${peerId}/muted`, { muted });
  },

  draft(conversationId: string): Promise<{ content: string; updatedAt: number | null }> {
    return get(`/chat/conversations/${conversationId}/draft`);
  },

  saveDraft(
    conversationId: string,
    content: string,
  ): Promise<{ content: string; updatedAt: number | null }> {
    return patch(`/chat/conversations/${conversationId}/draft`, { content }, { silent: true });
  },

  /* ------------------------------ 群聊 ------------------------------ */

  createGroup(input: {
    name: string;
    memberIds?: string[];
    avatar?: string;
  }): Promise<ChatConversation> {
    return post<ChatConversation>('/chat/groups', input);
  },

  groupDetail(conversationId: string): Promise<GroupDetail> {
    return get<GroupDetail>(`/chat/groups/${conversationId}`);
  },

  updateGroup(conversationId: string, input: GroupUpdateInput): Promise<ChatConversation> {
    return patch<ChatConversation>(
      `/chat/groups/${conversationId}`,
      input as Record<string, unknown>,
    );
  },

  addGroupMembers(
    conversationId: string,
    userIds: string[],
  ): Promise<{ added: number; conversation: ChatConversation }> {
    return post(`/chat/groups/${conversationId}/members`, { userIds });
  },

  removeGroupMember(
    conversationId: string,
    userId: string,
  ): Promise<{ removed: boolean; conversation: ChatConversation }> {
    return del(`/chat/groups/${conversationId}/members/${userId}`);
  },

  setMyGroupNickname(conversationId: string, nickname: string): Promise<GroupNicknameResult> {
    return patch<GroupNicknameResult>(`/chat/groups/${conversationId}/members/me`, { nickname });
  },

  setGroupMemberNickname(
    conversationId: string,
    userId: string,
    nickname: string,
  ): Promise<GroupNicknameResult> {
    return patch<GroupNicknameResult>(`/chat/groups/${conversationId}/members/${userId}`, {
      nickname,
    });
  },

  leaveGroup(conversationId: string): Promise<{ left: boolean }> {
    return post(`/chat/groups/${conversationId}/leave`, {});
  },

  transferGroup(conversationId: string, userId: string): Promise<ChatConversation> {
    return post<ChatConversation>(`/chat/groups/${conversationId}/transfer`, { userId });
  },

  dissolveGroup(conversationId: string): Promise<{ dissolved: boolean }> {
    return post(`/chat/groups/${conversationId}/dissolve`, {});
  },

  setGroupMuted(
    conversationId: string,
    muted: boolean,
  ): Promise<{ conversationId: string; muted: boolean }> {
    return patch(`/chat/groups/${conversationId}/muted`, { muted });
  },

  groupCandidates(
    conversationId: string,
    q = '',
    page = 1,
    limit = 20,
    cursor?: string,
  ): Promise<GroupUsersResult> {
    return get<GroupUsersResult>(`/chat/groups/${conversationId}/candidates`, {
      q,
      page,
      limit,
      cursor,
    });
  },

  searchGroupUsers(q = '', page = 1, limit = 20, cursor?: string): Promise<GroupUsersResult> {
    return get<GroupUsersResult>('/chat/groups/users', { q, page, limit, cursor });
  },

  /* ------------------------------ 好友 ------------------------------ */

  searchFriends(query: string, page = 1, limit = 20, cursor?: string): Promise<FriendSearchPage> {
    return get<FriendSearchPage>('/chat/friends/search', { q: query, page, limit, cursor });
  },

  userProfile(userId: string): Promise<ChatUserProfile> {
    return get<ChatUserProfile>(`/chat/users/${userId}`);
  },

  friendRequests(): Promise<FriendRequests> {
    return get<FriendRequests>('/chat/friends/requests');
  },

  sendFriendRequest(userId: string): Promise<{
    accepted: boolean;
    request: FriendRequest | null;
    friend: ChatUser | null;
    conversation?: ChatConversation;
  }> {
    return post('/chat/friends/requests', { userId });
  },

  acceptFriendRequest(
    requestId: string,
  ): Promise<{ friend: ChatUser; conversation?: ChatConversation }> {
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
    message?: { conversationId?: string; duration?: number; replyToId?: string },
  ): Promise<ChatUploadResult> {
    return uploadWithResume<ChatUploadResult>(
      file,
      {
        purpose: 'chat',
        kind,
        name: file.name || `${kind}.bin`,
        mime: file.type,
        ...(message?.conversationId ? { conversationId: message.conversationId } : {}),
        ...(message?.duration ? { duration: message.duration } : {}),
        ...(message?.replyToId ? { replyToId: message.replyToId } : {}),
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
  if (message.type === 'text' || message.type === 'system') return message.content;
  if (message.type === 'image') return '[图片]';
  if (message.type === 'voice') return '[语音]';
  return `[文件] ${message.name || ''}`;
}
