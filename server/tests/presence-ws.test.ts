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

const PASSWORD = 'presence-ws-pass-123';
let app: Express;
let server: Server;
let dataDir: string;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let aliceId = '';
let bobId = '';

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function loginCookie(username: string): Promise<string> {
  const res = await request(app).post('/api/auth/login').send({ username, password: PASSWORD });
  const cookies = res.headers['set-cookie'];
  const raw = Array.isArray(cookies) ? cookies[0] : cookies;
  if (!raw) throw new Error('登录没有返回 Cookie');
  return raw.split(';')[0] ?? '';
}

async function connect(cookie: string): Promise<WebSocket> {
  const port = (server.address() as AddressInfo).port;
  const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
  await once(ws, 'open');
  return ws;
}

async function disconnect(ws: WebSocket): Promise<void> {
  ws.close();
  await once(ws, 'close');
}

async function presenceNotifications() {
  const list = await bobAgent.get('/api/notifications');
  return list.body.items.filter((item: { kind: string }) => item.kind === 'presence');
}

async function clearBob(): Promise<void> {
  await bobAgent.delete('/api/notifications').expect(204);
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-presence-ws-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { attachRealtime } = await import('../src/realtime/hub.js');
  const { initPresenceNotifications } = await import('../src/modules/presence/service.js');
  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  server = createServer(app);
  attachRealtime(server);
  initPresenceNotifications(40);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));

  aliceId = ulid();
  userRepo.create({
    id: aliceId,
    username: 'ws_alice',
    displayName: '爱丽丝',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  bobId = ulid();
  userRepo.create({
    id: bobId,
    username: 'ws_bob',
    displayName: '鲍勃',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });

  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'ws_alice', password: PASSWORD });
  bobAgent = request.agent(app);
  await bobAgent.post('/api/auth/login').send({ username: 'ws_bob', password: PASSWORD });

  await aliceAgent.post('/api/chat/friends/requests').send({ userId: bobId }).expect(201);
  const requests = await bobAgent.get('/api/chat/friends/requests');
  await bobAgent
    .post(`/api/chat/friends/requests/${requests.body.incoming[0].id}/accept`)
    .expect(200);

  // 清理建立好友关系时产生的通知
  await clearBob();
  await aliceAgent.delete('/api/notifications').expect(204);
});

afterAll(async () => {
  const { closeRealtime } = await import('../src/realtime/hub.js');
  await closeRealtime('test');
  await new Promise<void>((resolve) => server.close(() => resolve()));
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('WebSocket 在线状态', () => {
  it('第一台设备上线通知，第二台设备登录不再通知', async () => {
    const cookie1 = await loginCookie('ws_alice');
    const ws1 = await connect(cookie1);
    await delay(20);

    let items = await presenceNotifications();
    expect(items).toHaveLength(1);
    expect(items[0].title).toContain('上线了');

    await clearBob();

    const cookie2 = await loginCookie('ws_alice');
    const ws2 = await connect(cookie2);
    await delay(20);

    items = await presenceNotifications();
    expect(items).toHaveLength(0);

    // 关闭其中一台，仍然有设备在线
    await disconnect(ws2);
    await delay(80);
    items = await presenceNotifications();
    expect(items).toHaveLength(0);

    // 最后一台也断开后，才发离线通知
    await disconnect(ws1);
    await delay(120);
    items = await presenceNotifications();
    expect(items).toHaveLength(1);
    expect(items[0].title).toContain('离线了');
  });

  it('刷新页面或短暂断线重连不会重复发上线通知', async () => {
    const cookie = await loginCookie('ws_alice');
    const ws1 = await connect(cookie);
    await delay(20);
    await clearBob();

    // 断开后还在离线防抖窗口内就重连，视为从未离线
    await disconnect(ws1);
    const ws2 = await connect(cookie);
    await delay(20);

    expect(await presenceNotifications()).toHaveLength(0);

    await disconnect(ws2);
    await delay(120);
    const items = await presenceNotifications();
    expect(items).toHaveLength(1);
    expect(items[0].title).toContain('离线了');
  });

  it('隐身状态不触发上线 / 离线通知', async () => {
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    userRepo.updateProfile(aliceId, { stealth: true });
    await clearBob();

    const cookie = await loginCookie('ws_alice');
    const ws = await connect(cookie);
    await delay(20);
    expect(await presenceNotifications()).toHaveLength(0);

    await disconnect(ws);
    await delay(120);
    expect(await presenceNotifications()).toHaveLength(0);

    userRepo.updateProfile(aliceId, { stealth: false });
  });
});
