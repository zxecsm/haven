import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { totpCode } from '../src/utils/totp.js';

const PASSWORD = 'account-pass-123';
const NEW_PASSWORD = 'account-pass-456';
let app: Express;
let dataDir: string;
let admin: ReturnType<typeof request.agent>;
let alice: ReturnType<typeof request.agent>;

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-account-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = 'admin-pass-123';
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  admin = request.agent(app);
  await admin
    .post('/api/auth/login')
    .send({ username: 'admin', password: 'admin-pass-123' })
    .expect(200);
  await admin.put('/api/admin/config').send({ allowRegister: true }).expect(200);

  alice = request.agent(app);
  const registered = await alice
    .post('/api/auth/register')
    .send({ username: 'alice', password: PASSWORD });

  expect(registered.status).toBe(201);
  expect(registered.body.user.username).toBe('alice');
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('注册与资料', () => {
  it('公开配置与注册即登录', async () => {
    const boot = await request(app).get('/api/auth/bootstrap');
    expect(boot.status).toBe(200);
    expect(boot.body.allowRegister).toBe(true);

    const me = await alice.get('/api/users/me');
    expect(me.status).toBe(200);
    expect(me.body.username).toBe('alice');

    const duplicate = await request(app)
      .post('/api/auth/register')
      .send({ username: 'alice', password: PASSWORD });
    expect(duplicate.status).toBe(409);
  });

  it('用户名只允许字母、数字和下划线', async () => {
    const chinese = await request(app)
      .post('/api/auth/register')
      .send({ username: '中文用户', password: PASSWORD });
    expect(chinese.status).toBe(400);

    const dashed = await request(app)
      .post('/api/auth/register')
      .send({ username: 'bad-name', password: PASSWORD });
    expect(dashed.status).toBe(400);

    const spaced = await request(app)
      .post('/api/auth/register')
      .send({ username: 'bad name', password: PASSWORD });
    expect(spaced.status).toBe(400);
  });

  it('修改用户名、昵称和开关', async () => {
    const updated = await alice.patch('/api/users/me').send({
      username: 'alice2',
      displayName: '爱丽丝',
      stealth: true,
    });

    expect(updated.status).toBe(200);
    expect(updated.body.username).toBe('alice2');
    expect(updated.body.displayName).toBe('爱丽丝');
    expect(updated.body.stealth).toBe(true);

    const conflict = await alice.patch('/api/users/me').send({ username: 'admin' });
    expect(conflict.status).toBe(409);

    const invalid = await alice.patch('/api/users/me').send({ username: '中文名' });
    expect(invalid.status).toBe(400);
  });

  it('PATCH /me 不修改转发配置', async () => {
    const attempt = await alice.patch('/api/users/me').send({
      displayName: '爱丽丝',
      forwardEnabled: true,
      forwardUrl: 'http://127.0.0.1:9/hook',
    });
    expect(attempt.status).toBe(200);
    expect(attempt.body.forwardEnabled).toBe(false);
    expect(attempt.body.forwardUrl).toBe('');

    const settings = await alice.get('/api/notifications/settings').expect(200);
    expect(settings.body.forward.enabled).toBe(false);
    expect(settings.body.forward.url).toBe('');
  });

  it('上传、读取、删除头像', async () => {
    const upload = await alice
      .post('/api/users/avatar')
      .attach('file', PNG, { filename: 'avatar.png', contentType: 'image/png' });

    expect(upload.status).toBe(201);
    expect(upload.body.avatar).toContain('/api/users/avatar/');

    const file = await alice.get(upload.body.avatar.split('?')[0]!);
    expect(file.status).toBe(200);
    expect(file.headers['content-type']).toContain('image/webp');

    const small = await alice.get(`${upload.body.avatar}&size=128`);
    expect(small.status).toBe(200);
    expect(small.headers['content-type']).toContain('image/webp');

    const original = await alice.get(`${upload.body.avatar}&original=1`);
    expect(original.status).toBe(200);
    expect(original.headers['content-type']).toContain('image/png');

    const removed = await alice.delete('/api/users/avatar');
    expect(removed.status).toBe(200);
    expect(removed.body.avatar).toBe('');
  });
  it('普通用户的回收站在自己的根目录 .h_trash', async () => {
    const me = await alice.get('/api/users/me');
    const userId = me.body.id as string;

    await alice
      .post('/api/files/file')
      .send({ path: '/', name: 'my.txt', content: 'x' })
      .expect(201);
    const trashed = await alice.post('/api/files/trash').send({ paths: ['/my.txt'] });
    expect(trashed.status).toBe(202);
    for (let attempt = 0; attempt < 100; attempt += 1) {
      const op = await alice.get(`/api/tasks/${trashed.body.task.id}`);
      if (op.body.status !== 'queued' && op.body.status !== 'running') {
        expect(op.body.status).toBe('done');
        break;
      }
      await new Promise((resolve) => setTimeout(resolve, 20));
    }

    expect(existsSync(join(dataDir, '.h_config', 'userFiles', userId, '.h_trash'))).toBe(true);

    const trash = await alice.get('/api/files/trash');
    expect(trash.body.items.some((item: { name: string }) => item.name === 'my.txt')).toBe(true);

    const empty = await alice.delete('/api/files/trash');
    expect(empty.status).toBe(202);
    for (let attempt = 0; attempt < 100; attempt += 1) {
      const op = await alice.get(`/api/tasks/${empty.body.task.id}`);
      if (op.body.status !== 'queued' && op.body.status !== 'running') break;
      await new Promise((resolve) => setTimeout(resolve, 20));
    }
  });
});

