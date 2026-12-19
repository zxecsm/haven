import { existsSync, mkdtempSync, readdirSync, rmSync, utimesSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';

const PASSWORD = 'public-api-pass-123';

/** 最小合法 PNG 文件头，足够通过 sniffImageType */
const PNG_BYTES = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

let app: Express;
let dataDir: string;
let cache: typeof import('../src/modules/publicapi/faviconCache.js');
let cacheDir: string;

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

  cache = await import('../src/modules/publicapi/faviconCache.js');
  const { appPath } = await import('../src/config/paths.js');
  cacheDir = appPath('favicons');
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

describe('公开接口 /favicon 磁盘缓存', () => {
  beforeEach(() => {
    rmSync(cacheDir, { recursive: true, force: true });
  });

  function age(file: string, msAgo: number): void {
    const date = new Date(Date.now() - msAgo);
    utimesSync(file, date, date);
  }

  function names(suffix: string): string[] {
    if (!existsSync(cacheDir)) return [];
    return readdirSync(cacheDir)
      .filter((name) => name.endsWith(suffix))
      .sort();
  }

  it('写入后可直接读取，MIME 按文件头识别', async () => {
    await cache.writeFaviconCache('Example.COM', PNG_BYTES);
    const hit = await cache.readFaviconCache('example.com');
    expect(hit?.mime).toBe('image/png');
    expect(hit?.data.equals(PNG_BYTES)).toBe(true);
    expect(names('.img')).toHaveLength(1);
    expect(readdirSync(cacheDir).some((name) => name.startsWith('.tmp-'))).toBe(false);
  });

  it('过期缓存按未命中处理并删除文件', async () => {
    await cache.writeFaviconCache('old.example', PNG_BYTES);
    const [file] = names('.img');
    expect(file).toBeDefined();
    age(join(cacheDir, file!), 8 * 24 * 3600_000);

    expect(await cache.readFaviconCache('old.example')).toBeNull();
    expect(names('.img')).toHaveLength(0);
  });

  it('损坏或非图片缓存按未命中处理并删除', async () => {
    await cache.writeFaviconCache('broken.example', Buffer.from('<html>error</html>'));
    expect(await cache.readFaviconCache('broken.example')).toBeNull();
    expect(names('.img')).toHaveLength(0);

    // 空文件同样视为无效缓存
    await cache.writeFaviconCache('empty.example', Buffer.alloc(0));
    expect(await cache.readFaviconCache('empty.example')).toBeNull();
    expect(names('.img')).toHaveLength(0);
  });

  it('负缓存 60 秒内有效，过期后自动清掉', async () => {
    await cache.rememberFaviconMiss('miss.example');
    expect(await cache.isFaviconMissRecent('miss.example')).toBe(true);

    const [file] = names('.miss');
    expect(file).toBeDefined();
    age(join(cacheDir, file!), 2 * 60_000);

    expect(await cache.isFaviconMissRecent('miss.example')).toBe(false);
    expect(names('.miss')).toHaveLength(0);
  });

  it('成功写入会清掉同一域名残留的负缓存', async () => {
    await cache.rememberFaviconMiss('recover.example');
    await cache.writeFaviconCache('recover.example', PNG_BYTES);
    expect(names('.miss')).toHaveLength(0);
    expect(await cache.readFaviconCache('recover.example')).not.toBeNull();
  });

  it('清理时删除过期文件并按数量上限淘汰最旧条目', async () => {
    await cache.writeFaviconCache('expired.example', PNG_BYTES);
    const [expired] = names('.img');
    expect(expired).toBeDefined();
    age(join(cacheDir, expired!), 8 * 24 * 3600_000);

    await cache.writeFaviconCache('a.example', PNG_BYTES);
    await cache.writeFaviconCache('b.example', PNG_BYTES);
    await cache.writeFaviconCache('c.example', PNG_BYTES);

    const icons = names('.img').filter((name) => name !== expired);
    expect(icons).toHaveLength(3);
    age(join(cacheDir, icons[0]!), 30_000);
    age(join(cacheDir, icons[1]!), 20_000);
    age(join(cacheDir, icons[2]!), 10_000);

    await cache.rememberFaviconMiss('m1.example');
    await cache.rememberFaviconMiss('m2.example');
    await cache.rememberFaviconMiss('m3.example');
    const misses = names('.miss');
    expect(misses).toHaveLength(3);
    age(join(cacheDir, misses[0]!), 30_000);
    age(join(cacheDir, misses[1]!), 20_000);
    age(join(cacheDir, misses[2]!), 10_000);

    await cache.sweepFaviconCache({
      maxIconFiles: 1,
      maxMissFiles: 1,
      maxTotalBytes: 1024 * 1024,
    });

    expect(names('.img')).toEqual([icons[2]]);
    expect(names('.miss')).toEqual([misses[2]]);
  });

  it('清理时按总字节上限淘汰最旧条目', async () => {
    await cache.writeFaviconCache('a.example', PNG_BYTES);
    await cache.writeFaviconCache('b.example', PNG_BYTES);
    await cache.writeFaviconCache('c.example', PNG_BYTES);

    const icons = names('.img');
    age(join(cacheDir, icons[0]!), 30_000);
    age(join(cacheDir, icons[1]!), 20_000);
    age(join(cacheDir, icons[2]!), 10_000);

    await cache.sweepFaviconCache({
      maxIconFiles: 1000,
      maxMissFiles: 1000,
      // 每张 8 字节，只允许保留一张
      maxTotalBytes: 10,
    });

    expect(names('.img')).toEqual([icons[2]]);
  });

  it('接口命中磁盘缓存时直接返回，不访问外网', async () => {
    await cache.writeFaviconCache('cached.example', PNG_BYTES);

    const image = await request(app)
      .get('/api/public/favicon')
      .query({ url: 'https://CACHED.example/some/page' });
    expect(image.status).toBe(200);
    expect(image.headers['content-type']).toContain('image/png');
    expect(image.body.equals(PNG_BYTES)).toBe(true);

    const json = await request(app)
      .get('/api/public/favicon')
      .query({ url: 'cached.example', format: 'json' });
    expect(json.status).toBe(200);
    expect(json.body.mime).toBe('image/png');
    expect(json.body.dataUrl).toBe(`data:image/png;base64,${PNG_BYTES.toString('base64')}`);
  });

  it('接口命中磁盘负缓存时直接返回 404，不访问外网', async () => {
    await cache.rememberFaviconMiss('missing.example');

    const res = await request(app).get('/api/public/favicon').query({ url: 'missing.example' });

    expect(res.status).toBe(404);
    expect(res.body.detail).toContain('暂时没有找到网站图标');
  });
});
