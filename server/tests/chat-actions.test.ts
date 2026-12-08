import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-actions-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let bobId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-actions-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { friendRepo } = await import('../src/db/repos/friend.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const makeUser = async (username: string, displayName: string) => {
    const id = ulid();
    userRepo.create({
      id,
      username,
      displayName,
      passwordHash: await hashPassword(PASSWORD),
      role: 'member',
    });
    const agent = request.agent(app);
    await agent.post('/api/auth/login').send({ username, password: PASSWORD });
    friendRepo.addFriend(adminId, id, Date.now());
    friendRepo.addFriend(id, adminId, Date.now());
    return { id, agent };
  };

  const alice = await makeUser('chat-actions-alice', '爱丽丝');
  aliceId = alice.id;
  aliceAgent = alice.agent;

  const bob = await makeUser('chat-actions-bob', '鲍勃');
  bobId = bob.id;
  bobAgent = bob.agent;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('聊天消息搜索与过滤', () => {
  it('支持关键词和日期范围', async () => {
    const { chatRepo } = await import('../src/db/repos/chat.repo.js');
    const { ulid } = await import('../src/utils/id.js');
    const base = Date.UTC(2026, 0, 1, 0, 0, 0);

    const add = (fromId: string, toId: string, content: string, offset: number) =>
      chatRepo.insert({
        id: ulid(),
        fromId,
        toId,
        type: 'text',
        content,
        meta: '',
        duration: 0,
        now: base + offset,
      });

    add(aliceId, adminId, '苹果 很好吃', 1000);
    add(adminId, aliceId, '香蕉也不错', 2000);
    add(aliceId, adminId, '苹果派更好吃', 3000);

    const keyword = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, q: '苹果' })
      .expect(200);
    expect(keyword.body.items.map((item: { content: string }) => item.content)).toEqual([
      '苹果 很好吃',
      '苹果派更好吃',
    ]);

    const range = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, from: base + 2500, to: base + 3500 })
      .expect(200);
    expect(range.body.items.map((item: { content: string }) => item.content)).toEqual([
      '苹果派更好吃',
    ]);

    const empty = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, q: '不存在的内容' })
      .expect(200);
    expect(empty.body.items).toHaveLength(0);
  });

  it('after 游标从指定时间往后翻页', async () => {
    const all = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, limit: 200 })
      .expect(200);
    const items = all.body.items as Array<{ createdAt: number }>;
    const cut = items[1]?.createdAt ?? 0;
    const expected = items.filter((item) => item.createdAt > cut).length;

    const res = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, after: cut, limit: 200 })
      .expect(200);
    const newer = res.body.items as Array<{ createdAt: number }>;
    expect(newer).toHaveLength(expected);
    expect(newer.every((item) => item.createdAt > cut)).toBe(true);
    expect(
      newer.every((item, index) => index === 0 || item.createdAt >= newer[index - 1]!.createdAt),
    ).toBe(true);
  });
});

describe('撤回与清空', () => {
  it('只能撤回自己发的消息', async () => {
    const mine = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: 'alice 要撤回' })
      .expect(201);
    const theirs = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId: aliceId, type: 'text', text: 'admin 的消息' })
      .expect(201);

    const denied = await adminAgent
      .post('/api/chat/messages/recall')
      .send({ peerId: aliceId, ids: [mine.body.id] })
      .expect(200);
    expect(denied.body.recalled).toEqual([]);
    expect(denied.body.skipped).toBe(1);

    const mixed = await aliceAgent
      .post('/api/chat/messages/recall')
      .send({ peerId: adminId, ids: [mine.body.id, theirs.body.id] })
      .expect(200);
    expect(mixed.body.recalled).toEqual([mine.body.id]);
    expect(mixed.body.skipped).toBe(1);

    const list = await adminAgent
      .get('/api/chat/messages')
      .query({ peerId: aliceId, limit: 200 })
      .expect(200);
    const ids = (list.body.items as Array<{ id: string }>).map((item) => item.id);
    expect(ids).not.toContain(mine.body.id);
    expect(ids).toContain(theirs.body.id);
  });

  it('一次最多处理 200 条', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const ids = Array.from({ length: 201 }, () => ulid());
    const res = await aliceAgent.post('/api/chat/messages/recall').send({ peerId: adminId, ids });
    expect(res.status).toBe(400);
  });

  it('清空当前会话', async () => {
    await adminAgent.post('/api/chat/messages/clear').send({ peerId: aliceId }).expect(200);

    const after = await adminAgent.get('/api/chat/messages').query({ peerId: aliceId }).expect(200);
    expect(after.body.items).toHaveLength(0);

    const fromAlice = await aliceAgent
      .get('/api/chat/messages')
      .query({ peerId: adminId })
      .expect(200);
    expect(fromAlice.body.items).toHaveLength(0);
  });
});

describe('转发消息', () => {
  it('把会话内的消息复制给另一个联系人', async () => {
    const first = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '第一条要转发的消息' })
      .expect(201);
    const second = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '第二条要转发的消息' })
      .expect(201);

    const forwarded = await adminAgent
      .post('/api/chat/messages/forward')
      .send({ peerId: aliceId, toPeerId: bobId, ids: [first.body.id, second.body.id] })
      .expect(200);
    expect(forwarded.body.forwarded).toBe(2);

    const bobList = await bobAgent.get('/api/chat/messages').query({ peerId: adminId }).expect(200);
    expect((bobList.body.items as Array<{ content: string }>).map((item) => item.content)).toEqual([
      '第一条要转发的消息',
      '第二条要转发的消息',
    ]);
    expect((bobList.body.items as Array<{ mine: boolean }>).every((item) => !item.mine)).toBe(true);
  });

  it('不能转发不属于该会话的消息', async () => {
    // admin 和 bob 之间的消息，不属于 admin 与 alice 的会话
    const outside = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId: bobId, type: 'text', text: '别的会话里的消息' })
      .expect(201);

    const res = await adminAgent
      .post('/api/chat/messages/forward')
      .send({ peerId: aliceId, toPeerId: bobId, ids: [outside.body.id] });
    expect(res.status).toBe(400);
  });
});
