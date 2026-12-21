import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'instant-pass-123';
let app: Express;
let dataDir: string;
let adminId = '';
let selfConversationId = '';
let agent: ReturnType<typeof request.agent>;
let libraryService: (typeof import('../src/modules/library/service.js'))['libraryService'];
let blobPath: (typeof import('../src/modules/library/service.js'))['blobPath'];
let quickHashBuffer: (typeof import('../src/modules/library/hash.js'))['quickHashBuffer'];
let fullHashBuffer: (typeof import('../src/modules/library/hash.js'))['fullHashBuffer'];
let blockChallengeHash: (typeof import('../src/modules/library/hash.js'))['blockChallengeHash'];

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9Z8WQAAAAASUVORK5CYII=',
  'base64',
);

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-instant-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const library = await import('../src/modules/library/service.js');
  libraryService = library.libraryService;
  blobPath = library.blobPath;
  const hash = await import('../src/modules/library/hash.js');
  quickHashBuffer = hash.quickHashBuffer;
  fullHashBuffer = hash.fullHashBuffer;
  blockChallengeHash = hash.blockChallengeHash;

  agent = request.agent(app);
  const login = await agent
    .post('/api/auth/login')
    .send({ username: 'admin', password: PASSWORD })
    .expect(200);
  adminId = login.body.user.id;
  const conversations = await agent.get('/api/chat/conversations').expect(200);
  selfConversationId = (
    conversations.body.items as Array<{ id: string; self: boolean }>
  ).find((item) => item.self)!.id;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

/** 种一个 blob，完成探测/挑战，再请求秒传到指定目标 */
async function instant(buffer: Buffer, mime: string, purpose: string, meta: unknown) {
  const stored = await libraryService.storeBuffer(buffer, mime);
  const quickHash = await quickHashBuffer(buffer);
  const fullHash = await fullHashBuffer(buffer);

  const probe = await agent
    .post('/api/library/probe')
    .send({ size: buffer.length, quickHash })
    .expect(200);
  expect(probe.body.match).toBe(true);
  const challenge = probe.body.challenge as {
    id: string;
    nonce: string;
    blockSize: number;
    indices: number[];
  };

  const responses: Array<{ index: number; hash: string }> = [];
  for (const index of challenge.indices) {
    responses.push({
      index,
      hash: await blockChallengeHash(
        blobPath(stored.hash),
        index,
        challenge.blockSize,
        challenge.nonce,
      ),
    });
  }

  const verify = await agent
    .post('/api/library/challenge/verify')
    .send({ challengeId: challenge.id, responses })
    .expect(200);
  expect(verify.body.passed).toBe(true);

  const result = await agent.post('/api/library/instant-upload').send({
    challengeId: challenge.id,
    fullHash,
    purpose,
    meta,
  });

  return { stored, challenge, fullHash, result };
}

