import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'notify-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let conversationId = '';
let receiver: Server;
let receiverPort = 0;
let received: Array<{ method: string; headers: Record<string, unknown>; body: string }> = [];

function waitFor(check: () => boolean, timeout = 3000): Promise<void> {
  return new Promise((resolve, reject) => {
    const started = Date.now();
    const tick = (): void => {
      if (check()) return resolve();
      if (Date.now() - started > timeout) return reject(new Error('等待超时'));
      setTimeout(tick, 40);
    };
    tick();
  });
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-notify-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  aliceId = ulid();
  userRepo.create({
    id: aliceId,
    username: 'notify_alice',
    displayName: '通知测试',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'notify_alice', password: PASSWORD });

  receiver = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => {
      body += String(chunk);
    });
    req.on('end', () => {
      received.push({
        method: req.method ?? '',
        headers: req.headers as Record<string, unknown>,
        body,
      });
      res.statusCode = 200;
      res.end('ok');
    });
  });
  await new Promise<void>((resolve) => receiver.listen(0, '127.0.0.1', resolve));
  receiverPort = (receiver.address() as AddressInfo).port;
});

afterAll(async () => {
  await new Promise<void>((resolve) => receiver.close(() => resolve()));
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('全局通知', () => {
  it('好友申请会写入通知中心', async () => {
    const sent = await aliceAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(sent.status).toBe(201);

    const list = await adminAgent.get('/api/notifications');
    expect(list.status).toBe(200);
    expect(list.body.unread).toBe(1);

    const notice = list.body.items[0];
    expect(notice.kind).toBe('friend');
    expect(notice.title).toContain('通知测试');
    expect(notice.app).toBe('chat');
    expect(notice.payload.tab).toBe('requests');
    expect(notice.refType).toBe('friend');
    expect(notice.refId).toBe(aliceId);
    expect(notice.readAt).toBeNull();

    await adminAgent.post(`/api/notifications/${notice.id}/read`).expect(200);
    expect((await adminAgent.get('/api/notifications/unread')).body.count).toBe(0);
  });

  it('同意好友申请会通知申请人', async () => {
    const incoming = await adminAgent.get('/api/chat/friends/requests');
    const accepted = await adminAgent
      .post(`/api/chat/friends/requests/${incoming.body.incoming[0].id}/accept`)
      .expect(200);
    conversationId = accepted.body.conversation.id as string;

    const list = await aliceAgent.get('/api/notifications');
    expect(list.body.unread).toBe(1);

    const notice = list.body.items.find((item: { kind: string }) => item.kind === 'friend');
    expect(notice.title).toContain('已同意');
    expect(notice.app).toBe('chat');
    expect(notice.payload.conversationId).toBe(conversationId);
  });

  it('连续聊天消息合并成一条未读通知', async () => {
    await adminAgent.post('/api/notifications/read-all').expect(200);
    await aliceAgent.post('/api/notifications/read-all').expect(200);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '第一条' })
      .expect(201);
    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '第二条' })
      .expect(201);

    const list = await adminAgent.get('/api/notifications');
    expect(list.body.unread).toBe(1);

    const chats = list.body.items.filter(
      (item: { kind: string; readAt: number | null }) => item.kind === 'chat' && !item.readAt,
    );
    expect(chats).toHaveLength(1);
    expect(chats[0].title).toBe('通知测试');
    expect(chats[0].body).toBe('第二条');
    expect(chats[0].payload.conversationId).toBe(conversationId);
    expect(chats[0].refType).toBe('chat');
    expect(chats[0].refId).toBe(conversationId);
  });

  it('聊天通知标题优先显示好友备注', async () => {
    await adminAgent.patch(`/api/chat/friends/${aliceId}`).send({ remark: '小爱' }).expect(200);
    await adminAgent.delete('/api/notifications').expect(204);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '带备注的消息' })
      .expect(201);

    const list = await adminAgent.get('/api/notifications');
    const chat = list.body.items.find((item: { kind: string }) => item.kind === 'chat');
    expect(chat.title).toBe('小爱');
    expect(chat.payload).toHaveProperty('avatar');
  });

  it('按来源标记已读，再按类型和全部标记', async () => {
    await adminAgent
      .post('/api/notifications/read-ref')
      .send({ kind: 'chat', refId: conversationId })
      .expect(200);
    expect((await adminAgent.get('/api/notifications/unread')).body.count).toBe(0);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '又来一条' })
      .expect(201);
    expect((await adminAgent.get('/api/notifications/unread')).body.count).toBe(1);

    await adminAgent.post('/api/notifications/read-kind').send({ kind: 'friend' }).expect(200);
    expect((await adminAgent.get('/api/notifications/unread')).body.count).toBe(1);

    const all = await adminAgent.post('/api/notifications/read-all');
    expect(all.body.updated).toBeGreaterThan(0);
    expect((await adminAgent.get('/api/notifications/unread')).body.count).toBe(0);
  });

  it('聊天长文本通知保留全文', async () => {
    const text = '这是一条很长的聊天消息。'.repeat(30);
    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text })
      .expect(201);

    const list = await adminAgent.get('/api/notifications');
    const chat = list.body.items.find((item: { kind: string }) => item.kind === 'chat');
    expect(chat.body).toBe(text);
  });

  it('通知列表支持游标分页', async () => {
    const { notificationService } = await import('../src/modules/notifications/service.js');
    await adminAgent.delete('/api/notifications').expect(204);

    for (let index = 0; index < 35; index += 1) {
      notificationService.push({
        userId: adminId,
        kind: 'system',
        title: `分页通知 ${index}`,
        body: '',
        app: '',
      });
    }

    const first = await adminAgent.get('/api/notifications').query({ limit: 30 });
    expect(first.body.items).toHaveLength(30);
    expect(first.body.hasMore).toBe(true);
    expect(typeof first.body.nextCursor).toBe('string');

    const second = await adminAgent
      .get('/api/notifications')
      .query({ limit: 30, cursor: first.body.nextCursor });
    expect(second.body.items).toHaveLength(5);
    expect(second.body.hasMore).toBe(false);
    expect(second.body.nextCursor).toBeNull();

    const ids = new Set(
      [...first.body.items, ...second.body.items].map((item: { id: string }) => item.id),
    );
    expect(ids.size).toBe(35);

    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('通知超过上限时优先删除最旧的已读记录', async () => {
    const { notificationService } = await import('../src/modules/notifications/service.js');
    const { notificationRepo } = await import('../src/db/repos/notification.repo.js');
    await adminAgent.delete('/api/notifications').expect(204);

    for (let index = 0; index < 6; index += 1) {
      notificationService.push({
        userId: adminId,
        kind: 'system',
        title: `裁剪通知 ${index}`,
        body: '',
        app: '',
      });
    }

    const list = await adminAgent.get('/api/notifications').query({ limit: 30 });
    const ids = list.body.items.map((item: { id: string }) => item.id);
    for (const id of ids.slice(0, 3)) {
      await adminAgent.post(`/api/notifications/${id}/read`).expect(200);
    }

    notificationRepo.trim(adminId, 4);

    const after = await adminAgent.get('/api/notifications').query({ limit: 30 });
    expect(after.body.items).toHaveLength(4);
    expect(
      after.body.items.filter((item: { readAt: number | null }) => item.readAt === null),
    ).toHaveLength(3);

    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('可以删除单条或清空通知', async () => {
    const { notificationService } = await import('../src/modules/notifications/service.js');
    if ((await adminAgent.get('/api/notifications')).body.items.length === 0) {
      notificationService.push({
        userId: adminId,
        kind: 'system',
        title: '待删除通知',
        body: '',
        app: '',
      });
    }

    const list = await adminAgent.get('/api/notifications');
    const first = list.body.items[0];
    await adminAgent.delete(`/api/notifications/${first.id}`).expect(204);

    const afterDelete = await adminAgent.get('/api/notifications');
    expect(afterDelete.body.items.some((item: { id: string }) => item.id === first.id)).toBe(false);

    await adminAgent.delete('/api/notifications').expect(204);
    const cleared = await adminAgent.get('/api/notifications');
    expect(cleared.body.items).toHaveLength(0);
    expect(cleared.body.unread).toBe(0);
  });
});

describe('外部转发与收信', () => {
  const forwardConfig = () => ({
    enabled: true,
    method: 'POST',
    url: `http://127.0.0.1:${receiverPort}/hook`,
    headers: { 'x-test': 'yes' },
    body: '{"title":"{{title}}","text":"{{text}}","event":"{{event}}"}',
    contentType: 'application/json',
  });

  it('聊天通知会按配置转发', async () => {
    received = [];
    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: forwardConfig() })
      .expect(200);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '转发测试消息' })
      .expect(201);

    await waitFor(() => received.length > 0);
    const request = received[0] as { headers: Record<string, unknown>; body: string };
    expect(request.headers['x-test']).toBe('yes');
    const payload = JSON.parse(request.body) as { event: string; title: string; text: string };
    expect(payload.event).toBe('chat.message');
    expect(payload.title.length).toBeGreaterThan(0);
    expect(payload.text).toBe('转发测试消息');
  });

  it('连续聊天消息合并成一条外部转发', async () => {
    received = [];
    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), kinds: ['chat'] } })
      .expect(200);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '合并第一条' })
      .expect(201);
    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '合并第二条' })
      .expect(201);

    await waitFor(() => received.length > 0);
    // 合并窗口结束前不应产生第二条转发请求
    await new Promise((resolve) => setTimeout(resolve, 300));
    expect(received).toHaveLength(1);

    const payload = JSON.parse((received[0] as { body: string }).body) as {
      event: string;
      text: string;
    };
    expect(payload.event).toBe('chat.message');
    expect(payload.text).toContain('收到 2 条新消息');
    expect(payload.text).toContain('合并第一条');
    expect(payload.text).toContain('合并第二条');

    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), kinds: ['chat', 'presence', 'reminder'] } })
      .expect(200);
    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('勿扰通知不会转发', async () => {
    await adminAgent.patch(`/api/chat/friends/${aliceId}/muted`).send({ muted: true }).expect(200);
    received = [];

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '勿扰消息' })
      .expect(201);

    await new Promise((resolve) => setTimeout(resolve, 400));
    expect(received).toHaveLength(0);

    await adminAgent.patch(`/api/chat/friends/${aliceId}/muted`).send({ muted: false }).expect(200);
  });

  it('好友上下线按勿扰状态转发', async () => {
    received = [];
    const { notificationService } = await import('../src/modules/notifications/service.js');

    notificationService.push({
      userId: adminId,
      kind: 'presence',
      title: 'Alice 上线了',
      body: '',
      app: 'chat',
      payload: { peerId: aliceId, online: true },
      dedupeKey: `presence:${aliceId}`,
      refType: 'presence',
      refId: aliceId,
    });
    await waitFor(() => received.length > 0);
    const payload = JSON.parse((received[0] as { body: string }).body) as { event: string };
    expect(payload.event).toBe('presence.change');

    received = [];
    notificationService.push({
      userId: adminId,
      kind: 'presence',
      title: 'Alice 上线了',
      body: '',
      app: 'chat',
      payload: { peerId: aliceId, online: true, silent: true },
      dedupeKey: `presence:${aliceId}`,
      refType: 'presence',
      refId: aliceId,
    });
    await new Promise((resolve) => setTimeout(resolve, 400));
    expect(received).toHaveLength(0);
    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('测试发送能请求到目标接口', async () => {
    received = [];
    const result = await adminAgent
      .post('/api/notifications/forward/test')
      .send(forwardConfig())
      .expect(200);

    expect(result.body.ok).toBe(true);
    expect(result.body.status).toBe(200);
    expect(result.body.durationMs).toBeTypeOf('number');
    await waitFor(() => received.length > 0);
  });

  it('普通成员拒绝转发到内网 / 元数据地址', async () => {
    for (const url of ['http://169.254.169.254/latest/meta-data/', 'http://10.0.0.1/']) {
      const result = await aliceAgent
        .post('/api/notifications/forward/test')
        .send({ ...forwardConfig(), url });
      expect(result.status).toBe(400);
      expect(result.body.code).toBe('BAD_REQUEST');
    }
  });

  it('超级管理员可以保存内网转发地址', async () => {
    const internal = 'http://10.10.10.10:8080/hook';
    const saved = await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), url: internal } })
      .expect(200);
    expect(saved.body.forward.url).toBe(internal);

    // 还原成测试收信服务，避免影响后面的转发用例
    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: forwardConfig() })
      .expect(200);
  });

  it('只转发勾选的通知类型', async () => {
    received = [];
    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), kinds: ['reminder'] } })
      .expect(200);

    await aliceAgent
      .post(`/api/chat/conversations/${conversationId}/messages`)
      .send({ type: 'text', text: '不转发聊天' })
      .expect(201);
    await new Promise((resolve) => setTimeout(resolve, 400));
    expect(received).toHaveLength(0);

    const created = await adminAgent
      .post('/api/reminders')
      .send({ title: '只发待办', dueAt: Date.now() - 1000 })
      .expect(201);
    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    processDueReminders();

    await waitFor(() => received.length > 0);
    const payload = JSON.parse((received[0] as { body: string }).body) as {
      event: string;
      title: string;
    };
    expect(payload.event).toBe('reminder.due');
    expect(payload.title).toBe('只发待办');

    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), kinds: ['reminder'] } })
      .expect(200);
    await adminAgent.delete(`/api/reminders/${created.body.id}`).expect(204);
    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('待办到点通知也会转发', async () => {
    received = [];
    const created = await adminAgent
      .post('/api/reminders')
      .send({ title: '转发待办', dueAt: Date.now() - 1000 })
      .expect(201);

    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    processDueReminders();

    await waitFor(() => received.length > 0);
    const payload = JSON.parse((received[0] as { body: string }).body) as {
      event: string;
      title: string;
    };
    expect(payload.event).toBe('reminder.due');
    expect(payload.title).toBe('转发待办');

    await adminAgent.delete(`/api/reminders/${created.body.id}`).expect(204);
    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('不能转发到自己的收信接口', async () => {
    const enabled = await adminAgent
      .put('/api/notifications/settings')
      .send({ receive: { enabled: true } })
      .expect(200);
    const token = enabled.body.receive.token as string;
    expect(token).toBeTruthy();

    await adminAgent
      .put('/api/notifications/settings')
      .send({
        forward: {
          ...forwardConfig(),
          url: `http://127.0.0.1:${receiverPort}/api/s/${token}`,
        },
      })
      .expect(400);
  });

  it('外部收信接口可以开关并写入通知', async () => {
    const settings = await adminAgent.get('/api/notifications/settings').expect(200);
    const token = settings.body.receive.token as string;

    received = [];
    await adminAgent.delete('/api/notifications').expect(204);
    await adminAgent
      .put('/api/notifications/settings')
      .send({ forward: { ...forwardConfig(), kinds: ['external'] } })
      .expect(200);

    await request(app)
      .post(`/api/s/${token}`)
      .send({ text: '外部消息', title: '外部标题' })
      .expect(200);

    const list = await adminAgent.get('/api/notifications').expect(200);
    const external = list.body.items.find((item: { kind: string }) => item.kind === 'external');
    expect(external).toBeTruthy();
    expect(external.title).toBe('外部标题');
    expect(external.body).toBe('外部消息');
    expect(external.payload.external).toBe(true);

    // 勾选外部收信类型后，外部通知也应该转发
    await waitFor(() => received.length > 0);
    const forwarded = JSON.parse((received[0] as { body: string }).body) as {
      event: string;
      kind: string;
      title: string;
    };
    expect(forwarded.event).toBe('external.receive');
    expect(forwarded.title).toBe('外部标题');
    const { SELF_FORWARD_HEADER } = await import('../src/modules/notifications/selfForward.js');
    const forwardRequest = received[0] as { headers: Record<string, unknown> };
    expect(forwardRequest.headers[SELF_FORWARD_HEADER.toLowerCase()]).toBeTypeOf('string');

    await adminAgent
      .put('/api/notifications/settings')
      .send({ receive: { enabled: false } })
      .expect(200);
    await request(app).post(`/api/s/${token}`).send({ text: '关闭后' }).expect(403);

    await adminAgent.put('/api/notifications/settings').send({ forward: { enabled: false } });
    await adminAgent.delete('/api/notifications').expect(204);
  });

  it('自己转发给自己的外部通知会被忽略', async () => {
    const settings = await adminAgent
      .put('/api/notifications/settings')
      .send({ receive: { enabled: true } })
      .expect(200);
    const token = settings.body.receive.token as string;
    const { SELF_FORWARD_HEADER, selfForwardMarker } =
      await import('../src/modules/notifications/selfForward.js');

    await adminAgent.delete('/api/notifications').expect(204);
    const result = await request(app)
      .post(`/api/s/${token}`)
      .set(SELF_FORWARD_HEADER, selfForwardMarker(token))
      .send({ text: '自己转发给自己', title: '循环消息' })
      .expect(200);
    expect(result.body.ignored).toBe(true);

    const list = await adminAgent.get('/api/notifications').expect(200);
    expect(list.body.items.some((item: { body: string }) => item.body === '自己转发给自己')).toBe(
      false,
    );

    // 同实例其他用户转发过来时标记不一致，不应被当成自转发忽略
    const otherUser = await request(app)
      .post(`/api/s/${token}`)
      .set(SELF_FORWARD_HEADER, selfForwardMarker('another-user-token'))
      .send({ text: '其他用户转发', title: '跨用户消息' })
      .expect(200);
    expect(otherUser.body.ignored).toBeUndefined();
    expect(otherUser.body.id).toBeTruthy();

    await adminAgent
      .put('/api/notifications/settings')
      .send({ receive: { enabled: false } })
      .expect(200);
    await adminAgent.delete('/api/notifications').expect(204);
  });
});
