import { del, get, post, put } from './http';
import type {
  ForwardTestResult,
  NotificationForwardConfig,
  NotificationList,
  NotificationSettings,
} from '@/types/api';

export const notificationsApi = {
  list(limit = 30, cursor?: string): Promise<NotificationList> {
    return get<NotificationList>('/notifications', cursor ? { limit, cursor } : { limit });
  },

  unread(): Promise<number> {
    return get<{ count: number }>('/notifications/unread').then((result) => result.count);
  },

  read(id: string): Promise<{ updated: number }> {
    return post(`/notifications/${id}/read`, undefined, { silent: true });
  },

  readAll(): Promise<{ updated: number }> {
    return post('/notifications/read-all', undefined, { silent: true });
  },

  readKind(kind: string): Promise<{ updated: number }> {
    return post('/notifications/read-kind', { kind }, { silent: true });
  },

  readRef(kind: string, refId: string): Promise<{ updated: number }> {
    return post('/notifications/read-ref', { kind, refId }, { silent: true });
  },

  remove(id: string): Promise<void> {
    return del(`/notifications/${id}`);
  },

  clear(): Promise<void> {
    return del('/notifications');
  },

  settings(): Promise<NotificationSettings> {
    return get<NotificationSettings>('/notifications/settings');
  },

  saveSettings(input: {
    forward?: Partial<NotificationForwardConfig>;
    receive?: { enabled?: boolean };
  }): Promise<NotificationSettings> {
    return put<NotificationSettings>('/notifications/settings', input);
  },

  rotateReceiveToken(): Promise<{ token: string }> {
    return post<{ token: string }>('/notifications/settings/receive/rotate');
  },

  testForward(input: Partial<NotificationForwardConfig>): Promise<ForwardTestResult> {
    return post<ForwardTestResult>('/notifications/forward/test', input);
  },
};
