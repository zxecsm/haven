import type { Readable } from 'node:stream';

import type { UserRow } from '../user/types.js';
import { getConfig } from '../../config/index.js';
import { AppError } from '../../utils/errors.js';
import { logger } from '../../utils/logger.js';
import { parseSafeUrl, safeRequest } from '../../utils/net/ssrf.js';
import { isSuperadmin } from '../user/roles.js';
import { SELF_FORWARD_HEADER, SELF_FORWARD_TOKEN } from './selfForward.js';

export type ForwardMethod = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export type ForwardContentType =
  'application/json' | 'application/x-www-form-urlencoded' | 'text/plain';
export type ForwardKind =
  'chat' | 'reminder' | 'friend' | 'presence' | 'task' | 'clipboard' | 'external';

export const FORWARD_METHODS: ForwardMethod[] = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'];
export const FORWARD_CONTENT_TYPES: ForwardContentType[] = [
  'application/json',
  'application/x-www-form-urlencoded',
  'text/plain',
];
export const FORWARD_KINDS: ForwardKind[] = [
  'chat',
  'reminder',
  'friend',
  'presence',
  'task',
  'clipboard',
  'external',
];
export const DEFAULT_FORWARD_KINDS: ForwardKind[] = [
  'chat',
  'presence',
  'reminder',
  'friend',
  'task',
  'external',
];

export interface ForwardConfig {
  enabled: boolean;
  method: ForwardMethod;
  url: string;
  headers: Record<string, string>;
  body: string;
  contentType: ForwardContentType;
  kinds: ForwardKind[];
}

export interface ForwardContext {
  event: string;
  title: string;
  text: string;
  body: string;
  kind: string;
  app: string;
  time: string;
  refType: string;
  refId: string;
  payload: Record<string, unknown>;
}

export interface ForwardResult {
  ok: boolean;
  status: number;
  durationMs: number;
  response: string;
  attempts: number;
}

export interface NotificationLike {
  kind: string;
  title: string;
  body: string;
  app: string;
  payload: Record<string, unknown>;
  refType: string;
  refId: string;
  createdAt: number;
}

const MAX_URL = 2000;
const MAX_BODY = 20_000;
const MAX_HEADERS = 32;
const MAX_RETRIES = 5;
const HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;

function asContentType(value: unknown): ForwardContentType {
  return FORWARD_CONTENT_TYPES.includes(value as ForwardContentType)
    ? (value as ForwardContentType)
    : 'application/json';
}

function asMethod(value: unknown): ForwardMethod {
  const upper = String(value ?? 'POST').toUpperCase() as ForwardMethod;
  return FORWARD_METHODS.includes(upper) ? upper : 'POST';
}

export function parseForwardKinds(raw: string): ForwardKind[] {
  const parts = raw
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);
  return [...new Set(parts)].filter((item): item is ForwardKind =>
    FORWARD_KINDS.includes(item as ForwardKind),
  );
}

export function parseForwardHeaders(raw: string): Record<string, string> {
  if (!raw.trim()) return {};
  try {
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    const headers: Record<string, string> = {};
    for (const [key, value] of Object.entries(parsed)) {
      if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') {
        headers[key] = String(value);
      }
    }
    return headers;
  } catch {
    return {};
  }
}

/** 判断转发地址是否就是当前用户自己的收信接口，避免自己给自己发形成循环 */
export function isSelfReceiveUrl(raw: string, receiveToken: string): boolean {
  if (!receiveToken) return false;
  try {
    const url = new URL(raw);
    return url.pathname.replace(/\/+$/, '') === `/api/s/${receiveToken}`;
  } catch {
    return false;
  }
}

