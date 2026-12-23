import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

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
let aliceConvId = '';
let bobConvId = '';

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
  const { ensureDirectConversation } = await import('../src/modules/chat/service.js');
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
    const conversation = ensureDirectConversation(adminId, id);
    return { id, agent, conversationId: conversation.id };
  };

  const alice = await makeUser('chat-actions-alice', '爱丽丝');
  aliceId = alice.id;
  aliceAgent = alice.agent;
  aliceConvId = alice.conversationId;

  const bob = await makeUser('chat-actions-bob', '鲍勃');
  bobId = bob.id;
  bobAgent = bob.agent;
  bobConvId = bob.conversationId;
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

    const add = (fromId: string, content: string, offset: number) =>
      chatRepo.insertMessage({
        id: ulid(),
        conversationId: aliceConvId,
        fromId,
        type: 'text',
        content,
        meta: '',
        duration: 0,
        now: base + offset,
      });

    add(aliceId, '苹果 很好吃', 1000);
    add(adminId, '香蕉也不错', 2000);
    add(aliceId, '苹果派更好吃', 3000);

    const keyword = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ q: '苹果' })
      .expect(200);
    expect(keyword.body.items.map((item: { content: string }) => item.content)).toEqual([
      '苹果 很好吃',
      '苹果派更好吃',
    ]);

    const range = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ from: base + 2500, to: base + 3500 })
      .expect(200);
    expect(range.body.items.map((item: { content: string }) => item.content)).toEqual([
      '苹果派更好吃',
    ]);

    const empty = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ q: '不存在的内容' })
      .expect(200);
    expect(empty.body.items).toHaveLength(0);
  });

  it('after 游标从指定时间往后翻页', async () => {
    const all = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const items = all.body.items as Array<{ createdAt: number }>;
    const cut = items[1]?.createdAt ?? 0;
    const expected = items.filter((item) => item.createdAt > cut).length;

    const res = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ after: cut, limit: 200 })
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
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: 'alice 要撤回' })
      .expect(201);
    const theirs = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: 'admin 的消息' })
      .expect(201);

    const denied = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids: [mine.body.id] })
      .expect(200);
    expect(denied.body.recalled).toEqual([]);
    expect(denied.body.skipped).toBe(1);

    const mixed = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids: [mine.body.id, theirs.body.id] })
      .expect(200);
    expect(mixed.body.recalled).toEqual([mine.body.id]);
    expect(mixed.body.skipped).toBe(1);

    const list = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const items = list.body.items as Array<{
      id: string;
      type: string;
      content: string;
      fromId: string;
      mine: boolean;
      createdAt: number;
    }>;
    const ids = items.map((item) => item.id);
    // 撤回不再删除消息：保留原 ID / 位置，原地变成系统提示
    expect(ids).toContain(mine.body.id);
    expect(ids).toContain(theirs.body.id);
    const recalledItem = items.find((item) => item.id === mine.body.id);
    expect(recalledItem).toMatchObject({
      type: 'system',
      content: '爱丽丝 撤回了一条消息',
      fromId: '',
      mine: false,
      createdAt: mine.body.createdAt as number,
    });
  });

  it('批量撤回超过单次上限会被拒绝', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const accepted = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids: Array.from({ length: 501 }, () => ulid()) });
    expect(accepted.status).toBe(200);

    const ids = Array.from({ length: 5001 }, () => ulid());
    const res = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/recall`)
      .send({ ids });
    expect(res.status).toBe(400);
  });

  it('清空只影响自己的视图，双方都清空后回收消息', async () => {
    await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/clear`)
      .send({})
      .expect(200);

    const after = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .expect(200);
    expect(after.body.items).toHaveLength(0);

    const fromAlice = await aliceAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .expect(200);
    expect(fromAlice.body.items).toHaveLength(5);
    expect(
      fromAlice.body.items.some((item: { content: string }) => item.content === 'admin 的消息'),
    ).toBe(true);
    expect(
      fromAlice.body.items.some(
        (item: { type: string; content: string }) =>
          item.type === 'system' && item.content === '爱丽丝 撤回了一条消息',
      ),
    ).toBe(true);

    const fresh = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '清空后的新消息' })
      .expect(201);
    const refreshed = await adminAgent
      .get(`/api/chat/conversations/${aliceConvId}/messages`)
      .expect(200);
    expect(refreshed.body.items.map((item: { content: string }) => item.content)).toEqual([
      '清空后的新消息',
    ]);

    const { chatRepo } = await import('../src/db/repos/chat.repo.js');
    // 此时 admin 已清空过旧消息，alice 再清空后旧消息对双方都不可见，只保留 admin 仍能看到的新消息
    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/clear`)
      .send({})
      .expect(200);
    const remaining = chatRepo.listMessages(
      aliceConvId,
      { at: null, id: null },
      { limit: 200 },
    );
    expect(remaining.map((row) => row.id)).toEqual([fresh.body.id as string]);

    // admin 也清空新消息后，会话消息全部回收
    await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/clear`)
      .send({})
      .expect(200);
    expect(
      chatRepo.listMessages(aliceConvId, { at: null, id: null }, { limit: 200 }),
    ).toHaveLength(0);
    expect(chatRepo.findMessage(fresh.body.id as string)).toBeNull();
  });

  it('全员清空后只释放聊天附件引用，保留文件库文件', async () => {
    const { blobPath, libraryService } = await import('../src/modules/library/service.js');
    const { appPath } = await import('../src/config/paths.js');
    const { libraryBlobRepo, libraryRefRepo } = await import('../src/db/repos/library.repo.js');
    const { chatRepo } = await import('../src/db/repos/chat.repo.js');
    const { chatUploadOwnerId } = await import('../src/modules/chat/service.js');

    const stored = await libraryService.storeBuffer(Buffer.from('chat-image'), 'image/png');
    const uploadKey = chatUploadOwnerId(aliceId, stored.hash);
    await libraryService.setRef('chat', uploadKey, aliceId, stored.hash);
    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'image', key: stored.hash, name: 'pic.png' })
      .expect(201);
    expect(existsSync(blobPath(stored.hash))).toBe(true);
    const thumbPath = appPath('thumbnails', 'chat', `${stored.hash}-320.webp`);
    mkdirSync(dirname(thumbPath), { recursive: true });
    writeFileSync(thumbPath, 'thumb');

    await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/clear`)
      .send({})
      .expect(200);
    await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/clear`)
      .send({})
      .expect(200);

    for (let i = 0; i < 100 && libraryRefRepo.count(stored.hash) > 0; i += 1) {
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
    expect(chatRepo.countByContent(stored.hash)).toBe(0);
    expect(libraryRefRepo.count(stored.hash)).toBe(0);
    // 业务删除只释放引用，blob 行、磁盘文件和缩略图保留，供之后秒传复用
    expect(libraryBlobRepo.findByHash(stored.hash)).not.toBeNull();
    expect(existsSync(blobPath(stored.hash))).toBe(true);
    expect(existsSync(thumbPath)).toBe(true);
  });
});

