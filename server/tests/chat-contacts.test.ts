import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-contacts-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let peerAgent: ReturnType<typeof request.agent>;
let adminId = '';
let peerId = '';
const friendIds: string[] = [];

interface ContactItem {
  id: string;
  self: boolean;
  unread: number;
  lastMessage: { id: string; content: string; createdAt: number } | null;
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-contacts-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { friendRepo } = await import('../src/db/repos/friend.repo.js');
  const { chatRepo } = await import('../src/db/repos/chat.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const hash = await hashPassword(PASSWORD);
  for (let i = 1; i <= 5; i += 1) {
    const id = ulid();
    friendIds.push(id);
    userRepo.create({
      id,
      username: `friend${i}`,
      displayName: `朋友 ${i}`,
      passwordHash: hash,
      role: 'member',
    });
    friendRepo.addFriend(adminId, id, Date.now());
    friendRepo.addFriend(id, adminId, Date.now());
    chatRepo.ensureThread(adminId, id, Date.now());
    chatRepo.ensureThread(id, adminId, Date.now());
  }

  peerId = friendIds[0]!;
  peerAgent = request.agent(app);
  await peerAgent.post('/api/auth/login').send({ username: 'friend1', password: PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('联系人分页', () => {
  it('按页码分页，不重复也不遗漏', async () => {
    const seen: string[] = [];
    let totalPages = 1;

    for (let page = 1; page <= totalPages; page += 1) {
      const res = await adminAgent.get('/api/chat/contacts').query({ page, pageSize: 2 });
      expect(res.status).toBe(200);

      const items = res.body.items as ContactItem[];
      expect(items.length).toBeLessThanOrEqual(2);
      expect(res.body.page).toBe(page);
      expect(res.body.pageSize).toBe(2);
      expect(res.body.total).toBe(6);
      totalPages = Math.max(1, Math.ceil((res.body.total as number) / 2));

      seen.push(...items.map((item) => item.id));
    }

    // 文件传输助手 + 5 个好友
    expect(seen).toHaveLength(6);
    expect(new Set(seen).size).toBe(6);
    expect(seen[0]).toBe(adminId);
  });

  it('按游标分页，不重复也不遗漏', async () => {
    const seen: string[] = [];
    let cursor: string | null = null;

    for (let guard = 0; guard < 10; guard += 1) {
      const res = await adminAgent
        .get('/api/chat/contacts')
        .query(cursor ? { limit: 2, cursor } : { limit: 2 });
      expect(res.status).toBe(200);

      const items = res.body.items as ContactItem[];
      seen.push(...items.map((item) => item.id));
      cursor = res.body.nextCursor as string | null;
      if (!cursor) break;
    }

    expect(cursor).toBeNull();
    expect(seen).toHaveLength(6);
    expect(new Set(seen).size).toBe(6);
    expect(seen[0]).toBe(adminId);

    const invalid = await adminAgent.get('/api/chat/contacts').query({ cursor: 'bad-cursor' });
    expect(invalid.status).toBe(400);
    expect(invalid.body.code).toBe('CURSOR_INVALID');
  });

  it('搜索按服务端分页，不包含文件传输助手', async () => {
    const first = await adminAgent
      .get('/api/chat/contacts')
      .query({ page: 1, pageSize: 2, q: 'friend' });
    expect(first.status).toBe(200);
    expect(first.body.total).toBe(5);
    expect(first.body.page).toBe(1);
    expect(first.body.pageSize).toBe(2);
    expect(first.body.items).toHaveLength(2);
    expect((first.body.items as ContactItem[]).some((item) => item.self)).toBe(false);

    const last = await adminAgent
      .get('/api/chat/contacts')
      .query({ page: 3, pageSize: 2, q: 'friend' });
    expect(last.status).toBe(200);
    expect(last.body.page).toBe(3);
    expect(last.body.items).toHaveLength(1);
  });

  it('空关键词返回所有可添加的用户，这里已经全部是好友', async () => {
    const res = await adminAgent.get('/api/chat/friends/search').query({ q: '' });
    expect(res.status).toBe(200);
    expect(res.body.items).toHaveLength(0);
    expect(res.body.total).toBe(0);
    expect(res.body.page).toBe(1);
  });

  it('添加好友搜索会排除已经是好友的人', async () => {
    const res = await adminAgent.get('/api/chat/friends/search').query({ q: 'friend' });
    expect(res.status).toBe(200);
    expect((res.body.items as unknown[]).length).toBe(0);
    expect(res.body.total).toBe(0);
  });

  it('发送消息更新排序和未读，已读后清零', async () => {
    const sent = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId, type: 'text', text: '分页测试消息' });
    expect(sent.status).toBe(201);

    const adminContacts = await adminAgent.get('/api/chat/contacts');
    const forAdmin = (adminContacts.body.items as ContactItem[]).find((item) => item.id === peerId);
    expect(forAdmin?.lastMessage?.content).toBe('分页测试消息');
    expect(forAdmin?.unread).toBe(0);

    const peerContacts = await peerAgent.get('/api/chat/contacts');
    const forPeer = (peerContacts.body.items as ContactItem[]).find((item) => item.id === adminId);
    expect(forPeer?.unread).toBe(1);

    await peerAgent.post('/api/chat/read').send({ peerId: adminId });
    const afterRead = await peerAgent.get('/api/chat/contacts');
    const refreshed = (afterRead.body.items as ContactItem[]).find((item) => item.id === adminId);
    expect(refreshed?.unread).toBe(0);
  });

  it('撤回最后一条消息后保留撤回提示和原位置', async () => {
    const before = await adminAgent.get('/api/chat/contacts');
    const beforeItems = before.body.items as ContactItem[];
    const beforeIndex = beforeItems.findIndex((item) => item.id === peerId);
    const beforeAt = beforeItems[beforeIndex]?.lastMessage?.createdAt;

    const first = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId, type: 'text', text: '第一条' });
    const second = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId, type: 'text', text: '第二条' });
    expect(first.status).toBe(201);
    expect(second.status).toBe(201);

    await adminAgent
      .post('/api/chat/messages/recall')
      .send({ peerId, ids: [second.body.id as string] });

    const res = await adminAgent.get('/api/chat/contacts');
    const afterItems = res.body.items as ContactItem[];
    const afterIndex = afterItems.findIndex((item) => item.id === peerId);
    const contact = afterItems[afterIndex];
    expect(contact?.lastMessage?.content).toBe('消息已撤回');
    expect(afterIndex).toBe(beforeIndex);
    expect(contact?.lastMessage?.createdAt).toBe((second.body as { createdAt: number }).createdAt);
    expect(beforeAt).toBeDefined();
  });

  it('清空聊天后保留清空提示和原位置', async () => {
    const before = await adminAgent.get('/api/chat/contacts');
    const beforeItems = before.body.items as ContactItem[];
    const beforeIndex = beforeItems.findIndex((item) => item.id === peerId);
    const beforeAt = beforeItems[beforeIndex]?.lastMessage?.createdAt;

    const cleared = await adminAgent.post('/api/chat/messages/clear').send({ peerId });
    expect(cleared.status).toBe(200);

    const res = await adminAgent.get('/api/chat/contacts');
    const afterItems = res.body.items as ContactItem[];
    const afterIndex = afterItems.findIndex((item) => item.id === peerId);
    const contact = afterItems[afterIndex];

    expect(contact?.lastMessage?.content).toBe('聊天记录已清空');
    expect(afterIndex).toBe(beforeIndex);
    expect(contact?.lastMessage?.createdAt).toBe(beforeAt);
  });

  it('抖一抖：离线好友直接提示不在线，不能抖自己', async () => {
    const offline = await adminAgent.post('/api/chat/nudge').send({ peerId });
    expect(offline.status).toBe(200);
    expect(offline.body.online).toBe(false);

    const self = await adminAgent.post('/api/chat/nudge').send({ peerId: adminId });
    expect(self.status).toBe(400);
  });

  it('一键全部已读', async () => {
    await peerAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '产生一条未读' });

    const before = await adminAgent.get('/api/chat/unread');
    expect(before.body.count).toBeGreaterThan(0);

    const res = await adminAgent.post('/api/chat/read/all');
    expect(res.status).toBe(200);

    const after = await adminAgent.get('/api/chat/unread');
    expect(after.body.count).toBe(0);
  });

  it('批量开启和关闭勿扰', async () => {
    const target = friendIds[2]!;

    const on = await adminAgent
      .post('/api/chat/friends/batch-mute')
      .send({ friendIds: [target], muted: true });
    expect(on.status).toBe(200);
    expect(on.body.updated).toBe(1);

    let contacts = await adminAgent.get('/api/chat/contacts');
    let contact = (contacts.body.items as (ContactItem & { muted: boolean })[]).find(
      (item) => item.id === target,
    );
    expect(contact?.muted).toBe(true);

    const off = await adminAgent
      .post('/api/chat/friends/batch-mute')
      .send({ friendIds: [target], muted: false });
    expect(off.status).toBe(200);

    contacts = await adminAgent.get('/api/chat/contacts');
    contact = (contacts.body.items as (ContactItem & { muted: boolean })[]).find(
      (item) => item.id === target,
    );
    expect(contact?.muted).toBe(false);
  });

  it('批量标记已读', async () => {
    const secondId = friendIds[1]!;
    const secondAgent = request.agent(app);
    await secondAgent
      .post('/api/auth/login')
      .send({ username: 'friend2', password: PASSWORD })
      .expect(200);

    await secondAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: 'friend2 的消息' });
    await peerAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: 'friend1 的消息' });

    const res = await adminAgent.post('/api/chat/read/batch').send({ peerIds: [peerId, secondId] });
    expect(res.status).toBe(200);
    expect(res.body.conversations).toBe(2);

    const contacts = await adminAgent.get('/api/chat/contacts');
    for (const id of [peerId, secondId]) {
      const item = (contacts.body.items as ContactItem[]).find((row) => row.id === id);
      expect(item?.unread).toBe(0);
    }
  });

  it('给自己发消息不计入未读', async () => {
    const before = await adminAgent.get('/api/chat/unread');
    const sent = await adminAgent
      .post('/api/chat/messages')
      .send({ peerId: adminId, type: 'text', text: '给自己留个便签' });
    expect(sent.status).toBe(201);

    const after = await adminAgent.get('/api/chat/unread');
    expect(after.body.count).toBe(before.body.count);

    const contacts = await adminAgent.get('/api/chat/contacts');
    const self = (contacts.body.items as ContactItem[]).find((item) => item.self);
    expect(self?.unread).toBe(0);
  });

  it('批量删除好友，单次最多 200 条', async () => {
    const targets = [friendIds[3]!, friendIds[4]!];
    const res = await adminAgent
      .post('/api/chat/friends/batch-delete')
      .send({ friendIds: targets });
    expect(res.status).toBe(200);
    expect(res.body.removed).toBe(2);

    const contacts = await adminAgent.get('/api/chat/contacts');
    const ids = (contacts.body.items as ContactItem[]).map((item) => item.id);
    expect(ids).not.toContain(targets[0]);
    expect(ids).not.toContain(targets[1]);

    const over = await adminAgent
      .post('/api/chat/friends/batch-delete')
      .send({ friendIds: Array.from({ length: 201 }, () => targets[0]) });
    expect(over.status).toBe(400);
  });
});
