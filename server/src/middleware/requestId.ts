import { randomUUID } from 'node:crypto';
import type { RequestHandler } from 'express';

const REQUEST_ID_PATTERN = /^[A-Za-z0-9._-]{1,128}$/;

/** 请求 ID：优先透传格式安全的上游 x-request-id，方便反代/日志串联 */
export const requestId: RequestHandler = (req, res, next) => {
  const incoming = req.get('x-request-id')?.trim();
  req.requestId = incoming && REQUEST_ID_PATTERN.test(incoming) ? incoming : randomUUID();
  res.setHeader('x-request-id', req.requestId);
  next();
};
