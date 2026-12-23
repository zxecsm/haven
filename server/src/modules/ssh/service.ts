import { createRequire } from 'node:module';

import type { ConnectConfig } from 'ssh2';

import {
  sshGroupRepo,
  sshHostRepo,
  sshKnownHostRepo,
  type SshGroupRow,
  type SshHostRow,
} from '../../db/repos/ssh.repo.js';
import {
  sshQuickCommandRepo,
  sshQuickGroupRepo,
  type SshQuickCommandRow,
  type SshQuickGroupRow,
} from '../../db/repos/ssh-extra.repo.js';
import { transaction } from '../../db/client.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { mapNetworkError, safeLookup } from '../../utils/net/ssrf.js';
import { decryptSecret, encryptSecret } from '../../utils/security/secret.js';
import { nowMs } from '../../utils/time.js';
import { isSuperadmin } from '../user/roles.js';
import { SSH_LIMITS, assertBatchSize } from './limits.js';

/**
 * ssh2 是 CommonJS 包，它的导出是运行时拼的对象，Node 的 ESM 静态分析看不到具名导出，
 * 所以这里用 createRequire 加载，避免 `import { Client } from 'ssh2'` 在 dist 里直接报错。
 */
const { Client: SshClient } = createRequire(import.meta.url)('ssh2') as typeof import('ssh2');

export type SshAuthType = 'password' | 'key';

export interface SshHostInput {
  title: string;
  host: string;
  port?: number;
  username: string;
  authType: SshAuthType;
  password?: string;
  privateKey?: string;
  passphrase?: string;
  groupId?: string | null;
}

export interface SshSecret {
  password?: string;
  privateKey?: string;
  passphrase?: string;
}

export interface SshExportHost {
  title: string;
  host: string;
  port: number;
  username: string;
  authType: SshAuthType;
  password?: string;
  privateKey?: string;
  passphrase?: string;
  groupPath: string[];
  sortOrder: number;
}

export interface SshExportQuickCommand {
  title: string;
  command: string;
  enter: boolean;
  sortOrder: number;
}

export interface SshExportQuickGroup {
  title: string;
  isDefault: boolean;
  sortOrder: number;
  commands: SshExportQuickCommand[];
}

export interface SshExportConfig {
  format: 'haven-ssh';
  version: 1;
  exportedAt: string;
  hosts?: {
    groups: Array<{ name: string; path: string[]; sortOrder: number }>;
    items: SshExportHost[];
  };
  quickCommands?: {
    groups: SshExportQuickGroup[];
  };
}

export interface SshImportHost {
  title: string;
  host: string;
  port?: number;
  username: string;
  authType: SshAuthType;
  password?: string;
  privateKey?: string;
  passphrase?: string;
  groupPath?: string[];
  sortOrder?: number;
}

export interface SshImportQuickCommand {
  title: string;
  command: string;
  enter?: boolean;
  sortOrder?: number;
}

export interface SshImportQuickGroup {
  title: string;
  commands?: SshImportQuickCommand[];
  sortOrder?: number;
}

export interface SshImportInput {
  hosts?: {
    groups?: Array<{ name: string; path?: string[]; sortOrder?: number }>;
    items?: SshImportHost[];
  };
  quickCommands?: {
    groups?: SshImportQuickGroup[];
  };
}

export interface SshImportResult {
  groupsCreated: number;
  hostsImported: number;
  hostsSkipped: number;
  quickGroupsCreated: number;
  commandsImported: number;
  commandsSkipped: number;
}

