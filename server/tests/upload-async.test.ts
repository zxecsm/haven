import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

// 真实测试环境是同一磁盘，这里强制判定为跨设备，验证落盘走后台任务分支
vi.mock('../src/utils/fs.js', async (importActual) => {
  const actual = await importActual<typeof import('../src/utils/fs.js')>();
  return { ...actual, sameDevice: async () => false };
});

const PASSWORD = 'upload-async-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-upload-async-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

async function waitTask(id: string): Promise<{
  status: string;
  error?: string;
  result?: { name?: string; path?: string };
}> {
  for (let attempt = 0; attempt < 300; attempt += 1) {
    const res = await agent.get(`/api/tasks/${id}`);
    expect(res.status).toBe(200);
    if (res.body.status !== 'queued' && res.body.status !== 'running') return res.body;
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error('任务超时');
}

describe('跨设备上传落盘', () => {
  it('complete 返回 202 + task，任务完成后文件落盘', async () => {
    const content = 'cross-device upload';
    const init = await agent
      .post('/api/uploads')
      .send({ purpose: 'file', path: '/', name: 'async.txt', size: content.length });

    expect(init.status).toBe(201);
    const id = init.body.id as string;

    await agent
      .patch(`/api/uploads/${id}?offset=0`)
      .set('Content-Type', 'application/octet-stream')
      .send(Buffer.from(content))
      .expect(200);

    const complete = await agent.post(`/api/uploads/${id}/complete`);
    expect(complete.status).toBe(202);
    expect(complete.body.task?.id).toBeTypeOf('string');

    const done = await waitTask(complete.body.task.id as string);
    expect(done.status).toBe('done');
    expect(done.result?.name).toBe('async.txt');
    // 管理员根目录即挂载目录
    expect(existsSync(join(dataDir, 'async.txt'))).toBe(true);

    // 会话已消费，不可再查
    expect((await agent.get(`/api/uploads/${id}`)).status).toBe(404);
  });
});
