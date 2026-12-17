import { del, get, patch as httpPatch, post } from './http';
import type {
  Bookmark,
  BookmarkGroup,
  BookmarkListResult,
  BookmarkTree,
  BookmarkTrashListResult,
  SiteMetadata,
} from '@/types/api';

export interface BookmarkInput {
  url: string;
  title?: string;
  groupId?: string | null;
  icon?: string;
  description?: string;
  tags?: string[];
}

export type BookmarkScope = 'all' | 'ungrouped' | 'group';

export interface BookmarkListOptions {
  scope: BookmarkScope;
  groupId?: string | null;
  q?: string;
  page?: number;
  pageSize?: number;
  cursor?: string;
}

export const bookmarksApi = {
  tree(): Promise<BookmarkTree> {
    return get<BookmarkTree>('/bookmarks/tree');
  },

  list(options: BookmarkListOptions): Promise<BookmarkListResult> {
    return get<BookmarkListResult>('/bookmarks/list', {
      scope: options.scope,
      groupId: options.groupId ?? undefined,
      q: options.q || undefined,
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
    });
  },

  get(id: string): Promise<Bookmark> {
    return get<Bookmark>(`/bookmarks/${id}`);
  },

  search(q: string, limit = 50): Promise<Bookmark[]> {
    return get<Bookmark[]>('/bookmarks/search', { q, limit });
  },

  fetchMetadata(url: string): Promise<SiteMetadata> {
    return post<SiteMetadata>('/bookmarks/fetch', { url });
  },

  create(input: BookmarkInput): Promise<Bookmark> {
    return post<Bookmark>('/bookmarks', {
      url: input.url,
      title: input.title ?? '',
      groupId: input.groupId ?? null,
      icon: input.icon ?? '',
      description: input.description ?? '',
      tags: input.tags ?? [],
    });
  },

  update(id: string, input: Partial<BookmarkInput>, baseUpdatedAt?: number): Promise<Bookmark> {
    return httpPatch<Bookmark>(`/bookmarks/${id}`, {
      ...(input as Record<string, unknown>),
      ...(baseUpdatedAt !== undefined ? { baseUpdatedAt } : {}),
    });
  },

  position(
    id: string,
    input: { groupId: string | null; beforeId?: string | null; afterId?: string | null },
  ): Promise<Bookmark> {
    return httpPatch<Bookmark>(`/bookmarks/${id}/position`, {
      groupId: input.groupId,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  fetchIcon(id: string): Promise<Bookmark> {
    return post<Bookmark>(`/bookmarks/${id}/icon`);
  },

  iconResolveUrl(id: string): string {
    return `/api/bookmarks/${id}/icon`;
  },

  remove(id: string): Promise<void> {
    return del(`/bookmarks/${id}`);
  },

  trash(ids: string[]): Promise<{ trashed: number }> {
    return post<{ trashed: number }>('/bookmarks/trash', { ids });
  },

  trashList(page = 1, pageSize = 50, q = '', cursor?: string): Promise<BookmarkTrashListResult> {
    return get<BookmarkTrashListResult>('/bookmarks/trash', {
      page,
      pageSize,
      q: q || undefined,
      cursor,
    });
  },

  trashCount(): Promise<{ count: number }> {
    return get<{ count: number }>('/bookmarks/trash/count');
  },

  restore(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/bookmarks/trash/restore', { ids });
  },

  purge(ids: string[]): Promise<{ purged: number }> {
    return post<{ purged: number }>('/bookmarks/trash/purge', { ids });
  },

  async emptyTrash(): Promise<{ purged: number }> {
    const response = await fetch('/api/bookmarks/trash', {
      method: 'DELETE',
      credentials: 'include',
    });
    if (!response.ok) throw new Error('清空回收站失败');
    return response.json();
  },

  async importHtml(html: string): Promise<{ groups: number; bookmarks: number; skipped: number }> {
    const response = await fetch('/api/bookmarks/import', {
      method: 'POST',
      credentials: 'include',
      headers: { 'content-type': 'text/html' },
      body: html,
    });
    if (!response.ok) {
      let message = '导入失败，请检查书签文件';
      try {
        const problem = (await response.json()) as { detail?: string; title?: string };
        message = problem.detail || problem.title || message;
      } catch {
        // 保留默认提示
      }
      throw new Error(message);
    }
    return response.json() as Promise<{
      groups: number;
      bookmarks: number;
      skipped: number;
    }>;
  },

  move(ids: string[], groupId: string | null): Promise<{ moved: number }> {
    return post<{ moved: number }>('/bookmarks/move', { ids, groupId });
  },

  reorder(ids: string[], groupId: string | null): Promise<{ moved: number }> {
    return post<{ moved: number }>('/bookmarks/reorder', { ids, groupId });
  },

  async uploadIcon(file: File): Promise<{ file: string }> {
    if (file.size > 512 * 1024) throw new Error('图标不能超过 512KB');
    const data = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => {
        const result = String(reader.result ?? '');
        resolve(result.slice(result.indexOf(',') + 1));
      };
      reader.onerror = () => reject(new Error('读取图标失败'));
      reader.readAsDataURL(file);
    });
    const ext = file.name.split('.').pop()?.toLowerCase() ?? '';
    const fallbackMime: Record<string, string> = {
      png: 'image/png',
      jpg: 'image/jpeg',
      jpeg: 'image/jpeg',
      gif: 'image/gif',
      webp: 'image/webp',
      avif: 'image/avif',
      svg: 'image/svg+xml',
      ico: 'image/x-icon',
    };
    return this.uploadIconData(data, file.type || fallbackMime[ext] || 'image/png');
  },

  uploadIconData(data: string, mime: string): Promise<{ file: string }> {
    return post<{ file: string }>('/bookmarks/icon', { data, mime });
  },

  async exportHtml(): Promise<Blob> {
    const response = await fetch('/api/bookmarks/export', { credentials: 'include' });
    if (!response.ok) throw new Error('导出失败，请稍后重试');
    return response.blob();
  },

  reorderGroups(ids: string[], parentId: string | null): Promise<{ moved: number }> {
    return post<{ moved: number }>('/bookmark-groups/reorder', { ids, parentId });
  },

  createGroup(name: string, parentId?: string | null): Promise<BookmarkGroup> {
    return post<BookmarkGroup>('/bookmark-groups', { name, parentId: parentId ?? null });
  },

  updateGroup(
    id: string,
    patch: { name?: string; parentId?: string | null },
  ): Promise<BookmarkGroup> {
    return httpPatch<BookmarkGroup>(`/bookmark-groups/${id}`, patch);
  },

  removeGroup(id: string): Promise<void> {
    return del(`/bookmark-groups/${id}`);
  },

  removeGroups(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/bookmark-groups/batch/delete', { ids });
  },

  iconUrl(file: string): string {
    return `/api/bookmarks/icons/${file}`;
  },
};

export function hostOf(url: string): string {
  try {
    return new URL(url).hostname.replace(/^www\./, '');
  } catch {
    return url;
  }
}
