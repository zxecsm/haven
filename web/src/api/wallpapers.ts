import { del, get, patch as httpPatch, post, put } from './http';
import type { components } from './generated/schema';
import { xhrUpload } from '@/uploads/xhr';
import type { Wallpaper, WallpaperVisibility } from '@/types/api';

type Schemas = components['schemas'];

export type WallpaperType = 'desktop' | 'mobile';
export type WallpaperScope = 'mine' | 'public' | 'favorites' | 'all';

export type WallpaperSlots = Schemas['WallpaperSlots'];
export type WallpaperPage = Schemas['WallpaperPage'];
export type WallpaperCounts = Schemas['WallpaperCounts'];

export const wallpapersApi = {
  counts(): Promise<WallpaperCounts> {
    return get<WallpaperCounts>('/wallpapers/counts');
  },

  list(
    scope: WallpaperScope = 'mine',
    type?: WallpaperType,
    page = 1,
    pageSize = 60,
    cursor?: string,
  ): Promise<WallpaperPage> {
    return get<WallpaperPage>('/wallpapers', { scope, type, page, pageSize, cursor });
  },

  random(type?: WallpaperType): Promise<Wallpaper | null> {
    return get<Wallpaper | null>('/wallpapers/random', { type });
  },

  slots(): Promise<WallpaperSlots> {
    return get<WallpaperSlots>('/wallpapers/slots');
  },

  setSlot(type: WallpaperType, wallpaperId: string | null): Promise<WallpaperSlots> {
    return put<WallpaperSlots>(`/wallpapers/slots/${type}`, { wallpaperId });
  },

  upload(
    file: File,
    type: WallpaperType,
    title: string,
    visibility: WallpaperVisibility = 'private',
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
  ): Promise<Wallpaper & { duplicate?: boolean; restored?: boolean }> {
    const form = new FormData();
    form.append('file', file, file.name);
    form.append('type', type);
    form.append('title', title);
    form.append('visibility', visibility);

    return xhrUpload<Wallpaper & { duplicate?: boolean; restored?: boolean }>(
      '/api/wallpapers/upload',
      form,
      {
        signal,
        onProgress,
      },
    );
  },

  update(
    id: string,
    input: { title?: string; type?: WallpaperType; visibility?: WallpaperVisibility },
  ): Promise<Wallpaper> {
    return httpPatch<Wallpaper>(`/wallpapers/${id}`, input);
  },

  favorite(id: string, favorite: boolean): Promise<{ wallpaper: Wallpaper; copied: boolean }> {
    return post<{ wallpaper: Wallpaper; copied: boolean }>(`/wallpapers/${id}/favorite`, {
      favorite,
    });
  },

  copy(id: string): Promise<{ wallpaper: Wallpaper; duplicate: boolean; restored?: boolean }> {
    return post<{ wallpaper: Wallpaper; duplicate: boolean; restored?: boolean }>(
      `/wallpapers/${id}/copy`,
    );
  },

  remove(id: string): Promise<void> {
    return del(`/wallpapers/${id}`);
  },

  batchFavorite(ids: string[], favorite: boolean): Promise<{ updated: number; copied: number }> {
    return post<{ updated: number; copied: number }>('/wallpapers/batch/favorite', {
      ids,
      favorite,
    });
  },

  batchRemove(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/wallpapers/batch/delete', { ids });
  },

  trash(page = 1, pageSize = 60, cursor?: string): Promise<WallpaperPage> {
    return get<WallpaperPage>('/wallpapers/trash', { page, pageSize, cursor });
  },

  restore(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/wallpapers/trash/restore', { ids });
  },

  purge(ids: string[]): Promise<{ purged: number }> {
    return post<{ purged: number }>('/wallpapers/trash/purge', { ids });
  },

  emptyTrash(): Promise<{ purged: number }> {
    return del<{ purged: number }>('/wallpapers/trash');
  },

  batchVisibility(
    ids: string[],
    visibility: WallpaperVisibility,
  ): Promise<{ updated: number; skipped: number }> {
    return post<{ updated: number; skipped: number }>('/wallpapers/batch/visibility', {
      ids,
      visibility,
    });
  },

  url(id: string): string {
    return `/api/wallpapers/file/${id}`;
  },
};
