import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export type ChatConversationType = 'direct' | 'group';
export type ChatMemberRole = 'owner' | 'admin' | 'member';
export type ChatMessageType = 'text' | 'image' | 'file' | 'voice' | 'system';

export interface ChatConversationRow {
  id: string;
  type: ChatConversationType;
  name: string;
  avatar: string;
  announcement: string;
  owner_id: string | null;
  direct_key: string;
  member_count: number;
  created_at: number;
  updated_at: number;
}

export interface ChatMemberRow {
  conversation_id: string;
  user_id: string;
  role: ChatMemberRole;
  muted: number;
  nickname: string;
  joined_at: number;
  joined_rowid: number;
  left_at: number | null;
  last_read_at: number | null;
  last_read_id: string | null;
}

export interface ChatMessageRow {
  /** SQLite 隐式 rowid，用于按入群时间点过滤历史消息 */
  rowid: number;
  id: string;
  conversation_id: string;
  from_id: string | null;
  type: ChatMessageType;
  content: string;
  meta: string;
  duration: number;
  reply_to_id: string | null;
  created_at: number;
  read_at: number | null;
}

export interface ChatThreadRow {
  user_id: string;
  conversation_id: string;
  peer_id: string | null;
  last_message_id: string | null;
  last_message_at: number;
  last_message_kind: string;
  last_message_preview: string;
  last_message_from: string;
  unread: number;
  last_read_at: number | null;
  last_read_id: string | null;
  cleared_at: number | null;
  cleared_id: string | null;
  pinned_at: number | null;
  updated_at: number;
}

export interface ChatDraftRow {
  user_id: string;
  conversation_id: string;
  content: string;
  updated_at: number;
}

export interface ChatMemberUserRow extends ChatMemberRow {
  username: string;
  display_name: string;
  avatar: string;
  stealth: number;
  user_updated_at: number;
}

/** 会话列表项：thread + 会话 + 成员关系 + 单聊对方资料 + 最后一条消息 */
export interface ChatConversationListRow {
  conversation_id: string;
  peer_id: string | null;
  last_message_at: number;
  pinned_at: number | null;
  /** 排序分组：0 文件传输助手、1 置顶、2 其他会话 */
  sort_rank: number;
  unread: number;
  last_message_kind: string;
  last_message_preview: string;
  last_message_from: string;
  conversation_type: ChatConversationType;
  conversation_name: string;
  conversation_avatar: string;
  announcement: string;
  owner_id: string | null;
  member_count: number;
  conversation_created_at: number;
  conversation_updated_at: number;
  role: ChatMemberRole;
  muted: number;
  peer_username: string | null;
  peer_display_name: string | null;
  peer_avatar: string | null;
  peer_stealth: number | null;
  peer_updated_at: number | null;
  peer_group_nickname: string | null;
  remark: string;
  m_id: string | null;
  m_from_id: string | null;
  m_type: ChatMessageType | null;
  m_content: string | null;
  m_meta: string | null;
  m_duration: number | null;
  m_reply_to_id: string | null;
  m_created_at: number | null;
  m_from_name: string | null;
  m_from_username: string | null;
  m_from_nickname: string | null;
  m_from_remark: string | null;
  m_from_avatar: string | null;
  m_from_updated_at: number | null;
}

export interface ChatMessageQuery {
  /** 游标：只取这个时间（及 id）之前的消息 */
  before?: number | null;
  beforeId?: string | null;
  /** 游标：只取这个时间（及 id）之后的消息（按时间正序返回） */
  after?: number | null;
  afterId?: string | null;
  limit: number;
  /** 关键词，只匹配文本消息 */
  q?: string;
  /** 起始时间（含） */
  from?: number | null;
  /** 结束时间（含） */
  to?: number | null;
}

export interface ChatWatermark {
  at: number | null;
  id: string | null;
}

/** LIKE 里把用户输入当成普通字符，避免 % _ 变成通配符 */
function escapeLike(value: string): string {
  return value.replace(/[\\%_]/g, (char) => `\\${char}`);
}

/** 单聊唯一键：两个用户 ID 排序后拼接，自己和自己也成立 */
export function directKey(a: string, b: string): string {
  return a < b ? `${a}:${b}` : `${b}:${a}`;
}

const THREAD_RANK = `CASE
  WHEN t.peer_id = t.user_id THEN 0
  WHEN t.pinned_at IS NOT NULL THEN 1
  ELSE 2
END`;