describe('文件库秒传', () => {
  it('文件管理器：库里命中后直接复制文件', async () => {
    const { result } = await instant(Buffer.from('instant file payload'), 'text/plain', 'file', {
      path: '/',
      name: 'instant-file.txt',
      conflict: 'rename',
    });

    expect(result.status).toBe(200);
    expect(result.body.matched).toBe(true);
    expect(result.body.result.name).toBe('instant-file.txt');
    expect(result.body.result.size).toBe(Buffer.byteLength('instant file payload'));

    const listing = await agent.get('/api/files/list').query({ path: '/' }).expect(200);
    expect(
      listing.body.entries.some((entry: { name: string }) => entry.name === 'instant-file.txt'),
    ).toBe(true);
  });

  it('文件管理器：同名冲突按 rename 生成副本', async () => {
    const buffer = Buffer.from('conflict payload');
    const first = await instant(buffer, 'text/plain', 'file', {
      path: '/',
      name: 'conflict.txt',
      conflict: 'rename',
    });
    expect(first.result.body.result.name).toBe('conflict.txt');

    const second = await instant(buffer, 'text/plain', 'file', {
      path: '/',
      name: 'conflict.txt',
      conflict: 'rename',
    });
    expect(second.result.body.matched).toBe(true);
    expect(second.result.body.result.name).not.toBe('conflict.txt');
  });

  it('文件管理器：大文件秒传先返回 pending，后台复制完成后出现在目录里', async () => {
    const filesModule = await import('../src/modules/files/service.js');
    const big = Buffer.alloc(filesModule.COPY_ASYNC_BYTES + 4096, 7);

    const { result } = await instant(big, 'application/octet-stream', 'file', {
      path: '/',
      name: 'big-instant.bin',
      conflict: 'rename',
    });

    expect(result.status).toBe(200);
    expect(result.body.matched).toBe(true);
    expect(result.body.result.pending).toBe(true);
    expect(result.body.result.name).toBe('big-instant.bin');
    expect(result.body.result.size).toBe(big.length);
    expect(result.body.result.job).toBeUndefined();

    let entry: { name: string; size: number } | undefined;
    for (let i = 0; i < 300; i += 1) {
      const listing = await agent.get('/api/files/list').query({ path: '/' }).expect(200);
      entry = listing.body.entries.find(
        (item: { name: string }) => item.name === 'big-instant.bin',
      );
      if (entry) break;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }

    expect(entry?.size).toBe(big.length);
  });

  it('聊天附件：命中后只建立引用，不再上传内容', async () => {
    const { stored, result } = await instant(
      Buffer.from('chat instant payload'),
      'text/plain',
      'chat',
      { kind: 'file', name: 'chat-instant.txt', mime: 'text/plain' },
    );

    expect(result.status).toBe(200);
    expect(result.body.matched).toBe(true);
    expect(result.body.result.key).toBe(stored.hash);
    expect(result.body.result.name).toBe('chat-instant.txt');
    expect(result.body.result.type).toBe('file');
  });

  it('聊天秒传带 conversationId 时由服务端直接建消息，且只建一条', async () => {
    const { stored, result } = await instant(
      Buffer.from('chat instant message payload'),
      'text/plain',
      'chat',
      {
        kind: 'file',
        name: 'chat-msg.txt',
        mime: 'text/plain',
        conversationId: selfConversationId,
      },
    );

    expect(result.body.result.message).toBeTruthy();
    expect(result.body.result.message.type).toBe('file');
    expect(result.body.result.message.mine).toBe(true);

    const list = await agent
      .get(`/api/chat/conversations/${selfConversationId}/messages`)
      .query({ limit: 50 })
      .expect(200);
    const matches = (list.body.items as Array<{ name: string; fileUrl: string }>).filter(
      (item) => item.name === 'chat-msg.txt',
    );
    expect(matches.length).toBe(1);
    expect(matches[0]?.fileUrl).toContain(stored.hash);
  });

  it('图床、壁纸、头像、书签图标都能从同一个 blob 秒传', async () => {
    const image = await instant(PNG, 'image/png', 'image', { title: 'tiny' });
    expect(image.result.body.matched).toBe(true);
    expect(image.result.body.result.title).toBe('tiny');
    expect(image.result.body.result.width).toBe(1);

    const wallpaper = await instant(PNG, 'image/png', 'wallpaper', {
      type: 'desktop',
      title: 'tiny-wallpaper',
      visibility: 'private',
    });
    expect(wallpaper.result.body.matched).toBe(true);
    expect(wallpaper.result.body.result.title).toBe('tiny-wallpaper');

    const avatar = await instant(PNG, 'image/png', 'avatar', {});
    expect(avatar.result.body.matched).toBe(true);
    expect(avatar.result.body.result.avatar).toBeTruthy();

    const icon = await instant(PNG, 'image/png', 'bookmark-icon', {});
    expect(icon.result.body.matched).toBe(true);
    expect(icon.result.body.result.file).toBe(icon.stored.hash);
  });

  it('音乐：秒传可直接加入指定歌单', async () => {
    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: '秒传目标歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;
    const buffer = Buffer.from('fake audio bytes with playlist');
    const first = await instant(buffer, 'audio/mpeg', 'music', {
      filename: 'instant-playlist.mp3',
      visibility: 'private',
      playlistId,
    });
    expect(first.result.body.matched).toBe(true);
    expect(first.result.body.result.duplicate).toBe(false);

    const detail = await agent.get(`/api/music/playlists/${playlistId}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      first.result.body.result.id,
    ]);
    expect(detail.body.playlist.trackCount).toBe(1);

    // 不存在或不属于当前用户的歌单被拒绝
    const invalid = await instant(Buffer.from('another audio'), 'audio/mpeg', 'music', {
      filename: 'instant-invalid.mp3',
      playlistId: 'missing-playlist',
    });
    expect(invalid.result.status).toBe(404);
  });

  it('音乐：命中后从 blob 创建曲目，第二次返回重复', async () => {
    const buffer = Buffer.from('fake audio bytes');
    const first = await instant(buffer, 'audio/mpeg', 'music', {
      filename: 'instant-song.mp3',
      visibility: 'private',
    });
    expect(first.result.body.matched).toBe(true);
    expect(first.result.body.result.title).toBe('instant-song');
    expect(first.result.body.result.duplicate).toBe(false);

    const second = await instant(buffer, 'audio/mpeg', 'music', {
      filename: 'instant-song.mp3',
      visibility: 'private',
    });
    expect(second.result.body.matched).toBe(true);
    expect(second.result.body.result.duplicate).toBe(true);
  });

  it('完整哈希不匹配时返回 matched=false', async () => {
    const buffer = Buffer.from('hash mismatch payload');
    const stored = await libraryService.storeBuffer(buffer, 'text/plain');
    const quickHash = await quickHashBuffer(buffer);

    const probe = await agent
      .post('/api/library/probe')
      .send({ size: buffer.length, quickHash })
      .expect(200);
    const challenge = probe.body.challenge;

    const responses: Array<{ index: number; hash: string }> = [];
    for (const index of challenge.indices) {
      responses.push({
        index,
        hash: await blockChallengeHash(
          blobPath(stored.hash),
          index,
          challenge.blockSize,
          challenge.nonce,
        ),
      });
    }
    await agent
      .post('/api/library/challenge/verify')
      .send({ challengeId: challenge.id, responses })
      .expect(200);

    const result = await agent.post('/api/library/instant-upload').send({
      challengeId: challenge.id,
      fullHash: 'f'.repeat(64),
      purpose: 'chat',
      meta: { kind: 'file', name: 'x.txt' },
    });
    expect(result.status).toBe(200);
    expect(result.body.matched).toBe(false);
  });
});
