import { del, get, post } from './http';
import { xhrUpload } from '@/uploads/xhr';
import type { HostedImage } from '@/types/api';

export interface ImagePage {
  items: HostedImage[];
  total: number;
  page: number;
  pageSize: number;
  nextCursor: string | null;
}

export const imagesApi = {
  counts(): Promise<{ active: number; trash: number }> {
    return get<{ active: number; trash: number }>('/images/counts');
  },

  list(page = 1, pageSize = 60, cursor?: string): Promise<ImagePage> {
    return get<ImagePage>('/images', { page, pageSize, cursor });
  },

  upload(
    file: File,
    title?: string,
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
  ): Promise<HostedImage & { duplicate?: boolean; restored?: boolean }> {
    const form = new FormData();
    form.append('file', file, file.name);
    if (title) form.append('title', title);

    return xhrUpload<HostedImage & { duplicate?: boolean; restored?: boolean }>(
      '/api/images/upload',
      form,
      {
        signal,
        onProgress,
      },
    );
  },

  remove(id: string): Promise<void> {
    return del(`/images/${id}`);
  },

  batchRemove(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/images/batch/delete', { ids });
  },

  trash(page = 1, pageSize = 60, cursor?: string): Promise<ImagePage> {
    return get<ImagePage>('/images/trash', { page, pageSize, cursor });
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
