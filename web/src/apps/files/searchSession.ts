import { reactive } from 'vue';

import type { FileEntry } from '@/types/api';

export type FileSortKey = 'name' | 'size' | 'mtime' | 'ctime';

/**
 * 每个目录标签页独立的一份搜索 / 排序会话。
 *
 * 文件管理器同一时间只挂载当前标签的 FileBrowser，切走时组件会卸载；
 * 会话放在组件外面，切回来时可以直接重新绑定，正在进行的搜索任务也能继续接上。
 */
export interface TabSearchSession {
  tabId: string;
  /** 这份会话当前绑定的目录；标签内换目录时会清空搜索并更新 */
  boundPath: string;

  query: string;
  results: FileEntry[];
  searching: boolean;
  cancelled: boolean;
  scanTaskId: string | null;
  snapshotId: string | null;
  total: number;
  loadedRows: number;
  hasMore: boolean;
  stale: boolean;
  truncated: boolean;
  builtAt: number;
  root: string;
  searchScrollTop: number;

  sortKey: FileSortKey;
  sortDir: 1 | -1;

  /** 递增用于作废在途请求（组件卸载后旧回调仍会检查） */
  pageToken: number;
  scanToken: number;
}

const sessions = new Map<string, TabSearchSession>();

export function getTabSearchSession(tabId: string): TabSearchSession {
  const existing = sessions.get(tabId);
  if (existing) return existing;

  const session = reactive<TabSearchSession>({
    tabId,
    boundPath: '',
    query: '',
    results: [],
    searching: false,
    cancelled: false,
    scanTaskId: null,
    snapshotId: null,
    total: 0,
    loadedRows: 0,
    hasMore: false,
    stale: false,
    truncated: false,
    builtAt: 0,
    root: '',
    searchScrollTop: 0,
    sortKey: 'name',
    sortDir: 1,
    pageToken: 0,
    scanToken: 0,
  });
  sessions.set(tabId, session);
  return session;
}

/** 清空一个会话的搜索状态，并作废它身上所有在途回调 */
export function resetTabSearchSession(session: TabSearchSession): void {
  session.pageToken += 1;
  session.query = '';
  session.results = [];
  session.searching = false;
  session.cancelled = false;
  session.scanTaskId = null;
  session.snapshotId = null;
  session.total = 0;
  session.loadedRows = 0;
  session.hasMore = false;
  session.stale = false;
  session.truncated = false;
  session.builtAt = 0;
  session.root = '';
  session.searchScrollTop = 0;
}

/** 标签关闭或从文件标签跳去别的目录时丢弃整个会话 */
export function dropTabSearchSession(tabId: string): void {
  const session = sessions.get(tabId);
  if (!session) return;
  session.pageToken += 1;
  session.searching = false;
  session.scanTaskId = null;
  sessions.delete(tabId);
}