describe('两步验证', () => {
  let secret = '';

  it('生成密钥并开启', async () => {
    const wrongPassword = await alice
      .post('/api/users/2fa/setup')
      .send({ password: 'wrong-password' });
    expect(wrongPassword.status).toBe(400);
    const setup = await alice.post('/api/users/2fa/setup').send({ password: PASSWORD });
    expect(setup.status).toBe(200);
    expect(setup.body.qrDataUrl).toContain('data:image/png;base64,');
    secret = setup.body.secret;

    const enabled = await alice.post('/api/users/2fa/enable').send({ code: totpCode(secret) });
    expect(enabled.status).toBe(200);
    expect(enabled.body.twoFactorEnabled).toBe(true);
  });

  it('登录必须带动态码', async () => {
    const missing = await request(app)
      .post('/api/auth/login')
      .send({ username: 'alice2', password: PASSWORD });
    expect(missing.status).toBe(401);
    expect(missing.body.code).toBe('AUTH_2FA_REQUIRED');

    const wrong = await request(app)
      .post('/api/auth/login')
      .send({ username: 'alice2', password: PASSWORD, code: '000000' });
    expect(wrong.status).toBe(401);
    expect(wrong.body.code).toBe('AUTH_2FA_INVALID');

    const loginCode = totpCode(secret);
    const ok = await request(app)
      .post('/api/auth/login')
      .send({ username: 'alice2', password: PASSWORD, code: loginCode });
    expect(ok.status).toBe(200);
    expect(ok.body.user.twoFactorEnabled).toBe(true);

    // 同一个验证码不能重放
    const replayed = await request(app)
      .post('/api/auth/login')
      .send({ username: 'alice2', password: PASSWORD, code: loginCode });
    expect(replayed.status).toBe(401);
    expect(replayed.body.code).toBe('AUTH_2FA_INVALID');
  });

  it('关闭两步验证', async () => {
    const wrongPassword = await alice
      .post('/api/users/2fa/disable')
      .send({ password: 'wrong-password' });
    expect(wrongPassword.status).toBe(400);
    const disabled = await alice.post('/api/users/2fa/disable').send({ password: PASSWORD });
    expect(disabled.status).toBe(200);
    expect(disabled.body.twoFactorEnabled).toBe(false);
  });
});

