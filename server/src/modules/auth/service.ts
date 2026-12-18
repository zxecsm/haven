import { loginGuard } from '../../auth/loginGuard.js';
import { createSession, type CreateSessionMeta } from '../../auth/session.js';
import { burnPasswordCheck, hashPassword, verifyPassword } from '../../auth/password.js';
import { getConfig } from '../../config/index.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { verifyTotpOnce } from '../../utils/totp.js';
import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';
import { toPublicUser, type PublicUser } from '../user/types.js';
import { notifyLogin } from './loginNotice.js';

const USERNAME = USERNAME_PATTERN;

export interface LoginResult {
  user: PublicUser;
  token: string;
  expiresAt: number;
}

function assertTwoFactor(userId: string, secret: string, code: string | undefined): void {
  if (!code) {
    throw new AppError('AUTH_2FA_REQUIRED', '需要两步验证', 401, '请输入两步验证码');
  }
  if (!verifyTotpOnce(userId, secret, code, 'login')) {
    throw new AppError('AUTH_2FA_INVALID', '两步验证失败', 401, '验证码不正确');
  }
}

export const authService = {
  async login(
    username: string,
    password: string,
    code: string | undefined,
    meta: CreateSessionMeta,
  ): Promise<LoginResult> {
    await loginGuard.check(username);
    const row = userRepo.findByUsername(username);

    // 用户不存在时也做一次同等耗时的哈希校验
    if (!row) {
      await burnPasswordCheck(password || 'invalid-password');
      loginGuard.fail(username);
      throw new AppError('AUTH_INVALID', '登录失败', 401, '用户名或密码错误');
    }

    const matched = password
      ? await verifyPassword(password, row.password_hash).catch(() => false)
      : false;
    if (!matched || row.status !== 'active') {
      loginGuard.fail(username);
      throw new AppError('AUTH_INVALID', '登录失败', 401, '用户名或密码错误');
    }

    if (row.twofa_enabled === 1) {
      try {
        assertTwoFactor(row.id, row.twofa_secret, code);
      } catch (error) {
        loginGuard.fail(username);
        throw error;
      }
    }

    loginGuard.success(username);
    const { token, expiresAt, sessionId } = createSession(row.id, meta);
    notifyLogin(row.id, sessionId, 'password', meta);

    return { user: toPublicUser(row), token, expiresAt };
  },

  async register(
    usernameInput: string,
    password: string,
    meta: CreateSessionMeta,
  ): Promise<LoginResult> {
    if (!getConfig().allowRegister) {
      throw AppError.forbidden('注册功能已关闭');
    }

    const username = usernameInput.trim();
    if (!USERNAME.test(username)) {
      throw AppError.badRequest(USERNAME_RULE);
    }

    if (userRepo.findByUsername(username)) {
      throw AppError.conflict('用户名已被占用');
    }

    const row = userRepo.create({
      id: ulid(),
      username,
      displayName: username,
      passwordHash: await hashPassword(password),
      role: 'member',
    });

    const { token, expiresAt, sessionId } = createSession(row.id, meta);
    notifyLogin(row.id, sessionId, 'register', meta);
    return { user: toPublicUser(row), token, expiresAt };
  },
};
