import { stmt } from '../client.js';

export type ChatMessageType = 'text' | 'image' | 'file' | 'voice';

export interface ChatMessageRow {
  id: string;
  from_id: string;
  to_id: string;
  type: ChatMessageType;
  content: string;
  meta: string;
  duration: number;
  created_at: number;
  read_at: number | null;
}

export interface ChatDraftRow {
  user_id: string;
  peer_id: string;
  content: string;
  updated_at: number;
}

export interface ChatThreadRow {
  user_id: string;
  peer_id: string;
  last_message_id: string | null;
  last_message_at: number;
  unread: number;
  last_message_kind: string;
  last_message_preview: string;
  last_message_from: string;
  updated_at: number;
}

/** 联系人分页查询：thread + 用户资料 + 好友备注 + 最后一条消息 */
export interface ChatContactRow {
  peer_id: string;
  last_message_at: number;
  unread: number;
  last_message_kind: string;
  last_message_preview: string;
  last_message_from: string;
  username: string;
  display_name: string;
  avatar: string;
  stealth: number;
  user_updated_at: number;
  remark: string;
  muted: number;
  m_id: string | null;
  m_from_id: string | null;
  m_to_id: string | null;
  m_type: ChatMessageType | null;
  m_content: string | null;
  m_meta: string | null;
  m_duration: number | null;
  m_created_at: number | null;
}

export interface ChatMessageQuery {
  /** 游标：只取这个时间之前的消息 */
  before?: number | null;
  /** 游标：只取这个时间之后的消息（按时间正序返回） */
  after?: number | null;
  limit: number;
  /** 关键词，只匹配文本消息 */
  q?: string;
  /** 起始时间（含） */
  from?: number | null;
  /** 结束时间（含） */
  to?: number | null;
}

/** LIKE 里把用户输入当成普通字符，避免 % _ 变成通配符 */
function escapeLike(value: string): string {
  return value.replace(/[\\%_]/g, (char) => `\\${char}`);
}

const CONTACT_SELECT = `
  SELECT t.peer_id, t.last_message_at, t.unread,
         t.last_message_kind, t.last_message_preview, t.last_message_from,
         u.username, u.display_name, u.avatar, u.stealth, u.updated_at AS user_updated_at,
         COALESCE(f.remark, '') AS remark, COALESCE(f.muted, 0) AS muted,
         m.id AS m_id, m.from_id AS m_from_id, m.to_id AS m_to_id, m.type AS m_type,
         m.content AS m_content, m.meta AS m_meta, m.duration AS m_duration,
         m.created_at AS m_created_at
  FROM chat_thread t
  JOIN user u ON u.id = t.peer_id
  LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id
  LEFT JOIN chat_message m ON m.id = t.last_message_id
`;

const CONTACT_FILTER = `
  WHERE t.user_id = ?
    AND t.peer_id <> t.user_id
    AND u.status = 'active'
    AND f.user_id IS NOT NULL
    AND (
      ? = ''
      OR u.username LIKE ? ESCAPE '\\'
      OR u.display_name LIKE ? ESCAPE '\\'
      OR COALESCE(f.remark, '') LIKE ? ESCAPE '\\'
    )
`;

