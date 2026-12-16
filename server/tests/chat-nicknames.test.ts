import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-nicknames-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let bobId = '';
let groupId = '';
let directId = '';

interface MemberItem {
  userId: string;
  username: string;
  displayName: string;
  nickname: string;
}

interface MessageItem {
  id: string;
  type: string;
  content: string;
  fromName: string;
  createdAt: number;
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-nicknames-'));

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
  const makeUser = async (username: string, displayName: string) => {
    const id = ulid();
    userRepo.create({
      id,
      username,
      displayName,
      passwordHash: hash,
      role: 'member',
    });
    const agent = request.agent(app);
    await agent.post('/api/auth/login').send({ username, password: PASSWORD });
    return { id, agent };
  };

  const alice = await makeUser('nick-alice', '爱丽丝');
  aliceId = alice.id;
  aliceAgent = alice.agent;

  const bob = await makeUser('nick-bob', '鲍勃');
  bobId = bob.id;
  bobAgent = bob.agent;

  friendRepo.addFriend(adminId, aliceId, Date.now());
  friendRepo.addFriend(aliceId, adminId, Date.now());
  directId = ensureDirectConversation(adminId, aliceId).id;

  const created = await adminAgent
    .post('/api/chat/groups')
    .send({ name: '昵称测试群', memberIds: [aliceId, bobId] })
    .expect(201);
  groupId = created.body.id as string;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('群昵称与展示名优先级', () => {
  it('自己可改，群主 / 管理员可改别人；校验长度和清空', async () => {
    const mine = await aliceAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: '  小爱  ' });
    expect(mine.status).toBe(200);
    expect(mine.body.nickname).toBe('小爱');
    expect(mine.body.displayName).toBe('小爱');

    const forbidden = await bobAgent
      .patch(`/api/chat/groups/${groupId}/members/${aliceId}`)
      .send({ nickname: '乱改' });
    expect(forbidden.status).toBe(403);

    const ownerEdit = await adminAgent
      .patch(`/api/chat/groups/${groupId}/members/${bobId}`)
      .send({ nickname: '小博' });
    expect(ownerEdit.status).toBe(200);
    expect(ownerEdit.body.nickname).toBe('小博');

    const tooLong = await aliceAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: 'a'.repeat(33) });
    expect(tooLong.status).toBe(400);

