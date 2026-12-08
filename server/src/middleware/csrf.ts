import type { RequestHandler } from 'express';

import { AppError } from '../utils/errors.js';

/**
 * CSRF 的第二道防线：
 * Cookie 已经是 SameSite=Lax，跨站 POST 默认不带 Cookie；
 * 这里再校验写操作的 Origin，浏览器请求必须与 Host 同源。
 * 没有 Origin 头的（curl、服务端调用）放行。
 */
export const verifyOrigin: RequestHandler = (req, _res, next) => {
  if (req.method === 'GET' || req.method === 'HEAD' || req.method === 'OPTIONS') {
    return next();
  }

  const origin = req.get('origin');
  if (!origin) return next();

  try {
    if (new URL(origin).host === req.get('host')) return next();
  } catch {
    // 非法 Origin 落到下面的拒绝逻辑
  }

  next(new AppError('CSRF_ORIGIN', '请求来源不合法', 403));
};
