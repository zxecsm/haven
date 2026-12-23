import type { IncomingMessage, Server as HttpServer } from 'node:http';
import { createRequire } from 'node:module';
import type { Duplex } from 'node:stream';
import { StringDecoder } from 'node:string_decoder';

import { parseCookie } from 'cookie';
import type { Client, ClientChannel } from 'ssh2';
import { WebSocket, WebSocketServer } from 'ws';

import { SESSION_COOKIE } from '../auth/cookie.js';
import { resolveSession, sessionDeadline } from '../auth/session.js';
import { sshService } from '../modules/ssh/service.js';
import { logger } from '../utils/logger.js';

/**
 * SSH 终端 WebSocket。
 *
 * 与应用的 /ws 分开：终端是高频二进制流，独立连接避免和业务事件互相影响。
 * 升级阶段校验 Cookie + 主机归属，每个用户限制并发会话数。
 *
 * 关闭码约定（前端 web/src/apps/ssh/SshApp.vue 依赖这些值）：
 * - 1000 shell 正常退出 / SSH 断开，前端不再重连
 * - 1012 服务端关闭或重启，前端自动重连
 * - 4001 登录态失效 / 会话被吊销 / 会话过期，终端会话按终态关闭
 * - 4004 主机配置不存在
 * - 4029 并发或连接频率超限（前端原因为 retryable 时继续退避重试）
 */

interface TerminalSession {
  userId: string;
  sessionId: string;
  expiresAt: number;
  expiryTimer: NodeJS.Timeout | null;
  client: Client;
  shell: ClientChannel | null;
  closed: boolean;
  /** 最近一次收到客户端消息 / pong 的时间，用于判定链路是否假死 */
  lastSeenAt: number;
  /** 前端标签页传来的稳定 key，重连时用来替换旧连接 */
  key: string;
  /** shell 打开前收到的尺寸请求，打开时直接使用，避免 80x24 初始尺寸竞态 */
  cols: number;
  rows: number;
  /** 背压：输出是否已暂停 */
  paused: boolean;
  /** 背压恢复检查定时器 */
  flowTimer: NodeJS.Timeout | null;
}

const MAX_SESSIONS_PER_USER = 20;
/** 每用户每分钟最多发起多少次终端升级，防止异常循环反复新建 SSH 连接（20 个标签同时重连也不受限） */
const MAX_UPGRADES_PER_MINUTE = 240;
/** 升级握手/认证阶段的超时，防止未认证 socket 长期占用资源 */
const UPGRADE_TIMEOUT_MS = 10_000;
/** Node 定时器最大可设置延时（2^31 - 1 毫秒），超过会溢出成 1ms 立即触发 */
const MAX_TIMER_DELAY_MS = 2_147_483_647;

/**
 * 心跳间隔。必须小于常见反向代理的空闲超时（Nginx 默认 60s、Cloudflare 约 100s），
 * 否则终端空闲一会儿就会被代理掐断。
 */
const HEARTBEAT_MS = 25_000;

/** 连续多久没有任何响应就认为连接已经死了，主动回收 SSH 会话 */
const HEARTBEAT_TIMEOUT_MS = 100_000;

/** WebSocket 发送缓冲高/低水位：超过高水位暂停 SSH 输出，低于低水位恢复 */
const WS_BUFFER_HIGH = 1024 * 1024;
const WS_BUFFER_LOW = 256 * 1024;
const FLOW_CHECK_MS = 100;

const CLOSE_SESSION_INVALID = 4001;
const CLOSE_HOST_NOT_FOUND = 4004;
const CLOSE_TOO_MANY = 4029;
const CLOSE_SERVER_RESTART = 1012;

const KEY_PATTERN = /^[A-Za-z0-9_-]{1,128}$/;

/** ssh2 的 CJS 导出无法被 ESM 静态分析，用 createRequire 拿构造函数 */
const { Client: SshClient } = createRequire(import.meta.url)('ssh2') as typeof import('ssh2');

const sessions = new Map<WebSocket, TerminalSession>();
const userCount = new Map<string, number>();
/** userId + key -> 当前 WebSocket，重连时替换旧连接 */
const sessionKeys = new Map<string, WebSocket>();
/** 每用户最近一分钟的升级时间戳 */
const upgradeAttempts = new Map<string, number[]>();

let wss: WebSocketServer | null = null;
let heartbeat: NodeJS.Timeout | null = null;
let closing = false;

