import type { CookieOptions, Request } from 'express';

import { getConfig } from '../config/index.js';

export const SESSION_COOKIE = 'sid';

/** 是否 HTTPS 请求：Express 的 req.protocol 会按 TRUST_PROXY 配置解析代理头 */
function isHttpsRequest(req?: Request): boolean {
  if (!req) return false;
  return req.protocol === 'https';
}

/**
 * 会话 Cookie：
 * - HttpOnly 防 XSS 读取
 * - SameSite=Lax 挡掉大部分 CSRF
 * - Secure 默认按请求协议自动判断，避免 HTTP 部署时 Cookie 被直接丢弃
 * - Max-Age 与数据库会话一致，默认 7 天
 */
export function sessionCookieOptions(req?: Request): CookieOptions {
  const config = getConfig();
  const secure =
    config.runtime.cookieSecure === 'always'
      ? true
      : config.runtime.cookieSecure === 'never'
        ? false
        : isHttpsRequest(req);

  return {
    httpOnly: true,
    sameSite: 'lax',
    secure,
    path: '/',
    maxAge: config.sessions.ttlDays * 24 * 60 * 60 * 1000,
  };
}
