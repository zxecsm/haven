import type { IncomingMessage, Server as HttpServer } from 'node:http';
import { randomUUID } from 'node:crypto';

import { parseCookie } from 'cookie';
import { WebSocket, WebSocketServer } from 'ws';

import { SESSION_COOKIE } from '../auth/cookie.js';
import { resolveSession, sessionDeadline, type SessionUser } from '../auth/session.js';
import type { PublicUser } from '../modules/user/types.js';
import { logger } from '../utils/logger.js';
import { currentBuildId } from '../web/build.js';
import type { ClientMessage, EventMessage, ServerMessage } from './protocol.js';
import { emitPresenceChange } from './presence.js';

interface ClientDevice {
  id: string;
  name: string;
  volume: number;
}

interface Client {
  id: string;
  user: PublicUser;
  sessionId: string;
  expiresAt: number;
  ws: WebSocket;
  topics: Set<string>;
  alive: boolean;
  device: ClientDevice | null;
}

export interface OnlineDevice {
  id: string;
  name: string;
  volume: number;
}

const HISTORY_SIZE = 500;
const MAX_BUFFERED_BYTES = 1024 * 1024;
const MAX_CONNECTIONS_PER_USER = 10;
const HEARTBEAT_MS = 30_000;

const clients = new Map<WebSocket, Client>();
const byUser = new Map<string, Set<WebSocket>>();
const history = new Map<string, EventMessage[]>();

let sequence = 0;
let wss: WebSocketServer | null = null;
let heartbeat: NodeJS.Timeout | null = null;
let shuttingDown = false;

export function publish(topic: string, data: unknown): EventMessage {
  return emitEvent(topic, data);
}

/** 只推给指定用户（聊天消息），其它订阅者收不到 */
export function publishToUsers(
  userIds: string[],
  topic: string,
  data: unknown,
  excludeConnId?: string,
): EventMessage {
  return emitEvent(topic, data, new Set(userIds), excludeConnId);
}

export function publishToUser(
  userId: string,
  topic: string,
  data: unknown,
  excludeConnId?: string,
): EventMessage {
  return publishToUsers([userId], topic, data, excludeConnId);
}

/** 当前用户在线客户端列表（按设备去重） */
export function listUserDevices(userId: string): OnlineDevice[] {
  const devices = new Map<string, OnlineDevice>();
  for (const client of clients.values()) {
    if (client.user.id !== userId || !client.device) continue;
    devices.set(client.device.id, { ...client.device });
  }
  return [...devices.values()].sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'));
}

export function isUserDeviceOnline(userId: string, deviceId: string): boolean {
  for (const client of clients.values()) {
    if (client.user.id === userId && client.device?.id === deviceId) return true;
  }
  return false;
}

function broadcastDevices(userId: string): void {
  publishToUser(userId, 'music', { type: 'devices', devices: listUserDevices(userId) });
}

function emitEvent(
  topic: string,
  data: unknown,
  targets?: Set<string>,
  excludeConnId?: string,
): EventMessage {
  sequence += 1;
  const event: EventMessage = { t: 'event', topic, seq: sequence, ts: Date.now(), data };

  // 定向事件（聊天、通知）只属于指定用户，不能进入全局历史；
  // 否则其它用户断线重连补发时可能看到别人的消息。
  if (!targets) {
    const list = history.get(topic) ?? [];
    list.push(event);
    if (list.length > HISTORY_SIZE) list.shift();
    history.set(topic, list);
  }

  for (const client of clients.values()) {
    if (!client.topics.has(topic)) continue;
    if (targets && !targets.has(client.user.id)) continue;
    // 剪贴板等场景：发送方自己的连接不需要再收一遍
    if (excludeConnId && client.id === excludeConnId) continue;
    send(client.ws, event);
  }
  return event;
}

