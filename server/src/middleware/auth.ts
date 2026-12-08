import type { RequestHandler } from 'express';

import { SESSION_COOKIE } from '../auth/cookie.js';
import { resolveSession } from '../auth/session.js';
import { isAdmin, isSuperadmin } from '../modules/user/roles.js';
import { AppError } from '../utils/errors.js';

/**
 * 从 Cookie 解析会话并挂到 req 上；没有会话就当作匿名请求。
 * requireAuth 负责把匿名请求挡在业务之外。
 */
export const attachUser: RequestHandler = (req, _res, next) => {
  const token = req.cookies?.[SESSION_COOKIE] as string | undefined;
  if (!token) return next();

  const session = resolveSession(token);
  if (session) {
    req.user = session.user;
    req.sessionId = session.sessionId;
  }
  next();
};

export const requireAuth: RequestHandler = (req, _res, next) => {
  if (!req.user) return next(AppError.unauthorized());
  next();
};

export const requireAdmin: RequestHandler = (req, _res, next) => {
  if (!req.user) return next(AppError.unauthorized());
  if (!isAdmin(req.user)) return next(AppError.forbidden('只有管理员可以访问'));
  next();
};

export const requireSuperadmin: RequestHandler = (req, _res, next) => {
  if (!req.user) return next(AppError.unauthorized());
  if (!isSuperadmin(req.user)) return next(AppError.forbidden('只有超级管理员可以访问'));
  next();
};
