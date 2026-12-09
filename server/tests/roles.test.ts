import { createServer } from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'roles-pass-123';
let app: Express;
let dataDir: string;
let superAgent: ReturnType<typeof request.agent>;
let adminAgent: ReturnType<typeof request.agent>;
let memberAgent: ReturnType<typeof request.agent>;
let adminId = '';
let otherAdminId = '';
let memberId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-roles-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  superAgent = request.agent(app);
  await superAgent
    .post('/api/auth/login')
    .send({ username: 'admin', password: PASSWORD })
    .expect(200);

  const admin = await superAgent
    .post('/api/admin/users')
    .send({ username: 'admin2', password: PASSWORD, role: 'admin' })
    .expect(201);
  adminId = admin.body.id;

  const other = await superAgent
    .post('/api/admin/users')
    .send({ username: 'admin3', password: PASSWORD, role: 'admin' })
    .expect(201);
  otherAdminId = other.body.id;

  const member = await superAgent
    .post('/api/admin/users')
    .send({ username: 'member1', password: PASSWORD, role: 'member' })
    .expect(201);
  memberId = member.body.id;

  adminAgent = request.agent(app);
  await adminAgent.post('/api/auth/login').send({ username: 'admin2', password: PASSWORD });

  memberAgent = request.agent(app);
  await memberAgent.post('/api/auth/login').send({ username: 'member1', password: PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('超级管理员与角色权限', () => {
  it('角色判定与管理员操作边界', async () => {
    expect((await superAgent.get('/api/users/me')).body.role).toBe('superadmin');
    expect((await adminAgent.get('/api/users/me')).body.role).toBe('admin');
    expect((await memberAgent.get('/api/users/me')).body.role).toBe('member');

    // 管理员不能创建管理员
    await adminAgent
      .post('/api/admin/users')
      .send({ username: 'admin4', password: PASSWORD, role: 'admin' })
      .expect(403);

    // 管理员可以创建会员、停用会员
    const created = await adminAgent
      .post('/api/admin/users')
      .send({ username: 'member2', password: PASSWORD, role: 'member' })
      .expect(201);
    await adminAgent
      .patch(`/api/admin/users/${created.body.id}/status`)
      .send({ status: 'disabled' })
      .expect(200);

    // 管理员不能操作其他管理员，也不能操作超级管理员
    await adminAgent
      .patch(`/api/admin/users/${otherAdminId}/status`)
      .send({ status: 'disabled' })
      .expect(403);
    await adminAgent
      .post(`/api/admin/users/${otherAdminId}/password`)
      .send({ password: 'another-pass-123' })
      .expect(403);

    const superRow = (await superAgent.get('/api/users/me')).body;
    await adminAgent.delete(`/api/admin/users/${superRow.id}`).expect(403);
    await adminAgent
      .patch(`/api/admin/users/${superRow.id}/status`)
      .send({ status: 'disabled' })
      .expect(403);

    // 会员完全进不了管理接口
    await memberAgent.get('/api/admin/users').expect(403);
  });

  it('超级管理员不可删除、停用或改角色', async () => {
    const superRow = (await superAgent.get('/api/users/me')).body;

    await superAgent.delete(`/api/admin/users/${superRow.id}`).expect(400);
    await superAgent
      .patch(`/api/admin/users/${superRow.id}/status`)
      .send({ status: 'disabled' })
      .expect(400);
    await superAgent
      .patch(`/api/admin/users/${superRow.id}/role`)
      .send({ role: 'member' })
      .expect(403);

    // 自己的注销入口也不能删掉超级管理员
    await superAgent.post('/api/users/delete-account').send({ password: PASSWORD }).expect(400);
  });

  it('敏感配置只有超级管理员能改', async () => {
    const adminConfig = await adminAgent.get('/api/admin/config').expect(200);
    expect(adminConfig.body.customHead).toBe('');
    expect(adminConfig.body.publicApi.enabled).toBe(false);

    await adminAgent
      .put('/api/admin/config')
      .send({ customHead: '<script>alert(1)</script>' })
      .expect(403);
    await adminAgent.post('/api/admin/secret-key/rotate').expect(403);
    await adminAgent.post('/api/admin/public-api/rotate').expect(403);
    await adminAgent.post('/api/admin/vacuum').expect(403);

    // 日志级别管理员可改，Cookie Secure / Trust Proxy 只有超级管理员
    const runtime = await superAgent.get('/api/admin/runtime').expect(200);
    expect(runtime.body.restartEnabled).toBe(false);
    expect(runtime.body.nodeEnv).toBe('test');

    const logLevel = await adminAgent
      .put('/api/admin/config')
      .send({ runtime: { logLevel: 'warn' } })
      .expect(200);
    expect(logLevel.body.runtime.logLevel).toBe('warn');

    await adminAgent
      .put('/api/admin/config')
      .send({ runtime: { cookieSecure: 'auto' } })
      .expect(403);
    await adminAgent
      .put('/api/admin/config')
      .send({ runtime: { trustProxy: '1' } })
      .expect(403);

    const runtimeConfig = await superAgent
      .put('/api/admin/config')
      .send({ runtime: { cookieSecure: 'auto', trustProxy: 'off', logLevel: 'silent' } })
      .expect(200);
    expect(runtimeConfig.body.runtime.trustProxy).toBe('off');

    // 测试环境未开启页面重启
    await superAgent.post('/api/admin/server/restart').expect(403);
    await adminAgent.post('/api/admin/server/restart').expect(403);

    // 文件权限 / 所属用户也归超级管理员
    await adminAgent
      .post('/api/files/mode')
      .send({ path: '/', mode: '755', recursive: false })
      .expect(403);
  });

  it('转移超级管理员需要密码，转移后权限互换', async () => {
    await superAgent
      .post(`/api/admin/users/${adminId}/transfer-superadmin`)
      .send({ password: 'wrong-password' })
      .expect(401);

    const transferred = await superAgent
      .post(`/api/admin/users/${adminId}/transfer-superadmin`)
      .send({ password: PASSWORD });
    expect(transferred.status).toBe(200);

    expect((await superAgent.get('/api/users/me')).body.role).toBe('admin');
    expect((await adminAgent.get('/api/users/me')).body.role).toBe('superadmin');

    // 新超级管理员可以把旧超级管理员降为成员
    const old = (await superAgent.get('/api/users/me')).body;
    await adminAgent.patch(`/api/admin/users/${old.id}/role`).send({ role: 'member' }).expect(200);
  });
});

describe('外部转发重试', () => {
  it('按设置次数重试 5xx，4xx 不重试', async () => {
    let hits = 0;
    const server = createServer((req, res) => {
      hits += 1;
      res.statusCode = hits <= 2 ? 500 : 200;
      res.end('ok');
    });
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
    const address = server.address();
    const port = typeof address === 'object' && address ? address.port : 0;

    const { sendForward, buildForwardContext } =
      await import('../src/modules/notifications/forward.js');
    const context = buildForwardContext({
      kind: 'chat',
      title: '测试',
      body: '内容',
      app: 'chat',
      payload: {},
      refType: '',
      refId: '',
      createdAt: Date.now(),
    });

    const config = {
      enabled: true,
      method: 'POST' as const,
      url: `http://127.0.0.1:${port}/hook`,
      headers: {},
      body: '{"title":"{{title}}"}',
      contentType: 'application/json' as const,
      kinds: ['reminder'] as const,
    };

    const result = await sendForward({ ...config, kinds: ['reminder'] }, context, '', 2);
    expect(result.ok).toBe(true);
    expect(result.attempts).toBe(3);
    expect(hits).toBe(3);

    hits = 0;
    const badServer = createServer((_req, res) => {
      hits += 1;
      res.statusCode = 400;
      res.end('bad');
    });
    await new Promise<void>((resolve) => badServer.listen(0, '127.0.0.1', resolve));
    const badAddress = badServer.address();
    const badPort = typeof badAddress === 'object' && badAddress ? badAddress.port : 0;

    const bad = await sendForward(
      {
        ...config,
        url: `http://127.0.0.1:${badPort}/hook`,
        kinds: ['reminder'],
      },
      context,
      '',
      3,
    );
    expect(bad.ok).toBe(false);
    expect(bad.attempts).toBe(1);
    expect(hits).toBe(1);

    server.close();
    badServer.close();
  });

  it('转发重试次数是管理员配置的系统设置', async () => {
    const current = await adminAgent.get('/api/admin/config').expect(200);
    expect(current.body.notifications.forwardRetries).toBe(1);

    await memberAgent
      .put('/api/admin/config')
      .send({ notifications: { forwardRetries: 4 } })
      .expect(403);

    const updated = await adminAgent
      .put('/api/admin/config')
      .send({ notifications: { forwardRetries: 4 } })
      .expect(200);
    expect(updated.body.notifications.forwardRetries).toBe(4);

    // 用户自己的通知设置里不再有 retries
    const settings = await memberAgent.get('/api/notifications/settings').expect(200);
    expect(settings.body.forward.retries).toBeUndefined();
  });
});
