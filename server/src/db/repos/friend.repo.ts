import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';
import type { UserRow } from '../../modules/user/types.js';

export type FriendRequestStatus = 'pending' | 'accepted' | 'rejected' | 'cancelled';

/** 好友列表：用户资料 + 当前用户给 ta 设置的备注 / 勿扰 */
export interface FriendRow extends UserRow {
  remark: string;
  muted: number;
}

export interface FriendRequestRow {
  id: string;
  from_id: string;
  to_id: string;
  status: FriendRequestStatus;
  created_at: number;
  updated_at: number;
}

export const friendRepo = {
  findRequestById(id: string): FriendRequestRow | null {
    return (
      stmt<[string], FriendRequestRow>('SELECT * FROM friend_request WHERE id = ?').get(id) ?? null
    );
  },

  /** 两个人之间任意方向的待处理申请（正常情况下最多一条），只认 created_at 晚于 createdAfter 的未过期申请 */
  findPendingBetween(
    userId: string,
    peerId: string,
    createdAfter: number,
  ): FriendRequestRow | null {
    return (
      stmt<[number, string, string, string, string], FriendRequestRow>(
        `SELECT * FROM friend_request
         WHERE status = 'pending'
           AND created_at > ?
           AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))
         ORDER BY created_at DESC
         LIMIT 1`,
      ).get(createdAfter, userId, peerId, peerId, userId) ?? null
    );
  },

  /** 批量判断搜索结果里哪些已经是好友 */
  friendIdsAmong(userId: string, ids: string[]): string[] {
    if (ids.length === 0) return [];
    const result: string[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      result.push(
        ...stmt<unknown[], { friend_id: string }>(
          `SELECT friend_id FROM friendship WHERE user_id = ? AND friend_id IN (${placeholders})`,
        )
          .all(userId, ...chunk)
          .map((row) => row.friend_id),
      );
    }
    return result;
  },

  /** 批量取搜索结果里与当前用户相关的待处理申请（按时间倒序），只认未过期的申请 */
  pendingAmong(userId: string, ids: string[], createdAfter: number): FriendRequestRow[] {
    if (ids.length === 0) return [];
    const rows: FriendRequestRow[] = [];
    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      rows.push(
        ...stmt<unknown[], FriendRequestRow>(
          `SELECT * FROM friend_request
           WHERE status = 'pending'
             AND created_at > ?
             AND ((from_id = ? AND to_id IN (${placeholders}))
               OR (to_id = ? AND from_id IN (${placeholders})))`,
        ).all(createdAfter, userId, ...chunk, userId, ...chunk),
      );
    }
    return rows.sort(
      (a, b) => b.created_at - a.created_at || (a.id < b.id ? 1 : a.id > b.id ? -1 : 0),
    );
  },

  listIncoming(toId: string, createdAfter: number): FriendRequestRow[] {
    return stmt<[string, number], FriendRequestRow>(
      `SELECT * FROM friend_request
       WHERE to_id = ? AND status = 'pending' AND created_at > ?
       ORDER BY created_at DESC`,
    ).all(toId, createdAfter);
  },

  listOutgoing(fromId: string, createdAfter: number): FriendRequestRow[] {
    return stmt<[string, number], FriendRequestRow>(
      `SELECT * FROM friend_request
       WHERE from_id = ? AND status = 'pending' AND created_at > ?
       ORDER BY created_at DESC`,
    ).all(fromId, createdAfter);
  },

  createRequest(input: {
    id: string;
    fromId: string;
    toId: string;
    now: number;
  }): FriendRequestRow {
    const row = stmt<Record<string, unknown>, FriendRequestRow>(
      `INSERT INTO friend_request (id, from_id, to_id, status, created_at, updated_at)
       VALUES (@id, @fromId, @toId, 'pending', @now, @now)
       RETURNING *`,
    ).get(input);

    if (!row) throw new Error('创建好友申请失败');
    return row;
  },

  updateRequestStatus(id: string, status: FriendRequestStatus, now: number): void {
    stmt<[string, number, string]>(
      'UPDATE friend_request SET status = ?, updated_at = ? WHERE id = ?',
    ).run(status, now, id);
  },

  /** 同意后把其它尚未处理的重复申请一并关闭 */
  closePendingBetween(userId: string, peerId: string, now: number): void {
    stmt<[number, string, string, string, string]>(
      `UPDATE friend_request SET status = 'cancelled', updated_at = ?
       WHERE status = 'pending'
         AND ((from_id = ? AND to_id = ?) OR (from_id = ? AND to_id = ?))`,
    ).run(now, userId, peerId, peerId, userId);
  },

  /** 把 created_at 不晚于 cutoff 的待处理申请静默置为已取消，返回处理条数 */
  expirePendingBefore(cutoff: number, now: number): number {
    return stmt<[number, number]>(
      `UPDATE friend_request SET status = 'cancelled', updated_at = ?
       WHERE status = 'pending' AND created_at <= ?`,
    ).run(now, cutoff).changes;
  },

  /** 删除 updated_at 不晚于 cutoff 的已处理申请记录，返回删除条数 */
  deleteFinishedBefore(cutoff: number): number {
    return stmt<[number]>(
      `DELETE FROM friend_request
       WHERE status <> 'pending' AND updated_at <= ?`,
    ).run(cutoff).changes;
  },

  /** 一次取回某用户的全部好友关系，供群成员/在线状态等列表避免逐人查询 */
  listFriendships(userId: string): Map<string, { remark: string; muted: boolean }> {
    const rows = stmt<[string], { friend_id: string; remark: string; muted: number }>(
      'SELECT friend_id, remark, muted FROM friendship WHERE user_id = ?',
    ).all(userId);
    return new Map(
      rows.map((row) => [row.friend_id, { remark: row.remark, muted: row.muted === 1 }]),
    );
  },

  /** 以目标用户为好友的一侧关系：接收方设置的备注和勿扰标记 */
  listIncomingFriendships(targetId: string): Map<string, { remark: string; muted: boolean }> {
    const rows = stmt<[string], { user_id: string; remark: string; muted: number }>(
      'SELECT user_id, remark, muted FROM friendship WHERE friend_id = ?',
    ).all(targetId);
    return new Map(
      rows.map((row) => [row.user_id, { remark: row.remark, muted: row.muted === 1 }]),
    );
  },

  isFriend(userId: string, peerId: string): boolean {
    return Boolean(
      stmt<[string, string], { ok: number }>(
        'SELECT 1 AS ok FROM friendship WHERE user_id = ? AND friend_id = ?',
      ).get(userId, peerId),
    );
  },

  getRemark(userId: string, friendId: string): string {
    return (
      stmt<[string, string], { remark: string }>(
        'SELECT remark FROM friendship WHERE user_id = ? AND friend_id = ?',
      ).get(userId, friendId)?.remark ?? ''
    );
  },

  isMuted(userId: string, friendId: string): boolean {
    return Boolean(
      stmt<[string, string], { muted: number }>(
        'SELECT muted FROM friendship WHERE user_id = ? AND friend_id = ?',
      ).get(userId, friendId)?.muted,
    );
  },

  setMuted(userId: string, friendId: string, muted: boolean): number {
    return stmt<[number, string, string]>(
      'UPDATE friendship SET muted = ? WHERE user_id = ? AND friend_id = ?',
    ).run(muted ? 1 : 0, userId, friendId).changes;
  },

  listFriends(userId: string): FriendRow[] {
    return stmt<[string], FriendRow>(
      `SELECT u.*, f.remark AS remark, f.muted AS muted FROM friendship f
       JOIN user u ON u.id = f.friend_id
       WHERE f.user_id = ? AND u.status = 'active'
       ORDER BY u.username COLLATE NOCASE`,
    ).all(userId);
  },

  listFriendIds(userId: string): string[] {
    return stmt<[string], { friend_id: string }>(
      'SELECT friend_id FROM friendship WHERE user_id = ?',
    )
      .all(userId)
      .map((row) => row.friend_id);
  },

  countFriends(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM friendship WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  updateRemark(userId: string, friendId: string, remark: string): number {
    return stmt<[string, string, string]>(
      'UPDATE friendship SET remark = ? WHERE user_id = ? AND friend_id = ?',
    ).run(remark, userId, friendId).changes;
  },

  addFriend(userId: string, friendId: string, now: number): void {
    stmt<[string, string, number]>(
      `INSERT INTO friendship (user_id, friend_id, created_at)
       VALUES (?, ?, ?)
       ON CONFLICT (user_id, friend_id) DO NOTHING`,
    ).run(userId, friendId, now);
  },

  removeFriend(userId: string, friendId: string): number {
    return stmt<[string, string]>('DELETE FROM friendship WHERE user_id = ? AND friend_id = ?').run(
      userId,
      friendId,
    ).changes;
  },
};
