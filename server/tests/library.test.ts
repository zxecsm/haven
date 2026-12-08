import { existsSync, mkdirSync, mkdtempSync, rmSync, utimesSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'library-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-library-'));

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

describe('文件库', () => {
  it('秒传、列表和下载', async () => {
    const content = Buffer.from('haven library content '.repeat(100));
    const source = join(dataDir, 'library-source.bin');
    writeFileSync(source, content);

    const { quickHashFile, fullHashFile, blockChallengeHash } =
      await import('../src/modules/library/hash.js');
    const { libraryService } = await import('../src/modules/library/service.js');
    const quickHash = await quickHashFile(source);
    const fullHash = await fullHashFile(source);
    const stored = await libraryService.storeBuffer(content, 'application/octet-stream');
    expect(stored.hash).toBe(fullHash);
    expect(stored.quickHash).toBe(quickHash);

    // 简单哈希命中 -> 块挑战 -> 完整哈希 -> 秒传
    const probe = await agent.post('/api/library/probe').send({ size: content.length, quickHash });
    expect(probe.body.match).toBe(true);
    const challenge = probe.body.challenge as {
      id: string;
      nonce: string;
      blockSize: number;
      indices: number[];
    };

    const responses = [];
    for (const index of challenge.indices) {
      responses.push({
        index,
        hash: await blockChallengeHash(source, index, challenge.blockSize, challenge.nonce),
      });
    }

    const verified = await agent
      .post('/api/library/challenge/verify')
      .send({ challengeId: challenge.id, responses });
    expect(verified.body.passed).toBe(true);

    const instant = await agent.post('/api/library/instant').send({
      challengeId: challenge.id,
      fullHash,
      name: 'library-copy.bin',
      mime: 'application/octet-stream',
    });
    expect(instant.body.matched).toBe(true);
    expect(instant.body.item.hash).toBe(fullHash);

    const list = await agent.get('/api/library');
    expect(list.body.items).toHaveLength(1);
    expect(list.body.stats.blobs).toBe(1);
    expect(list.body.stats.logicalSize).toBe(content.length);
    expect(list.body.stats.physicalSize).toBe(content.length);

    const download = await agent.get(`/api/library/files/${instant.body.item.id}/download`);
    expect(download.status).toBe(200);
    expect(Buffer.from(download.body).toString()).toBe(content.toString());
  });

  it('挑战失败不会误判为秒传', async () => {
    const base = Buffer.alloc(300_000);
    const different = Buffer.from(base);
    different[100_000] = 1;
    const sourceA = join(dataDir, 'challenge-a.bin');
    const sourceB = join(dataDir, 'challenge-b.bin');
    writeFileSync(sourceA, base);
    writeFileSync(sourceB, different);

    const { quickHashFile, blockChallengeHash } = await import('../src/modules/library/hash.js');
    const { libraryService } = await import('../src/modules/library/service.js');
    const quickA = await quickHashFile(sourceA);
    await libraryService.storeBuffer(base, 'application/octet-stream');

    const probe = await agent
      .post('/api/library/probe')
      .send({ size: different.length, quickHash: quickA });
    expect(probe.body.match).toBe(true);

    const challenge = probe.body.challenge as {
      id: string;
      nonce: string;
      blockSize: number;
      indices: number[];
    };
    const responses = [];
    for (const index of challenge.indices) {
      responses.push({
        index,
        hash: await blockChallengeHash(sourceB, index, challenge.blockSize, challenge.nonce),
      });
    }

    const verified = await agent
      .post('/api/library/challenge/verify')
      .send({ challengeId: challenge.id, responses });
    expect(verified.body.passed).toBe(false);
  });

  it('清理文件库会把无引用文件移入临时目录', async () => {
    const { libraryService, blobPath, sweepLibrary } =
      await import('../src/modules/library/service.js');
    const { db } = await import('../src/db/client.js');

    const stored = await libraryService.storeBuffer(Buffer.from('quarantine-me'), 'text/plain');
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash = ?').run(
      Date.now() - 20 * 60 * 1000,
      stored.hash,
    );

    const result = await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(result.removedBlobs).toBeGreaterThanOrEqual(1);
    expect(result.movedBytes).toBeGreaterThan(0);
    expect(result.trashDir).not.toBe('');

    const relative = join(
      stored.hash.slice(0, 2),
      stored.hash.slice(2, 4),
      stored.hash.slice(4, 6),
      stored.hash,
    );
    expect(existsSync(blobPath(stored.hash))).toBe(false);
    expect(existsSync(join(result.trashDir, relative))).toBe(true);
  });

  it('业务表仍引用但缺少 ref 的文件不会被误删', async () => {
    const { libraryService, blobPath, sweepLibrary } =
      await import('../src/modules/library/service.js');
    const { db } = await import('../src/db/client.js');

    const stored = await libraryService.storeBuffer(Buffer.from('still-in-use'), 'text/plain');
    const old = Date.now() - 20 * 60 * 1000;
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash = ?').run(old, stored.hash);
    // 模拟“业务行还在用，但 ref 丢了”的异常数据
    db.prepare("UPDATE user SET avatar = ? WHERE username = 'admin'").run(stored.hash);

    try {
      await sweepLibrary({
        signal: new AbortController().signal,
        set: () => undefined,
        add: () => undefined,
      } as unknown as Parameters<typeof sweepLibrary>[0]);

      expect(existsSync(blobPath(stored.hash))).toBe(true);
    } finally {
      db.prepare("UPDATE user SET avatar = '' WHERE username = 'admin'").run();
    }
  });

  it('搜索引擎图标的残留引用会被清理', async () => {
    const { libraryService, blobPath, sweepLibrary } =
      await import('../src/modules/library/service.js');
    const { db } = await import('../src/db/client.js');

    const admin = db.prepare("SELECT id FROM user WHERE username = 'admin'").get() as {
      id: string;
    };
    const stored = await libraryService.storeBuffer(Buffer.from('engine-icon'), 'text/plain');
    const old = Date.now() - 20 * 60 * 1000;
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash = ?').run(old, stored.hash);
    db.prepare(
      `INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
       VALUES ('search_engine_icon', 'missing-engine', ?, ?, ?)`,
    ).run(admin.id, stored.hash, old);

    const result = await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(result.removedRefs).toBeGreaterThanOrEqual(1);
    expect(existsSync(blobPath(stored.hash))).toBe(false);
  });

  it('新建引用有 10 分钟宽限，不会被清理', async () => {
    const { libraryService, blobPath, sweepLibrary } =
      await import('../src/modules/library/service.js');
    const { db } = await import('../src/db/client.js');

    const admin = db.prepare("SELECT id FROM user WHERE username = 'admin'").get() as {
      id: string;
    };
    const stored = await libraryService.storeBuffer(Buffer.from('fresh-ref'), 'text/plain');
    const old = Date.now() - 20 * 60 * 1000;
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash = ?').run(old, stored.hash);
    db.prepare(
      `INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
       VALUES ('bookmark_icon', 'missing-bookmark', ?, ?, ?)`,
    ).run(admin.id, stored.hash, Date.now());

    await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(existsSync(blobPath(stored.hash))).toBe(true);

    // 超过宽限期后才会被清理
    db.prepare(
      "UPDATE library_ref SET created_at = ? WHERE owner_type = 'bookmark_icon' AND owner_id = 'missing-bookmark'",
    ).run(old);

    await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(existsSync(blobPath(stored.hash))).toBe(false);
  });

  it('清理时会删除文件库里的空目录', async () => {
    const { sweepLibrary } = await import('../src/modules/library/service.js');

    const emptyDir = join(dataDir, '.h_config', 'library', 'zz', 'zz', 'zz');
    mkdirSync(emptyDir, { recursive: true });
    const oldDate = new Date(Date.now() - 20 * 60 * 1000);
    utimesSync(emptyDir, oldDate, oldDate);

    const result = await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(existsSync(emptyDir)).toBe(false);
    expect(result.removedDirs).toBeGreaterThanOrEqual(1);
  });
});