function send(ws: WebSocket, message: ServerMessage): void {
  if (ws.readyState !== WebSocket.OPEN) return;
  // 慢客户端保护：堆积超过 1MB 就丢弃本次推送，避免拖垮整个进程
  if (ws.bufferedAmount > MAX_BUFFERED_BYTES) return;
  ws.send(JSON.stringify(message));
}

function replay(ws: WebSocket, topic: string, since: number): void {
  const list = history.get(topic);
  if (!list || list.length === 0) return;

  const first = list[0];
  const last = list[list.length - 1];

  // 缓冲区已经覆盖不到请求的位置，让客户端改走 HTTP 全量拉取
  if (first && last && (since < first.seq - 1 || since > last.seq)) {
    send(ws, { t: 'resync', topics: [topic] });
    return;
  }

  for (const event of list) {
    if (event.seq > since) send(ws, event);
  }
}

function authenticate(req: IncomingMessage): SessionUser | null {
  const cookieHeader = req.headers.cookie;
  if (!cookieHeader) return null;

  const token = parseCookie(cookieHeader)[SESSION_COOKIE];
  if (!token) return null;

  // 与 HTTP 请求共用同一套数据库会话，WS 也支持立即吊销
  return resolveSession(token);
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

function handleMessage(client: Client, raw: WebSocket.RawData): void {
  let message: ClientMessage;
  try {
    message = JSON.parse(raw.toString()) as ClientMessage;
  } catch {
    return;
  }

  switch (message.t) {
    case 'sub': {
      for (const topic of message.topics.slice(0, 20)) client.topics.add(topic);
      send(client.ws, {
        t: 'haven',
        connId: client.id,
        serverTime: Date.now(),
        topics: [...client.topics],
        buildId: currentBuildId(),
      });
      if (typeof message.seq === 'number') {
        for (const topic of message.topics) replay(client.ws, topic, message.seq);
      }
      break;
    }
    case 'unsub': {
      for (const topic of message.topics) client.topics.delete(topic);
      break;
    }
    case 'device': {
      const id = typeof message.deviceId === 'string' ? message.deviceId.trim().slice(0, 64) : '';
      if (!id) {
        client.device = null;
        broadcastDevices(client.user.id);
        break;
      }
      client.device = {
        id,
        name: (message.deviceName ?? '').trim().slice(0, 64) || '未命名客户端',
        volume:
          typeof message.volume === 'number' && Number.isFinite(message.volume)
            ? Math.max(0, Math.min(1, message.volume))
            : (client.device?.volume ?? 0.8),
      };
      broadcastDevices(client.user.id);
      break;
    }
    case 'ping': {
      send(client.ws, { t: 'pong', id: message.id });
      break;
    }
    default:
      break;
  }
}

function dropClient(ws: WebSocket): void {
  const client = clients.get(ws);
  if (!client) return;
  const hadDevice = Boolean(client.device);

  clients.delete(ws);
  const sockets = byUser.get(client.user.id);
  sockets?.delete(ws);
  if (sockets && sockets.size === 0) {
    byUser.delete(client.user.id);
    if (!shuttingDown) emitPresenceChange(client.user.id, false);
  }
  if (hadDevice && !shuttingDown) broadcastDevices(client.user.id);
}

export function attachRealtime(server: HttpServer): void {
  shuttingDown = false;
  wss = new WebSocketServer({ noServer: true, maxPayload: 64 * 1024 });

  server.on('upgrade', (req, socket, head) => {
    const pathname = new URL(req.url ?? '/', 'http://localhost').pathname;
    if (pathname !== '/ws') {
      // 其它升级路径交给独立模块（比如 /ws/terminal）处理
      return;
    }
    if (!isSameOrigin(req)) {
      socket.write('HTTP/1.1 403 Forbidden\r\n\r\n');
      socket.destroy();
      return;
    }

    const session = authenticate(req);
    if (!session) {
      socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
      socket.destroy();
      return;
    }
    const user = session.user;

    const existing = byUser.get(user.id) ?? new Set<WebSocket>();
    if (existing.size >= MAX_CONNECTIONS_PER_USER) {
      const oldest = existing.values().next().value;
      if (oldest) oldest.close(1008, 'too many connections');
    }

    wss?.handleUpgrade(req, socket, head, (ws) => {
      const client: Client = {
        id: randomUUID(),
        user,
        sessionId: session.sessionId,
        expiresAt: session.expiresAt,
        ws,
        topics: new Set(),
        alive: true,
        device: null,
      };

      const firstDevice = existing.size === 0;
      clients.set(ws, client);
      existing.add(ws);
      byUser.set(user.id, existing);

      if (firstDevice) emitPresenceChange(user.id, true);

      ws.on('pong', () => {
        client.alive = true;
      });
      ws.on('message', (raw) => handleMessage(client, raw));
      ws.on('close', () => dropClient(ws));
      ws.on('error', () => dropClient(ws));

      send(ws, {
        t: 'haven',
        connId: client.id,
        serverTime: Date.now(),
        topics: [],
        buildId: currentBuildId(),
      });
      logger.debug({ connId: client.id, userId: user.id }, 'ws connected');
    });
  });

  heartbeat = setInterval(() => {
    const now = Date.now();
    for (const client of clients.values()) {
      // 回查会话行：会话被踢下线、超出设备上限被 trim 或过期后立即断开实时连接
      const deadline = sessionDeadline(client.sessionId, now);
      if (deadline === null) {
        send(client.ws, { t: 'bye', reason: 'session expired' });
        client.ws.close(4001, 'session expired');
        dropClient(client.ws);
        continue;
      }
      client.expiresAt = deadline;
      if (!client.alive) {
        client.ws.terminate();
        dropClient(client.ws);
        continue;
      }
      client.alive = false;
      client.ws.ping();
    }
  }, HEARTBEAT_MS);
  heartbeat.unref();

  logger.debug('websocket 已挂载 /ws');
}

export function onlineAccounts(): string[] {
  return [...byUser.keys()];
}

/** 语义更清晰：返回在线的用户 ID */
export function onlineUserIds(): string[] {
  return [...byUser.keys()];
}

export function onlineCount(): number {
  return clients.size;
}

/** 管理员停用 / 删除 / 重置账号后，立即断开该用户所有实时连接 */
export function closeUserConnections(userId: string, reason = 'account changed'): void {
  const sockets = byUser.get(userId);
  if (!sockets) return;
  for (const ws of sockets) {
    send(ws, { t: 'bye', reason });
    ws.close(4001, reason);
  }
}

/** 退出某个登录设备时，只关闭这个 session 对应的实时连接 */
export function closeSessionConnections(sessionId: string, reason = 'session revoked'): void {
  for (const client of clients.values()) {
    if (client.sessionId !== sessionId) continue;
    send(client.ws, { t: 'bye', reason });
    client.ws.close(4001, reason);
  }
}

/** 退出其他设备：保留当前 session，关闭该用户其余连接 */
export function closeOtherSessionConnections(
  userId: string,
  keepSessionId: string,
  reason = 'session revoked',
): void {
  const sockets = byUser.get(userId);
  if (!sockets) return;
  for (const ws of sockets) {
    const client = clients.get(ws);
    if (!client || client.sessionId === keepSessionId) continue;
    send(ws, { t: 'bye', reason });
    ws.close(4001, reason);
  }
}

export async function closeRealtime(reason = 'restart'): Promise<void> {
  shuttingDown = true;
  if (heartbeat) clearInterval(heartbeat);
  heartbeat = null;

  for (const client of clients.values()) {
    send(client.ws, { t: 'bye', reason });
    client.ws.close(1001, reason);
  }

  await new Promise<void>((resolve) => {
    if (!wss) return resolve();
    wss.close(() => resolve());
  });
  wss = null;
}
