import type { FileEntry } from '@/types/api';

export type DirSnapshot = {
  entries: FileEntry[];
  total: number;
  counts: { dirs: number; files: number };
  nextCursor: string | null;
  scrollTop: number;
};

/**
 * 目录列表快照。放在模块作用域里，FileBrowser 卸载后重挂载时仍能复用，
 * 避免从文件编辑页返回时先闪一下骨架屏。
 */
export const dirSnapshots = new Map<string, DirSnapshot>();
