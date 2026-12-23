import { chunkInternal } from '../../utils/batch.js';
import { nowMs } from '../../utils/time.js';
import { stmt } from '../client.js';
import type { UserRow } from '../../modules/user/types.js';

export interface CreateUserInput {
  id: string;
  username: string;
  displayName: string;
  passwordHash: string;
  role?: 'admin' | 'member';
  isSuperadmin?: boolean;
}

export interface AdminUserRow extends UserRow {
  session_count: number;
  last_seen_at: number | null;
}

export interface AdminUserQuery {
  q?: string;
  status?: 'active' | 'disabled';
  role?: 'superadmin' | 'admin' | 'member';
  limit: number;
  offset: number;
}

function adminWhere(query: Pick<AdminUserQuery, 'q' | 'status' | 'role'>): {
  sql: string;
  values: unknown[];
} {
  const clauses: string[] = [];
  const values: unknown[] = [];
  if (query.q) {
    const escaped = query.q.replace(/[\\%_]/g, '\\$&');
    clauses.push("(u.username LIKE ? ESCAPE '\\' OR u.display_name LIKE ? ESCAPE '\\')");
    values.push(`%${escaped}%`, `%${escaped}%`);
  }
  if (query.status) {
    clauses.push('u.status = ?');
    values.push(query.status);
  }
  if (query.role) {
    if (query.role === 'superadmin') {
      clauses.push('u.is_superadmin = 1');
    } else if (query.role === 'admin') {
      clauses.push("u.role = 'admin' AND u.is_superadmin = 0");
    } else {
      clauses.push("u.role = 'member'");
    }
  }
  return { sql: clauses.length ? `WHERE ${clauses.join(' AND ')}` : '', values };
}

/** 添加好友列表的公共过滤：只保留活跃用户，排除自己和已经是好友的人，可选关键词 */
function nonFriendFilter(userId: string, query: string): { sql: string; values: unknown[] } {
  const keyword = query.trim();
  const values: unknown[] = [userId, userId];
  let sql = `u.status = 'active'
    AND u.id <> ?
    AND NOT EXISTS (
      SELECT 1 FROM friendship f WHERE f.user_id = ? AND f.friend_id = u.id
    )`;

  if (keyword) {
    const escaped = keyword.replace(/[\\%_]/g, '\\$&');
    const pattern = `%${escaped}%`;
    sql += ` AND (u.username LIKE ? ESCAPE '\\' OR u.display_name LIKE ? ESCAPE '\\')`;
    values.push(pattern, pattern);
  }

  return { sql, values };
}

/**
 * 群聊候选用户过滤：只保留活跃用户、排除自己；传 conversationId 时排除该群当前成员。
 * 群聊不要求好友关系，因此这里不查 friendship。
 */
function groupCandidateFilter(
  userId: string,
  conversationId: string | null,
  query: string,
): { sql: string; values: unknown[] } {
  const keyword = query.trim();
  const values: unknown[] = [userId];
  let sql = `u.status = 'active' AND u.id <> ?`;

  if (conversationId) {
    sql += ` AND NOT EXISTS (
      SELECT 1 FROM chat_member cm
      WHERE cm.conversation_id = ? AND cm.user_id = u.id AND cm.left_at IS NULL
    )`;
    values.push(conversationId);
  }

  if (keyword) {
    const escaped = keyword.replace(/[\\%_]/g, '\\$&');
    const pattern = `%${escaped}%`;
    sql += ` AND (u.username LIKE ? ESCAPE '\\' OR u.display_name LIKE ? ESCAPE '\\')`;
    values.push(pattern, pattern);
  }

  return { sql, values };
}

