import type { StateEffect } from '@codemirror/state';

/**
 * 文件管理器的标签页同一时间只挂载当前标签的内容，
 * 切到别的标签页时列表 / 编辑器会被卸载。这里按标签记住浏览位置，
 * 切回来时还原，避免列表和编辑内容跳回顶部。
 *
 * 只保存在内存里，条目按上限裁剪，长期使用也不会无限增长。
 */

export interface EditorMemory {
  path: string;
  /** EditorView.scrollSnapshot() 的结果，重新创建编辑器时传给 scrollTo */
  scroll: StateEffect<unknown>;
  /** 光标选区，重新创建编辑器时使用 */
  anchor: number;
  head: number;
}

const MAX_DIR_ENTRIES = 200;
const MAX_EDITOR_ENTRIES = 100;

const dirScroll = new Map<string, number>();
const editorMemories = new Map<string, EditorMemory>();

function dirKey(tabId: string, path: string): string {
  return `${tabId}\u0000${path}`;
}

function trim(map: Map<string, unknown>, limit: number): void {
  while (map.size > limit) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) return;
    map.delete(oldest);
  }
}

/** 记录某个标签页在某个目录里的滚动位置（同一标签里前进/后退也用它还原） */
export function rememberDirScroll(tabId: string, path: string, top: number): void {
  if (!tabId || !path) return;
  dirScroll.set(dirKey(tabId, path), Math.max(0, top));
  trim(dirScroll, MAX_DIR_ENTRIES);
}

export function recallDirScroll(tabId: string, path: string): number | undefined {
  return dirScroll.get(dirKey(tabId, path));
}

/** 记录某个标签页里编辑器的滚动位置和光标 */
export function rememberEditorMemory(tabId: string, memory: EditorMemory): void {
  if (!tabId) return;
  editorMemories.set(tabId, memory);
  trim(editorMemories, MAX_EDITOR_ENTRIES);
}

export function recallEditorMemory(tabId: string): EditorMemory | undefined {
  return editorMemories.get(tabId);
}
