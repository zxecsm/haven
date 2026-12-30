import { del, get, post, rawClient, type TrackOptions } from './http';
import type { TaskDetail, TaskView } from '@/types/api';

export interface TaskListResult {
  items: TaskView[];
  active: number;
}

export type ThumbnailScope = 'image-host' | 'chat' | 'music' | 'wallpapers' | 'avatars' | 'files';

export const tasksApi = {
  list(options?: TrackOptions): Promise<TaskListResult> {
    return get<TaskListResult>('/tasks', undefined, options);
  },

  get(id: string, options?: TrackOptions): Promise<TaskDetail> {
    return get<TaskDetail>(`/tasks/${id}`, undefined, options);
  },

  cancel(id: string): Promise<TaskView> {
    return post<TaskView>(`/tasks/${id}/cancel`);
  },

  async remove(id: string): Promise<void> {
    await del(`/tasks/${id}`);
  },

  clearFinished(): Promise<{ removed: number }> {
    return rawClient<{ removed: number }>('/tasks/finished', { method: 'DELETE' });
  },

  cleanupLibrary(): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/library/cleanup');
  },

  cleanupPreview(): Promise<{ blobs: number; bytes: number }> {
    return get<{ blobs: number; bytes: number }>('/library/cleanup-preview');
  },

  cleanupLibraryTrash(): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/library/cleanup-trash');
  },

  cleanupThumbnails(scope: ThumbnailScope[]): Promise<{ task: TaskView }> {
    return post<{ task: TaskView }>('/library/cleanup-thumbnails', { scopes: scope });
  },
};
