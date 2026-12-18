import { publishToUserExceptSession } from '../../realtime/hub.js';
import { describeClientDevice } from '../../utils/device.js';
import { nowMs } from '../../utils/time.js';

export type LoginNoticeMethod = 'password' | 'passwordless' | 'register';

/**
 * 新设备登录后提醒同一账号当前在线的其他设备。
 * 仅实时推送，不写入通知中心，也不参与外部转发。
 */
export function notifyLogin(
  userId: string,
  sessionId: string,
  method: LoginNoticeMethod,
  meta: { ip: string; userAgent: string },
): void {
  const device = describeClientDevice(meta.userAgent);
  publishToUserExceptSession(
    userId,
    'auth',
    {
      kind: 'login',
      sessionId,
      method,
      device,
      ip: meta.ip.slice(0, 64),
      at: nowMs(),
    },
    sessionId,
  );
}
