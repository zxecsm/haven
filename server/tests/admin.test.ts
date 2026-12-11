import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'admin-test-pass';
let app: Express;
let dataDir: string;
let adminAgent: ReturnType<typeof request.agent>;
let memberAgent: ReturnType<typeof request.agent>;
let adminId = '';

async function createUser(username: string, password = 'member-pass-123'): Promise<string> {
  const created = await adminAgent
    .post('/api/admin/users')
    .send({ username, password, displayName: username })
    .expect(201);
  return created.body.id as string;
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-admin-'));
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

  const memberId = ulid();
  userRepo.create({
    id: memberId,
    username: 'admin_member',
    displayName: '普通成员',
    passwordHash: await hashPassword('member-pass-123'),
    role: 'member',
  });
  memberAgent = request.agent(app);
  await memberAgent
    .post('/api/auth/login')
    .send({ username: 'admin_member', password: 'member-pass-123' });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('管理员接口', () => {
  it('只有管理员能访问概览和用户列表', async () => {
    const overview = await adminAgent.get('/api/admin/overview').expect(200);
    expect(overview.body.host).toBeTruthy();
    expect(overview.body.app).toMatchObject({
      notesTrashed: expect.any(Number),
      imagesTrashed: expect.any(Number),
      bookmarksTrashed: expect.any(Number),
      musicTracksTrashed: expect.any(Number),
      wallpapersTrashed: expect.any(Number),
      tasksDone: expect.any(Number),
      libraryBlobs: expect.any(Number),
      libraryBytes: expect.any(Number),
    });
    await adminAgent.get('/api/admin/users').expect(200);

    await memberAgent.get('/api/admin/overview').expect(403);
    await memberAgent.get('/api/admin/users').expect(403);
  });

  it('文件库清理只能超级管理员执行', async () => {
    await adminAgent.post('/api/library/cleanup').expect(202);
    await adminAgent.post('/api/library/cleanup-trash').expect(202);
    await adminAgent
      .post('/api/library/cleanup-thumbnails')
      .send({ scope: ['image-host'] })
      .expect(202);

    const created = await adminAgent
      .post('/api/admin/users')
      .send({ username: 'cleanup_admin', password: 'cleanup-pass-123', role: 'admin' })
      .expect(201);
    expect(created.body.role).toBe('admin');

    const cleanupAdmin = request.agent(app);
    await cleanupAdmin
      .post('/api/auth/login')
      .send({ username: 'cleanup_admin', password: 'cleanup-pass-123' })
      .expect(200);

    for (const path of [
      '/api/library/cleanup',
      '/api/library/cleanup-trash',
      '/api/library/cleanup-thumbnails',
    ]) {
      await cleanupAdmin
        .post(path)
        .send({ scope: ['image-host'] })
        .expect(403);
      await memberAgent
        .post(path)
        .send({ scope: ['image-host'] })
        .expect(403);
    }
  });

  it('可以添加、搜索、分页、停用、重置密码和 2FA', async () => {
    const id = await createUser('managed_user', 'old-pass-123');

    const searched = await adminAgent.get('/api/admin/users').query({ q: 'managed_user' });
    expect(searched.body.items).toHaveLength(1);
    expect(searched.body.items[0].id).toBe(id);
    expect(searched.body.items[0].status).toBe('active');

    const paged = await adminAgent.get('/api/admin/users').query({ page: 1, pageSize: 1 });
    expect(paged.body.items).toHaveLength(1);
    expect(paged.body.pageSize).toBe(1);
    expect(paged.body.nextCursor).toEqual(expect.any(String));

    const cursorPage = await adminAgent
      .get('/api/admin/users')
      .query({ limit: 1, cursor: paged.body.nextCursor });
    expect(cursorPage.body.items).toHaveLength(1);
    expect(cursorPage.body.items[0].id).not.toBe(paged.body.items[0].id);
    expect(cursorPage.body.total).toBe(paged.body.total);

    const invalidCursor = await adminAgent
      .get('/api/admin/users')
      .query({ limit: 1, cursor: 'bad-cursor' });
    expect(invalidCursor.status).toBe(400);
    expect(invalidCursor.body.code).toBe('CURSOR_INVALID');

    await adminAgent
      .patch(`/api/admin/users/${id}/status`)
      .send({ status: 'disabled' })
      .expect(200);
    await request(app)
      .post('/api/auth/login')
      .send({ username: 'managed_user', password: 'old-pass-123' })
      .expect(401);

    await adminAgent.patch(`/api/admin/users/${id}/status`).send({ status: 'active' }).expect(200);
    await adminAgent
      .post(`/api/admin/users/${id}/password`)
      .send({ password: 'new-pass-123' })
      .expect(200);

    const login = await request(app)
      .post('/api/auth/login')
      .send({ username: 'managed_user', password: 'new-pass-123' });
    expect(login.status).toBe(200);

    await adminAgent.post(`/api/admin/users/${id}/2fa/reset`).expect(200);
  });

  it('创建用户时拒绝中文和特殊字符用户名', async () => {
    await adminAgent
      .post('/api/admin/users')
      .send({ username: '中文用户', password: 'member-pass-123' })
      .expect(400);
    await adminAgent
      .post('/api/admin/users')
      .send({ username: 'bad-name', password: 'member-pass-123' })
      .expect(400);
  });

  it('批量操作和物理删除', async () => {
    const first = await createUser('batch_one');
    const second = await createUser('batch_two');

    const { mkdirSync, existsSync } = await import('node:fs');
    const { memberFilesRoot } = await import('../src/config/paths.js');
    mkdirSync(join(memberFilesRoot(first), 'sub'), { recursive: true });

    const disabled = await adminAgent
      .post('/api/admin/users/batch')
      .send({ action: 'disable', ids: [first, second] })
      .expect(200);
    expect(disabled.body.updated).toBe(2);

    const list = await adminAgent.get('/api/admin/users').query({ q: 'batch-' });
    expect(list.body.items.every((item: { status: string }) => item.status === 'disabled')).toBe(
      true,
    );

    const deleted = await adminAgent
      .post('/api/admin/users/batch')
      .send({ action: 'delete', ids: [first, second] })
      .expect(200);
    expect(deleted.body.updated).toBe(2);
    expect(existsSync(memberFilesRoot(first))).toBe(false);

    const after = await adminAgent.get('/api/admin/users').query({ q: 'batch-' });
    expect(after.body.items).toHaveLength(0);
  });

  it('不能删除自己或最后一个管理员', async () => {
    await adminAgent.delete(`/api/admin/users/${adminId}`).expect(400);
  });

  it('用户可以注销自己的账号', async () => {
    const userId = await createUser('self_delete', 'self-pass-123');
    const fileThumbDir = join(dataDir, '.h_config', 'thumbnails', userId);
    const avatarThumbDir = join(dataDir, '.h_config', 'thumbnails', 'avatars');
    mkdirSync(fileThumbDir, { recursive: true });
    mkdirSync(avatarThumbDir, { recursive: true });
    writeFileSync(join(fileThumbDir, 'file.webp'), 'thumb');
    const avatarThumb = join(avatarThumbDir, `${userId}-123-64.webp`);
    writeFileSync(avatarThumb, 'thumb');

    const agent = request.agent(app);
    await agent
      .post('/api/auth/login')
      .send({ username: 'self_delete', password: 'self-pass-123' })
      .expect(200);

    await agent.post('/api/users/delete-account').send({ password: 'self-pass-123' }).expect(204);

    expect(existsSync(fileThumbDir)).toBe(false);
    expect(existsSync(avatarThumb)).toBe(false);

    const list = await adminAgent.get('/api/admin/users').query({ q: 'self_delete' });
    expect(list.body.items).toHaveLength(0);
  });

  it('用户可以查看并退出自己的登录设备', async () => {
    await createUser('session_user', 'session-pass-123');
    const first = request.agent(app);
    const second = request.agent(app);

    await first
      .post('/api/auth/login')
      .send({ username: 'session_user', password: 'session-pass-123' })
      .expect(200);
    await second
      .post('/api/auth/login')
      .send({ username: 'session_user', password: 'session-pass-123' })
      .expect(200);

    const list = await first.get('/api/users/sessions').expect(200);
    expect(list.body.items).toHaveLength(2);
    expect(list.body.items.filter((item: { current: boolean }) => item.current)).toHaveLength(1);
    const other = list.body.items.find((item: { current: boolean }) => !item.current);

    await first.delete(`/api/users/sessions/${other.id}`).expect(204);
    await second.get('/api/users/me').expect(401);

    await second
      .post('/api/auth/login')
      .send({ username: 'session_user', password: 'session-pass-123' })
      .expect(200);
    const revoked = await first.delete('/api/users/sessions?exceptCurrent=1').expect(200);
    expect(revoked.body.revoked).toBeGreaterThanOrEqual(1);
    await second.get('/api/users/me').expect(401);
    await first.get('/api/users/me').expect(200);
  });

  it('单用户最多保留 100 个有效登录设备', async () => {
    const id = await createUser('session_limit_user', 'session-pass-123');
    const { createSession } = await import('../src/auth/session.js');
    const { sessionRepo } = await import('../src/db/repos/session.repo.js');

    for (let index = 0; index < 105; index += 1) {
      createSession(id, { userAgent: `limit-test-${index}`, ip: '127.0.0.1' });
    }

    expect(sessionRepo.listByUser(id)).toHaveLength(100);
  });

  it('登录设备超过 60 天后强制失效', async () => {
    const id = await createUser('session_lifetime_user', 'session-pass-123');
    const { createSession, hashToken, resolveSession } = await import('../src/auth/session.js');
    const { stmt } = await import('../src/db/client.js');

    const { token } = createSession(id, { userAgent: 'lifetime-test', ip: '127.0.0.1' });
    const created = Date.now() - 61 * 24 * 60 * 60 * 1000;
    stmt<[number, number, string]>(
      'UPDATE session SET created_at = ?, expires_at = ? WHERE token_hash = ?',
    ).run(created, Date.now() + 24 * 60 * 60 * 1000, hashToken(token));

    expect(resolveSession(token)).toBeNull();
  });

  it('管理员可以查看和强制下线用户设备', async () => {
    const id = await createUser('admin_session_target', 'session-pass-123');
    const target = request.agent(app);
    await target
      .post('/api/auth/login')
      .send({ username: 'admin_session_target', password: 'session-pass-123' })
      .expect(200);

    const list = await adminAgent.get(`/api/admin/users/${id}/sessions`).expect(200);
    expect(list.body.items.length).toBeGreaterThanOrEqual(1);

    await adminAgent.delete(`/api/admin/users/${id}/sessions`).expect(200);
    await target.get('/api/users/me').expect(401);
  });

  it('日志接口仅管理员可用', async () => {
    const logs = await adminAgent.get('/api/admin/logs').query({ limit: 5 });
    expect(logs.status).toBe(200);
    expect(Array.isArray(logs.body.items)).toBe(true);

    await memberAgent.get('/api/admin/logs').expect(403);
  });

  it('管理员可以执行 VACUUM', async () => {
    const result = await adminAgent.post('/api/admin/vacuum').expect(200);
    expect(result.body.beforeBytes).toBeTypeOf('number');
    expect(result.body.afterBytes).toBeTypeOf('number');
    expect(result.body.durationMs).toBeTypeOf('number');

    await memberAgent.post('/api/admin/vacuum').expect(403);
  });

  it('普通管理员不能修改日志、配额和限流配置', async () => {
    await adminAgent
      .post('/api/admin/users')
      .send({ username: 'quota_admin', password: 'quota-pass-123', role: 'admin' })
      .expect(201);

    const quotaAdmin = request.agent(app);
    await quotaAdmin
      .post('/api/auth/login')
      .send({ username: 'quota_admin', password: 'quota-pass-123' })
      .expect(200);

    await quotaAdmin
      .put('/api/admin/config')
      .send({ logs: { retentionDays: 30 } })
      .expect(403);
    await quotaAdmin
      .put('/api/admin/config')
      .send({ notifications: { forwardRetries: 3 } })
      .expect(403);
    await quotaAdmin
      .put('/api/admin/config')
      .send({ limits: { clipboard: { maxMb: 5 } } })
      .expect(403);
    await quotaAdmin
      .put('/api/admin/config')
      .send({ rateLimits: { apiPerMinute: 1000 } })
      .expect(403);

    const allowed = await quotaAdmin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 50 } })
      .expect(200);
    expect(allowed.body.shares.monthlyLimit).toBe(50);
  });

  it('动态配置和密钥轮换', async () => {
    const initial = await adminAgent.get('/api/admin/config').expect(200);
    expect(initial.body.uploads.fileManager).toBeTypeOf('number');
    expect(initial.body.secretKeyId).toBeTruthy();

    const updated = await adminAgent
      .put('/api/admin/config')
      .send({
        uploads: { fileManager: 1024 * 1024 },
        customHead: '<meta name="test-head" content="1">',
        customBody: '<script>window.__havenTest = 1</script>',
      })
      .expect(200);
    expect(updated.body.uploads.fileManager).toBe(1024 * 1024);
    expect(updated.body.customHead).toContain('test-head');

    const bootstrap = await request(app).get('/api/auth/bootstrap').expect(200);
    expect(bootstrap.body.customBody).toContain('__havenTest');

    const host = await adminAgent
      .post('/api/ssh/hosts')
      .send({
        title: 'rotate-test',
        host: '127.0.0.1',
        port: 22,
        username: 'tester',
        authType: 'password',
        password: 'rotate-secret',
      })
      .expect(201);

    const rotated = await adminAgent.post('/api/admin/secret-key/rotate').expect(200);
    expect(rotated.body.reencrypted).toBeGreaterThanOrEqual(1);
    expect(rotated.body.keyId).not.toBe(initial.body.secretKeyId);

    const { sshService } = await import('../src/modules/ssh/service.js');
    const connection = sshService.connectionForUser(adminId, host.body.id);
    expect(connection.password).toBe('rotate-secret');
  });
});