const THREAD_SELECT = `
  SELECT
    t.conversation_id, t.peer_id, t.last_message_at, t.unread,
    t.pinned_at, ${THREAD_RANK} AS sort_rank,
    t.last_message_kind, t.last_message_preview, t.last_message_from,
    c.type AS conversation_type, c.name AS conversation_name,
    c.avatar AS conversation_avatar, c.announcement, c.owner_id, c.member_count,
    c.created_at AS conversation_created_at, c.updated_at AS conversation_updated_at,
    cm.role,
    CASE WHEN c.type = 'direct' THEN COALESCE(f.muted, 0) ELSE cm.muted END AS muted,
    p.username AS peer_username, p.display_name AS peer_display_name,
    p.avatar AS peer_avatar, p.stealth AS peer_stealth, p.updated_at AS peer_updated_at,
    COALESCE((
      SELECT pm.nickname FROM chat_member pm
      JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
        AND vm.user_id = t.user_id AND vm.left_at IS NULL
      JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
      WHERE pm.user_id = t.peer_id AND pm.left_at IS NULL AND pm.nickname <> ''
      ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1
    ), '') AS peer_group_nickname,
    COALESCE(f.remark, '') AS remark,
    m.id AS m_id, m.from_id AS m_from_id, m.type AS m_type,
    m.content AS m_content, m.meta AS m_meta, m.duration AS m_duration,
    m.reply_to_id AS m_reply_to_id,
    m.created_at AS m_created_at,
    su.display_name AS m_from_name, su.username AS m_from_username,
    COALESCE(sm.nickname, '') AS m_from_nickname,
    COALESCE(sf.remark, '') AS m_from_remark,
    su.avatar AS m_from_avatar,
    su.updated_at AS m_from_updated_at
  FROM chat_thread t
  JOIN chat_conversation c ON c.id = t.conversation_id
  JOIN chat_member cm ON cm.conversation_id = t.conversation_id AND cm.user_id = t.user_id
  LEFT JOIN user p ON p.id = t.peer_id
  LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id
  LEFT JOIN chat_message m ON m.id = t.last_message_id
  LEFT JOIN user su ON su.id = m.from_id
  LEFT JOIN chat_member sm ON sm.conversation_id = t.conversation_id
    AND sm.user_id = m.from_id AND sm.left_at IS NULL
  LEFT JOIN friendship sf ON sf.user_id = t.user_id AND sf.friend_id = m.from_id
`;

const THREAD_FILTER = `
  WHERE t.user_id = ?
    AND ((t.peer_id IS NULL OR t.peer_id <> t.user_id) OR ? = '')
    AND (
      ? = ''
      OR c.name LIKE ? ESCAPE '\\'
      OR p.username LIKE ? ESCAPE '\\'
      OR p.display_name LIKE ? ESCAPE '\\'
      OR COALESCE(f.remark, '') LIKE ? ESCAPE '\\'
      OR COALESCE((
        SELECT pm.nickname FROM chat_member pm
        JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
          AND vm.user_id = t.user_id AND vm.left_at IS NULL
        JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
        WHERE pm.user_id = t.peer_id AND pm.left_at IS NULL AND pm.nickname <> ''
        ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1
      ), '') LIKE ? ESCAPE '\\'
    )
`;

