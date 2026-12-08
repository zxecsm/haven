import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'presence-pass-123';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let aliceAgent: ReturnType<typeof request.agent>;
let bobAgent: ReturnType<typeof request.agent>;
let adminId = '';
let aliceId = '';
let bobId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-presence-'));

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
    username: 'presence_alice',
    displayName: '爱丽丝',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  aliceAgent = request.agent(app);
  await aliceAgent.post('/api/auth/login').send({ username: 'presence_alice', password: PASSWORD });

  bobId = ulid();
  userRepo.create({
    id: bobId,
    username: 'presence_bob',
    displayName: '鲍勃',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  bobAgent = request.agent(app);
  await bobAgent.post('/api/auth/login').send({ username: 'presence_bob', password: PASSWORD });

  // 爱丽丝和鲍勃成为好友
  await aliceAgent.post('/api/chat/friends/requests').send({ userId: bobId }).expect(201);
  const requests = await bobAgent.get('/api/chat/friends/requests');
  await bobAgent
    .post(`/api/chat/friends/requests/${requests.body.incoming[0].id}/accept`)
    .expect(200);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

async function clearNotifications(agent: ReturnType<typeof request.agent>): Promise<void> {
  await agent.delete('/api/notifications').expect(204);
}

describe('上线 / 离线通知', () => {
  it('好友上线、离线各发一条通知，未读状态会合并', async () => {
    await clearNotifications(bobAgent);

    const { notifyPresence } = await import('../src/modules/presence/service.js');
    notifyPresence(aliceId, true);

    let list = await bobAgent.get('/api/notifications');
    expect(list.body.unread).toBe(1);
    expect(list.body.items[0].kind).toBe('presence');
    expect(list.body.items[0].title).toContain('上线了');
    expect(list.body.items[0].payload.peerId).toBe(aliceId);
    expect(list.body.items[0].payload.online).toBe(true);
    expect(list.body.items[0].refType).toBe('presence');

    notifyPresence(aliceId, false);

    list = await bobAgent.get('/api/notifications');
    expect(list.body.unread).toBe(1);
    expect(list.body.items[0].title).toContain('离线了');
    expect(list.body.items[0].payload.online).toBe(false);
  });

  it('上线 / 离线通知优先显示好友备注', async () => {
    await bobAgent.patch(`/api/chat/friends/${aliceId}`).send({ remark: '小爱' }).expect(200);
    await clearNotifications(bobAgent);

    const { notifyPresence } = await import('../src/modules/presence/service.js');
    notifyPresence(aliceId, true);

    const list = await bobAgent.get('/api/notifications');
    expect(list.body.items[0].title).toContain('小爱');
    expect(list.body.items[0].payload).toHaveProperty('avatar');

    await bobAgent.patch(`/api/chat/friends/${aliceId}`).send({ remark: '' }).expect(200);
  });

  it('隐身状态不触发上线 / 离线通知', async () => {
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    userRepo.updateProfile(aliceId, { stealth: true });

    await clearNotifications(bobAgent);
    const { notifyPresence } = await import('../src/modules/presence/service.js');
    notifyPresence(aliceId, true);
    notifyPresence(aliceId, false);

    const list = await bobAgent.get('/api/notifications');
    expect(list.body.items).toHaveLength(0);
    expect(list.body.unread).toBe(0);

    userRepo.updateProfile(aliceId, { stealth: false });
  });

  it('不是好友就收不到在线状态通知', async () => {
    await clearNotifications(adminAgent);
    const { notifyPresence } = await import('../src/modules/presence/service.js');
    notifyPresence(aliceId, true);

    const list = await adminAgent.get('/api/notifications');
    expect(list.body.items).toHaveLength(0);
    expect(list.body.unread).toBe(0);
  });
});
