import QRCode from 'qrcode';

import { hashPassword, verifyPassword } from '../../auth/password.js';
import { friendRepo } from '../../db/repos/friend.repo.js';
import { sessionRepo } from '../../db/repos/session.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser, publishToUsers } from '../../realtime/hub.js';
import { closeOtherUserConnections } from '../../realtime/closeUser.js';
import { AppError } from '../../utils/errors.js';
import { generateTotpSecret, totpAuthUrl, verifyTotpOnce } from '../../utils/totp.js';
import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';
import { deleteUserAccount } from './delete.js';
import { isSuperadmin } from './roles.js';
import type { PublicUser, UserRow } from './types.js';
import { toPublicUser } from './types.js';

const USERNAME = USERNAME_PATTERN;

/** 资料或头像变化后，通知自己和所有好友刷新列表里的用户信息 */
function broadcastProfile(row: UserRow): void {
  const user = toPublicUser(row);
  const targets = [...friendRepo.listFriendIds(row.id), row.id];
  // 只广播好友列表需要的字段，不把 2FA / 转发设置等私人配置带出去
  publishToUsers(targets, 'chat', {
    kind: 'user-profile',
    user: {
      id: user.id,
      username: user.username,
      displayName: user.displayName,
      avatar: user.avatar,
      updatedAt: user.updatedAt,
    },
  });
}

/** 只同步给自己的客户端：账号私有设置 */
function broadcastOwnSettings(row: UserRow): void {
  const user = toPublicUser(row);
  publishToUser(row.id, 'user', {
    kind: 'account-settings',
    settings: {
      stealth: user.stealth,
      allowRemoteLogin: user.allowRemoteLogin,
      forwardEnabled: user.forwardEnabled,
      forwardUrl: user.forwardUrl,
      twoFactorEnabled: user.twoFactorEnabled,
    },
  });
}

/** 通知设置在其他模块直接改 user 表时，手动触发一次私有设置同步 */
export function notifyOwnSettings(userId: string): void {
  const row = userRepo.findById(userId);
  if (row) broadcastOwnSettings(row);
}

export interface ProfileInput {
  username?: string;
  displayName?: string;
  stealth?: boolean;
  allowRemoteLogin?: boolean;
  forwardEnabled?: boolean;
  forwardUrl?: string;
}

function normalizeUrl(value: string): string {
  const url = value.trim().slice(0, 500);
  if (!url) return '';
  let parsed: URL;
  try {
    parsed = new URL(url);
  } catch {
    throw AppError.badRequest('转发地址不是合法 URL');
  }
  if (!['http:', 'https:'].includes(parsed.protocol)) {
    throw AppError.badRequest('转发地址只支持 http/https');
  }
  return parsed.href;
}

