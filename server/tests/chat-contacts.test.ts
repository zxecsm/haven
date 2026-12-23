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
  peerId: string;
  type: 'direct' | 'group';
  self: boolean;
  unread: number;
  muted: boolean;
  pinned: boolean;
  lastMessage: {
    id: string;
    content: string;
    createdAt: number;
    type?: string;
    fromId?: string;
    mine?: boolean;
  } | null;
}

async function findConversation(
  agent: ReturnType<typeof request.agent>,
  peer: string,
): Promise<ContactItem | undefined> {
  const res = await agent.get('/api/chat/conversations').query({ pageSize: 200 });
  return (res.body.items as ContactItem[]).find((item) => item.peerId === peer);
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
  const { ensureDirectConversation } = await import('../src/modules/chat/service.js');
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
    ensureDirectConversation(adminId, id);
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

describe('会话列表与分页', () => {
  it('按页码分页，不重复也不遗漏', async () => {
    const seen: string[] = [];
    let totalPages = 1;
    let selfConversationId = '';

    for (let page = 1; page <= totalPages; page += 1) {
      const res = await adminAgent.get('/api/chat/conversations').query({ page, pageSize: 2 });
      expect(res.status).toBe(200);

      const items = res.body.items as ContactItem[];
      expect(items.length).toBeLessThanOrEqual(2);
      expect(res.body.page).toBe(page);
      expect(res.body.pageSize).toBe(2);
      expect(res.body.total).toBe(6);
      totalPages = Math.max(1, Math.ceil((res.body.total as number) / 2));

      if (page === 1) {
        expect(items[0]?.self).toBe(true);
        selfConversationId = items[0]?.id ?? '';
      }
      seen.push(...items.map((item) => item.id));
    }

    // 文件传输助手 + 5 个好友
    expect(seen).toHaveLength(6);
    expect(new Set(seen).size).toBe(6);
    expect(seen[0]).toBe(selfConversationId);
  });

  it('按游标分页，不重复也不遗漏', async () => {
    const seen: string[] = [];
    let cursor: string | null = null;
    let selfConversationId = '';

    for (let guard = 0; guard < 10; guard += 1) {
      const res = await adminAgent
        .get('/api/chat/conversations')
        .query(cursor ? { limit: 2, cursor } : { limit: 2 });
      expect(res.status).toBe(200);

      const items = res.body.items as ContactItem[];
      if (guard === 0) {
        expect(items[0]?.self).toBe(true);
        selfConversationId = items[0]?.id ?? '';
      }
      seen.push(...items.map((item) => item.id));
      cursor = res.body.nextCursor as string | null;
      if (!cursor) break;
    }

    expect(cursor).toBeNull();
    expect(seen).toHaveLength(6);
    expect(new Set(seen).size).toBe(6);
    expect(seen[0]).toBe(selfConversationId);

    const invalid = await adminAgent.get('/api/chat/conversations').query({ cursor: 'bad-cursor' });
    expect(invalid.status).toBe(400);
    expect(invalid.body.code).toBe('CURSOR_INVALID');
  });

  it('搜索按服务端分页，不包含文件传输助手', async () => {
    const first = await adminAgent
      .get('/api/chat/conversations')
      .query({ page: 1, pageSize: 2, q: 'friend' });
    expect(first.status).toBe(200);
    expect(first.body.total).toBe(5);
    expect(first.body.page).toBe(1);
    expect(first.body.pageSize).toBe(2);
    expect(first.body.items).toHaveLength(2);
    expect((first.body.items as ContactItem[]).some((item) => item.self)).toBe(false);

    const last = await adminAgent
      .get('/api/chat/conversations')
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
    const conv = await findConversation(adminAgent, peerId);
    expect(conv).toBeTruthy();

    const sent = await adminAgent
      .post(`/api/chat/conversations/${conv!.id}/messages`)
      .send({ type: 'text', text: '分页测试消息' });
    expect(sent.status).toBe(201);

    const adminContacts = await adminAgent.get('/api/chat/conversations');
    const forAdmin = (adminContacts.body.items as ContactItem[]).find(
      (item) => item.id === conv!.id,
    );
    expect(forAdmin?.lastMessage?.content).toBe('分页测试消息');
    expect(forAdmin?.unread).toBe(0);

    const peerContacts = await peerAgent.get('/api/chat/conversations');
    const forPeer = (peerContacts.body.items as ContactItem[]).find(
      (item) => item.id === conv!.id,
    );
    expect(forPeer?.unread).toBe(1);

    await peerAgent.post(`/api/chat/conversations/${conv!.id}/read`).expect(200);
    const afterRead = await peerAgent.get('/api/chat/conversations');
    const refreshed = (afterRead.body.items as ContactItem[]).find(
      (item) => item.id === conv!.id,
    );
    expect(refreshed?.unread).toBe(0);
  });

  it('撤回最后一条消息原地变成系统提示并保持位置', async () => {
    const conv = await findConversation(adminAgent, peerId);
    expect(conv).toBeTruthy();
    const convId = conv!.id;

    const before = await adminAgent.get('/api/chat/conversations');
    const beforeItems = before.body.items as ContactItem[];
    const beforeIndex = beforeItems.findIndex((item) => item.id === convId);

    const first = await adminAgent
      .post(`/api/chat/conversations/${convId}/messages`)
      .send({ type: 'text', text: '第一条' });
    const second = await adminAgent
      .post(`/api/chat/conversations/${convId}/messages`)
      .send({ type: 'text', text: '第二条' });
    expect(first.status).toBe(201);
    expect(second.status).toBe(201);

    await adminAgent
      .post(`/api/chat/conversations/${convId}/messages/recall`)
      .send({ ids: [second.body.id as string] })
      .expect(200);

    const res = await adminAgent.get('/api/chat/conversations');
    const afterItems = res.body.items as ContactItem[];
    const afterIndex = afterItems.findIndex((item) => item.id === convId);
    const contact = afterItems[afterIndex];
    expect(contact?.lastMessage?.id).toBe(second.body.id as string);
    expect(contact?.lastMessage?.type).toBe('system');
    expect(contact?.lastMessage?.content).toMatch(/撤回了一条消息$/);
    expect(contact?.lastMessage?.content).not.toBe('消息已撤回');
    expect(contact?.lastMessage?.createdAt).toBe(second.body.createdAt as number);
    expect(afterIndex).toBe(beforeIndex);

    const messageList = await adminAgent
      .get(`/api/chat/conversations/${convId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const ids = (messageList.body.items as Array<{ id: string }>).map((item) => item.id);
    expect(ids).toContain(second.body.id as string);
  });

  it('清空聊天后保留清空提示和原位置', async () => {
    const conv = await findConversation(adminAgent, peerId);
    expect(conv).toBeTruthy();
    const convId = conv!.id;

    const before = await adminAgent.get('/api/chat/conversations');
    const beforeItems = before.body.items as ContactItem[];
    const beforeIndex = beforeItems.findIndex((item) => item.id === convId);
    const beforeAt = beforeItems[beforeIndex]?.lastMessage?.createdAt;

    const cleared = await adminAgent
      .post(`/api/chat/conversations/${convId}/messages/clear`)
      .expect(200);
    expect(cleared.status).toBe(200);

    const res = await adminAgent.get('/api/chat/conversations');
    const afterItems = res.body.items as ContactItem[];
    const afterIndex = afterItems.findIndex((item) => item.id === convId);
    const contact = afterItems[afterIndex];

    expect(contact?.lastMessage?.content).toBe('聊天记录已清空');
    expect(afterIndex).toBe(beforeIndex);
    expect(contact?.lastMessage?.createdAt).toBe(beforeAt);
  });

  it('抖一抖：离线好友直接提示不在线，不能抖自己', async () => {
    const conv = await findConversation(adminAgent, peerId);
    expect(conv).toBeTruthy();
    const offline = await adminAgent
      .post(`/api/chat/conversations/${conv!.id}/nudge`)
      .send({});
    expect(offline.status).toBe(200);
    expect(offline.body.online).toBe(false);

    const conversations = await adminAgent.get('/api/chat/conversations');
    const self = (conversations.body.items as ContactItem[]).find((item) => item.self);
    expect(self).toBeTruthy();

    const res = await adminAgent.post(`/api/chat/conversations/${self!.id}/nudge`).send({});
    expect(res.status).toBe(400);
  });

  it('一键全部已读', async () => {
    const conv = await findConversation(adminAgent, peerId);
    expect(conv).toBeTruthy();

    await peerAgent
      .post(`/api/chat/conversations/${conv!.id}/messages`)
      .send({ type: 'text', text: '产生一条未读' })
      .expect(201);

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

    let contacts = await adminAgent.get('/api/chat/conversations');
    let contact = (contacts.body.items as ContactItem[]).find((item) => item.peerId === target);
    expect(contact?.muted).toBe(true);

    const off = await adminAgent
      .post('/api/chat/friends/batch-mute')
      .send({ friendIds: [target], muted: false });
    expect(off.status).toBe(200);

    contacts = await adminAgent.get('/api/chat/conversations');
    contact = (contacts.body.items as ContactItem[]).find((item) => item.peerId === target);
    expect(contact?.muted).toBe(false);
  });

  it('批量标记已读', async () => {
    const secondId = friendIds[1]!;
    const secondAgent = request.agent(app);
    await secondAgent
      .post('/api/auth/login')
      .send({ username: 'friend2', password: PASSWORD })
      .expect(200);

    const firstConv = await findConversation(adminAgent, peerId);
    const secondConv = await findConversation(adminAgent, secondId);
    expect(firstConv).toBeTruthy();
    expect(secondConv).toBeTruthy();

    await secondAgent
      .post(`/api/chat/conversations/${secondConv!.id}/messages`)
      .send({ type: 'text', text: 'friend2 的消息' })
      .expect(201);
    await peerAgent
      .post(`/api/chat/conversations/${firstConv!.id}/messages`)
      .send({ type: 'text', text: 'friend1 的消息' })
      .expect(201);

    const res = await adminAgent
      .post('/api/chat/read/batch')
      .send({ conversationIds: [firstConv!.id, secondConv!.id] });
    expect(res.status).toBe(200);
    expect(res.body.conversations).toBe(2);

    const contacts = await adminAgent.get('/api/chat/conversations');
    for (const id of [firstConv!.id, secondConv!.id]) {
      const item = (contacts.body.items as ContactItem[]).find((row) => row.id === id);
      expect(item?.unread).toBe(0);
    }
  });

  it('给自己发消息不计入未读', async () => {
    const before = await adminAgent.get('/api/chat/unread');
    const conversations = await adminAgent.get('/api/chat/conversations');
    const self = (conversations.body.items as ContactItem[]).find((item) => item.self);
    expect(self).toBeTruthy();

    const sent = await adminAgent
      .post(`/api/chat/conversations/${self!.id}/messages`)
      .send({ type: 'text', text: '给自己留个便签' });
    expect(sent.status).toBe(201);

    const after = await adminAgent.get('/api/chat/unread');
    expect(after.body.count).toBe(before.body.count);

    const contacts = await adminAgent.get('/api/chat/conversations');
    const refreshed = (contacts.body.items as ContactItem[]).find((item) => item.self);
    expect(refreshed?.unread).toBe(0);
    expect(refreshed?.lastMessage?.content).toBe('给自己留个便签');
  });

  it('批量置顶好友和群聊，置顶优先且游标分页不重不漏', async () => {
    const friendConv = await findConversation(adminAgent, peerId);
    expect(friendConv).toBeTruthy();
    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '置顶测试群', memberIds: [peerId] })
      .expect(201);
    const groupConvId = created.body.id as string;

    const pinned = await adminAgent
      .post('/api/chat/conversations/batch/pin')
      .send({ conversationIds: [friendConv!.id, groupConvId], pinned: true });
    expect(pinned.status).toBe(200);
    expect(pinned.body).toEqual({ updated: 2, pinned: true });

    const list = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    const items = list.body.items as ContactItem[];
    expect(items[0]?.self).toBe(true);
    expect(items.slice(1, 3).map((item) => item.id).sort()).toEqual(
      [friendConv!.id, groupConvId].sort(),
    );
    expect(items.slice(1, 3).every((item) => item.pinned)).toBe(true);
    expect(items.slice(3).every((item) => !item.pinned)).toBe(true);

    // 置顶之外到达新消息也不会把会话顶到置顶前面
    const secondConv = await findConversation(adminAgent, friendIds[1]!);
    expect(secondConv).toBeTruthy();
    const secondAgent = request.agent(app);
    await secondAgent
      .post('/api/auth/login')
      .send({ username: 'friend2', password: PASSWORD })
      .expect(200);
    await secondAgent
      .post(`/api/chat/conversations/${secondConv!.id}/messages`)
      .send({ type: 'text', text: '新消息不越过置顶' })
      .expect(201);
    const afterMessage = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    const afterItems = afterMessage.body.items as ContactItem[];
    expect(afterItems[0]?.self).toBe(true);
    expect(afterItems.slice(1, 3).every((item) => item.pinned)).toBe(true);

    const seen: string[] = [];
    let cursor: string | null = null;
    for (let guard = 0; guard < 20; guard += 1) {
      const res = await adminAgent
        .get('/api/chat/conversations')
        .query(cursor ? { limit: 2, cursor } : { limit: 2 });
      expect(res.status).toBe(200);
      seen.push(...(res.body.items as ContactItem[]).map((item) => item.id));
      cursor = res.body.nextCursor as string | null;
      if (!cursor) break;
    }
    expect(cursor).toBeNull();
    expect(new Set(seen).size).toBe(seen.length);
    expect(seen.slice(1, 3).sort()).toEqual([friendConv!.id, groupConvId].sort());

    const unpinned = await adminAgent
      .post('/api/chat/conversations/batch/pin')
      .send({ conversationIds: [friendConv!.id, groupConvId], pinned: false });
    expect(unpinned.status).toBe(200);
    expect(unpinned.body).toEqual({ updated: 2, pinned: false });
    const cleared = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    expect((cleared.body.items as ContactItem[]).every((item) => !item.pinned)).toBe(true);

    await adminAgent.post(`/api/chat/groups/${groupConvId}/dissolve`).expect(200);
  });

  it('单会话置顶：聊天页可单独切换好友和群聊，文件传输助手不支持', async () => {
    const friendConv = await findConversation(adminAgent, peerId);
    expect(friendConv).toBeTruthy();
    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '单个置顶测试群', memberIds: [peerId] })
      .expect(201);
    const groupConvId = created.body.id as string;

    const pinnedGroup = await adminAgent
      .patch(`/api/chat/conversations/${groupConvId}/pinned`)
      .send({ pinned: true });
    expect(pinnedGroup.status).toBe(200);
    expect(pinnedGroup.body).toEqual({ conversationId: groupConvId, pinned: true });

    const pinnedFriend = await adminAgent
      .patch(`/api/chat/conversations/${friendConv!.id}/pinned`)
      .send({ pinned: true });
    expect(pinnedFriend.status).toBe(200);
    expect(pinnedFriend.body).toEqual({ conversationId: friendConv!.id, pinned: true });

    const list = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    const items = list.body.items as ContactItem[];
    expect(items[0]?.self).toBe(true);
    expect(items.slice(1, 3).every((item) => item.pinned)).toBe(true);
    expect(items.slice(1, 3).map((item) => item.id)).toContain(friendConv!.id);
    expect(items.slice(1, 3).map((item) => item.id)).toContain(groupConvId);

    const unpinned = await adminAgent
      .patch(`/api/chat/conversations/${groupConvId}/pinned`)
      .send({ pinned: false });
    expect(unpinned.status).toBe(200);
    expect(unpinned.body).toEqual({ conversationId: groupConvId, pinned: false });
    const cleared = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    expect(
      (cleared.body.items as ContactItem[]).find((item) => item.id === groupConvId)?.pinned,
    ).toBe(false);

    const self = items.find((item) => item.self)!;
    const selfPinned = await adminAgent
      .patch(`/api/chat/conversations/${self.id}/pinned`)
      .send({ pinned: true });
    expect(selfPinned.status).toBe(400);
    const batchSelf = await adminAgent
      .post('/api/chat/conversations/batch/pin')
      .send({ conversationIds: [self.id], pinned: true });
    expect(batchSelf.status).toBe(200);
    expect(batchSelf.body).toEqual({ updated: 0, pinned: true });

    await adminAgent
      .patch(`/api/chat/conversations/${friendConv!.id}/pinned`)
      .send({ pinned: false })
      .expect(200);
    await adminAgent.post(`/api/chat/groups/${groupConvId}/dissolve`).expect(200);
  });

  it('会话级批量免打扰：好友和群聊统一处理，文件传输助手跳过', async () => {
    const friendConv = await findConversation(adminAgent, friendIds[2]!);
    expect(friendConv).toBeTruthy();
    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '免打扰测试群', memberIds: [peerId] })
      .expect(201);
    const groupConvId = created.body.id as string;
    const self = (await adminAgent.get('/api/chat/conversations')).body.items.find(
      (item: ContactItem) => item.self,
    ) as ContactItem;

    const on = await adminAgent
      .post('/api/chat/conversations/batch/mute')
      .send({ conversationIds: [friendConv!.id, groupConvId, self.id], muted: true });
    expect(on.status).toBe(200);
    expect(on.body).toEqual({ updated: 2, muted: true });

    const list = await adminAgent.get('/api/chat/conversations').query({ pageSize: 200 });
    const items = list.body.items as ContactItem[];
    expect(items.find((item) => item.id === friendConv!.id)?.muted).toBe(true);
    expect(items.find((item) => item.id === groupConvId)?.muted).toBe(true);
    expect(items.find((item) => item.id === self.id)?.muted).toBe(false);

    const off = await adminAgent
      .post('/api/chat/conversations/batch/mute')
      .send({ conversationIds: [friendConv!.id, groupConvId], muted: false });
    expect(off.status).toBe(200);
    expect(off.body).toEqual({ updated: 2, muted: false });

    await adminAgent.post(`/api/chat/groups/${groupConvId}/dissolve`).expect(200);
  });

  it('批量删除好友，超过单次上限会被拒绝', async () => {
    const targets = [friendIds[3]!, friendIds[4]!];
    const res = await adminAgent
      .post('/api/chat/friends/batch-delete')
      .send({ friendIds: targets });
    expect(res.status).toBe(200);
    expect(res.body.removed).toBe(2);

    const contacts = await adminAgent.get('/api/chat/conversations');
    const peerIds = (contacts.body.items as ContactItem[]).map((item) => item.peerId);
    expect(peerIds).not.toContain(targets[0]);
    expect(peerIds).not.toContain(targets[1]);

    const over = await adminAgent
      .post('/api/chat/friends/batch-delete')
      .send({ friendIds: Array.from({ length: 5001 }, () => targets[0]) });
    expect(over.status).toBe(400);
  });
});
