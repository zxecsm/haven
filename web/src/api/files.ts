import { del, get, patch as httpPatch, post, rawClient } from './http';
import { sharesApi } from './shares';
import type {
  FileEntry,
  FileFavorite,
  FileHistoryEntry,
  FileListResult,
  FileRevision,
  FileRevisionDetail,
  FileShare,
  FileTextResult,
  SearchPageResult,
  SearchScanResponse,
  ShareItem,
  TaskView,
  TrashListResult,
} from '@/types/api';

export type FileConflict = 'error' | 'overwrite' | 'rename';

/** 把统一分享记录转成文件管理器使用的分享视图 */
function toFileShare(item: ShareItem): FileShare {
  return {
    id: item.id,
    path: item.target,
    name: item.title,
    kind: item.kind === 'dir' ? 'dir' : 'file',
    token: item.token,
    url: item.url,
    directUrl:
      item.kind === 'file' && !item.hasPassword ? `/api/public/shares/${item.token}/download` : '',
    expiresAt: item.expiresAt,
    createdAt: item.createdAt,
    lastAccessAt: item.lastAccessAt,
    downloads: item.downloads,
  };
}

export interface FileListOptions {
  page?: number;
  pageSize?: number;
  cursor?: string;
  sort?: 'name' | 'size' | 'mtime' | 'ctime';
  dir?: 'asc' | 'desc';
  q?: string;
  showHidden?: boolean;
}

export interface FileTreeEntry {
  name: string;
  path: string;
  kind: 'dir' | 'file';
  /** 目录是否至少有一个可见子项；老接口 / 非目录可能没有 */
  hasChildren?: boolean;
}

export interface FileTreePage {
  items: FileTreeEntry[];
  nextCursor: string | null;
}

