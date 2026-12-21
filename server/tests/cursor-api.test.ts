import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'cursor-pass-123';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);

let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-cursor-'));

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

describe('文件列表游标', () => {
  it('按名称排序可以连续翻页，删除已读内容后不重复不漏项', async () => {
    const dir = join(dataDir, 'cursor-files');
    mkdirSync(dir, { recursive: true });
    for (let index = 0; index < 7; index += 1) {
      writeFileSync(join(dir, `cursor-${index}.txt`), 'x'.repeat(index + 1));
    }

    const first = await agent
      .get('/api/files/list')
      .query({ path: '/cursor-files', limit: 3, sort: 'name', dir: 'asc' })
      .expect(200);
    expect(first.body.nextCursor).toBeTruthy();
    expect(first.body.entries.map((entry: { name: string }) => entry.name)).toEqual([
      'cursor-0.txt',
      'cursor-1.txt',
      'cursor-2.txt',
    ]);

    // 模拟用户在第一页之后删掉一个文件：第二页仍应严格从游标之后开始
    rmSync(join(dir, 'cursor-0.txt'));

    const second = await agent
      .get('/api/files/list')
      .query({
        path: '/cursor-files',
        limit: 3,
        sort: 'name',
        dir: 'asc',
        cursor: first.body.nextCursor,
      })
      .expect(200);
    expect(second.body.nextCursor).toBeTruthy();
    expect(second.body.entries.map((entry: { name: string }) => entry.name)).toEqual([
      'cursor-3.txt',
      'cursor-4.txt',
      'cursor-5.txt',
    ]);

    const third = await agent
      .get('/api/files/list')
      .query({
        path: '/cursor-files',
        limit: 3,
        sort: 'name',
        dir: 'asc',
        cursor: second.body.nextCursor,
      })
      .expect(200);
    expect(third.body.nextCursor).toBeNull();
    expect(third.body.entries.map((entry: { name: string }) => entry.name)).toEqual([
      'cursor-6.txt',
    ]);
    expect(third.body.page).toBe(1);

    await agent
      .get('/api/files/list')
      .query({ path: '/cursor-files', cursor: 'not-a-cursor' })
      .expect(400);
  });

  it('按大小排序的游标翻页保持顺序', async () => {
    const dir = join(dataDir, 'cursor-size');
    mkdirSync(dir, { recursive: true });
    for (let index = 0; index < 5; index += 1) {
      writeFileSync(join(dir, `size-${index}.txt`), 'x'.repeat((index + 1) * 10));
    }

    const names: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 5; page += 1) {
      const res: request.Response = await agent
        .get('/api/files/list')
        .query({
          path: '/cursor-size',
          limit: 2,
          sort: 'size',
          dir: 'desc',
          ...(cursor ? { cursor } : {}),
        })
        .expect(200);
      names.push(...res.body.entries.map((entry: { name: string }) => entry.name));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }

    expect(names).toEqual(['size-4.txt', 'size-3.txt', 'size-2.txt', 'size-1.txt', 'size-0.txt']);
  });
});

describe('目录树游标', () => {
  it('按目录优先 + 名称分页，可遍历完整子项', async () => {
    const dir = join(dataDir, 'tree-cursor');
    mkdirSync(dir, { recursive: true });
    mkdirSync(join(dir, 'b-dir'), { recursive: true });
    mkdirSync(join(dir, 'a-dir'), { recursive: true });
    writeFileSync(join(dir, 'd.txt'), 'x');
    writeFileSync(join(dir, 'c.txt'), 'x');

    const walked: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 10; page += 1) {
      const res: request.Response = await agent
        .get('/api/files/tree')
        .query({
          path: '/tree-cursor',
          includeFiles: 1,
          limit: 2,
          ...(cursor ? { cursor } : {}),
        })
        .expect(200);
      expect(res.body.items.length).toBeLessThanOrEqual(2);
      walked.push(
        ...res.body.items.map(
          (item: { kind: string; name: string }) => `${item.kind}:${item.name}`,
        ),
      );
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }

    expect(walked).toEqual(['dir:a-dir', 'dir:b-dir', 'file:c.txt', 'file:d.txt']);

    await agent
      .get('/api/files/tree')
      .query({ path: '/tree-cursor', limit: 2, cursor: 'not-a-cursor' })
      .expect(400);
  });
});

