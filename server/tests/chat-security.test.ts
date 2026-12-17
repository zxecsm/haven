import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-security-pass-123';
let app: Express;
let dataDir: string;
let adminId = '';
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let aliceId = '';
let bobId = '';

interface MessageItem {
  id: string;
  type: string;
  content: string;
  fileUrl: string;
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-security-'));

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
  await adminAgent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD }).expect(200);
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const hash = await hashPassword(PASSWORD);
  const makeUser = async (username: string) => {
    const id = ulid();
    userRepo.create({ id, username, displayName: username, passwordHash: hash, role: 'member' });
    const agent = request.agent(app);
    await agent.post('/api/auth/login').send({ username, password: PASSWORD }).expect(200);
    return { id, agent };
  };

  const alice = await makeUser('sec-alice');
  aliceId = alice.id;
  aliceAgent = alice.agent;

  const bob = await makeUser('sec-bob');
  bobId = bob.id;
  bobAgent = bob.agent;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('聊天群历史可见性与附件归属', () => {
  it('新成员看不到入群前的历史消息、附件和引用预览；退群重加也看不到', async () => {
    const { chatUploadOwnerId } = await import('../src/modules/chat/service.js');
    const { libraryService } = await import('../src/modules/library/service.js');

    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '历史可见性测试群', memberIds: [aliceId] })
      .expect(201);
    const groupId = created.body.id as string;

    const oldText = await adminAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '入群前的老消息' })
      .expect(201);

    const attachment = await libraryService.storeBuffer(
      Buffer.from('old-attachment-content'),
      'image/png',
    );
    await libraryService.setRef(
      'chat',
      chatUploadOwnerId(adminId, attachment.hash),
      adminId,
      attachment.hash,
    );
    const oldAttachment = await adminAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'image', key: attachment.hash, name: 'old.png' })
      .expect(201);

    // alice 加入前看不到历史；加入后 bob 仍看不到入群前消息与附件
    await adminAgent
      .post(`/api/chat/groups/${groupId}/members`)
      .send({ userIds: [bobId] })
      .expect(200);

    const bobMessages = await bobAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    const bobItems = bobMessages.body.items as MessageItem[];
    expect(bobItems.some((item) => item.id === oldText.body.id)).toBe(false);
    expect(bobItems.some((item) => item.id === oldAttachment.body.id)).toBe(false);
    expect(bobItems.some((item) => item.content === '入群前的老消息')).toBe(false);
    expect(bobItems.some((item) => item.type === 'system' && item.content.includes('加入了群聊'))).toBe(
      true,
    );

    // 新成员不能通过 file 接口拿旧附件，也不能回复旧消息
    await bobAgent.get(`/api/chat/file/${attachment.hash}`).expect(404);
    await bobAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '试图引用旧消息', replyToId: oldText.body.id })
      .expect(400);

    // 会话列表里也不能露出入群前的旧消息摘要
    const bobConversations = await bobAgent.get('/api/chat/conversations').expect(200);
    const groupForBob = (
      bobConversations.body.items as Array<{
        id: string;
        lastMessage: { content: string } | null;
      }>
    ).find((item) => item.id === groupId);
    expect(groupForBob?.lastMessage?.content).not.toContain('入群前的老消息');

    // 入群后的新消息正常可见
    const afterJoin = await adminAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'text', text: '入群后的新消息' })
      .expect(201);
    const bobAfter = await bobAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect((bobAfter.body.items as MessageItem[]).some((item) => item.id === afterJoin.body.id)).toBe(
      true,
    );

    // 老成员 alice 仍然能看到历史
    const aliceMessages = await aliceAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect((aliceMessages.body.items as MessageItem[]).some((item) => item.id === oldText.body.id)).toBe(
      true,
    );

    // 退群后被重新加回，历史与旧附件同样不可见
    await aliceAgent.post(`/api/chat/groups/${groupId}/leave`).send({}).expect(200);
    await adminAgent
      .post(`/api/chat/groups/${groupId}/members`)
      .send({ userIds: [aliceId] })
      .expect(200);

    const aliceRejoined = await aliceAgent
      .get(`/api/chat/conversations/${groupId}/messages`)
      .query({ limit: 200 })
      .expect(200);
    expect(
      (aliceRejoined.body.items as MessageItem[]).some((item) => item.id === oldText.body.id),
    ).toBe(false);
    expect(
      (aliceRejoined.body.items as MessageItem[]).some((item) => item.content === '入群前的老消息'),
    ).toBe(false);
    await aliceAgent.get(`/api/chat/file/${attachment.hash}`).expect(404);
  });

  it('同一内容被多个用户上传时附件归属互不覆盖，未上传者不能引用', async () => {
    const { chatUploadOwnerId } = await import('../src/modules/chat/service.js');
    const { libraryService } = await import('../src/modules/library/service.js');

    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '附件归属测试群', memberIds: [aliceId] })
      .expect(201);
    const groupId = created.body.id as string;

    const shared = await libraryService.storeBuffer(
      Buffer.from('same-attachment-content-for-two-users'),
      'image/png',
    );
    await libraryService.setRef(
      'chat',
      chatUploadOwnerId(adminId, shared.hash),
      adminId,
      shared.hash,
    );

    // alice 没有上传过这份内容，不能凭 hash 引用
    await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'image', key: shared.hash, name: 'stolen.png' })
      .expect(400);

    // alice 自己上传同一份内容后也能发送，且不会覆盖 admin 的上传归属
    await libraryService.setRef(
      'chat',
      chatUploadOwnerId(aliceId, shared.hash),
      aliceId,
      shared.hash,
    );
    await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'image', key: shared.hash, name: 'alice.png' })
      .expect(201);
    await adminAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'image', key: shared.hash, name: 'admin.png' })
      .expect(201);

    const unknown = await libraryService.storeBuffer(
      Buffer.from('nobody-uploaded-this-chat-attachment'),
      'image/png',
    );
    await aliceAgent
      .post(`/api/chat/conversations/${groupId}/messages`)
      .send({ type: 'image', key: unknown.hash, name: 'unknown.png' })
      .expect(400);
  });

  it('群头像必须是自己上传的真实常见图片，拒绝伪装 SVG 与任意 blob', async () => {
    const { chatUploadOwnerId } = await import('../src/modules/chat/service.js');
    const { libraryService } = await import('../src/modules/library/service.js');

    const pngHead = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    const png = await libraryService.storeBuffer(
      Buffer.concat([pngHead, Buffer.from('group-avatar-content')]),
      'image/png',
    );
    await libraryService.setRef('chat', chatUploadOwnerId(adminId, png.hash), adminId, png.hash);

    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '合法头像群', avatar: png.hash })
      .expect(201);
    expect(created.body.avatar).toBe(`/api/chat/avatar/${png.hash}`);
    const avatarRes = await adminAgent.get(`/api/chat/avatar/${png.hash}`).expect(200);
    expect(avatarRes.headers['content-security-policy']).toContain('sandbox');

    // 内容实际是 SVG/HTML，即使声明成 image/png 也要拒绝
    const svg = await libraryService.storeBuffer(
      Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'),
      'image/png',
    );
    await libraryService.setRef('chat', chatUploadOwnerId(adminId, svg.hash), adminId, svg.hash);
    const disguised = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '伪装头像群', avatar: svg.hash });
    expect(disguised.status).toBe(400);
    expect(disguised.body.detail).toContain('常见图片格式');

    // 其他用户上传的图片不能拿来当群头像
    const otherPng = await libraryService.storeBuffer(
      Buffer.concat([pngHead, Buffer.from('other-user-avatar')]),
      'image/png',
    );
    await libraryService.setRef(
      'chat',
      chatUploadOwnerId(aliceId, otherPng.hash),
      aliceId,
      otherPng.hash,
    );
    const stolen = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '越权头像群', avatar: otherPng.hash });
    expect(stolen.status).toBe(400);
    expect(stolen.body.detail).toContain('群头像无效');
  });
});
