import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'chat-groups-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let memberIds: string[] = [];

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-chat-groups-'));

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

  const hash = await hashPassword(PASSWORD);
  for (let i = 1; i <= 4; i += 1) {
    const id = ulid();
    memberIds.push(id);
    userRepo.create({
      id,
      username: `group_member${i}`,
      displayName: `群成员 ${i}`,
      passwordHash: hash,
      role: 'member',
    });
  }
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('群聊动态限制', () => {
  it('群成员上限可动态配置并同步到建群、邀请和群详情', async () => {
    const configured = await adminAgent
      .put('/api/admin/config')
      .send({ limits: { chat: { groupMembers: 3, groups: 0 } } })
      .expect(200);
    expect(configured.body.limits.chat).toEqual({ groupMembers: 3, groups: 0 });

    const users = await adminAgent.get('/api/chat/groups/users').expect(200);
    expect(users.body.maxMembers).toBe(3);

    const tooMany = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '超过上限', memberIds });
    expect(tooMany.status).toBe(400);
    expect(tooMany.body.detail).toContain('群成员不能超过 3 人');

    const created = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '动态上限群', memberIds: memberIds.slice(0, 2) })
      .expect(201);
    const groupId = created.body.id as string;

    const detail = await adminAgent.get(`/api/chat/groups/${groupId}`).expect(200);
    expect(detail.body.maxMembers).toBe(3);
    expect(detail.body.members).toHaveLength(3);

    const candidates = await adminAgent
      .get(`/api/chat/groups/${groupId}/candidates`)
      .expect(200);
    expect(candidates.body.maxMembers).toBe(3);

    const overflow = await adminAgent
      .post(`/api/chat/groups/${groupId}/members`)
      .send({ userIds: [memberIds[3]] });
    expect(overflow.status).toBe(400);
    expect(overflow.body.detail).toContain('群成员不能超过 3 人');

    await adminAgent
      .delete(`/api/chat/groups/${groupId}/members/${memberIds[1]}`)
      .expect(200);
    await adminAgent
      .post(`/api/chat/groups/${groupId}/members`)
      .send({ userIds: [memberIds[3]] })
      .expect(200);

    await adminAgent.post(`/api/chat/groups/${groupId}/dissolve`).expect(200);
  });

  it('建群数量可动态配置，0 表示不限制', async () => {
    const configured = await adminAgent
      .put('/api/admin/config')
      .send({ limits: { chat: { groupMembers: 200, groups: 1 } } })
      .expect(200);
    expect(configured.body.limits.chat).toEqual({ groupMembers: 200, groups: 1 });

    const first = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '第一个群' })
      .expect(201);
    const groupId = first.body.id as string;

    const limited = await adminAgent
      .post('/api/chat/groups')
      .send({ name: '第二个群' });
    expect(limited.status).toBe(400);
    expect(limited.body.detail).toContain('建群数量已达上限（1）');

    await adminAgent.post(`/api/chat/groups/${groupId}/dissolve`).expect(200);
    await adminAgent
      .post('/api/chat/groups')
      .send({ name: '解散后再建' })
      .expect(201);

    await adminAgent
      .put('/api/admin/config')
      .send({ limits: { chat: { groups: 0 } } })
      .expect(200);
    await adminAgent
      .post('/api/chat/groups')
      .send({ name: '不限制后再建' })
      .expect(201);
  });
});
