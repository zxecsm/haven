import {
  closeOtherSessionConnections,
  closeSessionConnections,
  closeUserConnections,
} from './hub.js';
import {
  closeOtherSessionTerminals,
  closeSessionTerminals,
  closeUserTerminals,
} from './terminal.js';
import {
  closeOtherSessionSftpSessions,
  closeSessionSftpSessions,
  closeUserSftpSessions,
} from '../modules/ssh/sftp.js';

/** 账号级关闭：实时连接、SSH 终端、SFTP 全部断开 */
export function closeAllUserConnections(userId: string, reason = 'account changed'): void {
  closeUserConnections(userId, reason);
  closeUserTerminals(userId, reason);
  closeUserSftpSessions(userId);
}

/** 登录设备级关闭：只关闭某个 session 对应的连接 */
export function closeAllSessionConnections(sessionId: string, reason = 'session revoked'): void {
  closeSessionConnections(sessionId, reason);
  closeSessionTerminals(sessionId, reason);
  closeSessionSftpSessions(sessionId);
}

/** 保留当前设备，关闭其它设备的连接 */
export function closeOtherUserConnections(
  userId: string,
  keepSessionId: string,
  reason = 'session revoked',
): void {
  closeOtherSessionConnections(userId, keepSessionId, reason);
  closeOtherSessionTerminals(userId, keepSessionId, reason);
  closeOtherSessionSftpSessions(userId, keepSessionId);
}
