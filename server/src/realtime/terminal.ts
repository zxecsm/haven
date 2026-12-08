import type { Server as HttpServer } from 'node:http';
import { createRequire } from 'node:module';

import { parseCookie } from 'cookie';
import type { Client, ClientChannel } from 'ssh2';
import { WebSocket, WebSocketServer } from 'ws';

import { SESSION_COOKIE } from '../auth/cookie.js';
import { resolveSession } from '../auth/session.js';
import { sshService } from '../modules/ssh/service.js';
import { logger } from '../utils/logger.js';

/**
 * SSH 终端 WebSocket。
 *
 * 与应用的 /ws 分开：终端是高频二进制流，独立连接避免和业务事件互相影响。
 * 升级阶段校验 Cookie + 主机归属，每个用户限制并发会话数。
 */

interface TerminalSession {
  userId: string;
  sessionId: string;
  expiresAt: number;
  expiryTimer: NodeJS.Timeout | null;
  client: Client;
  shell: ClientChannel | null;
  closed: boolean;
}

const MAX_SESSIONS_PER_USER = 20;

/** ssh2 的 CJS 导出无法被 ESM 静态分析，用 createRequire 拿构造函数 */
const { Client: SshClient } = createRequire(import.meta.url)('ssh2') as typeof import('ssh2');

const sessions = new Map<WebSocket, TerminalSession>();
const userCount = new Map<string, number>();

let wss: WebSocketServer | null = null;

function send(ws: WebSocket, payload: unknown): void {
  if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(payload));
}

function cleanup(ws: WebSocket): void {
  const session = sessions.get(ws);
  if (!session) return;
  sessions.delete(ws);
  if (session.expiryTimer) {
    clearTimeout(session.expiryTimer);
    session.expiryTimer = null;
  }

  const count = (userCount.get(session.userId) ?? 1) - 1;
  if (count <= 0) userCount.delete(session.userId);
  else userCount.set(session.userId, count);

  try {
    session.shell?.end();
  } catch {
    // 忽略关闭异常
  }
  try {
    session.client.end();
  } catch {
    // 忽略关闭异常
  }
}

async function authorize(req: import('node:http').IncomingMessage) {
  const cookieHeader = req.headers.cookie;
  if (!cookieHeader) return null;

  const token = parseCookie(cookieHeader)[SESSION_COOKIE];
  if (!token) return null;

  return resolveSession(token);
}

