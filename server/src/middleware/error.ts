import type { ErrorRequestHandler, RequestHandler } from 'express';
import { ZodError } from 'zod';

import { AppError, type ProblemDetails } from '../utils/errors.js';
import { logger } from '../utils/logger.js';
import { redactUrl } from '../utils/redact.js';

function sendProblem(
  res: Parameters<ErrorRequestHandler>[2],
  problem: Omit<ProblemDetails, 'type'>,
): void {
  res
    .status(problem.status)
    .type('application/problem+json')
    .json({
      type: 'about:blank',
      ...problem,
    });
}

/** /api 下未匹配到的路由统一返回 404 problem+json */
export const notFoundApi: RequestHandler = (req, res) => {
  sendProblem(res, {
    title: '接口不存在',
    status: 404,
    detail: `${req.method} ${redactUrl(req.originalUrl)}`,
    code: 'ROUTE_NOT_FOUND',
    instance: redactUrl(req.originalUrl),
    requestId: req.requestId,
  });
};

export const errorHandler: ErrorRequestHandler = (err, req, res, _next) => {
  if (res.headersSent) return;

  const requestId = req.requestId;
  const instance = redactUrl(req.originalUrl);

  // zod 校验失败：取第一条错误，拼成「字段：原因」
  if (err instanceof ZodError) {
    const first = err.issues[0];
    const field = first?.path.join('.') || '参数';
    sendProblem(res, {
      title: '请求参数不合法',
      status: 400,
      detail: `${field}：${first?.message ?? '格式不正确'}`,
      code: 'VALIDATION_FAILED',
      instance,
      requestId,
    });
    return;
  }

  if (err instanceof AppError) {
    sendProblem(res, {
      title: err.title,
      status: err.status,
      detail: err.detail,
      code: err.code,
      instance,
      requestId,
    });
    return;
  }

  // body-parser 等框架层抛出的 4xx，别记成 500
  const status = (err as { status?: number }).status ?? (err as { statusCode?: number }).statusCode;
  if (typeof status === 'number' && status >= 400 && status < 500) {
    sendProblem(res, {
      title: '请求无法处理',
      status,
      detail: status === 400 ? '请求体格式不正确' : undefined,
      code: 'BAD_REQUEST',
      instance,
      requestId,
    });
    return;
  }

  logger.error({ err, requestId, method: req.method, url: instance }, '未捕获的请求错误');
  sendProblem(res, {
    title: '服务器内部错误',
    status: 500,
    code: 'INTERNAL_ERROR',
    instance,
    requestId,
  });
};
