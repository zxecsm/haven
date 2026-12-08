import { randomInt } from 'node:crypto';

import { env } from '../config/env.js';
import { hashPassword } from '../auth/password.js';
import { buildCredentialCard } from '../utils/console.js';
import { ulid } from '../utils/id.js';
import { logger } from '../utils/logger.js';
import { userRepo } from './repos/user.repo.js';

const ALPHABET = 'abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789';

function randomPassword(length = 14): string {
  let out = '';
  for (let i = 0; i < length; i += 1) {
    out += ALPHABET[randomInt(0, ALPHABET.length)];
  }
  return out;
}

/**
 * 空库时创建初始管理员。
 * 密码来自 HAVEN_ADMIN_PASSWORD，未配置则随机生成并打印到控制台。
 */
export async function ensureInitialUser(): Promise<void> {
  if (userRepo.count() > 0) return;

  const generated = !env.adminPassword;
  const password = env.adminPassword || randomPassword();

  userRepo.create({
    id: ulid(),
    username: 'admin',
    displayName: '管理员',
    passwordHash: await hashPassword(password),
    role: 'admin',
    isSuperadmin: true,
  });

  logger.info({ username: 'admin' }, '已创建初始超级管理员');
  // 随机密码只出现这一次，必须打印；日志文件里不落密码。
  if (generated) {
    process.stdout.write(buildCredentialCard('admin', password));
  }
}
