import { nowMs } from '../../utils/time.js';
import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export interface SessionRow {
  id: string;
  user_id: string;
  token_hash: string;
  created_at: number;
  last_seen_at: number;
  expires_at: number;
  user_agent: string;
  ip: string;
}

export interface CreateSessionInput {
  id: string;
  userId: string;
  tokenHash: string;
  expiresAt: number;
  userAgent: string;
  ip: string;
}

export const sessionRepo = {
  insert(input: CreateSessionInput): void {
    const now = nowMs();
    stmt<Record<string, unknown>>(
      `INSERT INTO session (id, user_id, token_hash, created_at, last_seen_at, expires_at, user_agent, ip)
       VALUES (@id, @userId, @tokenHash, @now, @now, @expiresAt, @userAgent, @ip)`,
    ).run({
      id: input.id,
      userId: input.userId,
      tokenHash: input.tokenHash,
      now,
      expiresAt: input.expiresAt,
      userAgent: input.userAgent,
      ip: input.ip,
    });
  },

  findByTokenHash(tokenHash: string): SessionRow | null {
    return (
      stmt<[string], SessionRow>('SELECT * FROM session WHERE token_hash = ?').get(tokenHash) ??
      null
    );
  },

  findById(id: string): SessionRow | null {
    return stmt<[string], SessionRow>('SELECT * FROM session WHERE id = ?').get(id) ?? null;
  },

  listByUser(userId: string, now = nowMs()): SessionRow[] {
    return stmt<[string, number], SessionRow>(
      `SELECT * FROM session
       WHERE user_id = ? AND expires_at > ?
       ORDER BY last_seen_at DESC`,
    ).all(userId, now);
  },

  findOwned(userId: string, id: string): SessionRow | null {
    return (
      stmt<[string, string], SessionRow>('SELECT * FROM session WHERE user_id = ? AND id = ?').get(
        userId,
        id,
      ) ?? null
    );
  },

  deleteOwned(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM session WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  /** 滑动续期：只更新 last_seen_at 和 expires_at，由调用方控制写入频率 */
  touch(id: string, lastSeenAt: number, expiresAt: number): void {
    stmt<[number, number, string]>(
      'UPDATE session SET last_seen_at = ?, expires_at = ? WHERE id = ?',
    ).run(lastSeenAt, expiresAt, id);
  },

  deleteByTokenHash(tokenHash: string): number {
    return stmt<[string]>('DELETE FROM session WHERE token_hash = ?').run(tokenHash).changes;
  },

  deleteByUser(userId: string): number {
    return stmt<[string]>('DELETE FROM session WHERE user_id = ?').run(userId).changes;
  },

  /** 修改密码后保留当前设备，其它设备强制重新登录 */
  deleteByUserExcept(userId: string, keepId: string): number {
    return stmt<[string, string]>('DELETE FROM session WHERE user_id = ? AND id != ?').run(
      userId,
      keepId,
    ).changes;
  },

  /** 定时清理过期会话，返回删除条数 */
  purgeExpired(before = nowMs()): number {
    return stmt<[number]>('DELETE FROM session WHERE expires_at <= ?').run(before).changes;
  },

  /** 清理超过绝对生命周期的会话 */
  purgeOlderThan(before: number): number {
    return stmt<[number]>('DELETE FROM session WHERE created_at <= ?').run(before).changes;
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM session WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  countActiveByUser(userId: string, now = nowMs()): number {
    return (
      stmt<[string, number], { total: number }>(
        'SELECT COUNT(*) AS total FROM session WHERE user_id = ? AND expires_at > ?',
      ).get(userId, now)?.total ?? 0
    );
  },

  /** 单用户最多保留 keep 个有效会话，优先删除最久未使用的；返回被删除的会话 id */
  trim(userId: string, keep: number, now = nowMs()): string[] {
    const excess = sessionRepo.countActiveByUser(userId, now) - keep;
    if (excess <= 0) return [];

    const rows = stmt<[string, number, number], { id: string }>(
      `SELECT id FROM session
       WHERE user_id = ? AND expires_at > ?
       ORDER BY last_seen_at ASC, created_at ASC
       LIMIT ?`,
    ).all(userId, now, excess);
    const ids = rows.map((row) => row.id);
    if (ids.length === 0) return [];

    for (const chunk of chunkInternal(ids)) {
      const placeholders = chunk.map(() => '?').join(', ');
      stmt<string[], unknown>(`DELETE FROM session WHERE id IN (${placeholders})`).run(...chunk);
    }
    return ids;
  },
};