function send(ws: WebSocket, payload: unknown): boolean {
  if (ws.readyState !== WebSocket.OPEN) return false;
  try {
    ws.send(JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

function keyOf(userId: string, key: string): string {
  return `${userId}\u0000${key}`;
}

/** userCount 同时包含已建立会话和正在异步握手的预留名额 */
function reserveUserSlot(userId: string): boolean {
  const current = userCount.get(userId) ?? 0;
  if (current >= MAX_SESSIONS_PER_USER) return false;
  userCount.set(userId, current + 1);
  return true;
}

function releaseUserSlot(userId: string): void {
  const count = (userCount.get(userId) ?? 1) - 1;
  if (count <= 0) userCount.delete(userId);
  else userCount.set(userId, count);
}

function isSameOrigin(req: IncomingMessage): boolean {
  const origin = req.headers.origin;
  // 非浏览器客户端不带 Origin，放行；浏览器必须同源，防跨站 WebSocket 劫持
  if (!origin) return true;
  try {
    return new URL(origin).host === req.headers.host;
  } catch {
    return false;
  }
}

function allowUpgrade(userId: string): boolean {
  const now = Date.now();
  const windowStart = now - 60_000;
  const list = (upgradeAttempts.get(userId) ?? []).filter((at) => at > windowStart);
  if (list.length >= MAX_UPGRADES_PER_MINUTE) {
    upgradeAttempts.set(userId, list);
    return false;
  }
  list.push(now);
  upgradeAttempts.set(userId, list);
  return true;
}

function setPaused(session: TerminalSession, paused: boolean): void {
  if (session.paused === paused) return;
  session.paused = paused;
  try {
    if (paused) {
      session.shell?.pause();
      session.shell?.stderr.pause();
    } else {
      session.shell?.resume();
      session.shell?.stderr.resume();
    }
  } catch {
    // 流已关闭时忽略
  }
}

function clearFlowTimer(session: TerminalSession): void {
  if (session.flowTimer) {
    clearInterval(session.flowTimer);
    session.flowTimer = null;
  }
}

/** 慢客户端保护：WebSocket 缓冲堆积时暂停 SSH 输出，回落后再恢复，避免内存无限增长 */
function updateFlowControl(ws: WebSocket, session: TerminalSession): void {
  if (session.closed || !session.shell) return;
  if (!session.paused && ws.bufferedAmount > WS_BUFFER_HIGH) {
    setPaused(session, true);
    if (!session.flowTimer) {
      session.flowTimer = setInterval(() => {
        if (session.closed || ws.readyState !== WebSocket.OPEN) return;
        if (ws.bufferedAmount <= WS_BUFFER_LOW) {
          clearFlowTimer(session);
          setPaused(session, false);
        }
      }, FLOW_CHECK_MS);
      session.flowTimer.unref();
    }
  }
}

function sendData(ws: WebSocket, session: TerminalSession, text: string): void {
  if (!text || session.closed || ws.readyState !== WebSocket.OPEN) return;
  try {
    ws.send(JSON.stringify({ t: 'data', data: text }));
  } catch {
    return;
  }
  updateFlowControl(ws, session);
}

/** 发送关闭通知并按约定关闭码关闭 WebSocket（只执行一次） */
function endSession(ws: WebSocket, session: TerminalSession, code: number, reason: string): void {
  if (session.closed) return;
  session.closed = true;
  send(ws, { t: 'close', reason });
  if (ws.readyState === WebSocket.OPEN) {
    try {
      ws.close(code, reason.slice(0, 120));
    } catch {
      try {
        ws.terminate();
      } catch {
        // 忽略
      }
    }
  }
}

/** 出错时先下发错误信息再关闭，前端据此判断是否继续重试 */
function failSession(ws: WebSocket, session: TerminalSession, message: string): void {
  if (session.closed) return;
  session.closed = true;
  send(ws, { t: 'error', message });
  if (ws.readyState === WebSocket.OPEN) {
    try {
      ws.close(1011, 'terminal error');
    } catch {
      // 忽略
    }
  }
  cleanup(ws);
}

function cleanup(ws: WebSocket): void {
  const session = sessions.get(ws);
  if (!session) return;
  session.closed = true;
  sessions.delete(ws);
  if (session.expiryTimer) {
    clearTimeout(session.expiryTimer);
    session.expiryTimer = null;
  }
  clearFlowTimer(session);

  const key = keyOf(session.userId, session.key);
  if (session.key && sessionKeys.get(key) === ws) sessionKeys.delete(key);

  releaseUserSlot(session.userId);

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

async function authorize(req: IncomingMessage) {
  const cookieHeader = req.headers.cookie;
  if (!cookieHeader) return null;

  const token = parseCookie(cookieHeader)[SESSION_COOKIE];
  if (!token) return null;

  return resolveSession(token);
}

/**
 * 升级阶段拒绝时也完成握手，然后用应用层 error 帧 + 关闭码告知原因。
 * 直接写 HTTP 401/404/429 的话浏览器只会看到 1006，前端无法区分原因，只能盲目重试。
 */
function failUpgrade(
  req: IncomingMessage,
  socket: Duplex,
  head: Buffer,
  closeCode: number,
  closeReason: string,
  message: string,
  retryable: boolean,
): void {
  const server = wss;
  if (!server) {
    socket.destroy();
    return;
  }
  try {
    server.handleUpgrade(req, socket, head, (ws) => {
      ws.on('error', () => undefined);
      send(ws, { t: 'error', code: closeCode, message, retryable });
      try {
        ws.close(closeCode, closeReason.slice(0, 120));
      } catch {
        // 忽略
      }
    });
  } catch {
    socket.destroy();
  }
}

/** 按会话截止时间安排过期定时器；超出 Node 定时器上限时分段重排 */
function scheduleExpiry(ws: WebSocket, session: TerminalSession): void {
  if (session.expiryTimer) {
    clearTimeout(session.expiryTimer);
    session.expiryTimer = null;
  }
  if (session.closed || !Number.isFinite(session.expiresAt)) return;
  const remaining = session.expiresAt - Date.now();
  if (remaining <= 0) {
    endSession(ws, session, CLOSE_SESSION_INVALID, 'session expired');
    cleanup(ws);
    return;
  }
  const delay = Math.min(remaining, MAX_TIMER_DELAY_MS);
  session.expiryTimer = setTimeout(() => {
    session.expiryTimer = null;
    if (session.closed) return;
    // 会话可能已滑动续期；以数据库中的当前截止时间为准，不能沿用建连时的旧值
    const deadline = sessionDeadline(session.sessionId);
    if (deadline === null) {
      endSession(ws, session, CLOSE_SESSION_INVALID, 'session expired');
      cleanup(ws);
      return;
    }
    session.expiresAt = deadline;
    scheduleExpiry(ws, session);
  }, delay);
  session.expiryTimer.unref();
}

/** 心跳时同步会话截止时间；会话被撤销或到期时立即关闭终端 */
function refreshSessionDeadline(ws: WebSocket, session: TerminalSession): boolean {
  const deadline = sessionDeadline(session.sessionId);
  if (deadline === null) {
    endSession(ws, session, CLOSE_SESSION_INVALID, 'session invalid');
    cleanup(ws);
    return false;
  }
  if (deadline !== session.expiresAt) {
    session.expiresAt = deadline;
    scheduleExpiry(ws, session);
  }
  return true;
}

export function attachTerminal(server: HttpServer): void {
  closing = false;
  wss = new WebSocketServer({ noServer: true, maxPayload: 256 * 1024 });

  server.on('upgrade', (req, socket, head) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (url.pathname !== '/ws/terminal') return;
    if (closing) {
      socket.destroy();
      return;
    }
    if (!isSameOrigin(req)) {
      socket.write('HTTP/1.1 403 Forbidden\r\n\r\n');
      socket.destroy();
      return;
    }

    // 认证/握手阶段设置超时，避免未认证连接长期挂起占用 socket
    const upgradeTimer = setTimeout(() => socket.destroy(), UPGRADE_TIMEOUT_MS);
    upgradeTimer.unref();
    const clearUpgradeTimer = () => clearTimeout(upgradeTimer);
    socket.once('close', clearUpgradeTimer);

    void (async () => {
      const sessionUser = await authorize(req);
      if (!sessionUser) {
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_SESSION_INVALID,
          'session invalid',
          '登录状态已失效，请重新登录',
          false,
        );
        return;
      }
      const user = sessionUser.user;

      if (!allowUpgrade(user.id)) {
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_TOO_MANY,
          'too many requests',
          '连接尝试过于频繁，请稍后再试',
          true,
        );
        return;
      }

      const hostId = url.searchParams.get('hostId') ?? '';
      if (!hostId) {
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_HOST_NOT_FOUND,
          'host not found',
          '缺少主机参数',
          false,
        );
        return;
      }

      const rawKey = url.searchParams.get('key') ?? '';
      const key = KEY_PATTERN.test(rawKey) ? rawKey : '';

      // 同一标签页重连时替换仍然挂在服务端的旧连接，避免旧会话占满并发上限
      if (key) {
        const oldWs = sessionKeys.get(keyOf(user.id, key));
        if (oldWs) {
          if (sessions.has(oldWs)) cleanup(oldWs);
          try {
            oldWs.terminate();
          } catch {
            // 忽略
          }
        }
      }

      if (!reserveUserSlot(user.id)) {
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_TOO_MANY,
          'too many sessions',
          `最多同时打开 ${MAX_SESSIONS_PER_USER} 个终端`,
          true,
        );
        return;
      }
      let slotHeld = true;
      const releasePendingSlot = () => {
        if (!slotHeld) return;
        slotHeld = false;
        releaseUserSlot(user.id);
      };
      socket.once('close', releasePendingSlot);

      let config;
      try {
        config = await sshService.resolveConnectConfig(user.id, hostId);
      } catch (error) {
        clearUpgradeTimer();
        releasePendingSlot();
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_HOST_NOT_FOUND,
          'host not found',
          (error as Error).message || 'SSH 配置不存在',
          false,
        );
        return;
      }

      // 解析配置期间可能已登出/被封禁；建立 SSH 前必须重新确认会话仍有效
      const deadline = sessionDeadline(sessionUser.sessionId);
      if (deadline === null) {
        clearUpgradeTimer();
        releasePendingSlot();
        failUpgrade(
          req,
          socket,
          head,
          CLOSE_SESSION_INVALID,
          'session invalid',
          '登录状态已失效，请重新登录',
          false,
        );
        return;
      }

      const target = wss;
      if (!target) {
        clearUpgradeTimer();
        releasePendingSlot();
        socket.destroy();
        return;
      }

      target.handleUpgrade(req, socket, head, (ws) => {
        clearUpgradeTimer();
        slotHeld = false;
        if (key) {
          const previous = sessionKeys.get(keyOf(user.id, key));
          if (previous && previous !== ws) {
            if (sessions.has(previous)) cleanup(previous);
            try {
              previous.terminate();
            } catch {
              // 忽略
            }
          }
          sessionKeys.set(keyOf(user.id, key), ws);
        }

        const session: TerminalSession = {
          userId: user.id,
          sessionId: sessionUser.sessionId,
          expiresAt: deadline,
          expiryTimer: null,
          client: new SshClient(),
          shell: null,
          closed: false,
          lastSeenAt: Date.now(),
          key,
          cols: 80,
          rows: 24,
          paused: false,
          flowTimer: null,
        };
        sessions.set(ws, session);

        scheduleExpiry(ws, session);

        ws.on('close', () => cleanup(ws));
        ws.on('error', () => cleanup(ws));
        ws.on('pong', () => {
          session.lastSeenAt = Date.now();
        });
        ws.on('message', (raw) => {
          let parsed: unknown;
          try {
            parsed = JSON.parse(raw.toString());
          } catch {
            return;
          }
          // null / 数组 / 原始值帧直接忽略，避免属性访问抛异常崩掉进程
          if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return;
          const message = parsed as {
            t?: string;
            data?: string;
            cols?: number;
            rows?: number;
          };

          session.lastSeenAt = Date.now();

          if (message.t === 'input' && typeof message.data === 'string') {
            try {
              session.shell?.write(message.data);
            } catch {
              // 终端已关闭时忽略
            }
          } else if (message.t === 'resize') {
            const cols = Math.max(20, Math.min(500, Number(message.cols) || 80));
            const rows = Math.max(5, Math.min(200, Number(message.rows) || 24));
            session.cols = cols;
            session.rows = rows;
            try {
              session.shell?.setWindow(rows, cols, 0, 0);
            } catch {
              // 终端已关闭时忽略
            }
          } else if (message.t === 'ping') {
            send(ws, { t: 'pong' });
          }
        });

        session.client.on('ready', () => {
          if (session.closed) return;
          const cols = session.cols;
          const rows = session.rows;
          session.client.shell({ term: 'xterm-256color', cols, rows }, (error, stream) => {
            if (error) {
              failSession(ws, session, `打开终端失败：${error.message}`);
              return;
            }
            if (session.closed) {
              try {
                stream.close();
              } catch {
                // 忽略
              }
              return;
            }

            session.shell = stream;
            // 请求 shell 期间尺寸可能又变了，补一次最终尺寸
            if (session.cols !== cols || session.rows !== rows) {
              try {
                stream.setWindow(session.rows, session.cols, 0, 0);
              } catch {
                // 忽略
              }
            }
            send(ws, { t: 'ready' });

            // SSH 流的 chunk 边界不保证落在 UTF-8 字符边界上，必须用 StringDecoder 拼接
            const stdoutDecoder = new StringDecoder('utf8');
            const stderrDecoder = new StringDecoder('utf8');
            stream.on('data', (chunk: Buffer) => {
              sendData(ws, session, stdoutDecoder.write(chunk));
            });
            stream.stderr.on('data', (chunk: Buffer) => {
              sendData(ws, session, stderrDecoder.write(chunk));
            });
            stream.on('close', () => {
              const stdoutRest = stdoutDecoder.end();
              const stderrRest = stderrDecoder.end();
              sendData(ws, session, stdoutRest);
              sendData(ws, session, stderrRest);
              endSession(ws, session, 1000, 'shell exited');
              cleanup(ws);
            });
          });
        });

        session.client.on('error', (error) => {
          failSession(ws, session, `SSH 连接失败：${error.message}`);
        });

        session.client.on('close', () => {
          if (!session.closed) {
            endSession(ws, session, 1000, 'ssh closed');
            cleanup(ws);
          }
        });

        try {
          session.client.connect(config);
        } catch (error) {
          failSession(ws, session, `SSH 连接失败：${(error as Error).message}`);
        }

        logger.debug({ userId: user.id, hostId }, 'terminal session opened');
      });
    })().catch(() => {
      socket.destroy();
    });
  });

  // 空闲保活：只靠 SSH 自己的 keepalive 保不住浏览器 ↔ 服务端这一段，
  // 反向代理会按「没有数据帧」计时并在 60s 左右切断 WebSocket。
  heartbeat = setInterval(() => {
    const now = Date.now();
    for (const [ws, session] of [...sessions]) {
      if (ws.readyState !== WebSocket.OPEN) {
        cleanup(ws);
        continue;
      }

      // 浏览器被挂起 / 网络中断时 pong 不会回来，超时后直接断开回收 SSH 会话；
      // 不发 close 文本帧，让浏览器识别为异常关闭并触发自动重连
      if (now - session.lastSeenAt > HEARTBEAT_TIMEOUT_MS) {
        ws.terminate();
        cleanup(ws);
        continue;
      }

      if (!refreshSessionDeadline(ws, session)) continue;

      // 原生 ping 帧 + 应用层 ping 各发一份：
      // 前者让浏览器自动回 pong，后者保证只转发数据帧的代理也能看到流量
      try {
        ws.ping();
      } catch {
        // 连接已经不可用，下一轮会被清理
      }
      send(ws, { t: 'ping' });
    }
  }, HEARTBEAT_MS);
  heartbeat.unref();
}

