import { shareRepo, type ShareKind } from '../../db/repos/share.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { nowMs } from '../../utils/time.js';

/** 目标被删除 / 移入回收站时，同步取消相关分享 */
export function revokeSharesForTarget(userId: string, kind: ShareKind, targetId: string): number {
  const removed = shareRepo.removeByTarget(userId, kind, targetId, nowMs());
  if (removed > 0) publishToUser(userId, 'shares', { type: 'shares' });
  return removed;
}