describe('图床游标', () => {
  it('上传多张图片后可以按游标遍历全量', async () => {
    const ids: string[] = [];
    for (let index = 0; index < 5; index += 1) {
      const upload = await agent
        .post('/api/images/upload')
        .field('title', `游标图片 ${index}`)
        .attach('file', Buffer.concat([PNG, Buffer.from(`cursor-image-${index}`)]), {
          filename: `cursor-image-${index}.png`,
          contentType: 'image/png',
        })
        .expect(201);
      ids.push(upload.body.id);
    }

    const walked: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 10; page += 1) {
      const res: request.Response = await agent
        .get('/api/images')
        .query({ limit: 2, ...(cursor ? { cursor } : {}) })
        .expect(200);
      walked.push(...res.body.items.map((item: { id: string }) => item.id));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }

    expect(walked).toHaveLength(5);
    expect(new Set(walked).size).toBe(5);
    expect(walked.sort()).toEqual([...ids].sort());

    await agent.get('/api/images').query({ cursor: 'broken' }).expect(400);
  });
});

describe('壁纸游标', () => {
  it('最新上传的壁纸排最前，收藏后也不会被挤下去，且能连续翻页', async () => {
    const ids: string[] = [];
    for (let index = 0; index < 4; index += 1) {
      const res = await agent
        .post('/api/wallpapers/upload')
        .field('type', 'desktop')
        .field('title', `游标壁纸 ${index}`)
        .attach('file', Buffer.concat([PNG, Buffer.from(`cursor-wall-${index}`)]), {
          filename: `cursor-wall-${index}.png`,
          contentType: 'image/png',
        })
        .expect(201);
      ids.push(res.body.id);
    }

    // 收藏最早上传的壁纸，验证不会把旧壁纸置顶
    await agent
      .post(`/api/wallpapers/${ids[0]}/favorite`)
      .send({ favorite: true })
      .expect(200);

    const walked: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 10; page += 1) {
      const res: request.Response = await agent
        .get('/api/wallpapers')
        .query({ scope: 'mine', type: 'desktop', limit: 2, ...(cursor ? { cursor } : {}) })
        .expect(200);
      walked.push(...res.body.items.map((item: { id: string }) => item.id));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }

    expect(walked).toEqual([...ids].reverse());

    await agent.get('/api/wallpapers').query({ cursor: 'broken' }).expect(400);
  });

  it('收藏范围按收藏时间倒序，最新收藏的排最前', async () => {
    const ids: string[] = [];
    for (let index = 0; index < 3; index += 1) {
      const res = await agent
        .post('/api/wallpapers/upload')
        .field('type', 'desktop')
        .field('title', `收藏壁纸 ${index}`)
        .attach('file', Buffer.concat([PNG, Buffer.from(`fav-wall-${index}`)]), {
          filename: `fav-wall-${index}.png`,
          contentType: 'image/png',
        })
        .expect(201);
      ids.push(res.body.id);
    }

    // 按 0 → 1 → 2 的顺序收藏，间隔一点时间让收藏时间可区分
    for (const id of ids) {
      await agent.post(`/api/wallpapers/${id}/favorite`).send({ favorite: true }).expect(200);
      await new Promise((resolve) => setTimeout(resolve, 5));
    }

    /** 其它用例也收藏过壁纸，这里只看本用例的三张 */
    const pick = (list: string[]): string[] => list.filter((id) => ids.includes(id));

    const list = await agent
      .get('/api/wallpapers')
      .query({ scope: 'favorites', type: 'desktop' })
      .expect(200);
    expect(pick(list.body.items.map((item: { id: string }) => item.id))).toEqual([...ids].reverse());

    // 取消后重新收藏最早那张，它会重新回到最前
    await agent
      .post(`/api/wallpapers/${ids[0]}/favorite`)
      .send({ favorite: false })
      .expect(200);
    await new Promise((resolve) => setTimeout(resolve, 5));
    await agent
      .post(`/api/wallpapers/${ids[0]}/favorite`)
      .send({ favorite: true })
      .expect(200);

    const walked: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 10; page += 1) {
      const res: request.Response = await agent
        .get('/api/wallpapers')
        .query({ scope: 'favorites', type: 'desktop', limit: 2, ...(cursor ? { cursor } : {}) })
        .expect(200);
      walked.push(...res.body.items.map((item: { id: string }) => item.id));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }

    expect(pick(walked)).toEqual([ids[0], ids[2], ids[1]]);
    expect(new Set(walked).size).toBe(walked.length);
  });
});
