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
  it('内容入库、简单哈希探测与块挑战校验', async () => {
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

    // 简单哈希命中 -> 块挑战 -> 完整哈希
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

  it('物理文件缺失时探测不会命中，也不会返回 500', async () => {
    const { libraryService, blobPath } = await import('../src/modules/library/service.js');
    const { rm } = await import('node:fs/promises');
    const { quickHashFile } = await import('../src/modules/library/hash.js');
    const content = Buffer.from('missing-physical-file');
    const source = join(dataDir, 'missing-physical.bin');
    writeFileSync(source, content);
    const stored = await libraryService.storeBuffer(content, 'text/plain');
    const quickHash = await quickHashFile(source);
    await rm(blobPath(stored.hash));

    const probe = await agent
      .post('/api/library/probe')
      .send({ size: content.length, quickHash })
      .expect(200);
    expect(probe.body.match).toBe(false);
  });

  it('释放引用后保留 blob 文件，仍可秒传命中', async () => {
    const { libraryService, blobPath, reclaimableStats } = await import(
      '../src/modules/library/service.js'
    );
    const { libraryBlobRepo } = await import('../src/db/repos/library.repo.js');
    const { db } = await import('../src/db/client.js');
    const admin = db.prepare("SELECT id FROM user WHERE username = 'admin'").get() as {
      id: string;
    };
    const stored = await libraryService.storeBuffer(Buffer.from('keep-for-instant'), 'text/plain');
    await libraryService.setRef('image', 'released-owner', admin.id, stored.hash);
    await libraryService.removeRef('image', 'released-owner');

    const old = Date.now() - 20 * 60 * 1000;
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash = ?').run(old, stored.hash);
    expect(reclaimableStats().blobs).toBeGreaterThanOrEqual(1);

    const probe = await agent
      .post('/api/library/probe')
      .send({ size: stored.size, quickHash: stored.quickHash })
      .expect(200);
    expect(probe.body.match).toBe(true);
    expect(libraryBlobRepo.findByHash(stored.hash)).not.toBeNull();
    expect(existsSync(blobPath(stored.hash))).toBe(true);

    // 只有超管手动清理才会把无引用文件移入临时目录
    const { sweepLibrary } = await import('../src/modules/library/service.js');
    await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);
    expect(existsSync(blobPath(stored.hash))).toBe(false);
    expect(libraryBlobRepo.findByHash(stored.hash)).toBeNull();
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

  it('清理文件库会回收孤立会话里无法访问的聊天附件和群头像', async () => {
    const { libraryService, blobPath, sweepLibrary } =
      await import('../src/modules/library/service.js');
    const { db } = await import('../src/db/client.js');
    const { ulid } = await import('../src/utils/id.js');

    const admin = db.prepare("SELECT id FROM user WHERE username = 'admin'").get() as {
      id: string;
    };
    const old = Date.now() - 20 * 60 * 1000;
    const attachment = await libraryService.storeBuffer(
      Buffer.from('ghost-chat-attachment'),
      'application/octet-stream',
    );
    const avatar = await libraryService.storeBuffer(Buffer.from('ghost-group-avatar'), 'image/png');
    db.prepare('UPDATE library_blob SET created_at = ? WHERE hash IN (?, ?)').run(
      old,
      attachment.hash,
      avatar.hash,
    );

    // 没有任何活跃成员的会话（例如账号被删除后遗留的数据）
    const conversationId = ulid();
    db.prepare(
      `INSERT INTO chat_conversation
         (id, type, name, avatar, announcement, owner_id, direct_key, member_count, created_at, updated_at)
       VALUES (?, 'group', '幽灵群', ?, '', NULL, '', 0, ?, ?)`,
    ).run(conversationId, avatar.hash, old, old);
    db.prepare(
      `INSERT INTO chat_message
         (id, conversation_id, from_id, type, content, meta, duration, created_at)
       VALUES (?, ?, NULL, 'file', ?, 'ghost.txt', 0, ?)`,
    ).run(ulid(), conversationId, attachment.hash, old);
    db.prepare(
      `INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
       VALUES ('chat', ?, ?, ?, ?)`,
    ).run(attachment.hash, admin.id, attachment.hash, old);
    db.prepare(
      `INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
       VALUES ('chat', ?, ?, ?, ?)`,
    ).run(avatar.hash, admin.id, avatar.hash, old);

    const result = await sweepLibrary({
      signal: new AbortController().signal,
      set: () => undefined,
      add: () => undefined,
    } as unknown as Parameters<typeof sweepLibrary>[0]);

    expect(result.removedChatRefs).toBeGreaterThanOrEqual(2);
    expect(result.removedBlobs).toBeGreaterThanOrEqual(2);
    expect(existsSync(blobPath(attachment.hash))).toBe(false);
    expect(existsSync(blobPath(avatar.hash))).toBe(false);
    expect(
      db
        .prepare('SELECT 1 FROM library_blob WHERE hash IN (?, ?)')
        .get(attachment.hash, avatar.hash),
    ).toBeUndefined();
  });
});
