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

const PASSWORD = 'chat-ws-pass-123';
let app: Express;
let server: Server;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let conversationId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-ws-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { attachRealtime } = await import('../src/realtime/hub.js');
  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { friendRepo } = await import('../src/db/repos/friend.repo.js');
  const { ensureDirectConversation } = await import('../src/modules/chat/service.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  server = createServer(app);
  attachRealtime(server);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  aliceId = ulid();
  userRepo.create({
    id: aliceId,
    username: 'chat-ws_alice',
    displayName: '爱丽丝',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'chat-ws_alice', password: PASSWORD });

  friendRepo.addFriend(adminId, aliceId, Date.now());
  friendRepo.addFriend(aliceId, adminId, Date.now());
  conversationId = ensureDirectConversation(adminId, aliceId).id;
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
  const res = await request(app).post('/api/auth/login').send({ username, password: PASSWORD });
  const cookies = res.headers['set-cookie'];
  const raw = Array.isArray(cookies) ? cookies[0] : cookies;
  if (!raw) throw new Error('登录没有返回 Cookie');
  return raw.split(';')[0] ?? '';
}

function nextEvent(
  ws: WebSocket,
): Promise<{ topic: string; data: { message?: { mine: boolean } } }> {
  return new Promise((resolve) => {
    const onMessage = (raw: WebSocket.RawData) => {
      const message = JSON.parse(raw.toString()) as {
        t: string;
        topic?: string;
        data?: { message?: { mine: boolean } };
      };
      if (message.t !== 'event' || message.topic !== 'chat') return;
      ws.off('message', onMessage);
      resolve({ topic: message.topic, data: message.data ?? {} });
    };
    ws.on('message', onMessage);
  });
}

describe('聊天实时事件', () => {
  it('好友修改资料后，其他在线好友能收到 user-profile', async () => {
    const port = (server.address() as AddressInfo).port;
    const cookie = await loginCookie('admin');
    const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
    await once(ws, 'open');
    ws.send(JSON.stringify({ t: 'sub', topics: ['chat'] }));

    const profileEvent = new Promise<{ kind?: string; user?: { id: string } }>((resolve) => {
      const onMessage = (raw: WebSocket.RawData) => {
        const message = JSON.parse(raw.toString()) as {
          t: string;
          topic?: string;
          data?: { kind?: string; user?: { id: string } };
        };
        if (message.t !== 'event' || message.topic !== 'chat') return;
        if (message.data?.kind !== 'user-profile') return;
        ws.off('message', onMessage);
        resolve(message.data);
      };
      ws.on('message', onMessage);
    });

    await aliceAgent.patch('/api/users/me').send({ displayName: '新的爱丽丝' }).expect(200);

    const event = await Promise.race([
      profileEvent,
      new Promise<never>((_, reject) =>
        setTimeout(() => reject(new Error('等待资料更新事件超时')), 2000),
      ),
    ]);
    expect(event.user?.id).toBe(aliceId);

    ws.close();
    await once(ws, 'close');
  });

  it('在线好友抖一抖：写入最后一条消息并推送 nudge 事件', async () => {
    const port = (server.address() as AddressInfo).port;
    const cookie = await loginCookie('chat-ws_alice');
    const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
    await once(ws, 'open');
    ws.send(JSON.stringify({ t: 'sub', topics: ['chat'] }));

    const nudgeEvent = new Promise<{ kind?: string; peerId?: string }>((resolve) => {
      const onMessage = (raw: WebSocket.RawData) => {
        const message = JSON.parse(raw.toString()) as {
          t: string;
          topic?: string;
          data?: { kind?: string; peerId?: string };
        };
        if (message.t !== 'event' || message.topic !== 'chat') return;
        if (message.data?.kind !== 'nudge') return;
        ws.off('message', onMessage);
        resolve(message.data);
      };
      ws.on('message', onMessage);
    });

    const res = await adminAgent.post(`/api/chat/conversations/${conversationId}/nudge`).send({});
    expect(res.status).toBe(200);
    expect(res.body.online).toBe(true);

    const event = await Promise.race([
      nudgeEvent,
      new Promise<never>((_, reject) =>
        setTimeout(() => reject(new Error('等待抖一抖事件超时')), 2000),
      ),
    ]);
    expect(event.peerId).toBe(adminId);

    const contacts = await adminAgent.get('/api/chat/conversations');
    const contact = (
      contacts.body.items as { id: string; lastMessage: { content: string } | null }[]
    ).find((item) => item.id === conversationId);
    expect(contact?.lastMessage?.content).toBe('抖一抖');

    ws.close();
    await once(ws, 'close');
  });

  it('勿扰好友抖一抖：只写入普通消息，不推送 nudge 事件', async () => {
    const { resetNudgeGuard } = await import('../src/modules/chat/nudgeGuard.js');
    resetNudgeGuard();

    await aliceAgent.patch(`/api/chat/friends/${adminId}/muted`).send({ muted: true }).expect(200);

    const port = (server.address() as AddressInfo).port;
    const cookie = await loginCookie('chat-ws_alice');
    const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
    await once(ws, 'open');
    ws.send(JSON.stringify({ t: 'sub', topics: ['chat'] }));

    let nudged = false;
    ws.on('message', (raw: WebSocket.RawData) => {
      const message = JSON.parse(raw.toString()) as {
        t: string;
        topic?: string;
        data?: { kind?: string };
      };
      if (message.t === 'event' && message.topic === 'chat' && message.data?.kind === 'nudge') {
        nudged = true;
      }
    });

    const res = await adminAgent.post(`/api/chat/conversations/${conversationId}/nudge`).send({});
    expect(res.status).toBe(200);
    expect(res.body.online).toBe(true);
    expect(res.body.limited).toBeUndefined();

    await new Promise((resolve) => setTimeout(resolve, 500));
    expect(nudged).toBe(false);

    const contacts = await aliceAgent.get('/api/chat/conversations');
    const contact = (
      contacts.body.items as { id: string; lastMessage: { content: string } | null }[]
    ).find((item) => item.id === conversationId);
    expect(contact?.lastMessage?.content).toBe('抖一抖');

    ws.close();
    await once(ws, 'close');

    await aliceAgent.patch(`/api/chat/friends/${adminId}/muted`).send({ muted: false }).expect(200);
  });

  it('接收方收到的消息 mine 为 false，不会显示成自己发的', async () => {
    const port = (server.address() as AddressInfo).port;
    const cookie = await loginCookie('admin');
    const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
    await once(ws, 'open');
    ws.send(JSON.stringify({ t: 'sub', topics: ['chat'] }));

    const event = nextEvent(ws);
    const sent = await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '接收方视角' });

    expect(sent.status).toBe(201);
    expect(sent.body.mine).toBe(true);

    const received = await Promise.race([
      event,
      new Promise<never>((_, reject) =>
        setTimeout(() => reject(new Error('等待聊天事件超时')), 2000),
      ),
    ]);

    expect(received.data.message?.mine).toBe(false);
    ws.close();
    await once(ws, 'close');
  });
});
