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

const PASSWORD = 'clip-pass-123';
let app: Express;
let server: Server;
let port = 0;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let aliceId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-clipboard-'));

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
  port = (server.address() as AddressInfo).port;

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });

  aliceId = ulid();
  userRepo.create({
    id: aliceId,
    username: 'clip_alice',
    displayName: '剪贴板测试',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'clip_alice', password: PASSWORD });
});

afterAll(async () => {
  const { closeRealtime } = await import('../src/realtime/hub.js');
  await closeRealtime('test');
  await new Promise<void>((resolve) => server.close(() => resolve()));
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

async function loginCookie(username: string): Promise<string> {
  const response = await request(app)
    .post('/api/auth/login')
    .send({ username, password: PASSWORD });
  const cookies = response.headers['set-cookie'];
  const raw = Array.isArray(cookies) ? cookies[0] : cookies;
  if (!raw) throw new Error('登录没有返回 Cookie');
  return raw.split(';')[0] ?? '';
}

interface ClipboardEvent {
  text: string;
  source: string;
  fromConnId: string;
}

/** 打开一条订阅了 clipboard 的 WS，返回连接和收到的剪贴板事件列表 */
async function openClipboardSocket(cookie: string): Promise<{
  ws: WebSocket;
  connId: string;
  events: ClipboardEvent[];
}> {
  const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
  await once(ws, 'open');

  const events: ClipboardEvent[] = [];
  let resolveHaven: (value: string) => void = () => undefined;
  const haven = new Promise<string>((resolve) => {
    resolveHaven = resolve;
  });

  ws.on('message', (raw: WebSocket.RawData) => {
    const message = JSON.parse(raw.toString()) as {
      t: string;
      connId?: string;
      topic?: string;
      data?: ClipboardEvent;
    };
    if (message.t === 'haven' && message.connId) resolveHaven(message.connId);
    if (message.t === 'event' && message.topic === 'clipboard' && message.data) {
      events.push(message.data);
    }
  });

  ws.send(JSON.stringify({ t: 'sub', topics: ['clipboard'] }));
  return { ws, connId: await haven, events };
}

describe('剪贴板', () => {
  it('未发送过时返回空内容', async () => {
    const res = await adminAgent.get('/api/clipboard');
    expect(res.status).toBe(200);
    expect(res.body).toEqual({ text: '', source: '', updatedAt: 0 });
  });

  it('保存后能读取最新一条，空白和换行原样保留', async () => {
    const text = '  第一行\n第二行\t结尾  ';
    const saved = await adminAgent.post('/api/clipboard').send({ text, source: 'Windows 客户端' });
    expect(saved.status).toBe(200);
    expect(saved.body.text).toBe(text);
    expect(saved.body.source).toBe('Windows 客户端');
    expect(saved.body.updatedAt).toBeGreaterThan(0);

    const latest = await adminAgent.get('/api/clipboard');
    expect(latest.body).toMatchObject({ text, source: 'Windows 客户端' });
  });

  it('后发覆盖前发，只保留一条', async () => {
    await adminAgent.post('/api/clipboard').send({ text: '第一条' });
    await adminAgent.post('/api/clipboard').send({ text: '第二条' });
    const latest = await adminAgent.get('/api/clipboard');
    expect(latest.body.text).toBe('第二条');
  });

  it('空内容会被拒绝', async () => {
    const res = await adminAgent.post('/api/clipboard').send({ text: '' });
    expect(res.status).toBe(400);
    expect(res.body.code).toBe('CLIPBOARD_EMPTY');
  });

  it('超过上限会被拒绝', async () => {
    const { getConfig } = await import('../src/config/index.js');
    const tooLarge = 'a'.repeat(getConfig().limits.clipboard.maxMb * 1024 * 1024 + 1);
    const res = await adminAgent.post('/api/clipboard').send({ text: tooLarge });
    expect(res.status).toBe(413);
    expect(res.body.code).toBe('CLIPBOARD_TOO_LARGE');
  });

  it('不同用户的剪贴板互相隔离', async () => {
    await adminAgent.post('/api/clipboard').send({ text: '管理员的秘密' });
    const alice = await aliceAgent.get('/api/clipboard');
    expect(alice.body.text).toBe('');

    await aliceAgent.post('/api/clipboard').send({ text: '爱丽丝的内容' });
    expect((await aliceAgent.get('/api/clipboard')).body.text).toBe('爱丽丝的内容');
    expect((await adminAgent.get('/api/clipboard')).body.text).toBe('管理员的秘密');
  });

  it('会写入通知中心并只保留最新一条记录', async () => {
    await aliceAgent
      .post('/api/clipboard')
      .send({ text: '一段很长的剪贴板内容\n带换行', source: 'Mac 客户端' });

    const first = await aliceAgent.get('/api/notifications');
    const notice = first.body.items.find((item: { kind: string }) => item.kind === 'clipboard');
    expect(notice).toBeTruthy();
    expect(notice.title).toBe('剪贴板（Mac 客户端）');
    expect(notice.body).toBe('一段很长的剪贴板内容 带换行');
    expect(notice.readAt).toBeNull();
    const unreadAfterFirst = first.body.unread;
    const firstId = notice.id;

    await aliceAgent.post('/api/clipboard').send({ text: '再次发送', source: 'Mac 客户端' });
    const second = await aliceAgent.get('/api/notifications');
    expect(second.body.unread).toBe(unreadAfterFirst);
    expect(
      second.body.items.filter((item: { kind: string }) => item.kind === 'clipboard'),
    ).toHaveLength(1);

    const latest = second.body.items.find((item: { kind: string }) => item.kind === 'clipboard');
    expect(latest.id).not.toBe(firstId);
    expect(latest.body).toBe('再次发送');
  });

  it('会把内容推给同账号的其它连接，发送连接自己不收', async () => {
    const cookie = await loginCookie('clip_alice');
    const sender = await openClipboardSocket(cookie);
    const receiver = await openClipboardSocket(cookie);

    await aliceAgent
      .post('/api/clipboard')
      .send({ text: '跨设备同步', source: 'Linux 客户端', clientConnId: sender.connId });

    await new Promise((resolve) => setTimeout(resolve, 200));

    expect(receiver.events).toHaveLength(1);
    expect(receiver.events[0]).toMatchObject({
      text: '跨设备同步',
      source: 'Linux 客户端',
      fromConnId: sender.connId,
    });
    expect(sender.events).toHaveLength(0);

    sender.ws.close();
    receiver.ws.close();
    await Promise.all([once(sender.ws, 'close'), once(receiver.ws, 'close')]);
  });
});
