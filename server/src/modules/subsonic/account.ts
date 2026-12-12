import { randomBytes } from 'node:crypto';

import { subsonicRepo } from '../../db/repos/subsonic.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { encryptSecret } from '../../utils/security/secret.js';
import { nowMs } from '../../utils/time.js';

export interface SubsonicAccountStatus {
  enabled: boolean;
  hasPassword: boolean;
  username: string;
  serverPath: string;
}

function status(userId: string): SubsonicAccountStatus {
  const row = userRepo.findById(userId);
  if (!row) throw AppError.notFound('用户不存在');
  const account = subsonicRepo.findAccount(userId);
  return {
    enabled: account?.enabled === 1,
    hasPassword: Boolean(account),
    username: row.username,
    serverPath: '/rest',
  };
}

/**
 * 生成新的 Subsonic 密码。
 *
 * 明文只在这一次响应里返回，之后数据库里只剩 secretKeys 加密后的密文；
 * 忘记密码只能重新生成（会让所有已配置的客户端失效）。
 */
function rotate(userId: string): SubsonicAccountStatus & { password: string } {
  const row = userRepo.findById(userId);
  if (!row) throw AppError.notFound('用户不存在');

  // 只用十六进制字符，避免个别客户端对 URL 安全字符处理不一致。
  const password = randomBytes(18).toString('hex');
  subsonicRepo.upsertAccount({
    userId,
    passwordEnc: encryptSecret({ password }),
    enabled: true,
    now: nowMs(),
  });

  return {
    ...status(userId),
    password,
  };
}

function setEnabled(userId: string, enabled: boolean): SubsonicAccountStatus {
  const account = subsonicRepo.findAccount(userId);
  if (!account) throw AppError.notFound('请先生成 Subsonic 密码');
  subsonicRepo.setEnabled(userId, enabled, nowMs());
  return status(userId);
}

function remove(userId: string): SubsonicAccountStatus {
  subsonicRepo.removeAccount(userId);
  return status(userId);
}

export const subsonicAccountService = {
  status,
  rotate,
  setEnabled,
  remove,
};
