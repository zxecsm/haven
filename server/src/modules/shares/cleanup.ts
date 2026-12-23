import { transaction } from '../../db/client.js';
import { shareRepo, type ShareKind } from '../../db/repos/share.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { nowMs } from '../../utils/time.js';

/** 目标被删除 / 移入回收站时，同步取消相关分享 */
export function revokeSharesForTarget(userId: string, kind: ShareKind, targetId: string): number {
  const removed = shareRepo.removeByTarget(userId, kind, targetId, nowMs());
  if (removed > 0) publishToUser(userId, 'shares', { type: 'shares' });
  return removed;
}

/** 批量取消多个目标的分享，只广播一次 */
export function revokeSharesForTargets(
  userId: string,
  kind: ShareKind,
  targetIds: string[],
): number {
  const removed = shareRepo.removeByTargets(userId, kind, targetIds, nowMs());
  if (removed > 0) publishToUser(userId, 'shares', { type: 'shares' });
  return removed;
}

function isSameOrInside(path: string, changed: string): boolean {
  return path === changed || (changed !== '/' && path.startsWith(`${changed}/`));
}

/** 文件/目录被改名、移动、回收或删除时，撤销指向旧路径及其子路径的分享 */
export function revokeFileSharesForPaths(userId: string, paths: string[]): number {
  const changed = [...new Set(paths.filter(Boolean))];
  if (changed.length === 0) return 0;

  const targets = shareRepo.listActiveFileTargets(userId);
  if (targets.length === 0) return 0;

  const now = nowMs();
  const removed = transaction(() => {
    let count = 0;
    for (const row of targets) {
      if (!changed.some((path) => isSameOrInside(row.target_id, path))) continue;
      count += shareRepo.remove(userId, row.id, now);
    }
    return count;
  });
  if (removed > 0) publishToUser(userId, 'shares', { type: 'shares' });
  return removed;
}
