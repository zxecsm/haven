import { get, post } from './http';
import type { User } from '@/types/api';

export interface LoginResult {
  user: User;
  expiresAt: number;
}

export const authApi = {
  bootstrap(): Promise<{ allowRegister: boolean }> {
    return get<{ allowRegister: boolean }>('/auth/bootstrap');
  },

  login(username: string, password: string, code?: string): Promise<LoginResult> {
    return post<LoginResult>('/auth/login', {
      username,
      password,
      ...(code ? { code } : {}),
    });
  },

  register(username: string, password: string): Promise<LoginResult> {
    return post<LoginResult>('/auth/register', { username, password });
  },

  logout(): Promise<void> {
    return post<void>('/auth/logout');
  },

  me(): Promise<User> {
    return get<User>('/users/me');
  },

  requestPasswordless(
    username: string,
  ): Promise<{ requestId: string; number: string; expiresAt: number }> {
    return post<{ requestId: string; number: string; expiresAt: number }>(
      '/auth/passwordless/request',
      {
        username,
      },
    );
  },

  passwordlessStatus(
    username: string,
    requestId: string,
  ): Promise<{ status: 'pending' } | (LoginResult & { status: 'approved' })> {
    return post<{ status: 'pending' } | (LoginResult & { status: 'approved' })>(
      '/auth/passwordless/status',
      { username, requestId },
    );
  },

  approvePasswordless(requestId: string, number: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/auth/passwordless/approve', { requestId, number });
  },

  denyPasswordless(requestId: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/auth/passwordless/deny', { requestId });
  },
};