export const userService = {
  me(userId: string): PublicUser {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');
    return toPublicUser(row);
  },

  updateProfile(userId: string, input: ProfileInput): PublicUser {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const patch: Parameters<typeof userRepo.updateProfile>[1] = {};

    if (input.username !== undefined) {
      const username = input.username.trim();
      if (!USERNAME.test(username)) {
        throw AppError.badRequest(USERNAME_RULE);
      }
      const exists = userRepo.findByUsername(username);
      if (exists && exists.id !== userId) throw AppError.conflict('用户名已被占用');
      patch.username = username;
    }

    if (input.displayName !== undefined) {
      const displayName = input.displayName.trim().slice(0, 32);
      if (!displayName) throw AppError.badRequest('昵称不能为空');
      patch.displayName = displayName;
    }

    if (input.stealth !== undefined) patch.stealth = input.stealth;
    if (input.allowRemoteLogin !== undefined) patch.allowRemoteLogin = input.allowRemoteLogin;

    if (input.forwardUrl !== undefined) patch.forwardUrl = normalizeUrl(input.forwardUrl);
    if (input.forwardEnabled !== undefined) patch.forwardEnabled = input.forwardEnabled;

    const nextForwardEnabled = patch.forwardEnabled ?? row.forward_enabled === 1;
    const nextForwardUrl = patch.forwardUrl ?? row.forward_url;
    if (nextForwardEnabled && !nextForwardUrl) {
      throw AppError.badRequest('开启转发前请先填写转发地址');
    }

    const updated = userRepo.updateProfile(userId, patch);
    broadcastProfile(updated);
    if (
      input.stealth !== undefined ||
      input.allowRemoteLogin !== undefined ||
      input.forwardEnabled !== undefined ||
      input.forwardUrl !== undefined
    ) {
      broadcastOwnSettings(updated);
    }
    return toPublicUser(updated);
  },

  async changePassword(
    userId: string,
    sessionId: string,
    currentPassword: string,
    newPassword: string,
  ): Promise<void> {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const matched = await verifyPassword(currentPassword, row.password_hash).catch(() => false);
    if (!matched) throw AppError.badRequest('当前密码不正确');
    if (newPassword.length < 6 || newPassword.length > 128) {
      throw AppError.badRequest('新密码长度需为 6-128 位');
    }
    if (newPassword === currentPassword) {
      throw AppError.badRequest('新密码不能与当前密码相同');
    }

    userRepo.updatePasswordHash(userId, await hashPassword(newPassword));
    // 其他设备的会话立即失效，当前设备保持登录
    sessionRepo.deleteByUserExcept(userId, sessionId);
    closeOtherUserConnections(userId, sessionId, 'password changed');
  },

  async setupTwoFactor(userId: string, password: string) {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');
    if (row.twofa_enabled === 1) throw AppError.badRequest('两步验证已开启，请先关闭');
    const matched = await verifyPassword(password, row.password_hash).catch(() => false);
    if (!matched) throw AppError.badRequest('当前密码不正确');

    const secret = generateTotpSecret();
    userRepo.setTwoFactor(userId, secret, false);

    const url = totpAuthUrl('Haven', row.username, secret);
    const qrDataUrl = await QRCode.toDataURL(url, {
      margin: 1,
      width: 240,
      color: { dark: '#0a101c', light: '#ffffff' },
    });

    return { secret, otpauthUrl: url, qrDataUrl };
  },

  enableTwoFactor(userId: string, code: string): PublicUser {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');
    if (!row.twofa_secret) throw AppError.badRequest('请先生成两步验证密钥');
    if (!verifyTotpOnce(userId, row.twofa_secret, code, '2fa-enable')) {
      throw AppError.badRequest('验证码不正确');
    }

    const updated = userRepo.setTwoFactor(userId, row.twofa_secret, true);
    broadcastOwnSettings(updated);
    return toPublicUser(updated);
  },

  async disableTwoFactor(userId: string, password: string, code: string): Promise<PublicUser> {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');
    if (row.twofa_enabled !== 1) throw AppError.badRequest('尚未开启两步验证');
    const matched = await verifyPassword(password, row.password_hash).catch(() => false);
    if (!matched) throw AppError.badRequest('当前密码不正确');
    if (!verifyTotpOnce(userId, row.twofa_secret, code, '2fa-disable')) {
      throw AppError.badRequest('验证码不正确');
    }

    const updated = userRepo.setTwoFactor(userId, '', false);
    broadcastOwnSettings(updated);
    return toPublicUser(updated);
  },

  setAvatar(userId: string, filename: string): PublicUser {
    const updated = userRepo.updateAvatar(userId, filename);
    broadcastProfile(updated);
    return toPublicUser(updated);
  },

  async deleteAccount(userId: string, password: string, code?: string): Promise<void> {
    const row = userRepo.findById(userId);
    if (!row) throw AppError.notFound('用户不存在');

    const matched = await verifyPassword(password, row.password_hash).catch(() => false);
    if (!matched) throw AppError.badRequest('密码不正确');
    if (
      row.twofa_enabled === 1 &&
      !verifyTotpOnce(userId, row.twofa_secret, code ?? '', 'account-delete')
    ) {
      throw AppError.badRequest('两步验证码不正确');
    }
    if (isSuperadmin(row)) {
      throw AppError.badRequest('超级管理员不能注销，请先转移身份');
    }
    if (row.role === 'admin' && userRepo.countActiveAdmins() <= 1) {
      throw AppError.badRequest('至少需要保留一个启用状态的管理员');
    }

    await deleteUserAccount(row);
  },

  findByUsername(username: string) {
    return userRepo.findByUsername(username);
  },
};