export function validateForwardConfig(
  input: Partial<ForwardConfig>,
  receiveToken = '',
  allowPrivate = false,
): ForwardConfig {
  const method = asMethod(input.method);
  const contentType = asContentType(input.contentType);
  const url = String(input.url ?? '').trim();
  const body = String(input.body ?? '');
  const headers = input.headers ?? {};
  const kinds =
    input.kinds === undefined
      ? DEFAULT_FORWARD_KINDS
      : [...new Set(input.kinds)].filter((kind): kind is ForwardKind =>
          FORWARD_KINDS.includes(kind),
        );

  if (url.length > MAX_URL) throw AppError.badRequest('转发地址过长');
  if (body.length > MAX_BODY) throw AppError.badRequest('请求体过大');

  const enabled = input.enabled !== false;

  if (enabled && kinds.length === 0) throw AppError.badRequest('至少选择一个要转发的通知类型');
  if (enabled && !url) throw AppError.badRequest('开启转发前请先填写接口地址');
  if (enabled && isSelfReceiveUrl(url, receiveToken)) {
    throw AppError.badRequest('不能转发到自己的收信接口');
  }

  if (url) {
    if (enabled) parseSafeUrl(url, allowPrivate);
  }

  if (!headers || typeof headers !== 'object' || Array.isArray(headers)) {
    throw AppError.badRequest('请求头必须是 JSON 对象');
  }

  const entries = Object.entries(headers);
  if (entries.length > MAX_HEADERS) throw AppError.badRequest('请求头数量过多');

  const normalizedHeaders: Record<string, string> = {};
  for (const [key, value] of entries) {
    if (!HEADER_NAME.test(key)) throw AppError.badRequest(`请求头名称不合法：${key}`);
    if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') {
      throw AppError.badRequest(`请求头 ${key} 必须是字符串`);
    }
    const text = String(value);
    if (text.length > 2000 || /[\r\n]/.test(text)) {
      throw AppError.badRequest(`请求头 ${key} 内容不合法`);
    }
    normalizedHeaders[key] = text;
  }

  if (enabled && method !== 'GET' && !body.trim()) {
    throw AppError.badRequest('请求体不能为空');
  }

  if (enabled && contentType === 'application/json' && body.trim()) {
    try {
      JSON.parse(body);
    } catch {
      throw AppError.badRequest('JSON 请求体格式不正确');
    }
  }

  return { enabled, method, url, headers: normalizedHeaders, body, contentType, kinds };
}

export function forwardConfigFromUser(row: UserRow): ForwardConfig {
  const kinds = parseForwardKinds(row.forward_kinds);
  return {
    enabled: row.forward_enabled === 1,
    method: asMethod(row.forward_method),
    url: row.forward_url,
    headers: parseForwardHeaders(row.forward_headers),
    body: row.forward_body,
    contentType: asContentType(row.forward_content_type),
    kinds: row.forward_kinds.trim() ? kinds : DEFAULT_FORWARD_KINDS,
  };
}

export function buildForwardContext(notification: NotificationLike): ForwardContext {
  const events: Record<string, string> = {
    chat: 'chat.message',
    reminder: 'reminder.due',
    friend: 'friend.event',
    presence: 'presence.change',
    task: 'task.event',
    clipboard: 'clipboard.copy',
    external: 'external.receive',
  };

  return {
    event: events[notification.kind] ?? notification.kind,
    title: notification.title,
    text: notification.body,
    body: notification.body,
    kind: notification.kind,
    app: notification.app,
    time: new Date(notification.createdAt).toISOString(),
    refType: notification.refType,
    refId: notification.refId,
    payload: notification.payload,
  };
}

function resolvePath(source: unknown, path: string): unknown {
  let current = source;
  for (const part of path.split('.').filter(Boolean)) {
    if (current === null || current === undefined) return undefined;
    if (typeof current !== 'object') return undefined;
    current = (current as Record<string, unknown>)[part];
  }
  return current;
}

function stringifyValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

function renderTemplate(template: string, context: ForwardContext, encode: boolean): string {
  return template.replace(/\{\{\s*([^{}]+?)\s*\}\}/g, (_, path: string) => {
    const value = stringifyValue(resolvePath(context, path.trim()));
    return encode ? encodeURIComponent(value) : value;
  });
}

function renderJson(value: unknown, context: ForwardContext): unknown {
  if (Array.isArray(value)) return value.map((item) => renderJson(item, context));
  if (value && typeof value === 'object') {
    const result: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(value)) result[key] = renderJson(item, context);
    return result;
  }
  if (typeof value === 'string') return renderTemplate(value, context, false);
  return value;
}

function appendQuery(target: URL, body: string, contentType: ForwardContentType): void {
  const text = body.trim();
  if (!text) return;

  if (contentType === 'application/json') {
    try {
      const parsed = JSON.parse(text) as unknown;
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
          if (value !== null && typeof value === 'object')
            target.searchParams.set(key, JSON.stringify(value));
          else target.searchParams.set(key, stringifyValue(value));
        }
        return;
      }
    } catch {
      // 交给下面的通用逻辑
    }
  }

  if (text.includes('=')) {
    const params = new URLSearchParams(text.startsWith('?') ? text.slice(1) : text);
    for (const [key, value] of params) target.searchParams.set(key, value);
    return;
  }

  target.searchParams.set('text', text);
}

