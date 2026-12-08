import { randomUUID } from 'node:crypto';
import type { RequestHandler } from 'express';

/** 请求 ID：优先透传上游的 x-request-id，方便反代/日志串联 */
export const requestId: RequestHandler = (req, res, next) => {
  const incoming = req.get('x-request-id');
  req.requestId = incoming && incoming.length <= 128 ? incoming : randomUUID();
  res.setHeader('x-request-id', req.requestId);
  next();
};
