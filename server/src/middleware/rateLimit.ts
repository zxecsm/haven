import type { RequestHandler } from 'express';
import { rateLimit } from 'express-rate-limit';

import { getConfig } from '../config/index.js';
import { env } from '../config/env.js';

/** 全局 API 兜底限流，登录等敏感接口再单独加更严格的 */
export const apiLimiter = rateLimit({
  windowMs: 60 * 1000,
  limit: () => getConfig().rateLimits.apiPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  skip: () => env.nodeEnv === 'test',
  message: { code: 0, codeText: '请求过于频繁，请稍后再试', data: null },
});

let loginLimiterInstance: RequestHandler | null = null;
let loginLimiterKey = '';

/** 登录失败限流：窗口和次数随动态配置变化，配置修改后立即使用新的限流器 */
export const loginLimiter: RequestHandler = (req, res, next) => {
  const security = getConfig().security;
  const key = `${security.loginWindowMinutes}:${security.loginMaxAttempts}`;

  if (!loginLimiterInstance || loginLimiterKey !== key) {
    loginLimiterKey = key;
    loginLimiterInstance = rateLimit({
      windowMs: security.loginWindowMinutes * 60 * 1000,
      limit: security.loginMaxAttempts,
      standardHeaders: 'draft-8',
      legacyHeaders: false,
      skipSuccessfulRequests: true,
      skip: () => env.nodeEnv === 'test',
      // 限流器按动态配置在请求中重建，create-at-init 的检查不适用
      validate: { creationStack: false },
      message: {
        code: 0,
        codeText: `登录尝试过于频繁，请 ${security.loginWindowMinutes} 分钟后再试`,
        data: null,
      },
    });
  }

  return loginLimiterInstance(req, res, next);
};
