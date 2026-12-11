import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'friends-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let bobId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-friends-'));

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
    username: 'alice',
    displayName: '爱丽丝',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'alice', password: PASSWORD });

  bobId = ulid();
  userRepo.create({
    id: bobId,
    username: 'bob',
    displayName: '鲍勃',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  bobAgent = request.agent(app);
  await bobAgent.post('/api/auth/login').send({ username: 'bob', password: PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('好友', () => {
  it('搜索用户并区分好友关系', async () => {
    const res = await adminAgent.get('/api/chat/friends/search').query({ q: 'alice' });
    expect(res.status).toBe(200);

    const alice = res.body.items.find((item: { id: string }) => item.id === aliceId);
    expect(alice.displayName).toBe('爱丽丝');
    expect(alice.relation).toBe('none');
    expect(alice.requestId).toBeNull();
  });

  it('默认列出所有非好友用户，并支持分页和搜索', async () => {
    const all = await adminAgent.get('/api/chat/friends/search');
    expect(all.status).toBe(200);
    expect(all.body.total).toBe(2);
    expect(all.body.items.map((item: { username: string }) => item.username)).toEqual([
      'alice',
      'bob',
    ]);
    expect(all.body.page).toBe(1);
    expect(all.body.pageSize).toBe(20);

    const second = await adminAgent.get('/api/chat/friends/search').query({ page: 2, limit: 1 });
    expect(second.body.total).toBe(2);
    expect(second.body.page).toBe(2);
    expect(second.body.pageSize).toBe(1);
    expect(second.body.items).toHaveLength(1);
    expect(second.body.items[0].username).toBe('bob');

    const cursorFirst = await adminAgent.get('/api/chat/friends/search').query({ limit: 1 });
    expect(cursorFirst.body.items[0].username).toBe('alice');
    expect(cursorFirst.body.nextCursor).toEqual(expect.any(String));

    const cursorSecond = await adminAgent
      .get('/api/chat/friends/search')
      .query({ limit: 1, cursor: cursorFirst.body.nextCursor });
    expect(cursorSecond.body.items[0].username).toBe('bob');
    expect(cursorSecond.body.nextCursor).toBeNull();

    const filtered = await adminAgent.get('/api/chat/friends/search').query({ q: 'bob' });
    expect(filtered.body.total).toBe(1);
    expect(filtered.body.items[0].id).toBe(bobId);

    // 页码越界时收回到最后一页
    const beyond = await adminAgent.get('/api/chat/friends/search').query({ page: 99, limit: 1 });
    expect(beyond.body.page).toBe(2);
    expect(beyond.body.items[0].username).toBe('bob');
  });

  it('非朋友不能发消息', async () => {
    const res = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '还没加好友' });
    expect(res.status).toBe(403);
  });

  it('发送好友申请，双方都能看到待处理记录', async () => {
    const sent = await aliceAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(sent.status).toBe(201);
    expect(sent.body.accepted).toBe(false);
    expect(sent.body.request.user.id).toBe(aliceId);

    const incoming = await adminAgent.get('/api/chat/friends/requests');
    expect(incoming.body.incoming).toHaveLength(1);
    expect(incoming.body.incoming[0].user.displayName).toBe('爱丽丝');

    const outgoing = await aliceAgent.get('/api/chat/friends/requests');
    expect(outgoing.body.outgoing).toHaveLength(1);
    expect(outgoing.body.outgoing[0].user.id).toBe(adminId);

    const search = await adminAgent.get('/api/chat/friends/search').query({ q: 'alice' });
    const alice = search.body.items.find((item: { id: string }) => item.id === aliceId);
    expect(alice.relation).toBe('pending_in');
    expect(alice.requestId).toBe(sent.body.request.id);

    // 重复申请被拒绝
    const again = await aliceAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(again.status).toBe(409);
  });

  it('同意后互相出现在联系人里，可以正常聊天', async () => {
    const incoming = await adminAgent.get('/api/chat/friends/requests');
    const requestId = incoming.body.incoming[0].id as string;

    const accepted = await adminAgent.post(`/api/chat/friends/requests/${requestId}/accept`);
    expect(accepted.status).toBe(200);
    expect(accepted.body.friend.id).toBe(aliceId);

    const adminContacts = await adminAgent.get('/api/chat/contacts');
    expect(adminContacts.body.items.some((item: { id: string }) => item.id === aliceId)).toBe(true);

    const aliceContacts = await aliceAgent.get('/api/chat/contacts');
    expect(aliceContacts.body.items.some((item: { id: string }) => item.id === adminId)).toBe(true);

    const search = await aliceAgent.get('/api/chat/friends/search').query({ q: 'admin' });
    expect((search.body.items as Array<{ id: string }>).some((item) => item.id === adminId)).toBe(
      false,
    );

    const sent = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '你好' });
    expect(sent.status).toBe(201);

    const messages = await adminAgent.get('/api/chat/messages').query({ peerId: aliceId });
    expect(messages.status).toBe(200);
    expect(messages.body.items).toHaveLength(1);
  });

  it('可以给好友设置备注，只影响自己看到的名字', async () => {
    const updated = await aliceAgent.patch(`/api/chat/friends/${adminId}`).send({ remark: '老板' });
    expect(updated.status).toBe(200);
    expect(updated.body.remark).toBe('老板');

    const aliceContacts = await aliceAgent.get('/api/chat/contacts');
    const adminContact = aliceContacts.body.items.find(
      (item: { id: string }) => item.id === adminId,
    );
    expect(adminContact.displayName).toBe('老板');
    expect(adminContact.remark).toBe('老板');
    expect(adminContact.nickname).not.toBe('老板');

    // 对方看到的仍然是自己的昵称
    const adminContacts = await adminAgent.get('/api/chat/contacts');
    const aliceContact = adminContacts.body.items.find(
      (item: { id: string }) => item.id === aliceId,
    );
    expect(aliceContact.displayName).toBe('爱丽丝');
    expect(aliceContact.remark).toBe('');

    await aliceAgent.patch(`/api/chat/friends/${adminId}`).send({ remark: '' }).expect(200);
    const restored = await aliceAgent.get('/api/chat/contacts');
    expect(
      restored.body.items.find((item: { id: string }) => item.id === adminId).displayName,
    ).toBe(adminContact.nickname);
  });

  it('可以设置好友勿扰，消息照常接收但通知静默', async () => {
    const muted = await adminAgent
      .patch(`/api/chat/friends/${aliceId}/muted`)
      .send({ muted: true });
    expect(muted.status).toBe(200);
    expect(muted.body.muted).toBe(true);

    const contacts = await adminAgent.get('/api/chat/contacts');
    const aliceContact = contacts.body.items.find((item: { id: string }) => item.id === aliceId);
    expect(aliceContact.muted).toBe(true);

    const sent = await aliceAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '勿扰测试消息' });
    expect(sent.status).toBe(201);

    const messages = await adminAgent.get('/api/chat/messages').query({ peerId: aliceId });
    expect(
      messages.body.items.some((item: { content: string }) => item.content === '勿扰测试消息'),
    ).toBe(true);

    const notes = await adminAgent.get('/api/notifications').query({ limit: 20 });
    const note = notes.body.items.find(
      (item: { kind: string; refId: string }) => item.kind === 'chat' && item.refId === aliceId,
    );
    expect(note.payload.silent).toBe(true);

    await adminAgent.patch(`/api/chat/friends/${aliceId}/muted`).send({ muted: false }).expect(200);
  });

  it('删除好友后双方关系解除，聊天记录清空', async () => {
    await aliceAgent.delete(`/api/chat/friends/${adminId}`).expect(200);

    const adminContacts = await adminAgent.get('/api/chat/contacts');
    expect(adminContacts.body.items.some((item: { id: string }) => item.id === aliceId)).toBe(
      false,
    );

    const aliceContacts = await aliceAgent.get('/api/chat/contacts');
    expect(aliceContacts.body.items.some((item: { id: string }) => item.id === adminId)).toBe(
      false,
    );

    const blocked = await adminAgent.get('/api/chat/messages').query({ peerId: aliceId });
    expect(blocked.status).toBe(403);

    // 重新加为好友，历史消息已经清空
    const sent = await aliceAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(sent.status).toBe(201);
    const incoming = await adminAgent.get('/api/chat/friends/requests');
    await adminAgent
      .post(`/api/chat/friends/requests/${incoming.body.incoming[0].id}/accept`)
      .expect(200);

    const cleared = await adminAgent.get('/api/chat/messages').query({ peerId: aliceId });
    expect(cleared.status).toBe(200);
    expect(cleared.body.items).toHaveLength(0);
  });

  it('拒绝申请后可以重新申请', async () => {
    const sent = await bobAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(sent.status).toBe(201);

    const incoming = await adminAgent.get('/api/chat/friends/requests');
    await adminAgent
      .post(`/api/chat/friends/requests/${incoming.body.incoming[0].id}/reject`)
      .expect(200);

    const after = await adminAgent.get('/api/chat/friends/requests');
    expect(after.body.incoming).toHaveLength(0);

    const outgoing = await bobAgent.get('/api/chat/friends/requests');
    expect(outgoing.body.outgoing).toHaveLength(0);

    const again = await bobAgent.post('/api/chat/friends/requests').send({ userId: adminId });
    expect(again.status).toBe(201);
  });

  it('可以撤回自己发出的申请', async () => {
    const outgoing = await bobAgent.get('/api/chat/friends/requests');
    const requestId = outgoing.body.outgoing[0].id as string;

    await bobAgent.delete(`/api/chat/friends/requests/${requestId}`).expect(200);

    const after = await adminAgent.get('/api/chat/friends/requests');
    expect(after.body.incoming).toHaveLength(0);
  });
});