export const chatRepo = {
  findById(id: string): ChatMessageRow | null {
    return (
      stmt<[string], ChatMessageRow>('SELECT * FROM chat_message WHERE id = ?').get(id) ?? null
    );
  },

  insert(input: {
    id: string;
    fromId: string;
    toId: string;
    type: ChatMessageType;
    content: string;
    meta: string;
    duration: number;
    now: number;
  }): ChatMessageRow {
    const row = stmt<Record<string, unknown>, ChatMessageRow>(
      `INSERT INTO chat_message (id, from_id, to_id, type, content, meta, duration, created_at)
       VALUES (@id, @fromId, @toId, @type, @content, @meta, @duration, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      fromId: input.fromId,
      toId: input.toId,
      type: input.type,
      content: input.content,
      meta: input.meta,
      duration: input.duration,
      now: input.now,
    });

    if (!row) throw new Error('发送消息失败');
    return row;
  },

  lastBetween(userId: string, peerId: string): ChatMessageRow | null {
    return (
      stmt<[string, string, string, string], ChatMessageRow>(
        `SELECT * FROM chat_message
         WHERE (from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?)
         ORDER BY created_at DESC, id DESC
         LIMIT 1`,
      ).get(userId, peerId, peerId, userId) ?? null
    );
  },

  listBetween(userId: string, peerId: string, query: ChatMessageQuery): ChatMessageRow[] {
    const keyword = query.q?.trim() ?? '';
    const pattern = `%${escapeLike(keyword)}%`;

    return stmt<
      [
        string,
        string,
        string,
        string,
        number | null,
        number | null,
        number | null,
        number | null,
        number | null,
        number | null,
        string,
        string,
        number,
      ],
      ChatMessageRow
    >(
      `SELECT * FROM chat_message
       WHERE ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))
         AND (? IS NULL OR created_at < ?)
         AND (? IS NULL OR created_at >= ?)
         AND (? IS NULL OR created_at <= ?)
         AND (? = '' OR (type = 'text' AND content LIKE ? ESCAPE '\\'))
       ORDER BY created_at DESC, id DESC
       LIMIT ?`,
    ).all(
      userId,
      peerId,
      peerId,
      userId,
      query.before ?? null,
      query.before ?? null,
      query.from ?? null,
      query.from ?? null,
      query.to ?? null,
      query.to ?? null,
      keyword,
      pattern,
      query.limit,
    );
  },

  /** 向下翻页：取 after 之后最早的一批，按时间正序返回 */
  listBetweenAfter(userId: string, peerId: string, after: number, limit: number): ChatMessageRow[] {
    return stmt<[string, string, string, string, number, number], ChatMessageRow>(
      `SELECT * FROM chat_message
       WHERE ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))
         AND created_at > ?
       ORDER BY created_at ASC, id ASC
       LIMIT ?`,
    ).all(userId, peerId, peerId, userId, after, limit);
  },

  /** 撤回/删除单条消息（调用方负责校验归属与事务） */
  deleteById(id: string): number {
    return stmt<[string]>('DELETE FROM chat_message WHERE id = ?').run(id).changes;
  },

  unreadCount(toId: string, fromId: string): number {
    return (
      stmt<[string, string], { total: number }>(
        `SELECT COUNT(*) AS total FROM chat_message
         WHERE to_id = ? AND from_id = ? AND read_at IS NULL`,
      ).get(toId, fromId)?.total ?? 0
    );
  },

  totalUnread(toId: string): number {
    return (
      stmt<[string], { total: number }>(
        `SELECT COUNT(*) AS total FROM chat_message
         WHERE to_id = ? AND read_at IS NULL AND from_id <> to_id`,
      ).get(toId)?.total ?? 0
    );
  },

  markRead(toId: string, fromId: string, now: number): number {
    return stmt<[number, string, string]>(
      `UPDATE chat_message SET read_at = ?
       WHERE to_id = ? AND from_id = ? AND read_at IS NULL`,
    ).run(now, toId, fromId).changes;
  },

  markAllRead(toId: string, now: number): number {
    return stmt<[number, string]>(
      'UPDATE chat_message SET read_at = ? WHERE to_id = ? AND read_at IS NULL',
    ).run(now, toId).changes;
  },

  /** 删除好友时清空双方全部聊天记录 */
  deleteBetween(userId: string, peerId: string): number {
    return stmt<[string, string, string, string]>(
      `DELETE FROM chat_message
       WHERE (from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?)`,
    ).run(userId, peerId, peerId, userId).changes;
  },

  /** 删除好友前收集双方用过的附件 key，用于清理不再被任何消息引用的文件库 blob */
  fileContentsBetween(userId: string, peerId: string): string[] {
    return stmt<[string, string, string, string], { content: string }>(
      `SELECT DISTINCT content FROM chat_message
       WHERE type <> 'text'
         AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))`,
    )
      .all(userId, peerId, peerId, userId)
      .map((row) => row.content);
  },

  /** 还有没有其它聊天消息引用这个附件 */
  countByContent(content: string): number {
    return (
      stmt<[string], { total: number }>(
        "SELECT COUNT(*) AS total FROM chat_message WHERE type <> 'text' AND content = ?",
      ).get(content)?.total ?? 0
    );
  },

  /** 当前用户是否是这条附件的收发方之一 */
  userCanAccessContent(userId: string, content: string): boolean {
    return Boolean(
      stmt<[string, string, string], { ok: number }>(
        `SELECT 1 AS ok FROM chat_message
         WHERE content = ? AND type <> 'text' AND (from_id = ? OR to_id = ?)
         LIMIT 1`,
      ).get(content, userId, userId),
    );
  },

  getDraft(userId: string, peerId: string): ChatDraftRow | null {
    return (
      stmt<[string, string], ChatDraftRow>(
        'SELECT * FROM chat_draft WHERE user_id = ? AND peer_id = ?',
      ).get(userId, peerId) ?? null
    );
  },

  saveDraft(userId: string, peerId: string, content: string, now: number): void {
    stmt<[string, string, string, number]>(
      `INSERT INTO chat_draft (user_id, peer_id, content, updated_at)
       VALUES (?, ?, ?, ?)
       ON CONFLICT (user_id, peer_id)
       DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
    ).run(userId, peerId, content, now);
  },

  deleteDraft(userId: string, peerId: string): number {
    return stmt<[string, string]>('DELETE FROM chat_draft WHERE user_id = ? AND peer_id = ?').run(
      userId,
      peerId,
    ).changes;
  },

  deleteDraftBetween(userId: string, peerId: string): number {
    return stmt<[string, string, string, string]>(
      `DELETE FROM chat_draft
       WHERE (user_id = ? AND peer_id = ?) OR (user_id = ? AND peer_id = ?)`,
    ).run(userId, peerId, peerId, userId).changes;
  },

  /* ---------------------------- 会话摘要 ---------------------------- */

  /** 好友刚建立或文件传输助手首次使用时，补一条空会话 */
  ensureThread(userId: string, peerId: string, now: number): void {
    stmt<[string, string, number]>(
      `INSERT OR IGNORE INTO chat_thread
         (user_id, peer_id, last_message_id, last_message_at, unread, updated_at)
       VALUES (?, ?, NULL, 0, 0, ?)`,
    ).run(userId, peerId, now);
  },

  /** 新消息写入后更新发送方 / 接收方各自的会话摘要 */
  touchThread(input: {
    userId: string;
    peerId: string;
    messageId: string;
    at: number;
    unreadDelta: number;
  }): void {
    const delta = Math.max(0, input.unreadDelta);
    stmt<[string, string, string, number, number, number, number]>(
      `INSERT INTO chat_thread
         (user_id, peer_id, last_message_id, last_message_at, unread, updated_at)
       VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT (user_id, peer_id) DO UPDATE SET
         last_message_id = excluded.last_message_id,
         last_message_at = excluded.last_message_at,
         last_message_kind = '',
         last_message_preview = '',
         last_message_from = '',
         unread = chat_thread.unread + ?,
         updated_at = excluded.updated_at`,
    ).run(input.userId, input.peerId, input.messageId, input.at, delta, input.at, delta);
  },

  markThreadRead(userId: string, peerId: string, now: number): void {
    stmt<[number, string, string]>(
      'UPDATE chat_thread SET unread = 0, updated_at = ? WHERE user_id = ? AND peer_id = ?',
    ).run(now, userId, peerId);
  },

  markAllThreadsRead(userId: string, now: number): number {
    return stmt<[number, string]>(
      'UPDATE chat_thread SET unread = 0, updated_at = ? WHERE user_id = ? AND unread > 0',
    ).run(now, userId).changes;
  },

  /** 清空会话：保留好友关系，但会话回到“未聊过”的状态 */
  resetThread(userId: string, peerId: string, now: number): void {
    stmt<[number, string, string]>(
      `UPDATE chat_thread
       SET last_message_id = NULL, last_message_at = 0, unread = 0, updated_at = ?
       WHERE user_id = ? AND peer_id = ?`,
    ).run(now, userId, peerId);
  },

  findThread(userId: string, peerId: string): ChatThreadRow | null {
    return (
      stmt<[string, string], ChatThreadRow>(
        'SELECT * FROM chat_thread WHERE user_id = ? AND peer_id = ?',
      ).get(userId, peerId) ?? null
    );
  },

  /**
   * 清空会话：保留原来的 last_message_at，好友不会因为清空被排到最后。
   * 列表里显示“聊天记录已清空”。
   */
  markThreadCleared(
    userId: string,
    peerId: string,
    fromId: string,
    preview: string,
    now: number,
  ): void {
    stmt<[string, string, number, string, string]>(
      `UPDATE chat_thread SET
         last_message_id = NULL,
         last_message_kind = 'cleared',
         last_message_preview = ?,
         last_message_from = ?,
         unread = 0,
         updated_at = ?
       WHERE user_id = ? AND peer_id = ?`,
    ).run(preview, fromId, now, userId, peerId);
  },

  /** 撤回最后一条消息：保留原时间位置，列表里显示“消息已撤回” */
  markThreadRecalled(
    userId: string,
    peerId: string,
    fromId: string,
    preview: string,
    now: number,
  ): void {
    stmt<[string, string, string, string, number, string, string]>(
      `UPDATE chat_thread SET
         last_message_id = NULL,
         last_message_kind = 'recalled',
         last_message_preview = ?,
         last_message_from = ?,
         unread = (
           SELECT COUNT(*) FROM chat_message
           WHERE to_id = ? AND from_id = ? AND read_at IS NULL
         ),
         updated_at = ?
       WHERE user_id = ? AND peer_id = ?`,
    ).run(preview, fromId, userId, peerId, now, userId, peerId);
  },

  removeThreadsBetween(userId: string, peerId: string): number {
    return stmt<[string, string, string, string]>(
      `DELETE FROM chat_thread
       WHERE (user_id = ? AND peer_id = ?) OR (user_id = ? AND peer_id = ?)`,
    ).run(userId, peerId, peerId, userId).changes;
  },

  /** 撤回消息后重算最后一条与未读数 */
  recomputeThread(userId: string, peerId: string, now: number): void {
    stmt<
      [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        number,
        string,
        string,
      ]
    >(
      `UPDATE chat_thread SET
         last_message_id = (
           SELECT id FROM chat_message
           WHERE (from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?)
           ORDER BY created_at DESC, id DESC LIMIT 1
         ),
         last_message_at = COALESCE((
           SELECT created_at FROM chat_message
           WHERE (from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?)
           ORDER BY created_at DESC, id DESC LIMIT 1
         ), 0),
         last_message_kind = '',
         last_message_preview = '',
         last_message_from = '',
         unread = (
           SELECT COUNT(*) FROM chat_message
           WHERE to_id = ? AND from_id = ? AND read_at IS NULL
         ),
         updated_at = ?
       WHERE user_id = ? AND peer_id = ?`,
    ).run(
      userId,
      peerId,
      peerId,
      userId,
      userId,
      peerId,
      peerId,
      userId,
      userId,
      peerId,
      now,
      userId,
      peerId,
    );
  },

  /** 最近聊天优先，其余按账号创建顺序（peer_id 是 ULID，天然递增） */
  listContacts(
    userId: string,
    query: { limit: number; offset: number; keyword: string },
  ): ChatContactRow[] {
    const pattern = `%${escapeLike(query.keyword)}%`;
    return stmt<[string, string, string, string, string, number, number], ChatContactRow>(
      `${CONTACT_SELECT}${CONTACT_FILTER}
       ORDER BY t.last_message_at DESC, t.peer_id ASC
       LIMIT ? OFFSET ?`,
    ).all(userId, query.keyword, pattern, pattern, pattern, query.limit, query.offset);
  },

  listContactsAfter(
    userId: string,
    query: { limit: number; keyword: string; lastMessageAt: number; peerId: string },
  ): ChatContactRow[] {
    const pattern = `%${escapeLike(query.keyword)}%`;
    return stmt<
      [string, string, string, string, string, number, number, string, number],
      ChatContactRow
    >(
      `${CONTACT_SELECT}${CONTACT_FILTER}
         AND (t.last_message_at < ? OR (t.last_message_at = ? AND t.peer_id > ?))
       ORDER BY t.last_message_at DESC, t.peer_id ASC
       LIMIT ?`,
    ).all(
      userId,
      query.keyword,
      pattern,
      pattern,
      pattern,
      query.lastMessageAt,
      query.lastMessageAt,
      query.peerId,
      query.limit,
    );
  },

  countContacts(userId: string, keyword: string): number {
    const pattern = `%${escapeLike(keyword)}%`;
    const row = stmt<[string, string, string, string, string], { count: number }>(
      `SELECT COUNT(*) AS count
       FROM chat_thread t
       JOIN user u ON u.id = t.peer_id
       LEFT JOIN friendship f ON f.user_id = t.user_id AND f.friend_id = t.peer_id
       ${CONTACT_FILTER}`,
    ).get(userId, keyword, pattern, pattern, pattern);
    return row?.count ?? 0;
  },

  findContact(userId: string, peerId: string): ChatContactRow | null {
    return (
      stmt<[string, string], ChatContactRow>(
        `${CONTACT_SELECT} WHERE t.user_id = ? AND t.peer_id = ?`,
      ).get(userId, peerId) ?? null
    );
  },

  draftsFor(userId: string, peerIds: string[]): ChatDraftRow[] {
    if (peerIds.length === 0) return [];
    const placeholders = peerIds.map(() => '?').join(', ');
    return stmt<unknown[], ChatDraftRow>(
      `SELECT * FROM chat_draft WHERE user_id = ? AND peer_id IN (${placeholders})`,
    ).all(userId, ...peerIds);
  },
};
