import {
  sshHistoryRepo,
  sshQuickCommandRepo,
  sshQuickGroupRepo,
  type SshQuickCommandRow,
  type SshQuickGroupRow,
} from '../../db/repos/ssh-extra.repo.js';
import { transaction } from '../../db/client.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { SSH_LIMITS, assertBatchSize } from './limits.js';

const MAX_HISTORY = 200;

function maxQuickGroups(): number {
  return SSH_LIMITS.quickGroups;
}

function maxQuickCommandsPerGroup(): number {
  return SSH_LIMITS.quickCommandsPerGroup;
}

function maxQuickCommandsTotal(): number {
  return SSH_LIMITS.quickCommandsTotal;
}

function toPublicGroup(row: SshQuickGroupRow) {
  return {
    id: row.id,
    title: row.title,
    isDefault: row.is_default === 1,
    sortOrder: row.sort_order,
  };
}

function toPublicCommand(row: SshQuickCommandRow) {
  return {
    id: row.id,
    groupId: row.group_id,
    title: row.title,
    command: row.command,
    enter: row.enter === 1,
    sortOrder: row.sort_order,
  };
}

function cleanTitle(value: string): string {
  const title = value.trim().slice(0, 64);
  if (!title) throw AppError.badRequest('标题不能为空');
  return title;
}

function cleanCommand(value: string): string {
  const command = value.slice(0, 2000);
  if (!command.trim()) throw AppError.badRequest('命令不能为空');
  return command;
}

