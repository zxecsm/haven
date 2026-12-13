import { del, get, post, patch, put, rawClient, type TrackOptions } from './http';
import type {
  AdminConfig,
  AdminLogResult,
  AdminLogStats,
  AdminUser,
  AdminUserList,
  AdminRuntimeInfo,
  SystemOverview,
  UserSession,
} from '@/types/api';

export interface AdminUserQuery {
  q?: string;
  status?: 'active' | 'disabled';
  role?: 'superadmin' | 'admin' | 'member';
  page?: number;
  pageSize?: number;
  cursor?: string;
}

export interface AdminLogQuery {
  after?: number;
  before?: number;
  levels?: string[];
  q?: string;
  limit?: number;
}

export const adminApi = {
  overview(): Promise<SystemOverview> {
    return get<SystemOverview>('/admin/overview');
  },

  users(query: AdminUserQuery = {}): Promise<AdminUserList> {
    return get<AdminUserList>('/admin/users', {
      q: query.q,
      status: query.status,
      role: query.role,
      page: query.page ?? 1,
      pageSize: query.pageSize ?? 20,
      cursor: query.cursor,
    });
  },

  createUser(input: {
    username: string;
    displayName?: string;
    password: string;
    role?: 'admin' | 'member';
  }): Promise<AdminUser> {
    return post<AdminUser>('/admin/users', input);
  },

  setUserStatus(id: string, status: 'active' | 'disabled'): Promise<{ ok: boolean }> {
    return patch(`/admin/users/${id}/status`, { status });
  },

  setUserRole(id: string, role: 'admin' | 'member'): Promise<AdminUser> {
    return patch<AdminUser>(`/admin/users/${id}/role`, { role });
  },

  transferSuperadmin(id: string, password: string, code?: string): Promise<{ ok: boolean }> {
    return post(`/admin/users/${id}/transfer-superadmin`, {
      password,
      ...(code ? { code } : {}),
    });
  },

  resetUserPassword(id: string, password: string): Promise<{ ok: boolean }> {
    return post(`/admin/users/${id}/password`, { password });
  },

  resetUserTwoFactor(id: string): Promise<{ ok: boolean }> {
    return post(`/admin/users/${id}/2fa/reset`);
  },

  userSessions(id: string): Promise<{ items: UserSession[] }> {
    return get<{ items: UserSession[] }>(`/admin/users/${id}/sessions`);
  },

  revokeUserSession(userId: string, sessionId: string): Promise<void> {
    return del(`/admin/users/${userId}/sessions/${sessionId}`);
  },

  revokeUserSessions(userId: string): Promise<{ revoked: number }> {
    return rawClient<{ revoked: number }>(`/admin/users/${userId}/sessions`, {
      method: 'DELETE',
    });
  },

  removeUser(id: string): Promise<void> {
    return del(`/admin/users/${id}`);
  },

  batchUsers(
    action: 'disable' | 'enable' | 'reset2fa' | 'delete',
    ids: string[],
  ): Promise<{ updated: number; skipped: Array<{ id: string; reason: string }> }> {
    return post('/admin/users/batch', { action, ids });
  },

  logs(query: AdminLogQuery = {}, options?: TrackOptions): Promise<AdminLogResult> {
    return get<AdminLogResult>(
      '/admin/logs',
      {
        after: query.after,
        before: query.before,
        levels: query.levels?.join(','),
        q: query.q,
        limit: query.limit ?? 100,
      },
      options,
    );
  },

  logStats(): Promise<AdminLogStats> {
    return get<AdminLogStats>('/admin/logs/stats');
  },

  config(): Promise<AdminConfig> {
    return get<AdminConfig>('/admin/config');
  },

  runtime(): Promise<AdminRuntimeInfo> {
    return get<AdminRuntimeInfo>('/admin/runtime');
  },

  restartServer(): Promise<{ ok: boolean; restarting: boolean }> {
    return post<{ ok: boolean; restarting: boolean }>('/admin/server/restart');
  },

  updateConfig(input: Record<string, unknown>): Promise<AdminConfig> {
    return put<AdminConfig>('/admin/config', input);
  },

  rotateSecretKey(): Promise<{ keyId: string; reencrypted: number }> {
    return post<{ keyId: string; reencrypted: number }>('/admin/secret-key/rotate');
  },

  rotatePublicApiToken(): Promise<{ token: string; prefix: string }> {
    return post<{ token: string; prefix: string }>('/admin/public-api/rotate');
  },

  vacuum(): Promise<{
    beforeBytes: number;
    afterBytes: number;
    freedBytes: number;
    durationMs: number;
  }> {
    return post<{
      beforeBytes: number;
      afterBytes: number;
      freedBytes: number;
      durationMs: number;
    }>('/admin/vacuum');
  },
};