export const chatRepo = {
  /* ---------------------------- 会话 ---------------------------- */

  findConversation(id: string): ChatConversationRow | null {
    return (
      stmt<[string], ChatConversationRow>('SELECT * FROM chat_conversation WHERE id = ?').get(id) ??
      null
    );
  },

  findDirectConversation(userA: string, userB: string): ChatConversationRow | null {
    return (
      stmt<[string, string], ChatConversationRow>(
        'SELECT * FROM chat_conversation WHERE direct_key = ? AND type = ?',
      ).get(directKey(userA, userB), 'direct') ?? null
    );
  },

  insertConversation(input: {
    id: string;
    type: ChatConversationType;
    name: string;
    avatar: string;
    announcement: string;
    ownerId: string | null;
    directKey: string;
    memberCount: number;
    now: number;
  }): ChatConversationRow {
    const row = stmt<Record<string, unknown>, ChatConversationRow>(
      `INSERT INTO chat_conversation
         (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
       VALUES (@id, @type, @name, @avatar, @announcement, @ownerId, @directKey, @memberCount, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      type: input.type,
      name: input.name,
      avatar: input.avatar,
      announcement: input.announcement,
      ownerId: input.ownerId,
      directKey: input.directKey,
      memberCount: input.memberCount,
      now: input.now,
    });
    if (!row) throw new Error('创建会话失败');
    return row;
  },

  updateConversation(
    id: string,
    patch: {
      name?: string;
      avatar?: string;
      announcement?: string;
      ownerId?: string | null;
      memberCount?: number;
      now?: number;
    },
  ): void {
    const sets: string[] = [];
    const params: Record<string, unknown> = { id };
    if (patch.name !== undefined) {
      sets.push('name = @name');
      params.name = patch.name;
    }
    if (patch.avatar !== undefined) {
      sets.push('avatar = @avatar');
      params.avatar = patch.avatar;
    }
    if (patch.announcement !== undefined) {
      sets.push('announcement = @announcement');
      params.announcement = patch.announcement;
    }
    if (patch.ownerId !== undefined) {
      sets.push('owner_id = @ownerId');
      params.ownerId = patch.ownerId;
    }
    if (patch.memberCount !== undefined) {
      sets.push('member_count = @memberCount');
      params.memberCount = patch.memberCount;
    }
    sets.push('updated_at = @now');
    params.now = patch.now ?? Date.now();
    stmt<Record<string, unknown>, unknown>(
      `UPDATE chat_conversation SET ${sets.join(', ')} WHERE id = @id`,
    ).run(params);
  },

  deleteConversation(id: string): number {
    return stmt<[string]>('DELETE FROM chat_conversation WHERE id = ?').run(id).changes;
  },

  /** 用户作为群主拥有的群聊数量 */
  countOwnedGroups(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        "SELECT COUNT(*) AS total FROM chat_conversation WHERE type = 'group' AND owner_id = ?",
      ).get(userId)?.total ?? 0
    );
  },

  /* ---------------------------- 成员 ---------------------------- */

  findMember(conversationId: string, userId: string): ChatMemberRow | null {
    return (
      stmt<[string, string], ChatMemberRow>(
        'SELECT * FROM chat_member WHERE conversation_id = ? AND user_id = ?',
      ).get(conversationId, userId) ?? null
    );
  },

  findActiveMember(conversationId: string, userId: string): ChatMemberRow | null {
    return (
      stmt<[string, string], ChatMemberRow>(
        `SELECT * FROM chat_member
         WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`,
      ).get(conversationId, userId) ?? null
    );
  },

  insertMember(input: {
    conversationId: string;
    userId: string;
    role: ChatMemberRole;
    now: number;
  }): void {
    stmt<[string, string, string, number]>(
      `INSERT INTO chat_member (conversation_id, user_id, role, muted, joined_at, joined_rowid)
       VALUES (?, ?, ?, 0, ?, (SELECT COALESCE(MAX(rowid), 0) FROM chat_message))
       ON CONFLICT (conversation_id, user_id) DO UPDATE SET
         role = excluded.role,
         muted = 0,
         nickname = '',
         joined_at = excluded.joined_at,
         joined_rowid = excluded.joined_rowid,
         left_at = NULL`,
    ).run(input.conversationId, input.userId, input.role, input.now);
  },

  setMemberRole(conversationId: string, userId: string, role: ChatMemberRole): void {
    stmt<[string, string, string]>(
      'UPDATE chat_member SET role = ? WHERE conversation_id = ? AND user_id = ?',
    ).run(role, conversationId, userId);
  },

  setMemberMuted(conversationId: string, userId: string, muted: boolean): void {
    stmt<[number, string, string]>(
      'UPDATE chat_member SET muted = ? WHERE conversation_id = ? AND user_id = ?',
    ).run(muted ? 1 : 0, conversationId, userId);
  },

  setMemberNickname(conversationId: string, userId: string, nickname: string): number {
    return stmt<[string, string, string]>(
      `UPDATE chat_member SET nickname = ?
       WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`,
    ).run(nickname, conversationId, userId).changes;
  },

  findMemberNickname(conversationId: string, userId: string): string {
    return (
      stmt<[string, string], { nickname: string }>(
        `SELECT nickname FROM chat_member
         WHERE conversation_id = ? AND user_id = ? AND left_at IS NULL`,
      ).get(conversationId, userId)?.nickname ?? ''
    );
  },

  /** 对方在双方共同所在群里最近使用过的非空群昵称（按入群时间倒序） */
  sharedGroupNickname(viewerId: string, targetId: string): string {
    if (!viewerId || !targetId) return '';
    return (
      stmt<[string, string], { nickname: string }>(
        `SELECT pm.nickname FROM chat_member pm
         JOIN chat_member vm ON vm.conversation_id = pm.conversation_id
           AND vm.user_id = ? AND vm.left_at IS NULL
         JOIN chat_conversation gc ON gc.id = pm.conversation_id AND gc.type = 'group'
         WHERE pm.user_id = ? AND pm.left_at IS NULL AND pm.nickname <> ''
         ORDER BY pm.joined_at DESC, pm.conversation_id DESC LIMIT 1`,
      ).get(viewerId, targetId)?.nickname ?? ''
    );
  },

  markMemberLeft(conversationId: string, userId: string, now: number): void {
    stmt<[number, string, string]>(
      `UPDATE chat_member SET left_at = ?, role = 'member'
       WHERE conversation_id = ? AND user_id = ?`,
    ).run(now, conversationId, userId);
  },

  listActiveMemberIds(conversationId: string): string[] {
    return stmt<[string], { user_id: string }>(
      'SELECT user_id FROM chat_member WHERE conversation_id = ? AND left_at IS NULL',
    )
      .all(conversationId)
      .map((row) => row.user_id);
  },

  countActiveMembers(conversationId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM chat_member WHERE conversation_id = ? AND left_at IS NULL',
      ).get(conversationId)?.total ?? 0
    );
  },

  listMembers(conversationId: string): ChatMemberUserRow[] {
    return stmt<[string], ChatMemberUserRow>(
      `SELECT cm.*, u.username, u.display_name, u.avatar, u.stealth,
              u.updated_at AS user_updated_at
       FROM chat_member cm
       JOIN user u ON u.id = cm.user_id
       WHERE cm.conversation_id = ? AND cm.left_at IS NULL
       ORDER BY CASE cm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END,
                cm.joined_at ASC`,
    ).all(conversationId);
  },

  /** 用户所在的所有会话（含已退出但会话仍存在的记录，用于清理） */
  listUserConversationIds(userId: string): string[] {
    return stmt<[string], { conversation_id: string }>(
      'SELECT conversation_id FROM chat_member WHERE user_id = ?',
    )
      .all(userId)
      .map((row) => row.conversation_id);
  },

  /* ---------------------------- 消息 ---------------------------- */

  findMessage(id: string): ChatMessageRow | null {
    return (
      stmt<[string], ChatMessageRow>('SELECT rowid AS rowid, * FROM chat_message WHERE id = ?').get(
        id,
      ) ?? null
    );
  },

  insertMessage(input: {
    id: string;
    conversationId: string;
    fromId: string | null;
    type: ChatMessageType;
    content: string;
    meta: string;
    duration: number;
    replyToId?: string | null;
    now: number;
  }): ChatMessageRow {
    const row = stmt<Record<string, unknown>, ChatMessageRow>(
      `INSERT INTO chat_message
         (id, conversation_id, from_id, type, content, meta, duration, reply_to_id, created_at)
       VALUES (@id, @conversationId, @fromId, @type, @content, @meta, @duration, @replyToId, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      conversationId: input.conversationId,
      fromId: input.fromId,
      type: input.type,
      content: input.content,
      meta: input.meta,
      duration: input.duration,
      replyToId: input.replyToId ?? null,
      now: input.now,
    });
    if (!row) throw new Error('发送消息失败');
    return row;
  },

  findMessagesByIds(ids: string[]): ChatMessageRow[] {
    const unique = [...new Set(ids)].filter(Boolean);
    if (unique.length === 0) return [];
    const rows: ChatMessageRow[] = [];
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<string[], ChatMessageRow>(
          `SELECT rowid AS rowid, * FROM chat_message WHERE id IN (${placeholders})`,
        ).all(...chunk),
      );
    }
    return rows;
  },

  /** 引用了指定消息的回复消息（撤回后需要把引用状态同步给在线客户端） */
  findRepliesTo(messageIds: string[]): ChatMessageRow[] {
    const unique = [...new Set(messageIds)].filter(Boolean);
    if (unique.length === 0) return [];
    const rows: ChatMessageRow[] = [];
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<string[], ChatMessageRow>(
          `SELECT * FROM chat_message
           WHERE reply_to_id IN (${placeholders})`,
        ).all(...chunk),
      );
    }
    return rows.sort(
      (a, b) => a.created_at - b.created_at || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0),
    );
  },

  deleteMessage(id: string): number {
    return stmt<[string]>('DELETE FROM chat_message WHERE id = ?').run(id).changes;
  },

  /** 删除一批消息；回复引用由外键 ON DELETE SET NULL 兜底 */
  deleteMessagesByIds(ids: string[]): number {
    const unique = [...new Set(ids)].filter(Boolean);
    if (unique.length === 0) return 0;
    let changes = 0;
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<string[]>(`DELETE FROM chat_message WHERE id IN (${placeholders})`).run(
        ...chunk,
      ).changes;
    }
    return changes;
  },

  /**
   * 找出对会话内所有当前有效成员都不可见的消息：
   * 每个有效成员都有清空水位，且消息早于（或等于）该水位；没有有效成员的会话全部可回收。
   */
  listFullyClearedMessages(conversationId: string, limit: number): ChatMessageRow[] {
    return stmt<[string, number], ChatMessageRow>(
      `SELECT m.rowid AS rowid, m.* FROM chat_message m
       WHERE m.conversation_id = ?
         AND NOT EXISTS (
           SELECT 1 FROM chat_member cm
           WHERE cm.conversation_id = m.conversation_id
             AND cm.left_at IS NULL
             AND m.rowid > cm.joined_rowid
             AND NOT EXISTS (
               SELECT 1 FROM chat_thread t
               WHERE t.user_id = cm.user_id
                 AND t.conversation_id = m.conversation_id
                 AND t.cleared_at IS NOT NULL
                 AND (
                   m.created_at < t.cleared_at
                   OR (m.created_at = t.cleared_at AND m.id <= COALESCE(t.cleared_id, ''))
                 )
             )
         )
       ORDER BY m.created_at ASC, m.id ASC
       LIMIT ?`,
    ).all(conversationId, limit);
  },

  listConversationIdsWithMessages(): string[] {
    return stmt<[], { conversation_id: string }>(
      'SELECT DISTINCT conversation_id FROM chat_message',
    )
      .all()
      .map((row) => row.conversation_id);
  },

  /** 撤回：保留原消息行（id / 时间 / 位置不变），原地改成系统提示 */
  recallMessage(id: string, content: string): number {
    return stmt<[string, string]>(
      `UPDATE chat_message
       SET type = 'system', content = ?, meta = '', duration = 0
       WHERE id = ? AND type <> 'system'`,
    ).run(content, id).changes;
  },

  latestMessage(conversationId: string): ChatMessageRow | null {
    return (
      stmt<[string], ChatMessageRow>(
        `SELECT rowid AS rowid, * FROM chat_message WHERE conversation_id = ?
         ORDER BY created_at DESC, id DESC LIMIT 1`,
      ).get(conversationId) ?? null
    );
  },

  /** 某成员在当前会话里可见的最新一条消息（跳过入群前的历史消息） */
  latestVisibleMessage(userId: string, conversationId: string): ChatMessageRow | null {
    return (
      stmt<[string, string], ChatMessageRow>(
        `SELECT m.rowid AS rowid, m.* FROM chat_message m
         JOIN chat_member cm ON cm.conversation_id = m.conversation_id
           AND cm.user_id = ? AND cm.left_at IS NULL
         WHERE m.conversation_id = ? AND m.rowid > cm.joined_rowid
         ORDER BY m.created_at DESC, m.id DESC LIMIT 1`,
      ).get(userId, conversationId) ?? null
    );
  },

  /**
   * 会话消息分页。
   * watermark 是「清空聊天」的游标，早于水位线的消息对当前用户不可见。
   */
  listMessages(
    conversationId: string,
    watermark: ChatWatermark,
    query: ChatMessageQuery,
    minRowid = 0,
  ): ChatMessageRow[] {
    const keyword = query.q?.trim() ?? '';
    const pattern = `%${escapeLike(keyword)}%`;
    const clearedAt = watermark.at ?? null;
    const clearedId = watermark.id ?? '';

    return stmt<Record<string, unknown>, ChatMessageRow>(
      `SELECT rowid AS rowid, * FROM chat_message
       WHERE conversation_id = @conversationId
         AND rowid > @minRowid
         AND (@clearedAt IS NULL OR created_at > @clearedAt OR (created_at = @clearedAt AND id > @clearedId))
         AND (@before IS NULL OR created_at < @before OR (created_at = @before AND id < @beforeId))
         AND (@from IS NULL OR created_at >= @from)
         AND (@to IS NULL OR created_at <= @to)
         AND (@keyword = '' OR (type = 'text' AND content LIKE @pattern ESCAPE '\\'))
       ORDER BY created_at DESC, id DESC
       LIMIT @limit`,
    ).all({
      conversationId,
      minRowid,
      clearedAt,
      clearedId,
      before: query.before ?? null,
      beforeId: query.beforeId ?? '',
      from: query.from ?? null,
      to: query.to ?? null,
      keyword,
      pattern,
      limit: query.limit,
    });
  },

  /** 向下翻页：取 after 之后最早的一批，按时间正序返回 */
  listMessagesAfter(
    conversationId: string,
    watermark: ChatWatermark,
    after: number,
    afterId: string,
    limit: number,
    minRowid = 0,
  ): ChatMessageRow[] {
    const clearedAt = watermark.at ?? null;
    const clearedId = watermark.id ?? '';
    return stmt<Record<string, unknown>, ChatMessageRow>(
      `SELECT rowid AS rowid, * FROM chat_message
       WHERE conversation_id = @conversationId
         AND rowid > @minRowid
         AND (@clearedAt IS NULL OR created_at > @clearedAt OR (created_at = @clearedAt AND id > @clearedId))
         AND (created_at > @after OR (@afterId <> '' AND created_at = @after AND id > @afterId))
       ORDER BY created_at ASC, id ASC
       LIMIT @limit`,
    ).all({
      conversationId,
      minRowid,
      clearedAt,
      clearedId,
      after,
      afterId,
      limit,
    });
  },

  /** 还有没有其它聊天消息引用这个附件 */
  countByContent(content: string): number {
    return (
      stmt<[string], { total: number }>(
        "SELECT COUNT(*) AS total FROM chat_message WHERE type NOT IN ('text', 'system') AND content = ?",
      ).get(content)?.total ?? 0
    );
  },

  /** 还有没有群头像引用这个附件 */
  countByAvatar(content: string): number {
    return (
      stmt<[string], { total: number }>(
        "SELECT COUNT(*) AS total FROM chat_conversation WHERE avatar <> '' AND avatar = ?",
      ).get(content)?.total ?? 0
    );
  },

  fileContentsInConversation(conversationId: string): string[] {
    return stmt<[string], { content: string }>(
      `SELECT DISTINCT content FROM chat_message
       WHERE conversation_id = ? AND type NOT IN ('text', 'system')`,
    )
      .all(conversationId)
      .map((row) => row.content);
  },

  /** 当前用户是否仍是这条附件所属会话的有效成员，且附件在入群后可见 */
  userCanAccessContent(userId: string, content: string): boolean {
    return Boolean(
      stmt<[string, string], { ok: number }>(
        `SELECT 1 AS ok FROM chat_message m
         JOIN chat_member cm ON cm.conversation_id = m.conversation_id
         WHERE m.content = ? AND m.type NOT IN ('text', 'system')
           AND cm.user_id = ? AND cm.left_at IS NULL
           AND m.rowid > cm.joined_rowid
         LIMIT 1`,
      ).get(content, userId),
    );
  },

  /** 群头像访问：当前用户仍是该群成员 */
  userCanAccessAvatar(userId: string, content: string): boolean {
    return Boolean(
      stmt<[string, string], { ok: number }>(
        `SELECT 1 AS ok FROM chat_conversation c
         JOIN chat_member cm ON cm.conversation_id = c.id
         WHERE c.avatar = ? AND cm.user_id = ? AND cm.left_at IS NULL
         LIMIT 1`,
      ).get(content, userId),
    );
  },

  /* ---------------------------- 会话摘要 ---------------------------- */

  ensureThread(input: {
    userId: string;
    conversationId: string;
    peerId: string | null;
    now: number;
  }): void {
    stmt<[string, string, string | null, number]>(
      `INSERT OR IGNORE INTO chat_thread
         (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
       VALUES (?, ?, ?, NULL, 0, 0, ?)`,
    ).run(input.userId, input.conversationId, input.peerId, input.now);
  },

  /** 新消息写入后更新所有成员的会话摘要 */
  touchThread(input: {
    userId: string;
    conversationId: string;
    peerId: string | null;
    messageId: string;
    at: number;
    unreadDelta: number;
  }): void {
    const delta = Math.max(0, input.unreadDelta);
    stmt<[string, string, string | null, string, number, number, number, number]>(
      `INSERT INTO chat_thread
         (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT (user_id, conversation_id) DO UPDATE SET
         last_message_id = excluded.last_message_id,
         last_message_at = excluded.last_message_at,
         last_message_kind = '',
         last_message_preview = '',
         last_message_from = '',
         unread = chat_thread.unread + ?,
         updated_at = excluded.updated_at`,
    ).run(
      input.userId,
      input.conversationId,
      input.peerId,
      input.messageId,
      input.at,
      delta,
      input.at,
      delta,
    );
  },

  /** 批量更新会话内所有成员的摘要，避免群消息为每个成员执行一次 SQL */
  touchThreads(input: {
    conversationId: string;
    memberIds: readonly string[];
    direct: boolean;
    messageId: string;
    at: number;
    senderId: string | null;
  }): void {
    if (input.memberIds.length === 0) return;
    for (const chunk of chunkInternal(input.memberIds)) {
      const placeholders = chunk.map(() => '(?,?,?,?,?,?,?)').join(', ');
      const values: Array<string | number | null> = [];
      for (const userId of chunk) {
        const peerId = input.direct
          ? (input.memberIds.find((id) => id !== userId) ?? userId)
          : null;
        const delta = input.senderId !== null && userId !== input.senderId ? 1 : 0;
        values.push(
          userId,
          input.conversationId,
          peerId,
          input.messageId,
          input.at,
          delta,
          input.at,
        );
      }
      stmt<Array<string | number | null>, unknown>(
        `INSERT INTO chat_thread
           (user_id, conversation_id, peer_id, last_message_id, last_message_at, unread, updated_at)
         VALUES ${placeholders}
         ON CONFLICT (user_id, conversation_id) DO UPDATE SET
           last_message_id = excluded.last_message_id,
           last_message_at = excluded.last_message_at,
           last_message_kind = '',
           last_message_preview = '',
           last_message_from = '',
           unread = chat_thread.unread + excluded.unread,
           updated_at = excluded.updated_at`,
      ).run(...values);
    }
  },

  markThreadRead(userId: string, conversationId: string, now: number): void {
    const thread = this.findThread(userId, conversationId);
    const latest = this.latestVisibleMessage(userId, conversationId);
    const clearedAt = thread?.cleared_at ?? null;
    const clearedId = thread?.cleared_id ?? '';
    const visible =
      latest &&
      (clearedAt === null ||
        latest.created_at > clearedAt ||
        (latest.created_at === clearedAt && latest.id > clearedId))
        ? latest
        : null;

    stmt<[number, string, number, string, string]>(
      `UPDATE chat_thread
       SET unread = 0, last_read_at = ?, last_read_id = ?, updated_at = ?
       WHERE user_id = ? AND conversation_id = ?`,
    ).run(visible?.created_at ?? now, visible?.id ?? '', now, userId, conversationId);
  },

  markAllThreadsRead(userId: string, now: number): number {
    const rows = stmt<[string], ChatThreadRow>(
      'SELECT * FROM chat_thread WHERE user_id = ? AND unread > 0',
    ).all(userId);
    for (const row of rows) this.markThreadRead(userId, row.conversation_id, now);
    return rows.length;
  },

  setThreadPinned(userId: string, conversationId: string, pinnedAt: number | null): number {
    return stmt<[number | null, string, string]>(
      'UPDATE chat_thread SET pinned_at = ? WHERE user_id = ? AND conversation_id = ?',
    ).run(pinnedAt, userId, conversationId).changes;
  },

  /** 清空聊天：只设置自己的游标水位，消息本身保留 */
  clearThread(input: {
    userId: string;
    conversationId: string;
    clearedAt: number;
    clearedId: string;
    preview: string;
    now: number;
  }): void {
    stmt<[number, string, number, string, string, string, number, string, string]>(
      `UPDATE chat_thread SET
         cleared_at = ?,
         cleared_id = ?,
         last_read_at = ?,
         last_read_id = ?,
         last_message_id = NULL,
         last_message_kind = 'cleared',
         last_message_preview = ?,
         last_message_from = ?,
         unread = 0,
         updated_at = ?
       WHERE user_id = ? AND conversation_id = ?`,
    ).run(
      input.clearedAt,
      input.clearedId,
      input.clearedAt,
      input.clearedId,
      input.preview,
      input.userId,
      input.now,
      input.userId,
      input.conversationId,
    );
  },

  /** 撤回消息后重算最后一条与未读数（只影响单个用户的视图） */
  recomputeThread(userId: string, conversationId: string, now: number): void {
    const thread = this.findThread(userId, conversationId);
    if (!thread) return;

    const member = this.findMember(conversationId, userId);
    const minRowid = member?.joined_rowid ?? 0;
    const clearedAt = thread.cleared_at ?? null;
    const clearedId = thread.cleared_id ?? '';
    const readAt = thread.last_read_at ?? null;
    const readId = thread.last_read_id ?? '';

    stmt<Record<string, unknown>, unknown>(
      `UPDATE chat_thread SET
         last_message_id = (
           SELECT id FROM chat_message
           WHERE conversation_id = @conversationId AND rowid > @minRowid
             AND (@clearedAt IS NULL OR created_at > @clearedAt OR (created_at = @clearedAt AND id > @clearedId))
           ORDER BY created_at DESC, id DESC LIMIT 1
         ),
         last_message_at = COALESCE((
           SELECT created_at FROM chat_message
           WHERE conversation_id = @conversationId AND rowid > @minRowid
             AND (@clearedAt IS NULL OR created_at > @clearedAt OR (created_at = @clearedAt AND id > @clearedId))
           ORDER BY created_at DESC, id DESC LIMIT 1
         ), 0),
         last_message_kind = '',
         last_message_preview = '',
         last_message_from = '',
         unread = (
           SELECT COUNT(*) FROM chat_message
           WHERE conversation_id = @conversationId AND rowid > @minRowid
             AND type <> 'system'
             AND from_id IS NOT NULL AND from_id <> @userId
             AND (@readAt IS NULL OR created_at > @readAt OR (created_at = @readAt AND id > @readId))
         ),
         updated_at = @now
       WHERE user_id = @userId AND conversation_id = @conversationId`,
    ).run({
      conversationId,
      minRowid,
      clearedAt,
      clearedId,
      readAt,
      readId,
      now,
      userId,
    });
  },

  findThread(userId: string, conversationId: string): ChatThreadRow | null {
    return (
      stmt<[string, string], ChatThreadRow>(
        'SELECT * FROM chat_thread WHERE user_id = ? AND conversation_id = ?',
      ).get(userId, conversationId) ?? null
    );
  },

  findThreadByPeer(userId: string, peerId: string): ChatThreadRow | null {
    return (
      stmt<[string, string], ChatThreadRow>(
        'SELECT * FROM chat_thread WHERE user_id = ? AND peer_id = ?',
      ).get(userId, peerId) ?? null
    );
  },

  deleteThread(userId: string, conversationId: string): number {
    return stmt<[string, string]>(
      'DELETE FROM chat_thread WHERE user_id = ? AND conversation_id = ?',
    ).run(userId, conversationId).changes;
  },

  deleteThreadsForConversation(conversationId: string): number {
    return stmt<[string]>('DELETE FROM chat_thread WHERE conversation_id = ?').run(conversationId)
      .changes;
  },

  totalUnread(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COALESCE(SUM(unread), 0) AS total FROM chat_thread WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  listThreads(
    userId: string,
    query: { limit: number; offset: number; keyword: string },
  ): ChatConversationListRow[] {
    const pattern = `%${escapeLike(query.keyword)}%`;
    return stmt<
      [string, string, string, string, string, string, string, string, number, number],
      ChatConversationListRow
    >(
      `${THREAD_SELECT}${THREAD_FILTER}
       ORDER BY ${THREAD_RANK} ASC, t.last_message_at DESC, t.conversation_id ASC
       LIMIT ? OFFSET ?`,
    ).all(
      userId,
      query.keyword,
      query.keyword,
      pattern,
      pattern,
      pattern,
      pattern,
      pattern,
      query.limit,
      query.offset,
    );
  },

  listThreadsAfter(
    userId: string,
    query: {
      limit: number;
      keyword: string;
      rank: number;
      lastMessageAt: number;
      conversationId: string;
    },
  ): ChatConversationListRow[] {
    const pattern = `%${escapeLike(query.keyword)}%`;
    return stmt<
      [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        number,
        number,
        number,
        number,
        string,
        number,
      ],
      ChatConversationListRow
    >(
      `${THREAD_SELECT}${THREAD_FILTER}
         AND (
           ${THREAD_RANK} > ?
           OR (${THREAD_RANK} = ? AND (t.last_message_at < ? OR (t.last_message_at = ? AND t.conversation_id > ?)))
         )
       ORDER BY ${THREAD_RANK} ASC, t.last_message_at DESC, t.conversation_id ASC
       LIMIT ?`,
    ).all(
      userId,
      query.keyword,
      query.keyword,
      pattern,
      pattern,
      pattern,
      pattern,
      pattern,
      query.rank,
      query.rank,
      query.lastMessageAt,
      query.lastMessageAt,
      query.conversationId,
      query.limit,
    );
  },

  countThreads(userId: string, keyword: string): number {
    const pattern = `%${escapeLike(keyword)}%`;
    const row = stmt<
      [string, string, string, string, string, string, string, string],
      { count: number }
    >(
      `SELECT COUNT(*) AS count
       FROM chat_thread t
       JOIN chat_conversation c ON c.id = t.conversation_id
       JOIN chat_member cm ON cm.conversation_id = t.conversation_id AND cm.user_id = t.user_id
       LEFT JOIN user p ON p.id = t.peer_id
       LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id
       ${THREAD_FILTER}`,
    ).get(userId, keyword, keyword, pattern, pattern, pattern, pattern, pattern);
    return row?.count ?? 0;
  },

  findThreadRow(userId: string, conversationId: string): ChatConversationListRow | null {
    return (
      stmt<[string, string], ChatConversationListRow>(
        `${THREAD_SELECT} WHERE t.user_id = ? AND t.conversation_id = ?`,
      ).get(userId, conversationId) ?? null
    );
  },

  findThreadRowByPeer(userId: string, peerId: string): ChatConversationListRow | null {
    return (
      stmt<[string, string], ChatConversationListRow>(
        `${THREAD_SELECT} WHERE t.user_id = ? AND t.peer_id = ?`,
      ).get(userId, peerId) ?? null
    );
  },

  /* ---------------------------- 草稿 ---------------------------- */

  getDraft(userId: string, conversationId: string): ChatDraftRow | null {
    return (
      stmt<[string, string], ChatDraftRow>(
        'SELECT * FROM chat_draft WHERE user_id = ? AND conversation_id = ?',
      ).get(userId, conversationId) ?? null
    );
  },

  saveDraft(userId: string, conversationId: string, content: string, now: number): void {
    stmt<[string, string, string, number]>(
      `INSERT INTO chat_draft (user_id, conversation_id, content, updated_at)
       VALUES (?, ?, ?, ?)
       ON CONFLICT (user_id, conversation_id)
       DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
    ).run(userId, conversationId, content, now);
  },

  deleteDraft(userId: string, conversationId: string): number {
    return stmt<[string, string]>(
      'DELETE FROM chat_draft WHERE user_id = ? AND conversation_id = ?',
    ).run(userId, conversationId).changes;
  },

  deleteDraftsForConversation(conversationId: string): number {
    return stmt<[string]>('DELETE FROM chat_draft WHERE conversation_id = ?').run(conversationId)
      .changes;
  },

  draftsFor(userId: string, conversationIds: string[]): ChatDraftRow[] {
    if (conversationIds.length === 0) return [];
    const rows: ChatDraftRow[] = [];
    for (const chunk of chunkInternal(conversationIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], ChatDraftRow>(
          `SELECT * FROM chat_draft WHERE user_id = ? AND conversation_id IN (${placeholders})`,
        ).all(userId, ...chunk),
      );
    }
    return rows;
  },
};
