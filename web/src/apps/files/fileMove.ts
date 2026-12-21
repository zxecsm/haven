import { ref } from 'vue';

export interface FileMoveRequest {
  paths: string[];
  targetPath: string;
  targetName: string;
}

export interface PendingFileMove {
  paths: string[];
  to: string;
}

/** 根目录与系统保留目录不能作为移动来源 */
export function isMovablePath(path: string): boolean {
  return path !== '/' && path !== '/.h_config' && path !== '/.h_trash';
}

export function parentDirOf(path: string): string {
  if (path === '/') return '/';
  const index = path.lastIndexOf('/');
  return index <= 0 ? '/' : path.slice(0, index);
}

/**
 * 过滤出实际要移动到 targetDir 的路径：
 * - 去掉重复项、根目录和系统保留目录
 * - 同时选中父目录和子目录时只保留父目录
 * - 不能移动到自身或自己的子目录里
 * - 已经位于目标目录下的项不产生移动
 */
export function normalizeMovePaths(paths: string[], targetDir: string): string[] {
  if (!targetDir.startsWith('/')) return [];
  const unique = [...new Set(paths.filter((path) => path.startsWith('/') && isMovablePath(path)))];
  const topLevel = unique.filter(
    (path) => !unique.some((other) => other !== path && path.startsWith(`${other}/`)),
  );
  return topLevel.filter((path) => {
    const targetInsideSource = targetDir === path || targetDir.startsWith(`${path}/`);
    return !targetInsideSource && parentDirOf(path) !== targetDir;
  });
}

/** 任务只返回 id，提交时记下来源和目标，供目录树 / 文件列表在完成后同步界面 */
const pendingMoves = new Map<string, PendingFileMove>();
const MAX_PENDING_MOVES = 200;

/**
 * 登记变化时通知任务监听器重新检查：
 * 任务可能在接口响应之前就已完成，此时监听器第一次看到它时还没有移动信息。
 */
export const pendingMoveVersion = ref(0);

export function rememberPendingMove(taskId: string, paths: string[], to: string): void {
  pendingMoves.set(taskId, { paths: [...paths], to });
  while (pendingMoves.size > MAX_PENDING_MOVES) {
    const oldest = pendingMoves.keys().next().value;
    if (oldest === undefined) break;
    pendingMoves.delete(oldest);
  }
  pendingMoveVersion.value += 1;
}

export function pendingMoveFor(taskId: string): PendingFileMove | undefined {
  return pendingMoves.get(taskId);
}
