import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-reply-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let bobId = '';
let aliceConvId = '';
let bobConvId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-reply-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { friendRepo } = await import('../src/db/repos/friend.repo.js');
  const { ensureDirectConversation } = await import('../src/modules/chat/service.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const aliceIdValue = ulid();
  userRepo.create({
    id: aliceIdValue,
    username: 'chat-reply-alice',
    displayName: '爱丽丝',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent
    .post('/api/auth/login')
    .send({ username: 'chat-reply-alice', password: PASSWORD });
  friendRepo.addFriend(adminId, aliceIdValue, Date.now());
  friendRepo.addFriend(aliceIdValue, adminId, Date.now());
  const alice = ensureDirectConversation(adminId, aliceIdValue);
  aliceId = aliceIdValue;
  aliceConvId = alice.id;

  const bobIdValue = ulid();
  userRepo.create({
    id: bobIdValue,
    username: 'chat-reply-bob',
    displayName: '鲍勃',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  friendRepo.addFriend(adminId, bobIdValue, Date.now());
  friendRepo.addFriend(bobIdValue, adminId, Date.now());
  const bob = ensureDirectConversation(adminId, bobIdValue);
  bobId = bobIdValue;
  bobConvId = bob.id;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('聊天回复消息', () => {
  it('回复同会话消息并返回引用信息', async () => {
    const original = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '原始消息' })
      .expect(201);
    expect(original.body.replyTo).toBeNull();

    const reply = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '收到', replyToId: original.body.id })
      .expect(201);
    expect(reply.body.replyTo).toMatchObject({
      id: original.body.id,
      fromId: adminId,
      type: 'text',
      preview: '原始消息',
      recalled: false,
      available: true,
    });
    expect(reply.body.replyTo.createdAt).toBe(original.body.createdAt);

    const list = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const replyInList = list.body.items.find((item: { id: string }) => item.id === reply.body.id);
    expect(replyInList.replyTo).toMatchObject({
      id: original.body.id,
      preview: '原始消息',
      recalled: false,
      available: true,
    });
  });

  it('拒绝跨会话、不存在或已撤回的回复目标', async () => {
    const bobMessage = await adminAgent
      .post(`/api/chat/conversations/${bobConvId}/messages`)
      .send({ type: 'text', text: '另一个会话' })
      .expect(201);
    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '跨会话回复', replyToId: bobMessage.body.id })
      .expect(400);

    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '不存在的消息', replyToId: '01ARZ3NDEKTSV4RRFFQ69G5FAV' })
      .expect(400);

    const mine = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '马上撤回' })
      .expect(201);
    await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids: [mine.body.id] })
      .expect(200);
    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '回复已撤回消息', replyToId: mine.body.id })
      .expect(400);
  });

  it('撤回原消息后引用消息变成已撤回', async () => {
    const original = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '稍后撤回' })
      .expect(201);
    const reply = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '引用它', replyToId: original.body.id })
      .expect(201);

    const recalled = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids: [original.body.id] })
      .expect(200);
    const updatedReply = recalled.body.messages.find(
      (item: { id: string }) => item.id === reply.body.id,
    );
    expect(updatedReply).toBeTruthy();
    expect(updatedReply.replyTo).toMatchObject({ id: original.body.id, recalled: true });
  });

  it('转发时丢弃回复引用', async () => {
    const original = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '要被引用的消息' })
      .expect(201);
    const reply = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '带引用转发', replyToId: original.body.id })
      .expect(201);

    const forwarded = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/forward`)
      .send({ toConversationId: bobConvId, ids: [reply.body.id] })
      .expect(200);
    expect(forwarded.body.messages).toHaveLength(1);
    expect(forwarded.body.messages[0].content).toBe('带引用转发');
    expect(forwarded.body.messages[0].replyTo).toBeNull();
  });

  it('回复携带引用时按会话成员解析显示名', async () => {
    const group = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '回复测试群', memberIds: [aliceId, bobId] })
      .expect(201);
    const groupId = group.body.id as string;

    const original = await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '群里的消息' })
      .expect(201);
    const reply = await adminAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '群里回复', replyToId: original.body.id })
      .expect(201);
    expect(reply.body.replyTo.fromName).toBe('爱丽丝');
  });
});
