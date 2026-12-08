import { del, get, post } from './http';
import { xhrUpload } from '@/uploads/xhr';
import type { HostedImage } from '@/types/api';

export interface ImagePage {
  items: HostedImage[];
  total: number;
  page: number;
  pageSize: number;
}

export const imagesApi = {
  list(page = 1, pageSize = 60): Promise<ImagePage> {
    return get<ImagePage>('/images', { page, pageSize });
  },

  upload(
    file: File,
    title?: string,
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
  ): Promise<HostedImage & { duplicate?: boolean }> {
    const form = new FormData();
    form.append('file', file, file.name);
    if (title) form.append('title', title);

    return xhrUpload<HostedImage & { duplicate?: boolean }>('/api/images/upload', form, {
      signal,
      onProgress,
    });
  },

  remove(id: string): Promise<void> {
    return del(`/images/${id}`);
  },

  batchRemove(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/images/batch/delete', { ids });
  },

  trash(page = 1, pageSize = 60): Promise<ImagePage> {
    return get<ImagePage>('/images/trash', { page, pageSize });
  },

  restore(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/images/trash/restore', { ids });
  },

  purge(ids: string[]): Promise<{ purged: number }> {
    return post<{ purged: number }>('/images/trash/purge', { ids });
  },

  emptyTrash(): Promise<{ purged: number }> {
    return del<{ purged: number }>('/images/trash');
  },
};
