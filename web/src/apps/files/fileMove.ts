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

/**
 * 规范化绝对 POSIX 路径：解析 . / ..，合并重复斜杠并去掉末尾斜杠（根目录除外）。
 * 空字符串、相对路径或包含控制字符时返回空字符串，调用方据此丢弃无效路径。
 */
export function normalizeFilePath(path: string): string {
  const raw = path.trim();
  if (!raw || !raw.startsWith('/') || /[\0\r\n]/.test(raw)) return '';
  const segments: string[] = [];
  for (const part of raw.split('/')) {
    if (!part || part === '.') continue;
    if (part === '..') {
      segments.pop();
      continue;
    }
    segments.push(part);
  }
  return segments.length === 0 ? '/' : `/${segments.join('/')}`;
}

export function baseNameOfPath(path: string): string {
  const normalized = normalizeFilePath(path);
  if (!normalized || normalized === '/') return '';
  return normalized.slice(normalized.lastIndexOf('/') + 1);
}

export function joinFilePath(base: string, name: string): string {
  const normalizedBase = normalizeFilePath(base);
  const cleanedName = name.trim();
  if (!normalizedBase || !cleanedName || cleanedName.includes('/') || cleanedName === '.' || cleanedName === '..') {
    return '';
  }
  return normalizeFilePath(`${normalizedBase === '/' ? '' : normalizedBase}/${cleanedName}`);
}

/** candidate 是否等于 ancestor 或位于其目录树内 */
export function isPathWithin(ancestor: string, candidate: string): boolean {
  const a = normalizeFilePath(ancestor);
  const c = normalizeFilePath(candidate);
  if (!a || !c) return false;
  if (a === '/') return true;
  return c === a || c.startsWith(`${a}/`);
}

/** 目标路径是否等于或包含源路径：覆盖会删除/替换源数据，前后端都应禁止 */
export function targetContainsSource(target: string, source: string): boolean {
  const t = normalizeFilePath(target);
  const s = normalizeFilePath(source);
  if (!t || !s) return false;
  return isPathWithin(t, s);
}

/** 根目录与系统保留目录不能作为移动来源 */
export function isMovablePath(path: string): boolean {
  const normalized = normalizeFilePath(path);
  return normalized !== '' && normalized !== '/' && normalized !== '/.haven';
}

export function parentDirOf(path: string): string {
  const normalized = normalizeFilePath(path);
  if (!normalized || normalized === '/') return '/';
  const index = normalized.lastIndexOf('/');
  return index <= 0 ? '/' : normalized.slice(0, index);
}

function uniqueTopLevelPaths(paths: string[]): string[] {
  const unique = [...new Set(paths)];
  return unique.filter((path) => !unique.some((other) => other !== path && isPathWithin(other, path)));
}

/**
 * 过滤出实际要移动到 targetDir 的路径：
 * - 规范化路径并去掉重复项、根目录和系统保留目录
 * - 同时选中父目录和子目录时只保留父目录
 * - 不能移动到自身或自己的子目录里
 * - 已经位于目标目录下的项不产生移动
 */
export function normalizeMovePaths(paths: string[], targetDir: string): string[] {
  const target = normalizeFilePath(targetDir);
  if (!target) return [];
  const normalized = paths
    .map((path) => normalizeFilePath(path))
    .filter((path) => isMovablePath(path));
  return uniqueTopLevelPaths(normalized).filter((path) => {
    const targetInsideSource = isPathWithin(path, target);
    return !targetInsideSource && parentDirOf(path) !== target;
  });
}

/**
 * 过滤出实际要复制到 targetDir 的路径：
 * - 与移动不同，复制到当前所在目录是合法的（生成重命名副本）
 * - 不能把目录复制到自身或其子目录里（否则会无限递归）
 */
export function normalizeCopyPaths(paths: string[], targetDir: string): string[] {
  const target = normalizeFilePath(targetDir);
  if (!target) return [];
  const normalized = paths
    .map((path) => normalizeFilePath(path))
    .filter((path) => path !== '' && path !== '/');
  return uniqueTopLevelPaths(normalized).filter((path) => !isPathWithin(path, target));
}

/** 压缩/批量操作前整理路径：去掉根目录、去重并折叠父子重叠项 */
export function normalizeSelectionPaths(paths: string[]): string[] {
  const normalized = paths
    .map((path) => normalizeFilePath(path))
    .filter((path) => path !== '' && path !== '/');
  return uniqueTopLevelPaths(normalized);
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
