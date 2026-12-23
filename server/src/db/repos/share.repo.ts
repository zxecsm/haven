import { stmt } from '../client.js';
import { chunkInternal } from '../../utils/batch.js';

export type ShareKind = 'file' | 'dir' | 'note' | 'bookmark_group' | 'playlist' | 'notebook';

export interface ShareRow {
  id: string;
  user_id: string;
  kind: ShareKind;
  target_id: string;
  token: string;
  title: string;
  password_hash: string;
  allow_private_tracks: number;
  expires_at: number | null;
  created_at: number;
  revoked_at: number | null;
  last_access_at: number | null;
  views: number;
  downloads: number;
}

export interface ShareListCursor {
  createdAt: number;
  id: string;
}

export const shareRepo = {
  listByUser(
    userId: string,
    kinds: ShareKind[] | undefined,
    limit: number,
    offset: number,
  ): ShareRow[] {
    if (kinds && kinds.length > 0) {
      const placeholders = kinds.map(() => '?').join(', ');
      return stmt<unknown[], ShareRow>(
        `SELECT * FROM share
         WHERE user_id = ? AND revoked_at IS NULL AND kind IN (${placeholders})
         ORDER BY created_at DESC, id DESC
         LIMIT ? OFFSET ?`,
      ).all(userId, ...kinds, limit, offset);
    }
    return stmt<[string, number, number], ShareRow>(
      `SELECT * FROM share
       WHERE user_id = ? AND revoked_at IS NULL
       ORDER BY created_at DESC, id DESC
       LIMIT ? OFFSET ?`,
    ).all(userId, limit, offset);
  },

  listAfter(
    userId: string,
    kinds: ShareKind[] | undefined,
    cursor: ShareListCursor,
    limit: number,
  ): ShareRow[] {
    if (kinds && kinds.length > 0) {
      const placeholders = kinds.map(() => '?').join(', ');
      return stmt<unknown[], ShareRow>(
        `SELECT * FROM share
         WHERE user_id = ? AND revoked_at IS NULL AND kind IN (${placeholders})
           AND (created_at < ? OR (created_at = ? AND id < ?))
         ORDER BY created_at DESC, id DESC
         LIMIT ?`,
      ).all(userId, ...kinds, cursor.createdAt, cursor.createdAt, cursor.id, limit);
    }
    return stmt<unknown[], ShareRow>(
      `SELECT * FROM share
       WHERE user_id = ? AND revoked_at IS NULL
         AND (created_at < ? OR (created_at = ? AND id < ?))
       ORDER BY created_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, cursor.createdAt, cursor.createdAt, cursor.id, limit);
  },

  countByUser(userId: string, kinds?: ShareKind[]): number {
    if (kinds && kinds.length > 0) {
      const placeholders = kinds.map(() => '?').join(', ');
      return (
        stmt<unknown[], { total: number }>(
          `SELECT COUNT(*) AS total FROM share WHERE user_id = ? AND revoked_at IS NULL AND kind IN (${placeholders})`,
        ).get(userId, ...kinds)?.total ?? 0
      );
    }
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM share WHERE user_id = ? AND revoked_at IS NULL',
      ).get(userId)?.total ?? 0
    );
  },

  countCreatedSince(userId: string, since: number): number {
    return (
      stmt<[string, number], { total: number }>(
        'SELECT COUNT(*) AS total FROM share WHERE user_id = ? AND created_at >= ?',
      ).get(userId, since)?.total ?? 0
    );
  },

  findOwned(userId: string, id: string): ShareRow | null {
    return (
      stmt<[string, string], ShareRow>(
        'SELECT * FROM share WHERE user_id = ? AND id = ? AND revoked_at IS NULL',
      ).get(userId, id) ?? null
    );
  },

  /** 当前有效的文件/目录分享目标：路径变更时用于批量撤销 */
  listActiveFileTargets(userId: string): Array<Pick<ShareRow, 'id' | 'kind' | 'target_id'>> {
    return stmt<[string], Pick<ShareRow, 'id' | 'kind' | 'target_id'>>(
      `SELECT id, kind, target_id FROM share
       WHERE user_id = ? AND revoked_at IS NULL AND kind IN ('file', 'dir')`,
    ).all(userId);
  },

  findByToken(token: string): ShareRow | null {
    return (
      stmt<[string], ShareRow>('SELECT * FROM share WHERE token = ? AND revoked_at IS NULL').get(
        token,
      ) ?? null
    );
  },

  findByTarget(userId: string, kind: ShareKind, targetId: string): ShareRow | null {
    return (
      stmt<[string, string, string], ShareRow>(
        'SELECT * FROM share WHERE user_id = ? AND kind = ? AND target_id = ? AND revoked_at IS NULL ORDER BY created_at DESC LIMIT 1',
      ).get(userId, kind, targetId) ?? null
    );
  },

  insert(input: {
    id: string;
    userId: string;
    kind: ShareKind;
    targetId: string;
    token: string;
    title: string;
    passwordHash: string;
    allowPrivateTracks: boolean;
    expiresAt: number | null;
    now: number;
  }): ShareRow {
    const row = stmt<Record<string, unknown>, ShareRow>(
      `INSERT INTO share
         (id, user_id, kind, target_id, token, title, password_hash,
          allow_private_tracks, expires_at, created_at)
       VALUES
         (@id, @userId, @kind, @targetId, @token, @title, @passwordHash,
          @allowPrivateTracks, @expiresAt, @now)
       RETURNING *`,
    ).get({
      ...input,
      allowPrivateTracks: input.allowPrivateTracks ? 1 : 0,
    });
    if (!row) throw new Error('创建分享失败');
    return row;
  },

  update(input: {
    userId: string;
    id: string;
    passwordHash: string;
    allowPrivateTracks: boolean;
    expiresAt: number | null;
  }): ShareRow | null {
    return (
      stmt<Record<string, unknown>, ShareRow>(
        `UPDATE share
         SET password_hash = @passwordHash,
             allow_private_tracks = @allowPrivateTracks,
             expires_at = @expiresAt
         WHERE user_id = @userId AND id = @id AND revoked_at IS NULL
         RETURNING *`,
      ).get({
        ...input,
        allowPrivateTracks: input.allowPrivateTracks ? 1 : 0,
      }) ?? null
    );
  },

  touch(id: string, now: number): void {
    stmt<[number, string]>(
      'UPDATE share SET last_access_at = ?, views = views + 1 WHERE id = ?',
    ).run(now, id);
  },

  countDownload(id: string, now: number): void {
    stmt<[number, string]>(
      'UPDATE share SET last_access_at = ?, downloads = downloads + 1 WHERE id = ?',
    ).run(now, id);
  },

  remove(userId: string, id: string, now: number): number {
    return stmt<[number, string, string]>(
      'UPDATE share SET revoked_at = ? WHERE user_id = ? AND id = ? AND revoked_at IS NULL',
    ).run(now, userId, id).changes;
  },

  removeByTarget(userId: string, kind: ShareKind, targetId: string, now: number): number {
    return stmt<[number, string, string, string]>(
      'UPDATE share SET revoked_at = ? WHERE user_id = ? AND kind = ? AND target_id = ? AND revoked_at IS NULL',
    ).run(now, userId, kind, targetId).changes;
  },

  /** 批量按目标撤销分享，自动按 500 分片 */
  removeByTargets(userId: string, kind: ShareKind, targetIds: string[], now: number): number {
    const unique = [...new Set(targetIds)].filter(Boolean);
    if (unique.length === 0) return 0;
    let changes = 0;
    for (const chunk of chunkInternal(unique)) {
      const placeholders = chunk.map(() => '?').join(', ');
      changes += stmt<unknown[], { changes: number }>(
        `UPDATE share SET revoked_at = ?
         WHERE user_id = ? AND kind = ? AND revoked_at IS NULL
           AND target_id IN (${placeholders})`,
      ).run(now, userId, kind, ...chunk).changes;
    }
    return changes;
  },

  /** 只删除已经不可能再影响本月配额的历史撤销记录 */
  pruneRevoked(createdBefore: number): number {
    return stmt<[number]>('DELETE FROM share WHERE revoked_at IS NOT NULL AND created_at < ?').run(
      createdBefore,
    ).changes;
  },

  /** 删除保留期已过的过期分享，避免表持续膨胀 */
  pruneExpired(expiredBefore: number): number {
    return stmt<[number]>(
      'DELETE FROM share WHERE expires_at IS NOT NULL AND revoked_at IS NULL AND expires_at <= ?',
    ).run(expiredBefore).changes;
  },
};
