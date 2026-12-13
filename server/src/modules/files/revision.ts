/**
 * 用户文件版本号。
 *
 * 任何会改变用户文件树的操作（创建、重命名、移动、删除、上传、解压等）
 * 成功后都调用 `bumpFilesRevision`，搜索快照用版本号判断是否失效，
 * 避免每次都重新扫描。
 */
const revisions = new Map<string, number>();

export function getFilesRevision(userId: string): number {
  return revisions.get(userId) ?? 0;
}

export function bumpFilesRevision(userId: string): void {
  revisions.set(userId, getFilesRevision(userId) + 1);
}
