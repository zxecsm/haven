import { rm } from 'node:fs/promises';

import { appPath, memberFilesRoot } from '../../config/paths.js';
import { sessionRepo } from '../../db/repos/session.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { closeAllUserConnections } from '../../realtime/closeUser.js';
import { logger } from '../../utils/logger.js';
import { isSuperadmin } from '../user/roles.js';
import { libraryService } from '../library/service.js';
import { clearUserAvatarThumbnails, clearUserFileThumbnails } from '../library/thumbnailCleanup.js';
import type { UserRow } from './types.js';

async function removeDir(dir: string): Promise<void> {
  try {
    await rm(dir, { recursive: true, force: true });
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== 'ENOENT') {
      logger.warn({ err: error, path: dir }, '删除用户目录失败');
    }
  }
}

/** 用户私有目录；管理员根目录是 dataDir，绝不能整目录删除 */
async function removeUserDirs(user: UserRow): Promise<void> {
  const dirs = [appPath('uploads', user.id)];

  if (!isSuperadmin(user)) {
    dirs.push(memberFilesRoot(user.id));
  }

  await Promise.all(dirs.map(removeDir));
}

/**
 * 物理删除用户及其数据。
 * 调用方负责权限校验（不能删除自己 / 最后一个管理员等）。
 */
export async function deleteUserAccount(user: UserRow): Promise<void> {
  sessionRepo.deleteByUser(user.id);
  closeAllUserConnections(user.id, 'account deleted');

  // 头像单独移除引用，其余 library ref 会随用户外键级联；blob 由手动清理文件库回收
  await libraryService.removeRef('avatar', user.id).catch(() => undefined);
  await removeUserDirs(user);
  await clearUserFileThumbnails(user.id);
  await clearUserAvatarThumbnails(user.id);

  userRepo.remove(user.id);
  logger.warn({ userId: user.id, username: user.username }, '用户账号已删除');
}