function toPublicHost(row: SshHostRow) {
  return {
    id: row.id,
    groupId: row.group_id,
    title: row.title,
    host: row.host,
    port: row.port,
    username: row.username,
    authType: row.auth_type,
    hasSecret: row.secret.length > 0,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function toPublicGroup(row: SshGroupRow) {
  return {
    id: row.id,
    parentId: row.parent_id,
    name: row.name,
    sortOrder: row.sort_order,
  };
}

function validateHost(input: {
  title: string;
  host: string;
  port?: number;
  username: string;
  authType: SshAuthType;
}): { title: string; host: string; port: number; username: string; authType: SshAuthType } {
  const title = input.title.trim().slice(0, 100);
  const host = input.host.trim();
  const username = input.username.trim();
  const port = input.port ?? 22;

  if (!title) throw AppError.badRequest('名称不能为空');
  if (!host || /\s/.test(host) || host.length > 255) throw AppError.badRequest('主机地址不合法');
  if (!username || username.length > 100) throw AppError.badRequest('用户名不合法');
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw AppError.badRequest('端口不合法');
  if (input.authType !== 'password' && input.authType !== 'key') {
    throw AppError.badRequest('认证方式不支持');
  }

  return { title, host, port, username, authType: input.authType };
}

type SshSecretInput = Pick<SshHostInput, 'authType' | 'password' | 'privateKey' | 'passphrase'>;

/** 只保留非空凭据；authType 表示当前登录方式，另一种凭据也会一并保存 */
function normalizeSecret(secret: SshSecret): SshSecret {
  const normalized: SshSecret = {};
  if (secret.password) normalized.password = secret.password;
  if (secret.privateKey) normalized.privateKey = secret.privateKey;
  if (secret.passphrase) normalized.passphrase = secret.passphrase;
  return normalized;
}

function assertActiveCredential(authType: SshAuthType, secret: SshSecret): void {
  if (authType === 'password') {
    if (!secret.password) throw AppError.badRequest('请输入密码');
    return;
  }
  if (!secret.privateKey) throw AppError.badRequest('请粘贴私钥');
}

function buildSecret(input: SshSecretInput): string {
  const secret = normalizeSecret({
    password: input.password,
    privateKey: input.privateKey,
    passphrase: input.passphrase,
  });
  assertActiveCredential(input.authType, secret);
  return encryptSecret(secret);
}

function decryptStoredSecret(secret: string): SshSecret {
  try {
    return decryptSecret<SshSecret>(secret);
  } catch {
    throw AppError.badRequest('SSH 凭据解密失败，请重新保存');
  }
}

/**
 * 主机密钥校验（TOFU）：
 * 首次连接某用户 + 主机 + 端口时记录服务端公钥的 SHA256 指纹，之后指纹变化直接拒绝，
 * 防止中间人攻击。指纹按原始主机名 + 端口保存（连接可能使用解析后的 IP）。
 */
function hostVerifierFor(userId: string, host: string, port: number) {
  const hostKey = host.trim().toLowerCase();
  return (fingerprint: string): boolean => {
    if (typeof fingerprint !== 'string' || !/^[a-f0-9]{64}$/i.test(fingerprint)) return false;
    const normalized = fingerprint.toLowerCase();
    const known = sshKnownHostRepo.find(userId, hostKey, port);
    if (!known) {
      sshKnownHostRepo.create({
        userId,
        host: hostKey,
        port,
        fingerprint: normalized,
        now: nowMs(),
      });
      const stored = sshKnownHostRepo.find(userId, hostKey, port);
      return stored ? stored.fingerprint === normalized : true;
    }
    return known.fingerprint === normalized;
  };
}

function connectionConfig(
  userId: string,
  host: {
    host: string;
    port: number;
    username: string;
    auth_type: SshAuthType;
    secret: string;
  },
): ConnectConfig {
  const secret = decryptStoredSecret(host.secret);
  const base: ConnectConfig = {
    host: host.host,
    port: host.port,
    username: host.username,
    hostHash: 'sha256',
    hostVerifier: hostVerifierFor(userId, host.host, host.port),
    readyTimeout: 9000,
    keepaliveInterval: 15_000,
    keepaliveCountMax: 3,
  };

  // 密码和私钥可能同时保存，但每次连接只使用当前选中的认证方式
  if (host.auth_type === 'password') {
    if (!secret.password) throw AppError.badRequest('当前为密码登录，但该主机还没有保存密码');
    return { ...base, password: secret.password };
  }
  if (!secret.privateKey) throw AppError.badRequest('当前为密钥登录，但该主机还没有保存私钥');
  return {
    ...base,
    privateKey: secret.privateKey,
    ...(secret.passphrase ? { passphrase: secret.passphrase } : {}),
  };
}

/** 是否允许连接内网地址：仅超级管理员豁免 SSRF 限制 */
function allowPrivateFor(userId: string): boolean {
  return isSuperadmin(userRepo.findById(userId));
}

/** 解析并校验目标主机地址，阻止普通用户连接内网/回环等敏感地址（测试环境放行回环） */
function resolveHostAddress(host: string, allowPrivate = false): Promise<string> {
  return new Promise((resolve, reject) => {
    safeLookup(host, {}, (error, address) => {
      if (error) {
        reject(mapNetworkError(error));
        return;
      }
      if (typeof address !== 'string') {
        reject(AppError.badRequest('无法解析目标主机'));
        return;
      }
      resolve(address);
    }, allowPrivate);
  });
}

function assertGroup(userId: string, groupId: string | null | undefined): void {
  if (!groupId) return;
  if (!sshGroupRepo.findOwned(userId, groupId)) throw AppError.badRequest('分组不存在');
}

function assertGroupDepth(userId: string, parentId: string | null): void {
  let depth = 0;
  let cursor = parentId;
  while (cursor) {
    depth += 1;
    if (depth >= SSH_LIMITS.groupDepth) {
      throw AppError.badRequest(`分组最多嵌套 ${SSH_LIMITS.groupDepth} 层`);
    }
    const row = sshGroupRepo.findOwned(userId, cursor);
    if (!row) throw AppError.badRequest('父分组不存在');
    cursor = row.parent_id;
  }
}

function assertGroupParent(userId: string, id: string, parentId: string): void {
  if (parentId === id) throw AppError.badRequest('不能把分组移动到自身');

  const seen = new Set<string>([id]);
  let cursor: string | null = parentId;

  while (cursor) {
    if (seen.has(cursor)) throw AppError.badRequest('不能把分组移动到自己的子分组');
    seen.add(cursor);
    const row = sshGroupRepo.findOwned(userId, cursor);
    if (!row) throw AppError.badRequest('父分组不存在');
    cursor = row.parent_id;
  }
}

/** 目标父分组深度 */
function groupDepth(userId: string, parentId: string | null): number {
  let depth = 0;
  let cursor = parentId;
  while (cursor) {
    depth += 1;
    const row = sshGroupRepo.findOwned(userId, cursor);
    if (!row) throw AppError.badRequest('父分组不存在');
    cursor = row.parent_id;
  }
  return depth;
}

/** 分组自身加上后代的最大层数 */
function groupSubtreeHeight(id: string, children: Map<string | null, SshGroupRow[]>): number {
  const list = children.get(id) ?? [];
  if (list.length === 0) return 1;
  return 1 + Math.max(...list.map((child) => groupSubtreeHeight(child.id, children)));
}

function assertGroupMoveDepth(
  userId: string,
  ids: string[],
  parentId: string | null,
  all: SshGroupRow[],
): void {
  const depth = groupDepth(userId, parentId);
  const children = new Map<string | null, SshGroupRow[]>();
  for (const group of all) {
    const list = children.get(group.parent_id) ?? [];
    list.push(group);
    children.set(group.parent_id, list);
  }
  for (const id of ids) {
    if (depth + groupSubtreeHeight(id, children) > SSH_LIMITS.groupDepth) {
      throw AppError.badRequest(`分组最多嵌套 ${SSH_LIMITS.groupDepth} 层`);
    }
  }
}

/** 测试连接：只做握手，成功后立即断开 */
export async function testSshConnection(config: ConnectConfig): Promise<{ message: string }> {
  return new Promise((resolve, reject) => {
    const client = new SshClient();
    let settled = false;

    const finish = (error?: Error) => {
      if (settled) return;
      settled = true;
      // 不能移除 error 监听：client.end() 之后仍可能触发 error 事件，没有监听会直接崩进程
      try {
        client.end();
      } catch {
        // 忽略关闭异常
      }
      if (error) reject(AppError.badRequest(`连接失败：${error.message}`));
      else resolve({ message: '连接成功' });
    };

    const timer = setTimeout(() => finish(new Error('连接超时')), 12_000);
    timer.unref();

    client.on('ready', () => {
      clearTimeout(timer);
      finish();
    });
    client.on('error', (error) => {
      clearTimeout(timer);
      finish(error);
    });

    try {
      client.connect(config);
    } catch (error) {
      clearTimeout(timer);
      finish(error as Error);
    }
  });
}

function buildGroupPathMap(groups: SshGroupRow[]): Map<string, string[]> {
  const byId = new Map(groups.map((group) => [group.id, group]));
  const paths = new Map<string, string[]>();
  const resolve = (id: string, seen = new Set<string>()): string[] => {
    const existing = paths.get(id);
    if (existing) return existing;
    const group = byId.get(id);
    if (!group || seen.has(id)) return [];
    const parent = group.parent_id ? resolve(group.parent_id, new Set([...seen, id])) : [];
    const path = [...parent, group.name];
    paths.set(id, path);
    return path;
  };
  for (const group of groups) resolve(group.id);
  return paths;
}

function pathKey(path: string[]): string {
  return path.join('\u0000');
}

function hostIdentity(host: {
  title: string;
  host: string;
  port: number;
  username: string;
}): string {
  return [host.title, host.host, String(host.port), host.username].join('\u0000');
}

function commandIdentity(groupId: string, title: string, command: string): string {
  return [groupId, title, command].join('\u0000');
}

export const sshService = {
  tree(userId: string) {
    return {
      groups: sshGroupRepo.listByUser(userId).map(toPublicGroup),
      hosts: sshHostRepo.listByUser(userId).map(toPublicHost),
    };
  },

  /** 主机详情：编辑表单回填用，返回解密后的全部凭据 */
  getHost(userId: string, id: string) {
    const row = sshHostRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('SSH 配置不存在');
    const secret = decryptStoredSecret(row.secret);
    return {
      ...toPublicHost(row),
      password: secret.password ?? '',
      privateKey: secret.privateKey ?? '',
      passphrase: secret.passphrase ?? '',
    };
  },

  /** 返回解密后的连接配置（不解析 DNS；真实连接请用 resolveConnectConfig） */
  connectionForUser(userId: string, hostId: string): ConnectConfig {
    const row = sshHostRepo.findOwned(userId, hostId);
    if (!row) throw AppError.notFound('SSH 配置不存在');
    return connectionConfig(userId, row);
  },

  /** 终端 / SFTP / 测试连接用：先做 SSRF 校验解析出真实 IP，再返回连接配置 */
  async resolveConnectConfig(userId: string, hostId: string): Promise<ConnectConfig> {
    const row = sshHostRepo.findOwned(userId, hostId);
    if (!row) throw AppError.notFound('SSH 配置不存在');
    const config = connectionConfig(userId, row);
    const address = await resolveHostAddress(row.host, allowPrivateFor(userId));
    return { ...config, host: address };
  },

  async test(userId: string, hostId: string) {
    return testSshConnection(await this.resolveConnectConfig(userId, hostId));
  },

  async testInput(userId: string, input: SshHostInput) {
    const base = validateHost(input);
    const secret = normalizeSecret({
      password: input.password,
      privateKey: input.privateKey,
      passphrase: input.passphrase,
    });
    assertActiveCredential(base.authType, secret);

    const address = await resolveHostAddress(base.host, allowPrivateFor(userId));
    return testSshConnection({
      host: address,
      port: base.port,
      username: base.username,
      hostHash: 'sha256',
      hostVerifier: hostVerifierFor(userId, base.host, base.port),
      ...(base.authType === 'password'
        ? { password: secret.password }
        : {
            privateKey: secret.privateKey,
            ...(secret.passphrase ? { passphrase: secret.passphrase } : {}),
          }),
      readyTimeout: 9000,
    });
  },

  createHost(userId: string, input: SshHostInput) {
    const base = validateHost(input);
    assertGroup(userId, input.groupId);
    if (sshHostRepo.countByUser(userId) >= SSH_LIMITS.hosts) {
      throw AppError.badRequest(`终端最多保存 ${SSH_LIMITS.hosts} 个`);
    }

    const row = sshHostRepo.create({
      id: ulid(),
      userId,
      groupId: input.groupId ?? null,
      title: base.title,
      host: base.host,
      port: base.port,
      username: base.username,
      authType: base.authType,
      secret: buildSecret(input),
      sortOrder: sshHostRepo.nextSortOrder(userId, input.groupId ?? null),
      now: nowMs(),
    });

    return toPublicHost(row);
  },

  updateHost(userId: string, id: string, input: Partial<SshHostInput>) {
    const existing = sshHostRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('SSH 配置不存在');

    const nextAuth = input.authType ?? existing.auth_type;
    const nextHost = validateHost({
      title: input.title ?? existing.title,
      host: input.host ?? existing.host,
      port: input.port ?? existing.port,
      username: input.username ?? existing.username,
      authType: nextAuth,
    });

    assertGroup(userId, input.groupId);

    let secret = existing.secret;
    if (
      input.password !== undefined ||
      input.privateKey !== undefined ||
      input.passphrase !== undefined ||
      input.authType !== undefined
    ) {
      const current = decryptStoredSecret(existing.secret);
      secret = buildSecret({
        authType: nextAuth,
        password: input.password !== undefined ? input.password : current.password,
        privateKey: input.privateKey !== undefined ? input.privateKey : current.privateKey,
        passphrase: input.passphrase !== undefined ? input.passphrase : current.passphrase,
      });
    }

    const row = sshHostRepo.update(
      id,
      {
        ...(input.groupId !== undefined ? { groupId: input.groupId ?? null } : {}),
        title: nextHost.title,
        host: nextHost.host,
        port: nextHost.port,
        username: nextHost.username,
        authType: nextHost.authType,
        secret,
      },
      nowMs(),
    );

    return toPublicHost(row);
  },

  removeHost(userId: string, id: string): void {
    const existing = sshHostRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('SSH 配置不存在');
    sshHostRepo.remove(userId, id);
    sshKnownHostRepo.removeHost(userId, existing.host.trim().toLowerCase(), existing.port);
  },

  removeHosts(userId: string, ids: string[]): { removed: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    return transaction(() => {
      const existing = unique.map((id) => {
        const row = sshHostRepo.findOwned(userId, id);
        if (!row) throw AppError.notFound('SSH 配置不存在');
        return row;
      });
      for (const id of unique) sshHostRepo.remove(userId, id);
      for (const row of existing) {
        sshKnownHostRepo.removeHost(userId, row.host.trim().toLowerCase(), row.port);
      }
      return { removed: unique.length };
    });
  },

  positionHosts(
    userId: string,
    ids: string[],
    groupId: string | null,
    input: { beforeId?: string | null; afterId?: string | null },
  ): { ok: true } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    assertGroup(userId, groupId);

    const selected = new Set(unique);
    const all = sshHostRepo.listByUser(userId);
    const byId = new Map(all.map((host) => [host.id, host]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('SSH 配置不存在');
    }

    // 传入 ids 的顺序即目标顺序
    const moving = unique.map((id) => byId.get(id)!);
    const target = all.filter((host) => host.group_id === groupId && !selected.has(host.id));
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId && selected.has(anchorId)) return { ok: true };
    let index = anchorId ? target.findIndex((host) => host.id === anchorId) : target.length;
    if (anchorId && index < 0) throw AppError.badRequest('目标主机不在同一分组');
    if (input.afterId && anchorId) index += 1;
    target.splice(index, 0, ...moving);

    transaction(() => {
      const now = nowMs();
      target.forEach((host, sortOrder) => {
        if (host.group_id !== groupId || host.sort_order !== sortOrder) {
          sshHostRepo.update(host.id, { groupId, sortOrder }, now);
        }
      });
    });
    return { ok: true };
  },

  createGroup(userId: string, name: string, parentId: string | null) {
    const trimmed = name.trim().slice(0, 64);
    if (!trimmed) throw AppError.badRequest('分组名称不能为空');
    if (sshGroupRepo.countByUser(userId) >= SSH_LIMITS.groups) {
      throw AppError.badRequest(`分组最多 ${SSH_LIMITS.groups} 个`);
    }
    if (parentId && !sshGroupRepo.findOwned(userId, parentId)) {
      throw AppError.badRequest('父分组不存在');
    }
    assertGroupDepth(userId, parentId);
    const row = sshGroupRepo.create({
      id: ulid(),
      userId,
      parentId,
      name: trimmed,
      sortOrder: sshGroupRepo.nextSortOrder(userId, parentId),
      now: nowMs(),
    });
    return toPublicGroup(row);
  },

  updateGroup(userId: string, id: string, patch: { name?: string; parentId?: string | null }) {
    const existing = sshGroupRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('分组不存在');

    if (patch.parentId !== undefined && patch.parentId !== null) {
      assertGroupParent(userId, id, patch.parentId);
      assertGroupDepth(userId, patch.parentId);
    }
    if (patch.name !== undefined && !patch.name.trim()) {
      throw AppError.badRequest('分组名称不能为空');
    }

    const row = sshGroupRepo.update(
      id,
      {
        ...(patch.name !== undefined ? { name: patch.name.trim().slice(0, 64) } : {}),
        ...(patch.parentId !== undefined ? { parentId: patch.parentId ?? null } : {}),
      },
      nowMs(),
    );
    return toPublicGroup(row);
  },

  removeGroup(userId: string, id: string): void {
    if (!sshGroupRepo.findOwned(userId, id)) throw AppError.notFound('分组不存在');
    sshGroupRepo.remove(userId, id);
  },

  removeGroups(userId: string, ids: string[]): { removed: number } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);
    return transaction(() => {
      for (const id of unique) {
        if (!sshGroupRepo.findOwned(userId, id)) throw AppError.notFound('分组不存在');
      }
      for (const id of unique) sshGroupRepo.remove(userId, id);
      return { removed: unique.length };
    });
  },

  positionGroups(
    userId: string,
    ids: string[],
    parentId: string | null,
    input: { beforeId?: string | null; afterId?: string | null },
  ): { ok: true } {
    const unique = [...new Set(ids)];
    assertBatchSize(unique.length);

    const all = sshGroupRepo.listByUser(userId);
    const selected = new Set(unique);
    const byId = new Map(all.map((group) => [group.id, group]));
    for (const id of unique) {
      if (!byId.has(id)) throw AppError.notFound('分组不存在');
    }

    if (parentId && selected.has(parentId)) return { ok: true };
    if (parentId) {
      assertGroup(userId, parentId);
      for (const id of unique) assertGroupParent(userId, id, parentId);
    }
    assertGroupMoveDepth(userId, unique, parentId, all);

    const moving = unique.map((id) => byId.get(id)!);
    const target = all.filter((group) => group.parent_id === parentId && !selected.has(group.id));
    const anchorId = input.beforeId ?? input.afterId ?? null;
    if (anchorId && selected.has(anchorId)) return { ok: true };
    let index = anchorId ? target.findIndex((group) => group.id === anchorId) : target.length;
    if (anchorId && index < 0) throw AppError.badRequest('目标分组不在同一层级');
    if (input.afterId && anchorId) index += 1;
    target.splice(index, 0, ...moving);

    transaction(() => {
      const now = nowMs();
      target.forEach((group, sortOrder) => {
        if (group.parent_id !== parentId || group.sort_order !== sortOrder) {
          sshGroupRepo.update(group.id, { parentId, sortOrder }, now);
        }
      });
    });
    return { ok: true };
  },

  exportConfig(
    userId: string,
    scope: 'hosts' | 'quick' | 'all' = 'all',
    includeSecrets = false,
  ): SshExportConfig {
    const groups = sshGroupRepo.listByUser(userId);
    const groupPaths = buildGroupPathMap(groups);
    const hosts = sshHostRepo.listByUser(userId);
    const quickGroups = sshQuickGroupRepo.listByUser(userId);
    const quickCommands = sshQuickCommandRepo.listByUser(userId);

    const config: SshExportConfig = {
      format: 'haven-ssh',
      version: 1,
      exportedAt: new Date().toISOString(),
    };

    if (scope === 'hosts' || scope === 'all') {
      config.hosts = {
        groups: groups.map((group) => ({
          name: group.name,
          path: groupPaths.get(group.id) ?? [group.name],
          sortOrder: group.sort_order,
        })),
        items: hosts.map((row) => {
          let secret: SshSecret = {};
          if (includeSecrets) {
            try {
              secret = decryptSecret<SshSecret>(row.secret);
            } catch {
              // 凭据损坏时仍然导出主机信息，导入时会因为没有凭据跳过
            }
          }
          return {
            title: row.title,
            host: row.host,
            port: row.port,
            username: row.username,
            authType: row.auth_type,
            ...(secret.password ? { password: secret.password } : {}),
            ...(secret.privateKey ? { privateKey: secret.privateKey } : {}),
            ...(secret.passphrase ? { passphrase: secret.passphrase } : {}),
            groupPath: row.group_id ? (groupPaths.get(row.group_id) ?? []) : [],
            sortOrder: row.sort_order,
          };
        }),
      };
    }

    if (scope === 'quick' || scope === 'all') {
      config.quickCommands = {
        groups: quickGroups.map((group) => ({
          title: group.title,
          isDefault: group.is_default === 1,
          sortOrder: group.sort_order,
          commands: quickCommands
            .filter((command) => command.group_id === group.id)
            .map((command) => ({
              title: command.title,
              command: command.command,
              enter: command.enter === 1,
              sortOrder: command.sort_order,
            })),
        })),
      };
    }

    return config;
  },

  importConfig(userId: string, input: SshImportInput): SshImportResult {
    const result: SshImportResult = {
      groupsCreated: 0,
      hostsImported: 0,
      hostsSkipped: 0,
      quickGroupsCreated: 0,
      commandsImported: 0,
      commandsSkipped: 0,
    };
    const now = nowMs();

    const existingGroups = sshGroupRepo.listByUser(userId);
    const existingPaths = buildGroupPathMap(existingGroups);
    const groupByPath = new Map<string, SshGroupRow>();
    for (const group of existingGroups) {
      groupByPath.set(pathKey(existingPaths.get(group.id) ?? [group.name]), group);
    }

    const existingHosts = sshHostRepo.listByUser(userId);
    const hostKeys = new Set(existingHosts.map(hostIdentity));
    const quickGroups = sshQuickGroupRepo.listByUser(userId);
    const quickByTitle = new Map(quickGroups.map((group) => [group.title, group]));
    const existingCommands = sshQuickCommandRepo.listByUser(userId);
    const commandKeys = new Set(
      existingCommands.map((command) =>
        commandIdentity(command.group_id, command.title, command.command),
      ),
    );
    const commandCounts = new Map<string, number>();
    for (const command of existingCommands) {
      commandCounts.set(command.group_id, (commandCounts.get(command.group_id) ?? 0) + 1);
    }

    let groupCount = existingGroups.length;
    let hostCount = existingHosts.length;
    let commandCount = existingCommands.length;

    const paths = new Map<string, string[]>();
    const registerPath = (path: string[] | undefined, fallbackName: string): void => {
      const names = (path && path.length > 0 ? path : [fallbackName])
        .map((name) => name.trim())
        .filter(Boolean);
      if (names.length === 0) return;
      if (names.length > SSH_LIMITS.groupDepth) {
        throw AppError.badRequest(`分组最多嵌套 ${SSH_LIMITS.groupDepth} 层`);
      }
      paths.set(pathKey(names), names);
    };

    for (const group of input.hosts?.groups ?? []) registerPath(group.path, group.name);
    for (const host of input.hosts?.items ?? []) {
      if (host.groupPath) registerPath(host.groupPath, '');
    }

    const orderedPaths = [...paths.values()].sort((a, b) => a.length - b.length);

    transaction(() => {
      for (const path of orderedPaths) {
        let parentId: string | null = null;
        for (let index = 0; index < path.length; index += 1) {
          const prefix = path.slice(0, index + 1);
          const key = pathKey(prefix);
          let group = groupByPath.get(key);
          if (!group) {
            if (groupCount >= SSH_LIMITS.groups) {
              throw AppError.badRequest(`分组最多 ${SSH_LIMITS.groups} 个`);
            }
            group = sshGroupRepo.create({
              id: ulid(),
              userId,
              parentId,
              name: prefix[index]!.slice(0, 64),
              sortOrder: sshGroupRepo.nextSortOrder(userId, parentId),
              now,
            });
            groupCount += 1;
            result.groupsCreated += 1;
            groupByPath.set(key, group);
          }
          parentId = group.id;
        }
      }

      for (const host of input.hosts?.items ?? []) {
        const hasSecret =
          host.authType === 'password' ? Boolean(host.password) : Boolean(host.privateKey);
        if (!hasSecret) {
          result.hostsSkipped += 1;
          continue;
        }

        const base = validateHost({
          title: host.title,
          host: host.host,
          port: host.port,
          username: host.username,
          authType: host.authType,
        });
        const key = hostIdentity(base);
        if (hostKeys.has(key)) {
          result.hostsSkipped += 1;
          continue;
        }
        if (hostCount >= SSH_LIMITS.hosts) {
          throw AppError.badRequest(`终端最多保存 ${SSH_LIMITS.hosts} 台`);
        }

        const group = host.groupPath?.length
          ? groupByPath.get(pathKey(host.groupPath.map((name) => name.trim())))
          : undefined;
        const row = sshHostRepo.create({
          id: ulid(),
          userId,
          groupId: group?.id ?? null,
          title: base.title,
          host: base.host,
          port: base.port,
          username: base.username,
          authType: base.authType,
          secret: buildSecret({
            ...base,
            password: host.password,
            privateKey: host.privateKey,
            passphrase: host.passphrase,
          }),
          sortOrder: sshHostRepo.nextSortOrder(userId, group?.id ?? null),
          now,
        });
        hostKeys.add(hostIdentity(row));
        hostCount += 1;
        result.hostsImported += 1;
      }

      for (const groupInput of input.quickCommands?.groups ?? []) {
        const title = groupInput.title.trim().slice(0, 64);
        if (!title) throw AppError.badRequest('快捷命令分组名称不能为空');

        let group = quickByTitle.get(title);
        if (!group) {
          if (quickGroups.length >= SSH_LIMITS.quickGroups) {
            throw AppError.badRequest(`快捷命令分组最多 ${SSH_LIMITS.quickGroups} 个`);
          }
          group = sshQuickGroupRepo.create({
            id: ulid(),
            userId,
            title,
            now,
          });
          group = sshQuickGroupRepo.update(
            group.id,
            { sortOrder: sshQuickGroupRepo.nextSortOrder(userId) },
            now,
          );
          quickGroups.push(group);
          quickByTitle.set(title, group);
          result.quickGroupsCreated += 1;
        }

        for (const commandInput of groupInput.commands ?? []) {
          const commandTitle = commandInput.title.trim().slice(0, 64);
          const command = commandInput.command;
          if (!commandTitle || !command) {
            throw AppError.badRequest('快捷命令标题和内容不能为空');
          }
          const key = commandIdentity(group.id, commandTitle, command);
          if (commandKeys.has(key)) {
            result.commandsSkipped += 1;
            continue;
          }
          if (commandCount >= SSH_LIMITS.quickCommandsTotal) {
            throw AppError.badRequest(`快捷命令总数最多 ${SSH_LIMITS.quickCommandsTotal} 条`);
          }
          if ((commandCounts.get(group.id) ?? 0) >= SSH_LIMITS.quickCommandsPerGroup) {
            throw AppError.badRequest(`每个分组最多 ${SSH_LIMITS.quickCommandsPerGroup} 条命令`);
          }

          sshQuickCommandRepo.create({
            id: ulid(),
            userId,
            groupId: group.id,
            title: commandTitle,
            command,
            enter: Boolean(commandInput.enter),
            sortOrder: sshQuickCommandRepo.nextSortOrder(group.id),
            now,
          });
          commandKeys.add(key);
          commandCounts.set(group.id, (commandCounts.get(group.id) ?? 0) + 1);
          commandCount += 1;
          result.commandsImported += 1;
        }
      }
    });

    return result;
  },
};
