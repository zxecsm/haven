import { get, patch, post, rawClient, del } from './http';
import type { components } from './generated/schema';
import { xhrUpload } from '@/uploads/xhr';
import type { RuntimeLimits, User } from '@/types/api';

type Schemas = components['schemas'];

export type ProfilePatch = Schemas['ProfilePatch'];
export type TwoFactorSetup = Schemas['TwoFactorSetupResponse'];
export type TwoFactorEnableResponse = Schemas['TwoFactorEnableResponse'];
export type TwoFactorRecoveryCodesResponse = Schemas['TwoFactorRecoveryCodesResponse'];
export type TwoFactorRecoveryCodesRegenerateResponse =
  Schemas['TwoFactorRecoveryCodesRegenerateResponse'];
type UserSession = Schemas['UserSession'];
type APIToken = Schemas['APIToken'];
type APITokenList = Schemas['APITokenList'];
type APITokenCreateRequest = Schemas['APITokenCreateRequest'];
type APITokenCreateResponse = Schemas['APITokenCreateResponse'];
type SystemSettings = Schemas['SystemSettings'];
type SystemSettingsPatch = Schemas['SystemSettingsPatch'];

export const userApi = {
  limits(): Promise<RuntimeLimits> {
    return get<RuntimeLimits>('/users/limits', undefined, { silent: true });
  },

  updateProfile(input: ProfilePatch): Promise<User> {
    return patch<User>('/users/me', input as Record<string, unknown>);
  },

  changePassword(currentPassword: string, newPassword: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/users/password', { currentPassword, newPassword });
  },

  deleteAccount(password: string, code?: string): Promise<void> {
    return rawClient<void>('/users/delete-account', {
      method: 'POST',
      body: { password, ...(code ? { code } : {}) },
    });
  },

  sessions(): Promise<{ items: UserSession[] }> {
    return get<{ items: UserSession[] }>('/users/sessions');
  },

  revokeSession(id: string): Promise<void> {
    return del(`/users/sessions/${id}`);
  },

  revokeSessions(ids: string[]): Promise<{ revoked: number }> {
    return rawClient<{ revoked: number }>('/users/sessions/batch', {
      method: 'DELETE',
      body: { ids },
    });
  },

  revokeOtherSessions(): Promise<{ revoked: number }> {
    return rawClient<{ revoked: number }>('/users/sessions?exceptCurrent=1', {
      method: 'DELETE',
    });
  },

  tokens(): Promise<APITokenList> {
    return get<APITokenList>('/users/tokens');
  },

  createToken(input: APITokenCreateRequest): Promise<APITokenCreateResponse> {
    return post<APITokenCreateResponse>('/users/tokens', input as Record<string, unknown>);
  },

  revokeToken(id: string): Promise<void> {
    return del(`/users/tokens/${id}`);
  },

  revokeTokens(ids: string[]): Promise<{ revoked: number }> {
    return rawClient<{ revoked: number }>('/users/tokens/batch', {
      method: 'DELETE',
      body: { ids },
    });
  },

  revokeAllTokens(): Promise<{ revoked: number }> {
    return rawClient<{ revoked: number }>('/users/tokens', {
      method: 'DELETE',
    });
  },

  setupTwoFactor(password: string): Promise<TwoFactorSetup> {
    return post<TwoFactorSetup>('/users/2fa/setup', { password });
  },

  enableTwoFactor(code: string): Promise<TwoFactorEnableResponse> {
    return post<TwoFactorEnableResponse>('/users/2fa/enable', { code });
  },

  disableTwoFactor(password: string, code: string): Promise<User> {
    return post<User>('/users/2fa/disable', { password, code });
  },

  recoveryCodesStatus(): Promise<TwoFactorRecoveryCodesResponse> {
    return get<TwoFactorRecoveryCodesResponse>('/users/2fa/recovery-codes');
  },

  regenerateRecoveryCodes(
    password: string,
    code: string,
  ): Promise<TwoFactorRecoveryCodesRegenerateResponse> {
    return post<TwoFactorRecoveryCodesRegenerateResponse>('/users/2fa/recovery-codes/regenerate', {
      password,
      code,
    });
  },

  uploadAvatar(
    file: File,
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
  ): Promise<User> {
    const form = new FormData();
    form.append('file', file, file.name);
    return xhrUpload<User>('/api/users/avatar', form, { signal, onProgress });
  },

  removeAvatar(): Promise<User> {
    return rawClient<User>('/users/avatar', { method: 'DELETE' });
  },

  systemSettings(): Promise<SystemSettings> {
    return get<SystemSettings>('/system/settings');
  },

  updateSystemSettings(input: SystemSettingsPatch): Promise<SystemSettings> {
    return patch<SystemSettings>('/system/settings', input as Record<string, unknown>);
  },
};
