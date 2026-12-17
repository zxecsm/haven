import { transaction } from '../../db/client.js';
import { hashPassword, verifyPassword } from '../../auth/password.js';
import { userRepo, type AdminUserQuery, type AdminUserRow } from '../../db/repos/user.repo.js';
import { sessionRepo } from '../../db/repos/session.repo.js';
import { onlineUserIds } from '../../realtime/hub.js';
import { closeAllUserConnections } from '../../realtime/closeUser.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';
import { verifyTotpOnce } from '../../utils/totp.js';
import { deleteUserAccount } from '../user/delete.js';
import { isSuperadmin } from '../user/roles.js';
import { userSessionService } from '../user/sessions.js';
import { toPublicUser, type PublicUser, type UserRow } from '../user/types.js';

const USERNAME = USERNAME_PATTERN;

export interface AdminUserItem {
  id: string;
  username: string;
  displayName: string;
  role: PublicUser['role'];
  avatar: string;
  twoFactorEnabled: boolean;
  status: 'active' | 'disabled';
  sessionCount: number;
  lastSeenAt: number | null;
  online: boolean;
  createdAt: number;
  updatedAt: number;
}

export interface AdminUserListResult {
  items: AdminUserItem[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
  summary: {
    total: number;
    active: number;
    disabled: number;
    admins: number;
    online: number;
  };
}

export interface AdminUserCreateInput {
  username: string;
  displayName?: string;
  password: string;
  role?: 'admin' | 'member';
}

function assertPassword(password: string): void {
  if (password.length < 6 || password.length > 128) {
    throw AppError.badRequest('密码长度需为 6-128 位');
  }
}

function toAdminUser(row: AdminUserRow, online: Set<string>): AdminUserItem {
  const user = toPublicUser(row);
  // 只返回管理页面需要的字段，不暴露转发地址、免密登录等用户私有设置
  return {
    id: user.id,
    username: user.username,
    displayName: user.displayName,
    role: user.role,
    avatar: user.avatar,
    twoFactorEnabled: user.twoFactorEnabled,
    status: row.status,
    sessionCount: row.session_count,
    lastSeenAt: row.last_seen_at,
    online: online.has(row.id),
    createdAt: user.createdAt,
    updatedAt: user.updatedAt,
  };
}

function requireTarget(id: string): UserRow {
  const row = userRepo.findById(id);
  if (!row) throw AppError.notFound('用户不存在');
  return row;
}

function requireActor(actorId: string): UserRow {
  const row = userRepo.findById(actorId);
  if (!row) throw AppError.unauthorized();
  return row;
}

/** 超级管理员不能被操作；管理员不能操作其他管理员 */
function assertCanManage(actor: UserRow, target: UserRow): void {
  if (isSuperadmin(target)) throw AppError.forbidden('不能操作超级管理员');
  if (!isSuperadmin(actor) && target.role === 'admin') {
    throw AppError.forbidden('管理员不能操作其他管理员');
  }
}

function protectTarget(actor: UserRow, target: UserRow, action: 'disable' | 'delete'): void {
  if (target.id === actor.id) throw AppError.badRequest('不能对自己执行该操作');
  assertCanManage(actor, target);
  if ((target.role === 'admin' || isSuperadmin(target)) && userRepo.countActiveAdmins() <= 1) {
    throw AppError.badRequest('至少需要保留一个启用状态的管理员');
  }
  if (action === 'disable' && target.status !== 'active') {
    throw AppError.badRequest('该用户已经是停用状态');
  }
}

function audit(
  actorId: string,
  action: string,
  targetIds: string[],
  extra: Record<string, unknown> = {},
): void {
  logger.warn({ adminId: actorId, action, targetIds, ...extra }, `管理员操作：${action}`);
}

export const adminUserService = {
  list(query: AdminUserQuery, rawCursor?: string): AdminUserListResult {
    const online = new Set(onlineUserIds());
    const page = Math.floor((query.offset ?? 0) / query.limit) + 1;
    const total = userRepo.adminCount(query);
    const summary = {
      ...userRepo.adminSummary(),
      online: online.size,
    };
    const scope = `admin:users:${query.q ?? ''}:${query.status ?? ''}:${query.role ?? ''}`;
    const view = (row: AdminUserRow) => toAdminUser(row, online);

    if (rawCursor) {
      const values = decodeCursor(rawCursor, scope);
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const pageData = toCursorPage(
        userRepo.adminListAfter(
          { ...query, limit: query.limit + 1 },
          { createdAt: values[0], id: values[1] },
        ),
        query.limit,
        (row) => encodeCursor(scope, [row.created_at, row.id]),
      );
      return {
        items: pageData.items.map(view),
        total,
        page: 1,
        pageSize: query.limit,
        nextCursor: pageData.nextCursor,
        summary,
      };
    }

    const rows = userRepo.adminList(query);
    const last = rows[rows.length - 1];
    return {
      items: rows.map(view),
      total,
      page,
      pageSize: query.limit,
      nextCursor:
        page * query.limit < total && last ? encodeCursor(scope, [last.created_at, last.id]) : null,
      summary,
    };
  },

  async create(actorId: string, input: AdminUserCreateInput): Promise<AdminUserItem> {
    const actor = requireActor(actorId);
    const username = input.username.trim();
    if (!USERNAME.test(username)) {
      throw AppError.badRequest(USERNAME_RULE);
    }
    if (userRepo.findByUsername(username)) throw AppError.conflict('用户名已被占用');
    assertPassword(input.password);

    const role = input.role === 'admin' ? 'admin' : 'member';
    if (role === 'admin' && !isSuperadmin(actor)) {
      throw AppError.forbidden('只有超级管理员可以创建管理员');
    }

    const row = userRepo.create({
      id: ulid(),
      username,
      displayName: input.displayName?.trim().slice(0, 32) || username,
      passwordHash: await hashPassword(input.password),
      role,
    });

    audit(actorId, 'user.create', [row.id], { role });
    return toAdminUser({ ...row, session_count: 0, last_seen_at: null }, new Set());
  },

  setStatus(actorId: string, targetId: string, status: 'active' | 'disabled'): UserRow {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    if (status === 'disabled') protectTarget(actor, target, 'disable');
    else assertCanManage(actor, target);

    const row = userRepo.setStatus(targetId, status);
    if (status === 'disabled') {
      sessionRepo.deleteByUser(targetId);
      closeAllUserConnections(targetId, 'account disabled');
    }
    audit(actorId, status === 'disabled' ? 'user.disable' : 'user.enable', [targetId]);
    return row;
  },

  async resetPassword(actorId: string, targetId: string, password: string): Promise<void> {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    assertCanManage(actor, target);
    assertPassword(password);

    userRepo.updatePasswordHash(targetId, await hashPassword(password));
    sessionRepo.deleteByUser(targetId);
    closeAllUserConnections(targetId, 'password reset');
    audit(actorId, 'user.password.reset', [targetId]);
  },

  resetTwoFactor(actorId: string, targetId: string): void {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    assertCanManage(actor, target);

    userRepo.setTwoFactor(targetId, '', false);
    sessionRepo.deleteByUser(targetId);
    closeAllUserConnections(targetId, '2fa reset');
    audit(actorId, 'user.2fa.reset', [targetId]);
  },

  listSessions(actorId: string, targetId: string) {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    assertCanManage(actor, target);
    return userSessionService.list(targetId);
  },

  revokeSession(actorId: string, targetId: string, sessionId: string): void {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    assertCanManage(actor, target);
    userSessionService.revoke(targetId, sessionId);
    audit(actorId, 'user.session.revoke', [targetId], { sessionId });
  },

  revokeSessions(actorId: string, targetId: string): number {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    assertCanManage(actor, target);
    const revoked = userSessionService.revokeAll(targetId);
    audit(actorId, 'user.session.revoke-all', [targetId], { revoked });
    return revoked;
  },

  async remove(actorId: string, targetId: string): Promise<void> {
    const actor = requireActor(actorId);
    const target = requireTarget(targetId);
    protectTarget(actor, target, 'delete');
    await deleteUserAccount(target);
    audit(actorId, 'user.delete', [targetId]);
  },

  setRole(actorId: string, targetId: string, role: 'admin' | 'member'): UserRow {
    const actor = requireActor(actorId);
    if (!isSuperadmin(actor)) throw AppError.forbidden('只有超级管理员可以修改角色');
    const target = requireTarget(targetId);
    if (isSuperadmin(target)) throw AppError.forbidden('不能修改超级管理员的角色');
    if (target.id === actorId) throw AppError.badRequest('不能修改自己的角色');
    if (target.role === role) return target;

    const row = userRepo.setRole(targetId, role);
    if (role === 'member') {
      sessionRepo.deleteByUser(targetId);
      closeAllUserConnections(targetId, 'role changed');
    }
    audit(actorId, 'user.role', [targetId], { role });
    return row;
  },

  async transferSuperadmin(
    actorId: string,
    targetId: string,
    password: string,
    code?: string,
  ): Promise<void> {
    const actor = requireActor(actorId);
    if (!isSuperadmin(actor)) throw AppError.forbidden('只有超级管理员可以转移身份');
    if (targetId === actorId) throw AppError.badRequest('不能转移给自己');

    const target = requireTarget(targetId);
    if (isSuperadmin(target)) throw AppError.badRequest('目标已经是超级管理员');
    if (target.role !== 'admin' || target.status !== 'active') {
      throw AppError.badRequest('目标必须是启用状态的管理员');
    }

    const matched = password
      ? await verifyPassword(password, actor.password_hash).catch(() => false)
      : false;
    if (!matched) throw new AppError('AUTH_INVALID', '验证失败', 401, '密码不正确');
    if (actor.twofa_enabled === 1) {
      if (!code || !verifyTotpOnce(actorId, actor.twofa_secret, code, 'transfer-superadmin')) {
        throw new AppError('AUTH_2FA_INVALID', '两步验证失败', 401, '验证码不正确');
      }
    }

    transaction(() => userRepo.transferSuperadmin(actorId, targetId));
    audit(actorId, 'superadmin.transfer', [targetId]);
  },

  async batch(
    actorId: string,
    action: 'disable' | 'enable' | 'reset2fa' | 'delete',
    ids: string[],
  ): Promise<{ updated: number; skipped: Array<{ id: string; reason: string }> }> {
    let updated = 0;
    const skipped: Array<{ id: string; reason: string }> = [];

    for (const id of [...new Set(ids)]) {
      try {
        if (action === 'disable') this.setStatus(actorId, id, 'disabled');
        else if (action === 'enable') this.setStatus(actorId, id, 'active');
        else if (action === 'reset2fa') this.resetTwoFactor(actorId, id);
        else await this.remove(actorId, id);
        updated += 1;
      } catch (error) {
        skipped.push({ id, reason: error instanceof Error ? error.message : '操作失败' });
      }
    }

    audit(actorId, `user.batch.${action}`, ids, { updated, skipped: skipped.length });
    return { updated, skipped };
  },
};
