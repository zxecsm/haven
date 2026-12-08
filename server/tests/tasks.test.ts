import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { mkdir, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'tasks-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;
let adminId = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-tasks-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  agent = request.agent(app);
  const login = await agent
    .post('/api/auth/login')
    .send({ username: 'admin', password: PASSWORD })
    .expect(200);
  adminId = login.body.user.id;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

async function waitTask(id: string) {
  for (let attempt = 0; attempt < 200; attempt += 1) {
    const response = await agent.get(`/api/tasks/${id}`).expect(200);
    if (response.body.status !== 'queued' && response.body.status !== 'running') {
      return response.body;
    }
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error('任务超时');
}

describe('任务中心', () => {
  it('复制任务完成后可以在任务列表里查看', async () => {
    await agent
      .post('/api/files/file')
      .send({ path: '/', name: 'task-source.txt', content: 'haven' })
      .expect(201);
    await agent.post('/api/files/dir').send({ path: '/', name: 'task-dest' }).expect(201);

    const started = await agent
      .post('/api/files/copy')
      .send({ paths: ['/task-source.txt'], to: '/task-dest' })
      .expect(202);

    expect(started.body.task.status).toBe('running');
    const done = await waitTask(started.body.task.id);
    expect(done.status).toBe('done');
    expect(done.result.copied).toEqual(['/task-dest/task-source.txt']);
    expect(done.hasResult).toBe(true);

    const list = await agent.get('/api/tasks').expect(200);
    expect(list.body.items.some((item: { id: string }) => item.id === started.body.task.id)).toBe(
      true,
    );
  });

  it('服务重启后未完成的任务标记为中断', async () => {
    const { taskRepo } = await import('../src/db/repos/task.repo.js');
    const { markInterruptedTasks } = await import('../src/modules/tasks/service.js');
    const now = Date.now();

    taskRepo.insert({
      id: '01ZZZZZZZZZZZZZZZZZZZZZZZZ',
      userId: adminId,
      app: 'files',
      type: 'copy',
      title: '重启前任务',
      detail: '',
      status: 'running',
      filesDone: 3,
      filesTotal: null,
      bytesDone: 1024,
      bytesTotal: null,
      itemsDone: 0,
      itemsTotal: null,
      error: '',
      result: null,
      createdAt: now - 1000,
      startedAt: now - 1000,
      finishedAt: null,
    });

    markInterruptedTasks();

    const list = await agent.get('/api/tasks').expect(200);
    const task = list.body.items.find(
      (item: { id: string }) => item.id === '01ZZZZZZZZZZZZZZZZZZZZZZZZ',
    );
    expect(task.status).toBe('interrupted');
    expect(task.finishedAt).toBeTruthy();
  });

  it('清理缩略图会直接删除选中的缓存目录', async () => {
    const dir = join(dataDir, '.h_config', 'thumbnails', 'image-host');
    await mkdir(dir, { recursive: true });
    const file = join(dir, 'deadbeef.webp');
    await writeFile(file, 'thumb');
    expect(existsSync(file)).toBe(true);

    const started = await agent
      .post('/api/library/cleanup-thumbnails')
      .send({ scope: ['image-host'] })
      .expect(202);
    const done = await waitTask(started.body.task.id);
    expect(done.status).toBe('done');
    expect(done.result.removedFiles).toBeGreaterThanOrEqual(1);
    expect(done.result.freedBytes).toBeGreaterThanOrEqual(5);
    expect(existsSync(file)).toBe(false);
  });

  it('彻底删除文件库临时目录', async () => {
    const dir = join(dataDir, '.h_config', 'library_trash', 'run-1');
    await mkdir(dir, { recursive: true });
    const file = join(dir, 'quarantined.bin');
    await writeFile(file, 'quarantine');
    expect(existsSync(file)).toBe(true);

    const started = await agent.post('/api/library/cleanup-trash').expect(202);
    const done = await waitTask(started.body.task.id);
    expect(done.status).toBe('done');
    expect(done.result.removedDirs).toBeGreaterThanOrEqual(1);
    expect(done.result.removedFiles).toBeGreaterThanOrEqual(1);
    expect(done.result.freedBytes).toBeGreaterThanOrEqual(10);
    expect(existsSync(dir)).toBe(false);
  });

  it('清理文件库会把失效引用和文件移入临时目录', async () => {
    const { libraryBlobRepo, libraryRefRepo } = await import('../src/db/repos/library.repo.js');
    const { blobPath } = await import('../src/modules/library/service.js');

    const hash = 'a'.repeat(64);
    const old = Date.now() - 20 * 60 * 1000;

    libraryBlobRepo.create({
      hash,
      quickHash: 'b'.repeat(64),
      size: 5,
      mime: 'text/plain',
      now: old,
    });
    libraryRefRepo.add({
      ownerType: 'chat',
      ownerId: hash,
      userId: adminId,
      blobHash: hash,
      now: old,
    });

    const target = blobPath(hash);
    await mkdir(dirname(target), { recursive: true });
    await writeFile(target, 'haven');

    const started = await agent.post('/api/library/cleanup').expect(202);
    const done = await waitTask(started.body.task.id);
    expect(done.status).toBe('done');
    expect(done.result.removedRefs).toBeGreaterThanOrEqual(1);
    expect(done.result.removedChatRefs).toBeGreaterThanOrEqual(1);
    expect(done.result.removedBlobs).toBeGreaterThanOrEqual(1);
    expect(done.result.movedBytes).toBeGreaterThanOrEqual(5);
    expect(done.result.trashDir).toBeTruthy();
    const relative = join(hash.slice(0, 2), hash.slice(2, 4), hash.slice(4, 6), hash);
    expect(existsSync(join(done.result.trashDir, relative))).toBe(true);
    expect(existsSync(target)).toBe(false);
    expect(libraryBlobRepo.findByHash(hash)).toBeNull();
  });
});
