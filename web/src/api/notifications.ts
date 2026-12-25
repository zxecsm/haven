import { del, get, post, put } from './http';
import type { components } from './generated/schema';
import type {
  ForwardTestResult,
  NotificationList,
  NotificationSettings,
} from '@/types/api';

type Schemas = components['schemas'];

export type NotificationSettingsInput = Schemas['NotificationSettingsInput'];
export type NotificationUpdatedResponse = Schemas['NotificationUpdatedResponse'];
export type NotificationUnreadResponse = Schemas['NotificationUnreadResponse'];
export type NotificationTokenResponse = Schemas['NotificationTokenResponse'];
export type NotificationForwardTestInput = Schemas['NotificationForwardPatch'];

export const notificationsApi = {
  list(limit = 30, cursor?: string): Promise<NotificationList> {
    return get<NotificationList>('/notifications', cursor ? { limit, cursor } : { limit });
  },

  unread(): Promise<number> {
    return get<NotificationUnreadResponse>('/notifications/unread').then((result) => result.count);
  },

  read(id: string): Promise<NotificationUpdatedResponse> {
    return post<NotificationUpdatedResponse>(`/notifications/${id}/read`, undefined, {
      silent: true,
    });
  },

  readAll(): Promise<NotificationUpdatedResponse> {
    return post<NotificationUpdatedResponse>('/notifications/read-all', undefined, {
      silent: true,
    });
  },

  readKind(kind: string): Promise<NotificationUpdatedResponse> {
    return post<NotificationUpdatedResponse>('/notifications/read-kind', { kind }, { silent: true });
  },

  readRef(kind: string, refId: string): Promise<NotificationUpdatedResponse> {
    return post<NotificationUpdatedResponse>(
      '/notifications/read-ref',
      { kind, refId },
      { silent: true },
    );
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

  saveSettings(input: NotificationSettingsInput): Promise<NotificationSettings> {
    return put<NotificationSettings>('/notifications/settings', input);
  },

  rotateReceiveToken(): Promise<NotificationTokenResponse> {
    return post<NotificationTokenResponse>('/notifications/settings/receive/rotate');
  },

  testForward(input: NotificationForwardTestInput): Promise<ForwardTestResult> {
    return post<ForwardTestResult>('/notifications/forward/test', input);
  },
};