export const filesApi = {
  list(path: string, options: FileListOptions = {}): Promise<FileListResult> {
    return get<FileListResult>('/files/list', {
      path,
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
      sort: options.sort,
      dir: options.dir,
      q: options.q,
      showHidden: options.showHidden ? 1 : 0,
    });
  },

  exists(path: string, names: string[]): Promise<string[]> {
    return post<{ existing: string[] }>('/files/exists', { path, names }).then(
      (result) => result.existing,
    );
  },

  tree(
    path: string,
    includeFiles = false,
  ): Promise<Array<{ name: string; path: string; kind: 'dir' | 'file' }>> {
    return get<Array<{ name: string; path: string; kind: 'dir' | 'file' }>>('/files/tree', {
      path,
      includeFiles: includeFiles ? 1 : undefined,
    });
  },

  /** 目录树分页：传 limit 时服务端返回游标页，供大目录按节点续页 */
  treePage(
    path: string,
    options: { includeFiles?: boolean; limit?: number; cursor?: string } = {},
  ): Promise<FileTreePage> {
    return get<FileTreePage>('/files/tree', {
      path,
      includeFiles: options.includeFiles ? 1 : undefined,
      limit: options.limit,
      cursor: options.cursor,
    });
  },

  complete(path: string): Promise<Array<{ name: string; path: string; kind: 'dir' | 'file' }>> {
    return get<{ items: Array<{ name: string; path: string; kind: 'dir' | 'file' }> }>(
      '/files/complete',
      { path },
    ).then((result) => result.items);
  },

  stat(path: string): Promise<FileEntry> {
    return get<FileEntry>('/files/stat', { path });
  },

  /** 启动搜索快照扫描；命中缓存时直接返回 snapshot，否则返回可取消的任务 */
  startSearchScan(
    path: string,
    options?: { deep?: boolean; force?: boolean },
  ): Promise<SearchScanResponse> {
    return post<SearchScanResponse>('/files/search/scan', {
      path,
      deep: options?.deep !== false,
      force: options?.force === true,
    });
  },

  /** 在搜索快照上分页查询 */
  searchPage(
    snapshotId: string,
    options: {
      q: string;
      offset?: number;
      limit?: number;
      sort?: 'name' | 'size' | 'mtime' | 'ctime';
      dir?: 'asc' | 'desc';
      showHidden?: boolean;
    },
  ): Promise<SearchPageResult> {
    return get<SearchPageResult>('/files/search/page', {
      snapshotId,
      q: options.q,
      offset: options.offset,
      limit: options.limit,
      sort: options.sort,
      dir: options.dir,
      showHidden: options.showHidden ? 1 : 0,
    });
  },

  readText(path: string): Promise<FileTextResult> {
    return get<FileTextResult>('/files/text', { path });
  },

  writeText(path: string, content: string): Promise<{ mtime: number; size: number }> {
    return rawClient<{ mtime: number; size: number }>('/files/text', {
      method: 'PUT',
      body: { path, content },
    });
  },

  createDir(path: string, name: string): Promise<FileEntry> {
    return post<FileEntry>('/files/dir', { path, name });
  },

  createFile(path: string, name: string, content = ''): Promise<FileEntry> {
    return post<FileEntry>('/files/file', { path, name, content });
  },

  rename(path: string, name: string): Promise<FileEntry> {
    return httpPatch<FileEntry>('/files/rename', { path, name });
  },

  move(paths: string[], to: string, conflict: FileConflict = 'error'): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/move', { paths, to, conflict });
  },

  copy(paths: string[], to: string, conflict: FileConflict = 'error'): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/copy', { paths, to, conflict });
  },

  directorySizeTask(path: string): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/size', { path });
  },

  setMode(paths: string[], mode: string, recursive = false): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/mode', { paths, mode, recursive });
  },

  setOwner(
    paths: string[],
    uid: number,
    gid: number,
    recursive = false,
  ): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/chown', { paths, uid, gid, recursive });
  },

  zip(paths: string[], dest: string, name: string): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/zip', { paths, dest, name });
  },

  unzip(path: string, dest?: string): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/unzip', { path, dest });
  },

  offline(url: string, path: string, name?: string): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/offline', { url, path, name });
  },

  favorites(): Promise<FileFavorite[]> {
    return get<{ items: FileFavorite[] }>('/files/favorites').then((result) => result.items);
  },

  toggleFavorite(path: string): Promise<{ favorited: boolean }> {
    return post<{ favorited: boolean }>('/files/favorites', { path });
  },

  removeFavorites(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/files/favorites/batch/delete', { ids });
  },

  clearFavorites(): Promise<{ removed: number }> {
    return del<{ removed: number }>('/files/favorites');
  },

  history(): Promise<FileHistoryEntry[]> {
    return get<{ items: FileHistoryEntry[] }>('/files/history').then((result) => result.items);
  },

  recordHistory(path: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/files/history', { path }, { silent: true });
  },

  removeHistory(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/files/history/batch/delete', { ids });
  },

  clearHistory(): Promise<void> {
    return del('/files/history');
  },

  draft(path: string): Promise<{ content: string; size: number; updatedAt: number } | null> {
    return get<{ content: string; size: number; updatedAt: number } | null>(
      '/files/draft',
      { path },
      { silent: true },
    );
  },

  saveDraft(
    path: string,
    content: string,
    options: { keepalive?: boolean; signal?: AbortSignal } = {},
  ): Promise<{ savedAt: number }> {
    return rawClient<{ savedAt: number }>(
      '/files/draft',
      {
        method: 'PUT',
        body: { path, content },
        ...(options.keepalive ? { keepalive: true } : {}),
        ...(options.signal ? { signal: options.signal } : {}),
      },
      { silent: true },
    );
  },

  removeDraft(path: string): Promise<void> {
    return rawClient<void>('/files/draft', { method: 'DELETE', query: { path } }, { silent: true });
  },

  revisions(path: string): Promise<FileRevision[]> {
    return get<{ items: FileRevision[] }>('/files/revisions', { path }).then(
      (result) => result.items,
    );
  },

  revision(id: string): Promise<FileRevisionDetail> {
    return get<FileRevisionDetail>(`/files/revisions/${id}`);
  },

  clearRevisions(path: string): Promise<{ removed: number }> {
    return rawClient<{ removed: number }>('/files/revisions', {
      method: 'DELETE',
      query: { path },
    });
  },

  cleanupRevisions(): Promise<{ removed: number }> {
    return post<{ removed: number }>('/files/revisions/cleanup');
  },

  async shares(): Promise<FileShare[]> {
    const first = await sharesApi.list({ kind: 'file', page: 1, pageSize: 100 });
    const rows: ShareItem[] = [...first.items];
    const pages = Math.ceil(first.total / 100);
    for (let page = 2; page <= pages; page += 1) {
      const next = await sharesApi.list({ kind: 'file', page, pageSize: 100 });
      rows.push(...next.items);
    }
    return rows.map(toFileShare);
  },

  createShare(path: string, expiresHours: number | null, password?: string): Promise<FileShare> {
    return sharesApi
      .create({ kind: 'file', target: path, expiresHours, password })
      .then(toFileShare);
  },

  revokeShare(id: string): Promise<void> {
    return sharesApi.revoke(id);
  },

  importMedia(input: {
    path: string;
    kind: 'music' | 'wallpaper';
    recursive: boolean;
    visibility: 'private' | 'public';
    wallpaperType: 'auto' | 'desktop' | 'mobile';
    playlistId?: string;
    keepOriginal: boolean;
  }): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/import-media', input);
  },

  /** 移入回收站（任务） */
  trash(paths: string[]): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/trash', { paths });
  },

  /** 直接删除，不经过回收站（任务） */
  remove(paths: string[]): Promise<{ task: TaskView }> {
    return rawClient<{ task: TaskView }>('/files', { method: 'DELETE', body: { paths } });
  },

  trashCount(): Promise<{ total: number }> {
    return get<{ total: number }>('/files/trash/count', undefined, { silent: true });
  },

  trashList(page = 1, pageSize = 50, cursor?: string): Promise<TrashListResult> {
    return get<TrashListResult>('/files/trash', { page, pageSize, cursor });
  },

  restore(id: string, conflict: FileConflict = 'error'): Promise<{ path: string }> {
    return post<{ path: string }>('/files/trash/restore', { id, conflict });
  },

  /** 批量恢复（任务） */
  restoreMany(ids: string[], conflict: FileConflict = 'rename'): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/trash/restore-batch', { ids, conflict });
  },

  purge(id: string): Promise<void> {
    return del(`/files/trash/${id}`);
  },

  /** 批量彻底删除（任务） */
  purgeMany(ids: string[]): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/files/trash/purge', { ids });
  },

  emptyTrash(): Promise<{ task: TaskView }> {
    return rawClient<{ task: TaskView }>('/files/trash', { method: 'DELETE' });
  },

  thumbUrl(path: string, mtime: number): string {
    return `/api/files/thumb?${new URLSearchParams({ path, v: String(mtime) }).toString()}`;
  },

  rawUrl(path: string, download = false): string {
    const query = new URLSearchParams({ path });
    if (download) query.set('download', '1');
    return `/api/files/raw?${query.toString()}`;
  },

  downloadUrl(path: string): string {
    return `/api/files/download?${new URLSearchParams({ path }).toString()}`;
  },
};

// 上传统一走断点续传接口，老的多部分上传已删除
export { uploadFiles } from './uploads';
export type { UploadProgress } from './uploads';