describe('转发消息', () => {
  it('把会话内的消息复制给另一个联系人', async () => {
    const first = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '第一条要转发的消息' })
      .expect(201);
    const second = await aliceAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages`)
      .send({ type: 'text', text: '第二条要转发的消息' })
      .expect(201);

    const forwarded = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/forward`)
      .send({ toConversationId: bobConvId, ids: [first.body.id, second.body.id] })
      .expect(200);
    expect(forwarded.body.forwarded).toBe(2);

    const bobList = await bobAgent
      .get(`/api/chat/conversations/${bobConvId}/messages`)
      .expect(200);
    expect((bobList.body.items as Array<{ content: string }>).map((item) => item.content)).toEqual([
      '第一条要转发的消息',
      '第二条要转发的消息',
    ]);
    expect((bobList.body.items as Array<{ mine: boolean }>).every((item) => !item.mine)).toBe(true);
  });

  it('不能转发不属于该会话的消息', async () => {
    // admin 和 bob 之间的消息，不属于 admin 与 alice 的会话
    const outside = await adminAgent
      .post(`/api/chat/conversations/${bobConvId}/messages`)
      .send({ type: 'text', text: '别的会话里的消息' })
      .expect(201);

    const res = await adminAgent
      .post(`/api/chat/conversations/${aliceConvId}/messages/forward`)
      .send({ toConversationId: bobConvId, ids: [outside.body.id] });
    expect(res.status).toBe(400);
  });
});
