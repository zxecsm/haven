import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import WebSocket from 'ws';

const PASSWORD = 'login-notify-pass-123';
const CHROME_WINDOWS =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

interface LoginNotice {
  kind: 'login';
  sessionId: string;
  method: 'password' | 'passwordless' | 'register';
  device: { browser: string; os: string; mobile: boolean; label: string };
  ip: string;
  at: number;
}

interface WsEvent {
  topic: string;
  seq: number;
  data: Record<string, unknown>;
}

interface TestClient {
  events: WsEvent[];
  waitForEvent: (predicate: (event: WsEvent) => boolean, timeout?: number) => Promise<WsEvent>;
  close: () => Promise<void>;
}

let app: Express;
let server: Server;
let dataDir: string;
let aliceId = '';

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function waitFor(check: () => boolean, timeout = 2000): Promise<void> {
  const started = Date.now();
  while (!check()) {
    if (Date.now() - started > timeout) throw new Error('等待超时');
    await delay(20);
  }
}

function extractCookie(setCookie: string | string[] | undefined): string {
  const raw = Array.isArray(setCookie) ? setCookie[0] : setCookie;
  if (!raw) throw new Error('登录没有返回 Cookie');
  return raw.split(';')[0] ?? '';
}

async function login(username: string, userAgent?: string): Promise<string> {
  const req = request(app).post('/api/auth/login');
  if (userAgent) req.set('User-Agent', userAgent);
  const res = await req.send({ username, password: PASSWORD }).expect(200);
  return extractCookie(res.headers['set-cookie']);
}

async function connect(cookie: string): Promise<TestClient> {
  const port = (server.address() as AddressInfo).port;
  const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
  const events: WsEvent[] = [];
  let subscribed = false;

  ws.on('message', (raw) => {
    try {
      const message = JSON.parse(raw.toString()) as {
        t?: string;
        topic?: string;
        seq?: number;
        data?: unknown;
        topics?: unknown;
      };
      if (
        message.t === 'haven' &&
        Array.isArray(message.topics) &&
        message.topics.includes('auth')
      ) {
        subscribed = true;
      }
      if (
        message.t === 'event' &&
        typeof message.topic === 'string' &&
        typeof message.seq === 'number'
      ) {
        events.push({
          topic: message.topic,
          seq: message.seq,
          data: (message.data && typeof message.data === 'object' ? message.data : {}) as Record<
            string,
            unknown
          >,
        });
      }
    } catch {
      // 忽略无法解析的帧
    }
  });

  await once(ws, 'open');
  ws.send(JSON.stringify({ t: 'sub', topics: ['auth'] }));
  await waitFor(() => subscribed);

  return {
    events,
    waitForEvent: async (predicate, timeout = 2000) => {
      await waitFor(() => events.some(predicate), timeout);
      return events.find(predicate) as WsEvent;
    },
    close: async () => {
      if (ws.readyState === WebSocket.CLOSED) return;
      const closed = once(ws, 'close');
      if (ws.readyState !== WebSocket.CLOSING) ws.close();
      await closed;
    },
  };
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-login-notify-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { attachRealtime } = await import('../src/realtime/hub.js');
  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  server = createServer(app);
  attachRealtime(server);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));

  aliceId = ulid();
  userRepo.create({
    id: aliceId,
    username: 'login_alice',
    displayName: '登录提醒',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });

  const bobId = ulid();
  userRepo.create({
    id: bobId,
    username: 'login_bob',
    displayName: '旁观者',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
});