export const sshQuickService = {
  list(userId: string) {
    const groups = sshQuickGroupRepo.listByUser(userId);
    const commands = sshQuickCommandRepo.listByUser(userId);

    return groups.map((group) => ({
      ...toPublicGroup(group),
      commands: commands.filter((command) => command.group_id === group.id).map(toPublicCommand),
    }));
  },

  createGroup(userId: string, title: string) {
    if (sshQuickGroupRepo.listByUser(userId).length >= maxQuickGroups()) {
      throw AppError.badRequest(`快捷命令分组最多 ${maxQuickGroups()} 个`);
    }
    const row = sshQuickGroupRepo.create({
      id: ulid(),
      userId,
      title: cleanTitle(title),
      now: nowMs(),
    });
    sshQuickGroupRepo.update(
      row.id,
      { sortOrder: sshQuickGroupRepo.nextSortOrder(userId) },
      nowMs(),
    );
    return toPublicGroup(sshQuickGroupRepo.findOwned(userId, row.id) ?? row);
  },

  updateGroup(userId: string, id: string, title: string) {
    const group = sshQuickGroupRepo.findOwned(userId, id);
    if (!group) throw AppError.notFound('快捷命令分组不存在');
    return toPublicGroup(sshQuickGroupRepo.update(id, { title: cleanTitle(title) }, nowMs()));
  },

  removeGroup(userId: string, id: string) {
    const group = sshQuickGroupRepo.findOwned(userId, id);
    if (!group) throw AppError.notFound('快捷命令分组不存在');
    sshQuickGroupRepo.remove(userId, id);
  },

  reorderGroups(userId: string, fromId: string, toId: string) {
    const from = sshQuickGroupRepo.findOwned(userId, fromId);
    const to = sshQuickGroupRepo.findOwned(userId, toId);
    if (!from || !to) throw AppError.notFound('快捷命令分组不存在');
    sshQuickGroupRepo.reorder(userId, fromId, toId, nowMs());
  },

  createCommand(
    userId: string,
    input: { groupId: string; title: string; command: string; enter?: boolean },
  ) {
    const group = sshQuickGroupRepo.findOwned(userId, input.groupId);
    if (!group) throw AppError.badRequest('快捷命令分组不存在');
    const allCommands = sshQuickCommandRepo.listByUser(userId);
    if (allCommands.length >= maxQuickCommandsTotal()) {
      throw AppError.badRequest(`快捷命令总数最多 ${maxQuickCommandsTotal()} 条`);
    }
    if (allCommands.filter((item) => item.group_id === group.id).length >= maxQuickCommandsPerGroup()) {
      throw AppError.badRequest(`每个分组最多 ${maxQuickCommandsPerGroup()} 条快捷命令`);
    }

    return toPublicCommand(
      sshQuickCommandRepo.create({
        id: ulid(),
        userId,
        groupId: group.id,
        title: cleanTitle(input.title),
        command: cleanCommand(input.command),
        enter: Boolean(input.enter),
        sortOrder: sshQuickCommandRepo.nextSortOrder(group.id),
        now: nowMs(),
      }),
    );
  },

  updateCommand(
    userId: string,
    id: string,
    patch: { groupId?: string; title?: string; command?: string; enter?: boolean },
  ) {
    const existing = sshQuickCommandRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('快捷命令不存在');

    if (patch.groupId !== undefined) {
      const group = sshQuickGroupRepo.findOwned(userId, patch.groupId);
      if (!group) throw AppError.badRequest('快捷命令分组不存在');
    }

    return toPublicCommand(
      sshQuickCommandRepo.update(
        id,
        {
          ...(patch.groupId !== undefined ? { groupId: patch.groupId } : {}),
          ...(patch.title !== undefined ? { title: cleanTitle(patch.title) } : {}),
          ...(patch.command !== undefined ? { command: cleanCommand(patch.command) } : {}),
          ...(patch.enter !== undefined ? { enter: patch.enter } : {}),
        },
        nowMs(),
      ),
    );
  },

  removeCommand(userId: string, id: string) {
    if (!sshQuickCommandRepo.findOwned(userId, id)) {
      throw AppError.notFound('快捷命令不存在');
    }
    sshQuickCommandRepo.remove(userId, id);
  },

  reorderCommands(userId: string, groupId: string, fromId: string, toId: string) {
    const group = sshQuickGroupRepo.findOwned(userId, groupId);
    if (!group) throw AppError.notFound('快捷命令分组不存在');
    const from = sshQuickCommandRepo.findOwned(userId, fromId);
    const to = sshQuickCommandRepo.findOwned(userId, toId);
    if (!from || !to || from.group_id !== groupId || to.group_id !== groupId) {
      throw AppError.badRequest('快捷命令不在同一分组');
    }
    sshQuickCommandRepo.reorder(userId, groupId, fromId, toId, nowMs());
  },

  moveCommand(userId: string, id: string, toGroupId: string) {
    const command = sshQuickCommandRepo.findOwned(userId, id);
    if (!command) throw AppError.notFound('快捷命令不存在');
    const group = sshQuickGroupRepo.findOwned(userId, toGroupId);
    if (!group) throw AppError.badRequest('快捷命令分组不存在');
    if (command.group_id === group.id) return toPublicCommand(command);
    const moved = sshQuickCommandRepo.moveToGroup(userId, id, group.id, nowMs());
    if (!moved) throw AppError.notFound('快捷命令不存在');
    return toPublicCommand(moved);
  },

  removeGroups(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    return transaction(() => {
      for (const id of unique) {
        if (!sshQuickGroupRepo.findOwned(userId, id)) throw AppError.notFound('快捷命令分组不存在');
      }
      for (const id of unique) sshQuickGroupRepo.remove(userId, id);
      return { removed: unique.length };
    });
  },

  removeCommands(userId: string, ids: string[]) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    return transaction(() => {
      for (const id of unique) {
        if (!sshQuickCommandRepo.findOwned(userId, id)) throw AppError.notFound('快捷命令不存在');
      }
      for (const id of unique) sshQuickCommandRepo.remove(userId, id);
      return { removed: unique.length };
    });
  },

  moveCommands(userId: string, ids: string[], toGroupId: string) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    return transaction(() => {
      const group = sshQuickGroupRepo.findOwned(userId, toGroupId);
      if (!group) throw AppError.badRequest('快捷命令分组不存在');
      for (const id of unique) {
        if (!sshQuickCommandRepo.findOwned(userId, id)) throw AppError.notFound('快捷命令不存在');
      }
      const now = nowMs();
      for (const id of unique) {
        sshQuickCommandRepo.moveToGroup(userId, id, group.id, now);
      }
      return { moved: unique.length, groupId: group.id };
    });
  },

  positionGroups(
    userId: string,
    ids: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const all = sshQuickGroupRepo.listByUser(userId);
    const selected = new Set(unique);
    const byId = new Map(all.map((group) => [group.id, group]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('快捷命令分组不存在');
    }
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId && selected.has(anchorId)) return { ok: true };
    const moving = unique.map((id) => byId.get(id)!);
    const rest = all.filter((group) => !selected.has(group.id));
    let index = anchorId ? rest.findIndex((group) => group.id === anchorId) : rest.length;
    if (index < 0) throw AppError.badRequest('目标分组不存在');
    if (input.afterId && anchorId) index += 1;
    rest.splice(index, 0, ...moving);
    transaction(() => {
      const now = nowMs();
      rest.forEach((group, sortOrder) => {
        if (group.sort_order !== sortOrder) {
          sshQuickGroupRepo.update(group.id, { sortOrder }, now);
        }
      });
    });
    return { ok: true };
  },

  positionCommands(
    userId: string,
    groupId: string,
    ids: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ) {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    const group = sshQuickGroupRepo.findOwned(userId, groupId);
    if (!group) throw AppError.notFound('快捷命令分组不存在');
    const all = sshQuickCommandRepo.listByUser(userId).filter((item) => item.group_id === groupId);
    const selected = new Set(unique);
    const byId = new Map(all.map((item) => [item.id, item]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('快捷命令不存在');
    }
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId && selected.has(anchorId)) return { ok: true };
    const moving = unique.map((id) => byId.get(id)!);
    const rest = all.filter((item) => !selected.has(item.id));
    let index = anchorId ? rest.findIndex((item) => item.id === anchorId) : rest.length;
    if (index < 0) throw AppError.badRequest('目标快捷命令不存在');
    if (input.afterId && anchorId) index += 1;
    rest.splice(index, 0, ...moving);
    transaction(() => {
      const now = nowMs();
      rest.forEach((item, sortOrder) => {
        if (item.sort_order !== sortOrder) {
          sshQuickCommandRepo.update(item.id, { sortOrder }, now);
        }
      });
    });
    return { ok: true };
  },

  history(userId: string): string[] {
    return sshHistoryRepo.listByUser(userId, MAX_HISTORY).map((row) => row.command);
  },

  addHistory(userId: string, command: string): string[] {
    const value = command.trim().slice(0, 2000);
    if (!value) return this.history(userId);
    sshHistoryRepo.add({ id: ulid(), userId, command: value, now: nowMs() });
    sshHistoryRepo.prune(userId, MAX_HISTORY);
    return this.history(userId);
  },
};
