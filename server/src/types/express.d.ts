import type { PublicUser } from '../modules/user/types.js';

declare global {
  namespace Express {
    interface Request {
      /** 请求 ID，贯穿日志和 problem+json 响应 */
      requestId: string;
      /** 当前登录用户（已脱敏） */
      user?: PublicUser;
      /** 当前会话 ID，退出登录/设备管理时使用 */
      sessionId?: string;
    }
  }
}

export {};