export function attachTerminal(server: HttpServer): void {
  wss = new WebSocketServer({ noServer: true, maxPayload: 256 * 1024 });

  server.on('upgrade', (req, socket, head) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (url.pathname !== '/ws/terminal') return;

    void (async () => {
      const sessionUser = await authorize(req);
      if (!sessionUser) {
        socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
        socket.destroy();
        return;
      }
      const user = sessionUser.user;

      const hostId = url.searchParams.get('hostId') ?? '';
      if (!hostId) {
        socket.write('HTTP/1.1 400 Bad Request\r\n\r\n');
        socket.destroy();
        return;
      }

      if ((userCount.get(user.id) ?? 0) >= MAX_SESSIONS_PER_USER) {
        socket.write('HTTP/1.1 429 Too Many Requests\r\n\r\n');
        socket.destroy();
        return;
      }

      let config;
      try {
        config = sshService.connectionForUser(user.id, hostId);
      } catch {
        socket.write('HTTP/1.1 404 Not Found\r\n\r\n');
        socket.destroy();
        return;
      }

      wss?.handleUpgrade(req, socket, head, (ws) => {
        userCount.set(user.id, (userCount.get(user.id) ?? 0) + 1);

        const session: TerminalSession = {
          userId: user.id,
          sessionId: sessionUser.sessionId,
          expiresAt: sessionUser.expiresAt,
          expiryTimer: null,
          client: new SshClient(),
          shell: null,
          closed: false,
        };
        sessions.set(ws, session);

        if (Number.isFinite(session.expiresAt)) {
          session.expiryTimer = setTimeout(
            () => {
              send(ws, { t: 'close', reason: 'session expired' });
              ws.close(4001, 'session expired');
              cleanup(ws);
            },
            Math.max(0, session.expiresAt - Date.now()),
          );
          session.expiryTimer.unref();
        }

        ws.on('close', () => cleanup(ws));
        ws.on('error', () => cleanup(ws));
        ws.on('message', (raw) => {
          let message: { t?: string; data?: string; cols?: number; rows?: number };
          try {
            message = JSON.parse(raw.toString()) as typeof message;
          } catch {
            return;
          }

          if (message.t === 'input' && typeof message.data === 'string') {
            session.shell?.write(message.data);
          } else if (message.t === 'resize') {
            const cols = Math.max(20, Math.min(500, Number(message.cols) || 80));
            const rows = Math.max(5, Math.min(200, Number(message.rows) || 24));
            session.shell?.setWindow(rows, cols, 0, 0);
          } else if (message.t === 'ping') {
            send(ws, { t: 'pong' });
          }
        });

        session.client.on('ready', () => {
          session.client.shell({ term: 'xterm-256color', cols: 80, rows: 24 }, (error, stream) => {
            if (error) {
              send(ws, { t: 'error', message: `打开终端失败：${error.message}` });
              ws.close();
              return;
            }

            session.shell = stream;
            send(ws, { t: 'ready' });

            stream.on('data', (chunk: Buffer) => {
              send(ws, { t: 'data', data: chunk.toString('utf8') });
            });
            stream.stderr.on('data', (chunk: Buffer) => {
              send(ws, { t: 'data', data: chunk.toString('utf8') });
            });
            stream.on('close', () => {
              send(ws, { t: 'close' });
              ws.close();
            });
          });
        });

        session.client.on('error', (error) => {
          send(ws, { t: 'error', message: `SSH 连接失败：${error.message}` });
          ws.close();
        });

        session.client.on('close', () => {
          if (ws.readyState === WebSocket.OPEN) {
            send(ws, { t: 'close' });
            ws.close();
          }
        });

        try {
          session.client.connect(config);
        } catch (error) {
          send(ws, { t: 'error', message: `SSH 连接失败：${(error as Error).message}` });
          ws.close();
        }

        logger.debug({ userId: user.id, hostId }, 'terminal session opened');
      });
    })().catch(() => {
      socket.destroy();
    });
  });
}

/** 停用 / 删除账号时关闭该用户全部终端 */
export function closeUserTerminals(userId: string, reason = 'account changed'): void {
  for (const [ws, session] of [...sessions]) {
    if (session.userId !== userId) continue;
    send(ws, { t: 'close', reason });
    ws.close(4001, reason);
    cleanup(ws);
  }
}

/** 撤销某个登录设备时关闭该设备的终端 */
export function closeSessionTerminals(sessionId: string, reason = 'session revoked'): void {
  for (const [ws, session] of [...sessions]) {
    if (session.sessionId !== sessionId) continue;
    send(ws, { t: 'close', reason });
    ws.close(4001, reason);
    cleanup(ws);
  }
}

/** 改密码 / 撤销其它设备时保留当前设备的终端 */
export function closeOtherSessionTerminals(
  userId: string,
  keepSessionId: string,
  reason = 'session revoked',
): void {
  for (const [ws, session] of [...sessions]) {
    if (session.userId !== userId || session.sessionId === keepSessionId) continue;
    send(ws, { t: 'close', reason });
    ws.close(4001, reason);
    cleanup(ws);
  }
}

export async function closeTerminal(reason = 'shutdown'): Promise<void> {
  for (const [ws] of sessions) {
    send(ws, { t: 'close', reason });
    ws.close(1001, reason);
    cleanup(ws);
  }

  await new Promise<void>((resolve) => {
    if (!wss) return resolve();
    wss.close(() => resolve());
  });
  wss = null;
}
