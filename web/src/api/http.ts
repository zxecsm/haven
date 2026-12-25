import { ofetch, type FetchOptions, type ResponseType } from 'ofetch';

import type { components } from './generated/schema';
import { beginRequest, type RequestKind } from '@/utils/requestActivity';

type ProblemDetails = components['schemas']['ProblemDetails'];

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

export interface TrackOptions {
  /** 后台写入 / 轮询读取不点亮窗口进度条 */
  silent?: boolean;
}

/**
 * 请求统一登记到全局活动指示器。
 *
 * 只在用户刚操作过（点击 / 按键）时显示顶部进度条，后台自动保存和轮询不会闪。
 */
function trackedRequest<T>(
  request: () => Promise<T>,
  options: TrackOptions = {},
  kind: RequestKind = 'write',
): Promise<T> {
  if (options.silent) return request();

  const finish = beginRequest(kind);
  let task: Promise<T>;

  try {
    task = request();
  } catch (error) {
    finish();
    throw error;
  }

  return task.finally(finish);
}

/**
 * GET：成功响应就是业务数据本身，没有信封。
 *
 * 搜索、筛选、刷新列表等由用户操作触发的读取会点亮窗口进度条；
 * 轮询和后台同步传 `{ silent: true }`。
 */
export function get<T>(path: string, query?: Query, options?: TrackOptions): Promise<T> {
  return trackedRequest(() => client<T>(path, { method: 'GET', query }), options, 'read');
}

export function post<T>(
  path: string,
  body?: Record<string, unknown>,
  options?: TrackOptions,
): Promise<T> {
  return trackedRequest(() => client<T>(path, { method: 'POST', body }), options);
}

export function patch<T>(
  path: string,
  body?: Record<string, unknown>,
  options?: TrackOptions,
): Promise<T> {
  return trackedRequest(() => client<T>(path, { method: 'PATCH', body }), options);
}

export function put<T>(
  path: string,
  body?: Record<string, unknown>,
  options?: TrackOptions,
): Promise<T> {
  return trackedRequest(() => client<T>(path, { method: 'PUT', body }), options);
}

export async function del<T = void>(
  path: string,
  body?: Record<string, unknown>,
  options?: TrackOptions,
): Promise<T> {
  return trackedRequest(() => client<T>(path, { method: 'DELETE', body }), options);
}

/**
 * 需要自定义 method / query 的调用（上传、草稿、批量删除等）。
 * 这里也统一跟踪，保证绕过 post/patch/del 的写请求同样有反馈。
 */
export function rawClient<T, R extends ResponseType = 'json'>(
  path: string,
  options: FetchOptions<R> = {},
  track: TrackOptions = {},
): Promise<T> {
  const method = String(options.method ?? 'GET').toUpperCase();
  const kind: RequestKind = method === 'GET' || method === 'HEAD' ? 'read' : 'write';
  return trackedRequest(() => client<T, R>(path, options) as Promise<T>, track, kind);
}