describe('密码与免密登录', () => {
  let second: ReturnType<typeof request.agent>;

  it('修改密码并让其它设备下线', async () => {
    second = request.agent(app);
    await second
      .post('/api/auth/login')
      .send({ username: 'alice2', password: PASSWORD })
      .expect(200);

    const wrong = await alice
      .post('/api/users/password')
      .send({ currentPassword: 'wrong', newPassword: NEW_PASSWORD });
    expect(wrong.status).toBe(400);

    const changed = await alice
      .post('/api/users/password')
      .send({ currentPassword: PASSWORD, newPassword: NEW_PASSWORD });
    expect(changed.status).toBe(200);

    expect((await second.get('/api/users/me')).status).toBe(401);
    expect((await alice.get('/api/users/me')).status).toBe(200);
  });

  it('免密登录：选错数字后请求立即作废', async () => {
    const requester = request.agent(app);
    const requested = await requester
      .post('/api/auth/passwordless/request')
      .send({ username: 'alice2' });

    expect(requested.status).toBe(200);
    expect(requested.body.requestId).toMatch(/^[A-Za-z0-9_-]{22}$/);
    expect(requested.body.number).toMatch(/^\d{2}$/);

    const wrongNumber = requested.body.number === '10' ? '11' : '10';
    const wrong = await alice
      .post('/api/auth/passwordless/approve')
      .send({ requestId: requested.body.requestId, number: wrongNumber });
    expect(wrong.status).toBe(400);
    expect(wrong.body.code).toBe('PASSWORDLESS_MISMATCH');

    const retried = await alice
      .post('/api/auth/passwordless/approve')
      .send({ requestId: requested.body.requestId, number: requested.body.number });
    expect(retried.status).toBe(404);

    const status = await requester
      .post('/api/auth/passwordless/status')
      .send({ username: 'alice2', requestId: requested.body.requestId });
    expect(status.status).toBe(404);
  });

  it('免密登录：选对数字后批准、轮询拿会话', async () => {
    const requester = request.agent(app);
    const requested = await requester
      .post('/api/auth/passwordless/request')
      .send({ username: 'alice2' });

    expect(requested.status).toBe(200);
    expect(requested.body.requestId).toMatch(/^[A-Za-z0-9_-]{22}$/);
    expect(requested.body.number).toMatch(/^\d{2}$/);

    const pending = await requester
      .post('/api/auth/passwordless/status')
      .send({ username: 'alice2', requestId: requested.body.requestId });
    expect(pending.body.status).toBe('pending');

    await alice
      .post('/api/auth/passwordless/approve')
      .send({ requestId: requested.body.requestId, number: requested.body.number })
      .expect(200);

    const approved = await requester
      .post('/api/auth/passwordless/status')
      .send({ username: 'alice2', requestId: requested.body.requestId });

    expect(approved.status).toBe(200);
    expect(approved.body.status).toBe('approved');
    expect(approved.body.user.username).toBe('alice2');
    expect(approved.body.token).toBeUndefined();
    expect((await requester.get('/api/users/me')).status).toBe(200);
  });

  it('关闭免密登录后拒绝请求', async () => {
    await alice.patch('/api/users/me').send({ allowRemoteLogin: false }).expect(200);

    const denied = await request(app)
      .post('/api/auth/passwordless/request')
      .send({ username: 'alice2' });
    expect(denied.status).toBe(403);
  });
});

describe('系统设置与每日壁纸', () => {
  it('管理员可以关闭注册', async () => {
    const updated = await admin.patch('/api/system/settings').send({ allowRegister: false });
    expect(updated.status).toBe(200);
    expect(updated.body.allowRegister).toBe(false);

    const blocked = await request(app)
      .post('/api/auth/register')
      .send({ username: 'bob', password: 'bob-pass-123' });
    expect(blocked.status).toBe(403);

    const forbidden = await alice.patch('/api/system/settings').send({ allowRegister: true });
    expect(forbidden.status).toBe(403);
  });
});
