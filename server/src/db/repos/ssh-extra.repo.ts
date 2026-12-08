import { stmt, transaction } from '../client.js';

export interface SshQuickGroupRow {
  id: string;
  user_id: string;
  title: string;
  sort_order: number;
  is_default: number;
  created_at: number;
  updated_at: number;
}

export interface SshQuickCommandRow {
  id: string;
  user_id: string;
  group_id: string;
  title: string;
  command: string;
  enter: number;
  sort_order: number;
  created_at: number;
  updated_at: number;
}

export interface SshHistoryCommandRow {
  id: string;
  user_id: string;
  command: string;
  created_at: number;
}

export const sshQuickGroupRepo = {
  listByUser(userId: string): SshQuickGroupRow[] {
    return stmt<[string], SshQuickGroupRow>(
      `SELECT * FROM ssh_quick_group
       WHERE user_id = ?
       ORDER BY is_default DESC, sort_order, created_at, id`,
    ).all(userId);
  },

  findOwned(userId: string, id: string): SshQuickGroupRow | null {
    return (
      stmt<[string, string], SshQuickGroupRow>(
        'SELECT * FROM ssh_quick_group WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    title: string;
    isDefault?: boolean;
    now: number;
  }): SshQuickGroupRow {
    const row = stmt<Record<string, unknown>, SshQuickGroupRow>(
      `INSERT INTO ssh_quick_group
         (id, user_id, title, sort_order, is_default, created_at, updated_at)
       VALUES (@id, @userId, @title, @sortOrder, @isDefault, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      title: input.title,
      sortOrder: 0,
      isDefault: input.isDefault ? 1 : 0,
      now: input.now,
    });

    if (!row) throw new Error('创建快捷命令分组失败');
    return row;
  },

  update(id: string, patch: { title?: string; sortOrder?: number }, now: number): SshQuickGroupRow {
    const sets: string[] = [];
    const values: unknown[] = [];

    if (patch.title !== undefined) {
      sets.push('title = ?');
      values.push(patch.title);
    }
    if (patch.sortOrder !== undefined) {
      sets.push('sort_order = ?');
      values.push(patch.sortOrder);
    }
    sets.push('updated_at = ?');
    values.push(now);

    const row = stmt<unknown[], SshQuickGroupRow>(
      `UPDATE ssh_quick_group SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新快捷命令分组失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM ssh_quick_group WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  reorder(userId: string, fromId: string, toId: string, now: number): void {
    const list = this.listByUser(userId);
    const from = list.findIndex((item) => item.id === fromId);
    const to = list.findIndex((item) => item.id === toId);
    if (from < 0 || to < 0 || from === to) return;

    const [moved] = list.splice(from, 1);
    if (!moved) return;
    list.splice(to, 0, moved);

    transaction(() => {
      list.forEach((item, index) => {
        this.update(item.id, { sortOrder: index }, now);
      });
    });
  },

  nextSortOrder(userId: string): number {
    const row = stmt<[string], { value: number }>(
      'SELECT COALESCE(MAX(sort_order), -1) + 1 AS value FROM ssh_quick_group WHERE user_id = ?',
    ).get(userId);
    return row?.value ?? 0;
  },
};

export const sshQuickCommandRepo = {
  listByUser(userId: string): SshQuickCommandRow[] {
    return stmt<[string], SshQuickCommandRow>(
      `SELECT * FROM ssh_quick_command
       WHERE user_id = ?
       ORDER BY sort_order, created_at, id`,
    ).all(userId);
  },

  findOwned(userId: string, id: string): SshQuickCommandRow | null {
    return (
      stmt<[string, string], SshQuickCommandRow>(
        'SELECT * FROM ssh_quick_command WHERE user_id = ? AND id = ?',
      ).get(userId, id) ?? null
    );
  },

  create(input: {
    id: string;
    userId: string;
    groupId: string;
    title: string;
    command: string;
    enter: boolean;
    sortOrder: number;
    now: number;
  }): SshQuickCommandRow {
    const row = stmt<Record<string, unknown>, SshQuickCommandRow>(
      `INSERT INTO ssh_quick_command
         (id, user_id, group_id, title, command, enter, sort_order, created_at, updated_at)
       VALUES (@id, @userId, @groupId, @title, @command, @enter, @sortOrder, @now, @now)
       RETURNING *`,
    ).get({
      id: input.id,
      userId: input.userId,
      groupId: input.groupId,
      title: input.title,
      command: input.command,
      enter: input.enter ? 1 : 0,
      sortOrder: input.sortOrder,
      now: input.now,
    });

    if (!row) throw new Error('创建快捷命令失败');
    return row;
  },

  update(
    id: string,
    patch: {
      groupId?: string;
      title?: string;
      command?: string;
      enter?: boolean;
      sortOrder?: number;
    },
    now: number,
  ): SshQuickCommandRow {
    const map: Record<string, string> = {
      groupId: 'group_id',
      title: 'title',
      command: 'command',
      enter: 'enter',
      sortOrder: 'sort_order',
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
    values.push(now);

    const row = stmt<unknown[], SshQuickCommandRow>(
      `UPDATE ssh_quick_command SET ${sets.join(', ')} WHERE id = ? RETURNING *`,
    ).get(...values, id);

    if (!row) throw new Error('更新快捷命令失败');
    return row;
  },

  remove(userId: string, id: string): number {
    return stmt<[string, string]>('DELETE FROM ssh_quick_command WHERE user_id = ? AND id = ?').run(
      userId,
      id,
    ).changes;
  },

  nextSortOrder(groupId: string): number {
    const row = stmt<[string], { value: number }>(
      'SELECT COALESCE(MAX(sort_order), -1) + 1 AS value FROM ssh_quick_command WHERE group_id = ?',
    ).get(groupId);
    return row?.value ?? 0;
  },

  reorder(userId: string, groupId: string, fromId: string, toId: string, now: number): void {
    const list = this.listByUser(userId).filter((item) => item.group_id === groupId);
    const from = list.findIndex((item) => item.id === fromId);
    const to = list.findIndex((item) => item.id === toId);
    if (from < 0 || to < 0 || from === to) return;

    const [moved] = list.splice(from, 1);
    if (!moved) return;
    list.splice(to, 0, moved);

    transaction(() => {
      list.forEach((item, index) => this.update(item.id, { sortOrder: index }, now));
    });
  },

  moveToGroup(
    userId: string,
    id: string,
    toGroupId: string,
    now: number,
  ): SshQuickCommandRow | null {
    const existing = this.findOwned(userId, id);
    if (!existing) return null;
    return this.update(id, { groupId: toGroupId, sortOrder: this.nextSortOrder(toGroupId) }, now);
  },
};

export const sshHistoryRepo = {
  listByUser(userId: string, limit: number): SshHistoryCommandRow[] {
    return stmt<[string, number], SshHistoryCommandRow>(
      `SELECT * FROM ssh_history_command
       WHERE user_id = ?
       ORDER BY created_at DESC, id DESC
       LIMIT ?`,
    ).all(userId, limit);
  },

  add(input: { id: string; userId: string; command: string; now: number }): void {
    transaction(() => {
      stmt<[string, string]>(
        'DELETE FROM ssh_history_command WHERE user_id = ? AND command = ?',
      ).run(input.userId, input.command);
      stmt<[string, string, string, number]>(
        'INSERT INTO ssh_history_command (id, user_id, command, created_at) VALUES (?, ?, ?, ?)',
      ).run(input.id, input.userId, input.command, input.now);
    });
  },

  prune(userId: string, keep: number): void {
    stmt<[string, string, number]>(
      `DELETE FROM ssh_history_command
       WHERE user_id = ?
         AND id NOT IN (
           SELECT id FROM ssh_history_command
           WHERE user_id = ?
           ORDER BY created_at DESC, id DESC
           LIMIT ?
         )`,
    ).run(userId, userId, keep);
  },
};