afterAll(async () => {
  const { closeRealtime } = await import('../src/realtime/hub.js');
  await closeRealtime('test');
  await new Promise<void>((resolve) => server.close(() => resolve()));
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('新设备登录提醒', () => {
  it('密码登录后通知其他在线设备，包含 IP 和登录方式', async () => {
    const alice = await connect(await login('login_alice'));
    const bob = await connect(await login('login_bob'));
    try {
      const newLogin = await request(app)
        .post('/api/auth/login')
        .set('User-Agent', CHROME_WINDOWS)
        .send({ username: 'login_alice', password: PASSWORD })
        .expect(200);

      const event = await alice.waitForEvent(
        (item) => item.topic === 'auth' && item.data.kind === 'login',
      );
      const data = event.data as unknown as LoginNotice;
      expect(data.method).toBe('password');
      expect(data.device).toEqual({
        browser: 'Chrome',
        os: 'Windows',
        mobile: false,
        label: 'Chrome · Windows',
      });
      expect(data.ip.length).toBeGreaterThan(0);
      expect(data.sessionId.length).toBeGreaterThan(0);
      expect(typeof data.at).toBe('number');

      await delay(80);
      expect(bob.events.some((item) => item.data.kind === 'login')).toBe(false);

      // 仅实时提醒，不落通知中心
      const cookie = extractCookie(newLogin.headers['set-cookie']);
      const list = await request(app).get('/api/notifications').set('Cookie', cookie).expect(200);
      expect(list.body.items.some((item: { kind: string }) => item.kind === 'login')).toBe(false);
      expect(list.body.unread).toBe(0);
    } finally {
      await alice.close();
      await bob.close();
    }
  });

  it('免密登录下发会话后通知其他在线设备', async () => {
    const existingCookie = await login('login_alice');
    const existing = await connect(existingCookie);
    try {
      const requestRes = await request(app)
        .post('/api/auth/passwordless/request')
        .set('User-Agent', CHROME_WINDOWS)
        .send({ username: 'login_alice' })
        .expect(200);
      const { requestId, number } = requestRes.body as { requestId: string; number: string };

      await existing.waitForEvent(
        (item) =>
          item.topic === 'auth' &&
          item.data.kind === 'login-request' &&
          item.data.requestId === requestId,
      );

      await request(app)
        .post('/api/auth/passwordless/approve')
        .set('Cookie', existingCookie)
        .send({ requestId, number })
        .expect(200);

      await request(app)
        .post('/api/auth/passwordless/status')
        .set('User-Agent', CHROME_WINDOWS)
        .send({ username: 'login_alice', requestId })
        .expect(200);

      const event = await existing.waitForEvent(
        (item) => item.topic === 'auth' && item.data.kind === 'login',
      );
      const data = event.data as unknown as LoginNotice;
      expect(data.method).toBe('passwordless');
      expect(data.device.label).toBe('Chrome · Windows');
      expect(data.ip.length).toBeGreaterThan(0);
    } finally {
      await existing.close();
    }
  });

  it('新登录会话本身不会收到自己的登录提醒', async () => {
    const firstCookie = await login('login_alice');
    const first = await connect(firstCookie);
    try {
      const secondLogin = await request(app)
        .post('/api/auth/login')
        .set('User-Agent', CHROME_WINDOWS)
        .send({ username: 'login_alice', password: PASSWORD })
        .expect(200);

      const loginEvent = await first.waitForEvent((item) => item.data.kind === 'login');
      const { sessionId } = loginEvent.data as unknown as LoginNotice;

      const second = await connect(extractCookie(secondLogin.headers['set-cookie']));
      try {
        const { notifyLogin } = await import('../src/modules/auth/loginNotice.js');
        notifyLogin(aliceId, sessionId, 'password', {
          ip: '10.0.0.2',
          userAgent: CHROME_WINDOWS,
        });

        const event = await first.waitForEvent(
          (item) => item.data.kind === 'login' && item.data.ip === '10.0.0.2',
        );
        expect((event.data as unknown as LoginNotice).sessionId).toBe(sessionId);

        await delay(80);
        expect(second.events.some((item) => item.data.kind === 'login')).toBe(false);
      } finally {
        await second.close();
      }
    } finally {
      await first.close();
    }
  });
});
