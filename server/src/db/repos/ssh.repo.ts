import { stmt } from '../client.js';

export interface SshGroupRow {
  id: string;
  user_id: string;
  parent_id: string | null;
  name: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
}

export interface SshHostRow {
  id: string;
  user_id: string;
  group_id: string | null;
  title: string;
  host: string;
  port: number;
  username: string;
  auth_type: 'password' | 'key';
  secret: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
}

export const sshGroupRepo = {
  listByUser(userId: string): SshGroupRow[] {
    return stmt<[string], SshGroupRow>(
      `SELECT * FROM ssh_group
       WHERE user_id = ?
       ORDER BY sort_order, name COLLATE NOCASE, id`,
    ).all(userId);
  },

  findOwned(userId: string, id: string): SshGroupRow | null {
    return (
      stmt<[string, string], SshGroupRow>(
        'SELECT * FROM ssh_group WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM ssh_group WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  nextSortOrder(userId: string, parentId: string | null): number {
    return (
      stmt<[string, string | null], { value: number }>(
        `SELECT COALESCE(MAX(sort_order), -1) + 1 AS value
         FROM ssh_group
         WHERE user_id = ? AND parent_id IS ?`,
      ).get(userId, parentId)?.value ?? 0
    );
  },

  create(input: {
    id: string;
    userId: string;
    parentId: string | null;
    name: string;
    sortOrder: number;
    now: number;
  }): SshGroupRow {
    const row = stmt<Record<string, unknown>, SshGroupRow>(
      `INSERT INTO ssh_group (id, user_id, parent_id, name, sort_order, created_at, updated_at)
       VALUES (@id, @userId, @parentId, @name, @sortOrder, @now, @now)
       RETURNING *`,
    ).get(input);

    if (!row) throw new Error('创建分组失败');
    return row;
  },

  update(
    id: string,
    patch: { name?: string; parentId?: string | null; sortOrder?: number },
    now: number,
  ): SshGroupRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.name !== undefined) {
      sets.push('name = ?');
      values.push(patch.name);
    }
    if (patch.parentId !== undefined) {
      sets.push('parent_id = ?');
      values.push(patch.parentId);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }
    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], SshGroupRow>(
      `UPDATE ssh_group SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新分组失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM ssh_group WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },
};

export interface SshKnownHostRow {
  user_id: string;
  host: string;
  port: number;
  fingerprint: string;
  created_at: number;
}

/** SSH 主机密钥 TOFU 记录：按用户 + 主机 + 端口保存首次见到的 SHA256 指纹 */
export const sshKnownHostRepo = {
  find(userId: string, host: string, port: number): SshKnownHostRow | null {
    return (
      stmt<[string, string, number], SshKnownHostRow>(
        'SELECT * FROM ssh_known_host WHERE user_id = ? AND host = ? AND port = ?',
      ).get(userId, host, port) ?? null
    );
  },

  create(input: {
    userId: string;
    host: string;
    port: number;
    fingerprint: string;
    now: number;
  }): void {
    stmt<Record<string, unknown>, unknown>(
      `INSERT OR IGNORE INTO ssh_known_host (user_id, host, port, fingerprint, created_at)
       VALUES (@userId, @host, @port, @fingerprint, @now)`,
    ).run(input);
  },

  removeHost(userId: string, host: string, port: number): number {
    return stmt<[string, string, number]>(
      'DELETE FROM ssh_known_host WHERE user_id = ? AND host = ? AND port = ?',
    ).run(userId, host, port).changes;
  },
};

export const sshHostRepo = {
  listByUser(userId: string): SshHostRow[] {
    return stmt<[string], SshHostRow>(
      `SELECT * FROM ssh_host
       WHERE user_id = ?
       ORDER BY sort_order, title COLLATE NOCASE, id`,
    ).all(userId);
  },

  findOwned(userId: string, id: string): SshHostRow | null {
    return (
      stmt<[string, string], SshHostRow>('SELECT * FROM ssh_host WHERE user_id = ? AND id = ?').get(
        userId,
        id,
      ) ?? null
    );
  },

  countByUser(userId: string): number {
    return (
      stmt<[string], { total: number }>(
        'SELECT COUNT(*) AS total FROM ssh_host WHERE user_id = ?',
      ).get(userId)?.total ?? 0
    );
  },

  nextSortOrder(userId: string, groupId: string | null): number {
    return (
      stmt<[string, string | null], { value: number }>(
        `SELECT COALESCE(MAX(sort_order), -1) + 1 AS value
         FROM ssh_host
         WHERE user_id = ? AND group_id IS ?`,
      ).get(userId, groupId)?.value ?? 0
    );
  },

  create(input: {
    id: string;
    userId: string;
    groupId: string | null;
    title: string;
    host: string;
    port: number;
    username: string;
    authType: 'password' | 'key';
    secret: string;
    sortOrder: number;
    now: number;
  }): SshHostRow {
    const row = stmt<Record<string, unknown>, SshHostRow>(
      `INSERT INTO ssh_host
         (id, user_id, group_id, title, host, port, username, auth_type, secret, sort_order, created_at, updated_at)
       VALUES
         (@id, @userId, @groupId, @title, @host, @port, @username, @authType, @secret, @sortOrder, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      groupId: input.groupId,
      title: input.title,
      host: input.host,
      port: input.port,
      username: input.username,
      authType: input.authType,
      secret: input.secret,
      sortOrder: input.sortOrder,
      now: input.now,
    });

    if (!row) throw new Error('创建 SSH 配置失败');
    return row;
  },

  update(
    id: string,
    patch: {
      groupId?: string | null;
      title?: string;
      host?: string;
      port?: number;
      username?: string;
      authType?: 'password' | 'key';
      secret?: string;
      sortOrder?: number;
    },
    now: number,
  ): SshHostRow {
    const map: Record<string, string> = {
      groupId: 'group_id',
      title: 'title',
      host: 'host',
      port: 'port',
      username: 'username',
      authType: 'auth_type',
      secret: 'secret',
      sortOrder: 'sort_order',
    };
    const sets: string[] = [];
    const values: unknown[] = [];

    for (const [key, column] of Object.entries(map)) {
      const value = (patch as Record<string, unknown>)[key];
      if (value === undefined) continue;
      sets.push(`${column} = ?`);
      values.push(value);
    }

    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], SshHostRow>(
      `UPDATE ssh_host SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新 SSH 配置失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM ssh_host WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },
};