export const userRepo = {
  findById(id: string): UserRow | null {
    return stmt<[string], UserRow>('SELECT * FROM user WHERE id = ?').get(id) ?? null;
  },

  findByUsername(username: string): UserRow | null {
    // username 列带 COLLATE NOCASE，所以这里大小写不敏感
    return stmt<[string], UserRow>('SELECT * FROM user WHERE username = ?').get(username) ?? null;
  },

  findByReceiveToken(token: string): UserRow | null {
    return stmt<[string], UserRow>('SELECT * FROM user WHERE receive_token = ?').get(token) ?? null;
  },

  count(): number {
    return stmt<[], { total: number }>('SELECT COUNT(*) AS total FROM user').get()?.total ?? 0;
  },

  listActive(): UserRow[] {
    return stmt<[], UserRow>(
      "SELECT * FROM user WHERE status = 'active' ORDER BY username COLLATE NOCASE",
    ).all();
  },

  /** 按用户名 / 昵称模糊搜索（用于添加好友） */
  searchActive(query: string, limit: number): UserRow[] {
    const escaped = query.replace(/[\\%_]/g, '\\$&');
    const pattern = `%${escaped}%`;
    return stmt<[string, string, number], UserRow>(
      `SELECT * FROM user
       WHERE status = 'active'
         AND (username LIKE ? ESCAPE '\\' OR display_name LIKE ? ESCAPE '\\')
       ORDER BY username COLLATE NOCASE
       LIMIT ?`,
    ).all(pattern, pattern, limit);
  },

  /** 添加好友列表：排除自己、已经是好友的人；关键词为空时返回全部 */
  listNonFriends(userId: string, query: string, limit: number, offset: number): UserRow[] {
    const filter = nonFriendFilter(userId, query);
    return stmt<unknown[], UserRow>(
      `SELECT u.* FROM user u
       WHERE ${filter.sql}
       ORDER BY u.username COLLATE NOCASE, u.id
       LIMIT ? OFFSET ?`,
    ).all(...filter.values, limit, offset);
  },

  listNonFriendsAfter(
    userId: string,
    query: string,
    cursor: { username: string; id: string },
    limit: number,
  ): UserRow[] {
    const filter = nonFriendFilter(userId, query);
    return stmt<unknown[], UserRow>(
      `SELECT u.* FROM user u
       WHERE ${filter.sql}
         AND (
           u.username COLLATE NOCASE > ?
           OR (u.username COLLATE NOCASE = ? AND u.id > ?)
         )
       ORDER BY u.username COLLATE NOCASE, u.id
       LIMIT ?`,
    ).all(...filter.values, cursor.username, cursor.username, cursor.id, limit);
  },

  countNonFriends(userId: string, query: string): number {
    const filter = nonFriendFilter(userId, query);
    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total FROM user u WHERE ${filter.sql}`,
      ).get(...filter.values)?.total ?? 0
    );
  },

  /** 群聊候选用户：排除自己和当前群成员，可选关键词 */
  listGroupCandidates(
    userId: string,
    conversationId: string | null,
    query: string,
    limit: number,
    offset: number,
  ): UserRow[] {
    const filter = groupCandidateFilter(userId, conversationId, query);
    return stmt<unknown[], UserRow>(
      `SELECT u.* FROM user u
       WHERE ${filter.sql}
       ORDER BY u.username COLLATE NOCASE, u.id
       LIMIT ? OFFSET ?`,
    ).all(...filter.values, limit, offset);
  },

  listGroupCandidatesAfter(
    userId: string,
    conversationId: string | null,
    query: string,
    cursor: { username: string; id: string },
    limit: number,
  ): UserRow[] {
    const filter = groupCandidateFilter(userId, conversationId, query);
    return stmt<unknown[], UserRow>(
      `SELECT u.* FROM user u
       WHERE ${filter.sql}
         AND (
           u.username COLLATE NOCASE > ?
           OR (u.username COLLATE NOCASE = ? AND u.id > ?)
         )
       ORDER BY u.username COLLATE NOCASE, u.id
       LIMIT ?`,
    ).all(...filter.values, cursor.username, cursor.username, cursor.id, limit);
  },

  countGroupCandidates(userId: string, conversationId: string | null, query: string): number {
    const filter = groupCandidateFilter(userId, conversationId, query);
    return (
      stmt<unknown[], { total: number }>(
        `SELECT COUNT(*) AS total FROM user u WHERE ${filter.sql}`,
      ).get(...filter.values)?.total ?? 0
    );
  },

  adminList(query: AdminUserQuery): AdminUserRow[] {
    const where = adminWhere(query);
    return stmt<unknown[], AdminUserRow>(
      `SELECT u.*,
              (SELECT COUNT(*) FROM session s WHERE s.user_id = u.id) AS session_count,
              (SELECT MAX(s.last_seen_at) FROM session s WHERE s.user_id = u.id) AS last_seen_at
       FROM user u
       ${where.sql}
       ORDER BY u.created_at DESC, u.id DESC
       LIMIT ? OFFSET ?`,
    ).all(...where.values, query.limit, query.offset);
  },

  adminListAfter(query: AdminUserQuery, cursor: { createdAt: number; id: string }): AdminUserRow[] {
    const where = adminWhere(query);
    return stmt<unknown[], AdminUserRow>(
      `SELECT u.*,
              (SELECT COUNT(*) FROM session s WHERE s.user_id = u.id) AS session_count,
              (SELECT MAX(s.last_seen_at) FROM session s WHERE s.user_id = u.id) AS last_seen_at
       FROM user u
       ${where.sql || 'WHERE 1 = 1'}
         AND (u.created_at < ? OR (u.created_at = ? AND u.id < ?))
       ORDER BY u.created_at DESC, u.id DESC
       LIMIT ?`,
    ).all(...where.values, cursor.createdAt, cursor.createdAt, cursor.id, query.limit);
  },

  adminCount(query: Pick<AdminUserQuery, 'q' | 'status' | 'role'>): number {
    const where = adminWhere(query);
    return (
      stmt<unknown[], { total: number }>(`SELECT COUNT(*) AS total FROM user u ${where.sql}`).get(
        ...where.values,
      )?.total ?? 0
    );
  },

  adminSummary(): { total: number; active: number; disabled: number; admins: number } {
    return (
      stmt<[], { total: number; active: number; disabled: number; admins: number }>(
        `SELECT COUNT(*) AS total,
              SUM(CASE WHEN status = 'active' THEN 1 ELSE 0 END) AS active,
              SUM(CASE WHEN status = 'disabled' THEN 1 ELSE 0 END) AS disabled,
              SUM(CASE WHEN role = 'admin' OR is_superadmin = 1 THEN 1 ELSE 0 END) AS admins
       FROM user`,
      ).get() ?? { total: 0, active: 0, disabled: 0, admins: 0 }
    );
  },

  countActiveAdmins(): number {
    return (
      stmt<[], { total: number }>(
        "SELECT COUNT(*) AS total FROM user WHERE (role = 'admin' OR is_superadmin = 1) AND status = 'active'",
      ).get()?.total ?? 0
    );
  },

  findSuperadmin(): UserRow | null {
    return stmt<[], UserRow>('SELECT * FROM user WHERE is_superadmin = 1 LIMIT 1').get() ?? null;
  },

  setRole(id: string, role: 'admin' | 'member'): UserRow {
    const row = stmt<[string, number, string], UserRow>(
      'UPDATE user SET role = ?, updated_at = ? WHERE id = ? RETURNING *',
    ).get(role, nowMs(), id);
    if (!row) throw new Error('更新用户角色失败');
    return row;
  },

  setSuperadmin(id: string): UserRow {
    const row = stmt<[number, string], UserRow>(
      "UPDATE user SET is_superadmin = 1, role = 'admin', updated_at = ? WHERE id = ? RETURNING *",
    ).get(nowMs(), id);
    if (!row) throw new Error('设置超级管理员失败');
    return row;
  },

  setStatus(id: string, status: 'active' | 'disabled'): UserRow {
    const row = stmt<[string, number, string], UserRow>(
      'UPDATE user SET status = ?, updated_at = ? WHERE id = ? RETURNING *',
    ).get(status, nowMs(), id);
    if (!row) throw new Error('更新用户状态失败');
    return row;
  },

  remove(id: string): number {
    return stmt<[string]>('DELETE FROM user WHERE id = ?').run(id).changes;
  },

  create(input: CreateUserInput): UserRow {
    const now = nowMs();
    const row = stmt<Record<string, unknown>, UserRow>(
      `INSERT INTO user (id, username, display_name, password_hash, role, is_superadmin, created_at, updated_at)
       VALUES (@id, @username, @displayName, @passwordHash, @role, @superadmin, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      username: input.username,
      displayName: input.displayName,
      passwordHash: input.passwordHash,
      role: input.role ?? 'member',
      superadmin: input.isSuperadmin ? 1 : 0,
      now,
    });

    if (!row) throw new Error('创建用户失败');
    return row;
  },

  updatePasswordHash(id: string, passwordHash: string): void {
    stmt<[string, number, string]>(
      'UPDATE user SET password_hash = ?, updated_at = ? WHERE id = ?',
    ).run(passwordHash, nowMs(), id);
  },

  updateProfile(
    id: string,
    patch: {
      username?: string;
      displayName?: string;
      stealth?: boolean;
      allowRemoteLogin?: boolean;
      forwardEnabled?: boolean;
      forwardUrl?: string;
      forwardMethod?: string;
      forwardHeaders?: string;
      forwardBody?: string;
      forwardContentType?: string;
      forwardKinds?: string;
      receiveEnabled?: boolean;
      receiveToken?: string;
    },
  ): UserRow {
    const map: Record<string, string> = {
      username: 'username',
      displayName: 'display_name',
      stealth: 'stealth',
      allowRemoteLogin: 'allow_remote_login',
      forwardEnabled: 'forward_enabled',
      forwardUrl: 'forward_url',
      forwardMethod: 'forward_method',
      forwardHeaders: 'forward_headers',
      forwardBody: 'forward_body',
      forwardContentType: 'forward_content_type',
      forwardKinds: 'forward_kinds',
      receiveEnabled: 'receive_enabled',
      receiveToken: 'receive_token',
    };

    const sets: string[] = [];
    const values: unknown[] = [];

    for (const [key, column] of Object.entries(map)) {
      const value = (patch as Record<string, unknown>)[key];
      if (value === undefined) continue;
      sets.push(`${column} = ?`);
      values.push(typeof value === 'boolean' ? (value ? 1 : 0) : value);
    }

    sets.push('updated_at = ?');
    values.push(nowMs());

    const row = stmt<unknown[], UserRow>(
      `UPDATE user SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新用户失败');
    return row;
  },

  setTwoFactor(id: string, secret: string, enabled: boolean): UserRow {
    const row = stmt<[string, number, number, string], UserRow>(
      `UPDATE user SET twofa_secret = ?, twofa_enabled = ?, updated_at = ?
       WHERE id = ? RETURNING *`,
    ).get(secret, enabled ? 1 : 0, nowMs(), id);

    if (!row) throw new Error('更新两步验证失败');
    return row;
  },

  updateAvatar(id: string, avatar: string): UserRow {
    const row = stmt<[string, number, string], UserRow>(
      'UPDATE user SET avatar = ?, updated_at = ? WHERE id = ? RETURNING *',
    ).get(avatar, nowMs(), id);

    if (!row) throw new Error('更新头像失败');
    return row;
  },

  findSlotUsers(wallpaperId: string): string[] {
    return this.findSlotUsersMany([wallpaperId]).get(wallpaperId) ?? [];
  },

  /** 批量查出每张壁纸被哪些用户设为桌面/移动端槽位 */
  findSlotUsersMany(wallpaperIds: string[]): Map<string, string[]> {
    const result = new Map<string, Set<string>>();
    for (const chunk of chunkInternal(wallpaperIds)) {
      const placeholders = chunk.map(() => '?').join(', ');
      const rows = stmt<
        unknown[],
        {
          id: string;
          desktop_wallpaper_id: string | null;
          mobile_wallpaper_id: string | null;
        }
      >(
        `SELECT id, desktop_wallpaper_id, mobile_wallpaper_id FROM user
         WHERE desktop_wallpaper_id IN (${placeholders})
            OR mobile_wallpaper_id IN (${placeholders})`,
      ).all(...chunk, ...chunk);
      for (const row of rows) {
        for (const id of [row.desktop_wallpaper_id, row.mobile_wallpaper_id]) {
          if (!id) continue;
          const users = result.get(id) ?? new Set<string>();
          users.add(row.id);
          result.set(id, users);
        }
      }
    }
    return new Map([...result].map(([id, users]) => [id, [...users]]));
  },

  setWallpaperSlot(
    userId: string,
    type: 'desktop' | 'mobile',
    wallpaperId: string | null,
  ): UserRow {
    const column = type === 'desktop' ? 'desktop_wallpaper_id' : 'mobile_wallpaper_id';
    const row = stmt<[string | null, string], UserRow>(
      `UPDATE user SET ${column} = ? WHERE id = ? RETURNING *`,
    ).get(wallpaperId, userId);

    if (!row) throw new Error('保存壁纸设置失败');
    return row;
  },
};
