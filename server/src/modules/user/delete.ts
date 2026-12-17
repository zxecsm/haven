import { rm } from 'node:fs/promises';

import { appPath, memberFilesRoot } from '../../config/paths.js';
import { db, transaction } from '../../db/client.js';
import { libraryRefRepo } from '../../db/repos/library.repo.js';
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
  // 先停用并断开会话，阻止删除期间重新登录或新建数据；用户行删除失败时仍保留可恢复状态
  if (!isSuperadmin(user)) userRepo.setStatus(user.id, 'disabled');
  sessionRepo.deleteByUser(user.id);
  closeAllUserConnections(user.id, 'account deleted');

  // 记录该用户的全部文件库引用：删除用户后 ref 会随外键级联消失，需要手动回收 blob
  const userRefHashes = (
    db
      .prepare('SELECT DISTINCT blob_hash FROM library_ref WHERE user_id = ?')
      .all(user.id) as Array<{ blob_hash: string }>
  ).map((row) => row.blob_hash);

  // 先删数据库行（外键级联引用），失败时用户目录和文件仍完整保留
  userRepo.remove(user.id);

  // 用户删除后可能留下没有任何活跃成员的会话（例如文件传输助手 / 只有自己退出的群），
  // 这些会话的消息和头像对任何人都不可访问，及时清掉，避免文件库留下无法回收的幽灵文件。
  const orphanConversations = db
    .prepare(
      `SELECT c.id, c.avatar FROM chat_conversation c
       WHERE NOT EXISTS (
         SELECT 1 FROM chat_member cm
         WHERE cm.conversation_id = c.id AND cm.left_at IS NULL
       )`,
    )
    .all() as Array<{ id: string; avatar: string }>;
  const attachmentKeys = new Set<string>();
  if (orphanConversations.length > 0) {
    const contentsQuery = db.prepare(
      `SELECT DISTINCT content FROM chat_message
       WHERE conversation_id = ? AND type NOT IN ('text', 'system')`,
    );
    const deleteConversation = db.prepare('DELETE FROM chat_conversation WHERE id = ?');
    transaction(() => {
      for (const conversation of orphanConversations) {
        if (conversation.avatar) attachmentKeys.add(conversation.avatar);
        for (const row of contentsQuery.all(conversation.id) as Array<{ content: string }>) {
          attachmentKeys.add(row.content);
        }
        deleteConversation.run(conversation.id);
      }
    });
  }

  await removeUserDirs(user);
  await clearUserFileThumbnails(user.id);
  await clearUserAvatarThumbnails(user.id);

  const referenceQuery = db.prepare(
    `SELECT 1 FROM chat_message
       WHERE type NOT IN ('text', 'system') AND content = ?
     UNION ALL
     SELECT 1 FROM chat_conversation WHERE avatar = ?
     LIMIT 1`,
  );
  for (const key of attachmentKeys) {
    if (!libraryService.isBlobHash(key)) continue;
    if (referenceQuery.get(key, key)) continue;
    libraryRefRepo.removeByBlob('chat', key);
    await libraryService.gcBlob(key).catch(() => undefined);
  }

  // 用户级联删除后，回收不再被任何业务数据引用的文件库 blob
  for (const hash of new Set([...userRefHashes, ...attachmentKeys])) {
    if (!libraryService.isBlobHash(hash)) continue;
    await libraryService.gcBlob(hash).catch(() => undefined);
  }

  logger.warn({ userId: user.id, username: user.username }, '用户账号已删除');
}
