import { once } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import WebSocket from 'ws';

const PASSWORD = 'search-sync-pass-123';

let app: Express;
let server: Server;
let dataDir: string;
let cookie = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-search-sync-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { attachRealtime } = await import('../src/realtime/hub.js');
  server = createServer(app);
  attachRealtime(server);
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()));

  const res = await request(app).post('/api/auth/login').send({
    username: 'admin',
    password: PASSWORD,
  });
  const setCookie = res.headers['set-cookie'] as unknown as string[] | undefined;
  cookie = setCookie?.[0]?.split(';')[0] ?? '';
  if (!cookie) throw new Error('登录没有返回 Cookie');
});

afterAll(async () => {
  const { closeRealtime } = await import('../src/realtime/hub.js');
  await closeRealtime('test');
  await new Promise<void>((resolve) => server.close(() => resolve()));
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

interface SearchEvent {
  kind: string;
  items?: Array<{ id: string; name: string }>;
  currentEngineId?: string | null;
  engineId?: string;
  item?: Record<string, unknown>;
}

/** 订阅 search 主题，并支持按 kind 等待事件（先到的会缓存） */
async function connectSearchClient(): Promise<{
  ws: WebSocket;
  next: (kind: string) => Promise<SearchEvent>;
}> {
  const port = (server.address() as AddressInfo).port;
  const ws = new WebSocket(`ws://127.0.0.1:${port}/ws`, { headers: { cookie } });
  const queue: SearchEvent[] = [];
  const waiters: Array<{ kind: string; resolve: (event: SearchEvent) => void }> = [];

  ws.on('message', (raw) => {
    const message = JSON.parse(raw.toString()) as {
      t: string;
      topic?: string;
      data?: SearchEvent;
    };
    if (message.t !== 'event' || message.topic !== 'search' || !message.data) return;
    const index = waiters.findIndex((waiter) => waiter.kind === message.data!.kind);
    if (index >= 0) {
      const [waiter] = waiters.splice(index, 1);
      waiter!.resolve(message.data);
      return;
    }
    queue.push(message.data);
  });

  await once(ws, 'open');
  ws.send(JSON.stringify({ t: 'sub', topics: ['search'] }));

  async function next(kind: string): Promise<SearchEvent> {
    const index = queue.findIndex((event) => event.kind === kind);
    if (index >= 0) {
      const [event] = queue.splice(index, 1);
      return event!;
    }

    return new Promise<SearchEvent>((resolve, reject) => {
      const waiter = { kind, resolve };
      waiters.push(waiter);
      setTimeout(() => {
        const at = waiters.indexOf(waiter);
        if (at < 0) return;
        waiters.splice(at, 1);
        reject(new Error(`等待 ${kind} 事件超时`));
      }, 3000);
    });
  }

  return { ws, next };
}

describe('搜索窗口多端同步', () => {
  it('切换引擎、搜索历史、最近书签变更都会推送到其它端', async () => {
    const { ws, next } = await connectSearchClient();

    const initial = await request(app).get('/api/search/engines').set('Cookie', cookie);
    expect(initial.status).toBe(200);
    const firstEngineId = String(initial.body.items[0].id);

    // 新增引擎：推送完整引擎列表 + 当前引擎
    const createdEngineEvent = next('engines');
    const created = await request(app).post('/api/search/engines').set('Cookie', cookie).send({
      name: '同步引擎',
      letter: 'S',
      color: '#123456',
      url: 'https://sync.example/search?q={query}',
    });
    expect(created.status).toBe(201);
    const enginesPayload = await createdEngineEvent;
    expect(enginesPayload.items?.map((item) => item.id)).toContain(String(created.body.id));

    // 切换当前引擎
    const currentEvent = next('current-engine');
    await request(app)
      .put('/api/search/current-engine')
      .set('Cookie', cookie)
      .send({ engineId: created.body.id })
      .expect(200);
    expect((await currentEvent).engineId).toBe(created.body.id);

    // 记录搜索历史
    const historyEvent = next('history');
    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: '多端同步' })
      .expect(204);
    const historyPayload = await historyEvent;
    expect(historyPayload.item?.query).toBe('多端同步');
    expect(historyPayload.item?.engineId).toBe(created.body.id);
    expect(historyPayload.item?.kind).toBe('search');

    // 直接打开网址：历史记录标记为 url，不关联搜索引擎，同时归一化 http(s) 地址
    const urlHistoryEvent = next('history');
    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: 'https://example.com', kind: 'url' })
      .expect(204);
    const urlHistoryPayload = await urlHistoryEvent;
    expect(urlHistoryPayload.item?.query).toBe('https://example.com/');
    expect(urlHistoryPayload.item?.kind).toBe('url');
    expect(urlHistoryPayload.item?.engineId).toBeNull();
    expect(urlHistoryPayload.item?.engineName).toBe('');

    // 清空搜索历史
    const historyCleared = next('history-cleared');
    await request(app).delete('/api/search/history').set('Cookie', cookie).expect(204);
    await historyCleared;

    // 打开书签 → 最近书签
    const bookmark = await request(app)
      .post('/api/bookmarks')
      .set('Cookie', cookie)
      .send({ url: 'https://sync.example/bookmark', title: '同步书签' });
    expect(bookmark.status).toBe(201);

    const bookmarkEvent = next('bookmark-history');
    await request(app)
      .post('/api/search/bookmark-history')
      .set('Cookie', cookie)
      .send({ bookmarkId: bookmark.body.id })
      .expect(204);
    const bookmarkPayload = await bookmarkEvent;
    expect(bookmarkPayload.item?.bookmarkId).toBe(bookmark.body.id);
    expect(bookmarkPayload.item?.title).toBe('同步书签');

    // 清空最近书签
    const bookmarkCleared = next('bookmark-history-cleared');
    await request(app).delete('/api/search/bookmark-history').set('Cookie', cookie).expect(204);
    await bookmarkCleared;

    // 删除引擎后当前引擎回落到剩下的那个
    const removedEngineEvent = next('engines');
    await request(app)
      .delete(`/api/search/engines/${created.body.id}`)
      .set('Cookie', cookie)
      .expect(204);
    const removedPayload = await removedEngineEvent;
    expect(removedPayload.items).toHaveLength(1);
    expect(removedPayload.currentEngineId).toBe(firstEngineId);

    ws.close();
    await once(ws, 'close');
  });
});