function buildRequest(
  config: ForwardConfig,
  context: ForwardContext,
  selfToken: string,
  allowPrivate: boolean,
): { url: string; method: ForwardMethod; headers: Record<string, string>; body?: string } {
  const target = parseSafeUrl(renderTemplate(config.url, context, true), allowPrivate);
  if (isSelfReceiveUrl(target.href, selfToken)) {
    throw AppError.badRequest('不能转发到自己的收信接口');
  }

  const headers: Record<string, string> = {};
  for (const [key, value] of Object.entries(config.headers)) {
    headers[key] = renderTemplate(value, context, false);
  }
  // 固定带上当前进程的标记，收信接口据此识别并忽略自己转发给自己的请求
  for (const key of Object.keys(headers)) {
    if (key.toLowerCase() === SELF_FORWARD_HEADER) delete headers[key];
  }
  headers[SELF_FORWARD_HEADER] = SELF_FORWARD_TOKEN;
  if (!Object.keys(headers).some((key) => key.toLowerCase() === 'x-haven-event')) {
    headers['x-haven-event'] = context.event;
  }

  let body: string | undefined;
  if (config.body) {
    if (config.contentType === 'application/json') {
      try {
        const parsed = JSON.parse(config.body) as unknown;
        body = JSON.stringify(renderJson(parsed, context));
      } catch {
        body = renderTemplate(config.body, context, false);
      }
    } else {
      body = renderTemplate(config.body, context, false);
    }
  }

  if (config.method === 'GET') {
    appendQuery(target, body ?? '', config.contentType);
    body = undefined;
  }

  if (body && !Object.keys(headers).some((key) => key.toLowerCase() === 'content-type')) {
    headers['content-type'] = config.contentType;
  }

  return { url: target.href, method: config.method, headers, body };
}

async function readLimitedText(stream: Readable, maxBytes: number): Promise<string> {
  const chunks: Buffer[] = [];
  let total = 0;
  try {
    for await (const chunk of stream) {
      const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk as Uint8Array);
      const remaining = maxBytes - total;
      if (remaining <= 0) break;
      chunks.push(buffer.subarray(0, remaining));
      total += Math.min(buffer.length, remaining);
      if (total >= maxBytes) break;
    }
  } finally {
    stream.destroy();
  }
  return Buffer.concat(chunks).toString('utf8');
}

export async function sendForward(
  config: ForwardConfig,
  context: ForwardContext,
  selfToken = '',
  retries = getConfig().notifications.forwardRetries,
  allowPrivate = false,
): Promise<ForwardResult> {
  const request = buildRequest(config, context, selfToken, allowPrivate);
  const attempts = Math.max(1, Math.min(MAX_RETRIES + 1, retries + 1));
  const started = Date.now();
  let last: ForwardResult | null = null;
  let lastError: unknown = null;

  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    try {
      const response = await safeRequest(request.url, {
        method: request.method,
        body: request.body,
        headers: request.headers,
        timeoutMs: 10_000,
        maxRedirects: 3,
        accept: '*/*',
        allowErrorStatus: true,
        allowPrivate,
      });

      // 只回显前 1000 个字符，避免把大响应带进通知测试
      const text = await readLimitedText(response.stream, 1000);
      const ok = response.statusCode >= 200 && response.statusCode < 300;

      last = {
        ok,
        status: response.statusCode,
        durationMs: Date.now() - started,
        response: text,
        attempts: attempt,
      };

      // 4xx（除 429）通常是请求本身有问题，重试没有意义
      if (ok || (response.statusCode < 500 && response.statusCode !== 429)) return last;
    } catch (error) {
      // SSRF 校验失败等 400 错误直接返回，不做无意义的重试
      if (error instanceof AppError && error.status === 400) throw error;
      lastError = error;
    }

    if (attempt < attempts) {
      await new Promise((resolve) => setTimeout(resolve, 400 * attempt));
    }
  }

  if (last) return last;
  throw lastError instanceof Error ? lastError : new Error('转发失败');
}

/**
 * 通知中心产生的聊天/待办通知，按用户配置转发到外部。
 * 转发失败只记日志，绝不影响站内通知本身。
 */
export function forwardNotification(notification: NotificationLike, user: UserRow): void {
  if (user.forward_enabled !== 1 || !user.forward_url) return;
  if (notification.payload.silent === true) return;

  const config = forwardConfigFromUser(user);
  if (!config.kinds.includes(notification.kind as ForwardKind)) return;

  try {
    const context = buildForwardContext(notification);
    void sendForward(config, context, user.receive_token, undefined, isSuperadmin(user))
      .then((result) => {
        if (!result.ok) {
          logger.debug(
            { status: result.status, userId: user.id, kind: notification.kind },
            '外部通知转发被拒绝',
          );
        }
      })
      .catch((error: Error) => {
        logger.debug(
          { err: error.message, userId: user.id, kind: notification.kind },
          '外部通知转发失败',
        );
      });
  } catch (error) {
    logger.debug({ err: (error as Error).message, userId: user.id }, '外部通知配置无效');
  }
}
