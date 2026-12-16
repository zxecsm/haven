import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'upload-large-pass-123';
const GB = 1024 * 1024 * 1024;
let app: Express;
let dataDir: string;
let adminId = '';
let selfConversationId = '';
let agent: ReturnType<typeof request.agent>;
let clearUploadHashCache: (typeof import('../src/modules/uploads/service.js'))['clearUploadHashCache'];
let fullHashBuffer: (typeof import('../src/modules/library/hash.js'))['fullHashBuffer'];
let appPath: (typeof import('../src/config/paths.js'))['appPath'];

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-upload-large-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  const uploads = await import('../src/modules/uploads/service.js');
  clearUploadHashCache = uploads.clearUploadHashCache;
  const hash = await import('../src/modules/library/hash.js');
  fullHashBuffer = hash.fullHashBuffer;
  const paths = await import('../src/config/paths.js');
  appPath = paths.appPath;

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD }).expect(200);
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

async function initSession(input: Record<string, unknown>) {
  const response = await agent.post('/api/uploads').send(input);
  return response;
}

describe('大文件上传', () => {
  it('按文件大小动态选择分片，10GB 为 50MB', async () => {
    const big = await initSession({
      purpose: 'chat',
      kind: 'file',
      name: 'big.bin',
      size: 10 * GB,
      mime: 'application/octet-stream',
      conversationId: selfConversationId,
    });
    expect(big.status).toBe(201);
    expect(big.body.chunkSize).toBe(50 * 1024 * 1024);
    expect(big.body.minChunkSize).toBe(4 * 1024 * 1024);
    expect(big.body.maxChunkSize).toBe(50 * 1024 * 1024);
    await agent.delete(`/api/uploads/${big.body.id}`).expect(204);

    const oneG = await initSession({
      purpose: 'chat',
      kind: 'file',
      name: 'one-g.bin',
      size: 1 * GB,
      mime: 'application/octet-stream',
    });
    expect(oneG.status).toBe(201);
    expect(oneG.body.chunkSize).toBe(Math.ceil(GB / 200));
    await agent.delete(`/api/uploads/${oneG.body.id}`).expect(204);

    const file = await initSession({
      purpose: 'file',
      name: 'big-file.bin',
      size: 10 * GB,
      mime: 'application/octet-stream',
    });
    expect(file.status).toBe(201);
    expect(file.body.chunkSize).toBe(50 * 1024 * 1024);
    await agent.delete(`/api/uploads/${file.body.id}`).expect(204);
  });

  it('聊天文件和文件管理器上限都是 10GB，超过拒绝', async () => {
    const chatTooBig = await initSession({
      purpose: 'chat',
      kind: 'file',
      name: 'too-big.bin',
      size: 10 * GB + 1,
      mime: 'application/octet-stream',
    });
    expect(chatTooBig.status).toBe(400);

    const fileTooBig = await initSession({
      purpose: 'file',
      name: 'too-big.bin',
      size: 10 * GB + 1,
      mime: 'application/octet-stream',
    });
    expect(fileTooBig.status).toBe(400);
  });

  it('边收边算哈希，模拟重启后继续上传仍能得到正确哈希并直接建消息', async () => {
    const data = Buffer.alloc(300_000);
    for (let i = 0; i < data.length; i += 1) data[i] = i % 251;

    const init = await initSession({
      purpose: 'chat',
      kind: 'file',
      name: 'resume.txt',
      size: data.length,
      mime: 'text/plain',
      conversationId: selfConversationId,
    });
    expect(init.status).toBe(201);
    const id = init.body.id as string;
    expect(init.body.chunkSize).toBe(4 * 1024 * 1024);

    const first = data.subarray(0, 100_000);
    const second = data.subarray(100_000, 200_000);
    const third = data.subarray(200_000);

    const append = (offset: number, chunk: Buffer) =>
      agent
        .patch(`/api/uploads/${id}?offset=${offset}`)
        .set('content-type', 'application/octet-stream')
        .send(chunk)
        .expect(200);

    await append(0, first);
    const hashFile = join(appPath('uploads', adminId), `${id}.hash`);
    const stateAfterFirst = readFileSync(hashFile, 'utf8');

    await append(first.length, second);

    // 模拟 append 成功但状态没来得及落盘：把 .hash 退回上一段，并清空内存 hasher
    writeFileSync(hashFile, stateAfterFirst);
    clearUploadHashCache();

    await append(first.length + second.length, third);

    const completed = await agent.post(`/api/uploads/${id}/complete`).expect(200);
    const expectedHash = await fullHashBuffer(data);

    expect(completed.body.key).toBe(expectedHash);
    expect(completed.body.message).toBeTruthy();
    expect(completed.body.message.id).toBe(id);
    expect(completed.body.message.type).toBe('file');
    expect(completed.body.message.fileUrl).toContain(expectedHash);
    expect(completed.body.message.mine).toBe(true);

    // complete 重试：同一个 upload id 不会再建一条消息
    const retried = await agent.post(`/api/uploads/${id}/complete`).expect(200);
    expect(retried.body.message.id).toBe(id);
    expect(retried.body.key).toBe(expectedHash);

    const list = await agent
      .get(`/api/chat/conversations/${selfConversationId}/messages`)
      .query({ limit: 50 })
      .expect(200);
    const matches = (list.body.items as Array<{ id: string }>).filter((item) => item.id === id);
    expect(matches.length).toBe(1);
  });
});
