import { del, get, patch, post, put } from './http';
import type { components } from './generated/schema';
import { useAuthStore } from '@/stores/auth';
import type {
  BookmarkHistoryEntry,
  SearchEngine,
  SearchEngineListResult,
  SearchHistoryEntry,
} from '@/types/api';

type Schemas = components['schemas'];

export type SearchEngineInput = Schemas['SearchEngineInput'];
export type SearchEngineUpdateInput = Schemas['SearchEngineUpdateRequest'];

export const searchApi = {
  engines(): Promise<SearchEngineListResult> {
    return get<SearchEngineListResult>('/search/engines');
  },

  createEngine(input: SearchEngineInput): Promise<SearchEngine> {
    return post<SearchEngine>('/search/engines', { ...input });
  },

  updateEngine(id: string, input: SearchEngineUpdateInput): Promise<SearchEngine> {
    return patch<SearchEngine>(`/search/engines/${id}`, { ...input });
  },

  deleteEngine(id: string, expectedUpdatedAt?: number): Promise<void> {
    const query =
      expectedUpdatedAt && expectedUpdatedAt > 0
        ? `?expectedUpdatedAt=${encodeURIComponent(String(expectedUpdatedAt))}`
        : '';
    return del(`/search/engines/${id}${query}`);
  },

  setCurrentEngine(engineId: string): Promise<{ engineId: string }> {
    return put<{ engineId: string }>('/search/current-engine', { engineId }, { silent: true });
  },

  async uploadIcon(file: File): Promise<string> {
    const limit = useAuthStore().runtimeLimits.bookmarkIconMaxBytes;
    if (file.size > limit) throw new Error(`图标不能超过 ${Math.floor(limit / 1024)}KB`);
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
    const result = await post<{ file: string }>('/search/icons', {
      data,
      mime: file.type || fallbackMime[ext] || 'image/png',
    });
    return result.file;
  },

  fetchIcon(url: string): Promise<{ file: string; preview: string }> {
    return post<{ file: string; preview?: string }>('/search/icons/fetch', { url }).then(
      (result) => ({ file: result.file, preview: result.preview ?? '' }),
    );
  },

  iconUrl(file: string): string {
    return `/api/search/icons/${file}`;
  },

  history(limit?: number): Promise<{ items: SearchHistoryEntry[] }> {
    return get<{ items: SearchHistoryEntry[] }>(
      '/search/history',
      limit === undefined ? undefined : { limit },
    );
  },

  recordHistory(query: string, engineId: string): Promise<void> {
    return post('/search/history', { query, engineId }, { silent: true });
  },

  /** 记录直接打开的网址：不关联搜索引擎，历史里显示「直接访问」 */
  recordVisit(url: string): Promise<void> {
    return post('/search/history', { query: url, kind: 'url' }, { silent: true });
  },

  clearHistory(): Promise<void> {
    return del('/search/history');
  },

  bookmarkHistory(limit = 8): Promise<{ items: BookmarkHistoryEntry[] }> {
    return get<{ items: BookmarkHistoryEntry[] }>('/search/bookmark-history', { limit });
  },

  recordBookmarkOpen(bookmarkId: string): Promise<void> {
    return post('/search/bookmark-history', { bookmarkId }, { silent: true });
  },

  clearBookmarkHistory(): Promise<void> {
    return del('/search/bookmark-history');
  },
};