    const cleared = await aliceAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: '   ' });
    expect(cleared.status).toBe(200);
    expect(cleared.body.nickname).toBe('');
    expect(cleared.body.displayName).toBe('爱丽丝');

    // 恢复群昵称，并提升 bob 为管理员验证管理员权限
    await aliceAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: '小爱' })
      .expect(200);
    const { chatRepo } = await import('../src/db/repos/chat.repo.js');
    chatRepo.setMemberRole(groupId, bobId, 'admin');
    const adminEdit = await bobAgent
      .patch(`/api/chat/groups/${groupId}/members/${aliceId}`)
      .send({ nickname: '小爱同学' });
    expect(adminEdit.status).toBe(200);
    expect(adminEdit.body.nickname).toBe('小爱同学');
    await aliceAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: '小爱' })
      .expect(200);
  });

  it('好友备注优先于群昵称，非好友 / 群聊里使用群昵称', async () => {
    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '老板' })
      .expect(200);

    const adminDetail = await adminAgent.get(`/api/chat/groups/${groupId}`).expect(200);
    const aliceForAdmin = (adminDetail.body.members as MemberItem[]).find(
      (member) => member.userId === aliceId,
    );
    expect(aliceForAdmin?.displayName).toBe('老板');
    expect(aliceForAdmin?.nickname).toBe('小爱');

    const bobDetail = await bobAgent.get(`/api/chat/groups/${groupId}`).expect(200);
    const aliceForBob = (bobDetail.body.members as MemberItem[]).find(
      (member) => member.userId === aliceId,
    );
    expect(aliceForBob?.displayName).toBe('小爱');
    expect(aliceForBob?.nickname).toBe('小爱');

    const filtered = await bobAgent
      .get(`/api/chat/groups/${groupId}/members`)
      .query({ q: '小爱' })
      .expect(200);
    expect(
      (filtered.body.members as MemberItem[]).some((member) => member.userId === aliceId),
    ).toBe(true);

    const sent = await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '群里的消息' })
      .expect(201);
    expect(sent.body.fromName).toBe('小爱');

    const adminMessages = await adminAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const adminMessage = (adminMessages.body.items as MessageItem[]).find(
      (item) => item.id === sent.body.id,
    );
    expect(adminMessage?.fromName).toBe('老板');

    const bobMessages = await bobAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const bobMessage = (bobMessages.body.items as MessageItem[]).find(
      (item) => item.id === sent.body.id,
    );
    expect(bobMessage?.fromName).toBe('小爱');

    const adminContacts = await adminAgent.get('/api/chat/conversations').expect(200);
    const groupForAdmin = (
      adminContacts.body.items as Array<{
        id: string;
        lastMessage: { id: string; fromName: string } | null;
      }>
    ).find((item) => item.id === groupId);
    expect(groupForAdmin?.lastMessage?.fromName).toBe('老板');

    const bobContacts = await bobAgent.get('/api/chat/conversations').expect(200);
    const groupForBob = (
      bobContacts.body.items as Array<{
        id: string;
        lastMessage: { id: string; fromName: string } | null;
      }>
    ).find((item) => item.id === groupId);
    expect(groupForBob?.lastMessage?.fromName).toBe('小爱');

    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '' })
      .expect(200);
    const restored = await adminAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect(
      (restored.body.items as MessageItem[]).find((item) => item.id === sent.body.id)
        ?.fromName,
    ).toBe('小爱');
  });

  it('单聊会话名和搜索也能使用群昵称 / 备注优先级', async () => {
    const directForAdmin = async () => {
      const res = await adminAgent.get(`/api/chat/conversations/${directId}`).expect(200);
      return res.body as { displayName: string; nickname: string; groupNickname: string };
    };
    let direct = await directForAdmin();
    expect(direct.displayName).toBe('小爱');
    expect(direct.nickname).toBe('爱丽丝');
    expect(direct.groupNickname).toBe('小爱');

    const search = await adminAgent.get('/api/chat/conversations').query({ q: '小爱' });
    expect(search.status).toBe(200);
    expect(
      (search.body.items as Array<{ id: string }>).some((item) => item.id === directId),
    ).toBe(true);

    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '老板' })
      .expect(200);
    direct = await directForAdmin();
    expect(direct.displayName).toBe('老板');

    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '' })
      .expect(200);
    expect((await directForAdmin()).displayName).toBe('小爱');
  });

  it('撤回消息原地变成系统提示，并按查看者解析展示名', async () => {
    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '老板' })
      .expect(200);

    const first = await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '要撤回的第一条' })
      .expect(201);
    const second = await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '保留的第二条' })
      .expect(201);

    const recalled = await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages/recall`)
      .send({ ids: [first.body.id] })
      .expect(200);
    expect(recalled.body.recalled).toEqual([first.body.id]);
    expect(recalled.body.messages[0]).toMatchObject({
      id: first.body.id,
      type: 'system',
      content: '小爱 撤回了一条消息',
      createdAt: first.body.createdAt as number,
    });

    const forAdmin = await adminAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const adminItems = forAdmin.body.items as MessageItem[];
    const adminRecalled = adminItems.find((item) => item.id === first.body.id);
    expect(adminRecalled).toMatchObject({
      id: first.body.id,
      type: 'system',
      content: '老板 撤回了一条消息',
      createdAt: first.body.createdAt as number,
    });
    expect(
      adminItems.findIndex((item) => item.id === first.body.id) <
        adminItems.findIndex((item) => item.id === second.body.id),
    ).toBe(true);

    const forBob = await bobAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const bobRecalled = (forBob.body.items as MessageItem[]).find(
      (item) => item.id === first.body.id,
    );
    expect(bobRecalled?.content).toBe('小爱 撤回了一条消息');

    // 单聊撤回同样按查看者解析：备注 > 共享群昵称 > 用户昵称
    const dm = await aliceAgent
      .post(`/api/chat/conversations/${directId}/messages`)
      .send({ type: 'text', text: '要撤回的私聊' })
      .expect(201);
    await aliceAgent
      .post(`/api/chat/conversations/${directId}/messages/recall`)
      .send({ ids: [dm.body.id] })
      .expect(200);

    const directForAdmin = await adminAgent
      .get(`/api/chat/conversations/${directId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const adminDm = (directForAdmin.body.items as MessageItem[]).find(
      (item) => item.id === dm.body.id,
    );
    expect(adminDm).toMatchObject({
      id: dm.body.id,
      type: 'system',
      content: '老板 撤回了一条消息',
    });

    await adminAgent
      .patch(`/api/chat/friends/${aliceId}`)
      .send({ remark: '' })
      .expect(200);
    const directNoRemark = await adminAgent
      .get(`/api/chat/conversations/${directId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect(
      (directNoRemark.body.items as MessageItem[]).find((item) => item.id === dm.body.id)
        ?.content,
    ).toBe('小爱 撤回了一条消息');
  });

  it('群系统消息使用群昵称', async () => {
    await adminAgent
      .patch(`/api/chat/groups/${groupId}/members/me`)
      .send({ nickname: '群主大人' })
      .expect(200);
    await adminAgent
      .patch(`/api/chat/groups/${groupId}`)
      .send({ name: '改名后的群' })
      .expect(200);

    const messages = await aliceAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect(
      (messages.body.items as MessageItem[]).some(
        (item) =>
          item.type === 'system' &&
          item.content === '群主大人 将群名修改为「改名后的群」',
      ),
    ).toBe(true);
  });
});
