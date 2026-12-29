import { get, post } from './http';
import type { components } from './generated/schema';
import type { User } from '@/types/api';

type Schemas = components['schemas'];

export type LoginResult = Schemas['AuthSessionResponse'];
export type BootstrapConfig = Schemas['BootstrapResponse'];
export type PasswordlessRequestResult = Schemas['PasswordlessRequestResponse'];
export type PasswordlessStatusResult = Schemas['PasswordlessStatusResponse'];
export type CaptchaChallenge = Schemas['CaptchaChallengeResponse'];
export type CaptchaPoint = Schemas['CaptchaPoint'];
export type CaptchaTheme = 'light' | 'dark';

export interface CaptchaAnswer {
  captchaId: string;
  captchaPoints: CaptchaPoint[];
}

export const authApi = {
  bootstrap(): Promise<BootstrapConfig> {
    return get<BootstrapConfig>('/auth/bootstrap');
  },

  captcha(theme?: CaptchaTheme): Promise<CaptchaChallenge> {
    return get<CaptchaChallenge>('/auth/captcha', theme ? { theme } : undefined, { silent: true });
  },

  login(
    username: string,
    password: string,
    code?: string,
    captcha?: CaptchaAnswer,
  ): Promise<LoginResult> {
    return post<LoginResult>('/auth/login', {
      username,
      password,
      ...(code ? { code } : {}),
      ...(captcha ? { captchaId: captcha.captchaId, captchaPoints: captcha.captchaPoints } : {}),
    });
  },

  register(username: string, password: string, captcha?: CaptchaAnswer): Promise<LoginResult> {
    return post<LoginResult>('/auth/register', {
      username,
      password,
      ...(captcha ? { captchaId: captcha.captchaId, captchaPoints: captcha.captchaPoints } : {}),
    });
  },

  logout(): Promise<void> {
    return post<void>('/auth/logout');
  },

  me(): Promise<User> {
    return get<User>('/users/me');
  },

  requestPasswordless(
    username: string,
    captcha?: CaptchaAnswer,
  ): Promise<PasswordlessRequestResult> {
    return post<PasswordlessRequestResult>('/auth/passwordless/request', {
      username,
      ...(captcha ? { captchaId: captcha.captchaId, captchaPoints: captcha.captchaPoints } : {}),
    });
  },

  passwordlessStatus(username: string, requestId: string): Promise<PasswordlessStatusResult> {
    return post<PasswordlessStatusResult>('/auth/passwordless/status', {
      username,
      requestId,
    });
  },

  approvePasswordless(requestId: string, number: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/auth/passwordless/approve', { requestId, number });
  },

  denyPasswordless(requestId: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/auth/passwordless/deny', { requestId });
  },
};
