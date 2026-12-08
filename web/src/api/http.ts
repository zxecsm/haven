import { ofetch } from 'ofetch';

import type { ProblemDetails } from '@/types/api';

/**
 * 统一错误类型。
 *
 * 后端错误遵循 RFC 9457（problem+json），这里把 detail/title 转成可直接展示的 message，
 * 同时保留 code 给程序判断（例如 401 时跳登录页）。
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly detail?: string;
  readonly requestId?: string;

  constructor(problem: Partial<ProblemDetails> | undefined, status: number) {
    super(problem?.detail || problem?.title || `请求失败（${status}）`);
    this.name = 'ApiError';
    this.status = status;
    this.code = problem?.code ?? 'UNKNOWN';
    this.detail = problem?.detail;
    this.requestId = problem?.requestId;
  }
}

const client = ofetch.create({
  baseURL: '/api',
  credentials: 'include',
  retry: 0,
  async onResponseError({ response }) {
    throw new ApiError(response._data as Partial<ProblemDetails> | undefined, response.status);
  },
});

type Query = Record<string, string | number | boolean | undefined | null>;

/** GET：成功响应就是业务数据本身，没有信封 */
export function get<T>(path: string, query?: Query): Promise<T> {
  return client<T>(path, { method: 'GET', query });
}

export function post<T>(path: string, body?: Record<string, unknown>): Promise<T> {
  return client<T>(path, { method: 'POST', body });
}

export function patch<T>(path: string, body?: Record<string, unknown>): Promise<T> {
  return client<T>(path, { method: 'PATCH', body });
}

export function put<T>(path: string, body?: Record<string, unknown>): Promise<T> {
  return client<T>(path, { method: 'PUT', body });
}

export async function del<T = void>(path: string, body?: Record<string, unknown>): Promise<T> {
  return client<T>(path, { method: 'DELETE', body });
}

export { client as rawClient };
