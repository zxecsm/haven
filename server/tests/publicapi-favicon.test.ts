import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'public-api-pass-123';

let app: Express;
let dataDir: string;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-publicapi-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const admin = request.agent(app);
  await admin.post('/api/auth/login').send({ username: 'admin', password: PASSWORD }).expect(200);
  await admin
    .put('/api/admin/config')
    .send({ publicApi: { enabled: true, allowAnonymous: true, favicon: true } })
    .expect(200);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('公开接口 /favicon', () => {
  it('相对路径按参数错误返回 400，不去解析主机名 pub', async () => {
    const res = await request(app).get('/api/public/favicon').query({ url: '/pub/audio.html' });

    expect(res.status).toBe(400);
    expect(res.body.code).toBe('BAD_REQUEST');
    expect(res.body.detail).toContain('完整网址');
  });

  it('不带协议的相对路径同样被拒绝', async () => {
    const res = await request(app).get('/api/public/favicon').query({ url: 'pub/audio.html' });

    expect(res.status).toBe(400);
    expect(res.body.code).toBe('BAD_REQUEST');
  });

  it('域名解析失败返回 4xx 而不是 500', async () => {
    const res = await request(app)
      .get('/api/public/favicon')
      .query({ url: 'no-such-host.invalid' });

    expect(res.status).toBeGreaterThanOrEqual(400);
    expect(res.status).toBeLessThan(500);
    expect(res.body.code).not.toBe('INTERNAL_ERROR');
  });

  it('网络层错误统一映射成 AppError（4xx）', async () => {
    const { mapNetworkError } = await import('../src/utils/net/ssrf.js');
    const { AppError } = await import('../src/utils/errors.js');

    const notFound = mapNetworkError(
      Object.assign(new Error('getaddrinfo ENOTFOUND x'), { code: 'ENOTFOUND' }),
    );
    expect(notFound).toBeInstanceOf(AppError);
    expect((notFound as InstanceType<typeof AppError>).status).toBe(400);
    expect((notFound as InstanceType<typeof AppError>).detail).toBe('无法解析目标域名');

    const refused = mapNetworkError(
      Object.assign(new Error('connect ECONNREFUSED'), { code: 'ECONNREFUSED' }),
    );
    expect((refused as InstanceType<typeof AppError>).detail).toBe('目标拒绝连接');

    // 认不出来的错误原样抛出，交给全局兜底
    const unknown = new Error('boom');
    expect(mapNetworkError(unknown)).toBe(unknown);
  });
});