/** 停用 / 删除账号时关闭该用户全部终端 */
export function closeUserTerminals(userId: string, reason = 'account changed'): void {
  for (const [ws, session] of [...sessions]) {
    if (session.userId !== userId) continue;
    endSession(ws, session, CLOSE_SESSION_INVALID, reason);
    cleanup(ws);
  }
}

/** 撤销某个登录设备时关闭该设备的终端 */
export function closeSessionTerminals(sessionId: string, reason = 'session revoked'): void {
  for (const [ws, session] of [...sessions]) {
    if (session.sessionId !== sessionId) continue;
    endSession(ws, session, CLOSE_SESSION_INVALID, reason);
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
    endSession(ws, session, CLOSE_SESSION_INVALID, reason);
    cleanup(ws);
  }
}

export async function closeTerminal(_reason = 'shutdown'): Promise<void> {
  closing = true;
  if (heartbeat) {
    clearInterval(heartbeat);
    heartbeat = null;
  }
  const server = wss;
  wss = null;

  const sockets: WebSocket[] = [];
  for (const [ws, session] of [...sessions]) {
    sockets.push(ws);
    // 服务端重启/关闭：发送可重连关闭码，前端会自动重连
    if (!session.closed) {
      session.closed = true;
      if (ws.readyState === WebSocket.OPEN) {
        try {
          ws.close(CLOSE_SERVER_RESTART, 'shutdown');
        } catch {
          try {
            ws.terminate();
          } catch {
            // 忽略
          }
        }
      }
    }
    cleanup(ws);
  }

  if (!server) return;
  await new Promise<void>((resolve) => {
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve();
    };
    const timer = setTimeout(() => {
      for (const ws of sockets) {
        try {
          ws.terminate();
        } catch {
          // 忽略
        }
      }
      done();
    }, 500);
    timer.unref();
    server.close(done);
  });
  sessions.clear();
  userCount.clear();
  sessionKeys.clear();
  upgradeAttempts.clear();
}
