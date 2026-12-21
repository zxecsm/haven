import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'bmk-pass-123';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;
let memberAgent: ReturnType<typeof request.agent>;

interface ListedBookmark {
  id: string;
  title: string;
  url: string;
  icon: string;
  description: string;
  tags: string[];
  groupId: string | null;
  updatedAt: number;
}

async function listBookmarks(
  query: Record<string, string | number | boolean> = {},
): Promise<ListedBookmark[]> {
  const res = await agent
    .get('/api/bookmarks/list')
    .query({ pageSize: 200, ...query })
    .expect(200);
  return res.body.items as ListedBookmark[];
}

async function purgeBookmark(id: string): Promise<void> {
  await agent.post('/api/bookmarks/trash').send({ ids: [id] });
  await agent.post('/api/bookmarks/trash/purge').send({ ids: [id] });
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-bmk-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  const { hashPassword } = await import('../src/auth/password.js');
  const { ulid } = await import('../src/utils/id.js');

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });

  userRepo.create({
    id: ulid(),
    username: 'bmk_member',
    displayName: '书签成员',
    passwordHash: await hashPassword(PASSWORD),
    role: 'member',
  });
  memberAgent = request.agent(app);
  await memberAgent.post('/api/auth/login').send({ username: 'bmk_member', password: PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('SSRF 防护', () => {
  it('普通成员抓取时拦截内网、回环、元数据地址和非法协议', async () => {
    const urls = [
      'http://127.0.0.1/',
      'http://localhost:5555/',
      'http://10.0.0.1/',
      'http://172.16.0.1/',
      'http://192.168.1.1/',
      'http://169.254.169.254/latest/meta-data',
      'http://[::1]/',
      'http://2130706433/',
      'http://0x7f000001/',
      'file:///etc/passwd',
      'ftp://example.com/',
    ];

    for (const url of urls) {
      const res = await memberAgent.post('/api/bookmarks/fetch').send({ url });
      expect(res.status, url).toBe(400);
    }
  });

  it('超级管理员的抓取豁免只放开内网，协议和账号校验不变', async () => {
    const { parseSafeUrl, parseHttpUrl } = await import('../src/utils/net/ssrf.js');

    expect(() => parseSafeUrl('http://10.0.0.1/')).toThrow('目标地址不允许访问');
    expect(parseSafeUrl('http://10.0.0.1/', true).hostname).toBe('10.0.0.1');
    expect(parseSafeUrl('http://169.254.169.254/latest/meta-data', true).hostname).toBe(
      '169.254.169.254',
    );
    expect(() => parseHttpUrl('file:///etc/passwd', true, true)).toThrow('只支持 http/https');
    expect(() => parseHttpUrl('http://user:pass@192.168.1.1/', true, true)).toThrow(
      'URL 不能包含账号密码',
    );
  });

  it('地址分类正确', async () => {
    const { isBlockedIp } = await import('../src/utils/net/ssrf.js');

    for (const ip of [
      '127.0.0.1',
      '10.1.2.3',
      '172.20.0.1',
      '192.168.1.1',
      '169.254.169.254',
      '::1',
      'fc00::1',
      '2001:db8::1',
      '::ffff:127.0.0.1',
    ]) {
      expect(isBlockedIp(ip), ip).toBe(true);
    }

    for (const ip of ['8.8.8.8', '1.1.1.1', '2606:4700:4700::1111']) {
      expect(isBlockedIp(ip), ip).toBe(false);
    }
  });

  it('解析页面标题、描述和图标候选', async () => {
    const { parsePageMetadata } = await import('../src/modules/bookmarks/metadata.js');

    const meta = parsePageMetadata(
      `<html><head>
        <title> Example Site </title>
        <meta name="description" content="A demo description">
        <link rel="icon" href="/small.png" sizes="32x32">
        <link rel="apple-touch-icon" href="/apple.png" sizes="180x180">
      </head></html>`,
      new URL('https://example.com/page'),
    );

    expect(meta.title).toBe('Example Site');
    expect(meta.description).toBe('A demo description');
    expect(meta.iconCandidates[0]).toBe('https://example.com/apple.png');
    expect(meta.iconCandidates).toContain('https://example.com/favicon.ico');
  });
});

describe('图标与页面校验', () => {
  it('按文件头识别图片格式，HTML / JSON 一律不算图片', async () => {
    const { sniffImageType } = await import('../src/utils/imageSniff.js');

    expect(sniffImageType(PNG)?.mime).toBe('image/png');
    expect(sniffImageType(Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46]))?.ext).toBe(
      'jpg',
    );
    expect(sniffImageType(Buffer.from('GIF89a....', 'latin1'))?.ext).toBe('gif');
    expect(sniffImageType(Buffer.from('RIFF1234WEBP', 'latin1'))?.ext).toBe('webp');
    expect(sniffImageType(Buffer.from([0x00, 0x00, 0x01, 0x00, 0x01, 0x00]))?.ext).toBe('ico');
    expect(
      sniffImageType(Buffer.from('<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>'))
        ?.ext,
    ).toBe('svg');

    expect(sniffImageType(Buffer.from('<!doctype html><html><body>404</body></html>'))).toBeNull();
    expect(sniffImageType(Buffer.from('{"error":"not found"}'))).toBeNull();
    expect(sniffImageType(Buffer.alloc(0))).toBeNull();
  });

  it('图标入库前拒绝伪装成图片的 HTML', async () => {
    const { saveIconBuffer } = await import('../src/modules/bookmarks/metadata.js');
    const { libraryService } = await import('../src/modules/library/service.js');

    // 站点把 404 页面当 favicon.ico 返回，还带着 image/x-icon
    await expect(
      saveIconBuffer(Buffer.from('<html><body>not found</body></html>'), 'image/x-icon'),
    ).rejects.toThrow('图标内容不是图片');

    const hash = await saveIconBuffer(PNG, 'image/png');
    expect(libraryService.isBlobHash(hash)).toBe(true);
    expect(libraryService.blobMime(hash)).toContain('image/');
  });

  it('只解析 HTML：JSON 接口和错误页不会被当成网页', async () => {
    const { createServer } = await import('node:http');
    const { fetchSiteMetadata } = await import('../src/modules/bookmarks/metadata.js');

    const server = createServer((req, res) => {
      if (req.url === '/api.json') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end('{"error":"not found"}');
        return;
      }
      // 包括 /favicon.ico 在内都返回 HTML，图标应当被拒绝但页面本身可以解析
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end('<html><head><title>本地页面</title></head><body>hi</body></html>');
    });
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
    const port = (server.address() as { port: number }).port;

    try {
      const page = await fetchSiteMetadata(`http://127.0.0.1:${port}/`);
      expect(page.title).toBe('本地页面');
      expect(page.icon).toBe('');

      await expect(fetchSiteMetadata(`http://127.0.0.1:${port}/api.json`)).rejects.toThrow(
        '目标不是网页',
      );
    } finally {
      server.close();
    }
  });
});

describe('书签与分组', () => {
  it('创建嵌套分组和书签，树接口返回', async () => {
    const rootGroup = await agent.post('/api/bookmark-groups').send({ name: '开发' });
    expect(rootGroup.status).toBe(201);

    const childGroup = await agent
      .post('/api/bookmark-groups')
      .send({ name: '前端', parentId: rootGroup.body.id });
    expect(childGroup.status).toBe(201);

    const bookmark = await agent.post('/api/bookmarks').send({
      url: 'https://vuejs.org/guide/',
      title: 'Vue 文档',
      groupId: childGroup.body.id,
      description: '渐进式框架',
      tags: ['vue', '前端'],
    });

    expect(bookmark.status).toBe(201);
    expect(bookmark.body.tags).toEqual(['vue', '前端']);

    const tree = await agent.get('/api/bookmarks/tree');
    expect(tree.body.groups.map((item: { name: string }) => item.name)).toEqual(['开发', '前端']);
    expect(tree.body.counts.all).toBe(1);
    expect(tree.body.counts.byGroup[childGroup.body.id]).toBe(1);

    const list = await listBookmarks({ scope: 'group', groupId: childGroup.body.id });
    expect(list[0]?.groupId).toBe(childGroup.body.id);
  });

  it('允许保存内网书签，普通成员抓取仍然被拦截', async () => {
    const res = await memberAgent
      .post('/api/bookmarks')
      .send({ url: 'http://192.168.1.1/admin', title: '路由器' });
    expect(res.status).toBe(201);

    const fetchRes = await memberAgent
      .post('/api/bookmarks/fetch')
      .send({ url: 'http://192.168.1.1/admin' });
    expect(fetchRes.status).toBe(400);
    expect(fetchRes.body.detail).toBe('目标地址不允许访问');
  });

  it('搜索标题、网址和标签', async () => {
    const byTitle = await agent.get('/api/bookmarks/search').query({ q: 'Vue' });
    expect(byTitle.body).toHaveLength(1);

    const byTag = await agent.get('/api/bookmarks/search').query({ q: '前端' });
    expect(byTag.body).toHaveLength(1);

    const byHost = await agent.get('/api/bookmarks/search').query({ q: 'vuejs.org' });
    expect(byHost.body).toHaveLength(1);
  });

  it('更新书签、移动分组', async () => {
    const tree = await agent.get('/api/bookmarks/tree');
    const bookmarks = await listBookmarks();
    const bookmark = bookmarks.find((item) => item.title === 'Vue 文档');
    const rootGroup = tree.body.groups.find((item: { name: string }) => item.name === '开发');
    expect(bookmark).toBeTruthy();

    const updated = await agent
      .patch(`/api/bookmarks/${bookmark!.id}`)
      .send({ title: 'Vue 3 文档', groupId: rootGroup.id });
    expect(updated.status).toBe(200);
    expect(updated.body.title).toBe('Vue 3 文档');
    expect(updated.body.groupId).toBe(rootGroup.id);
  });

  it('拒绝非法 URL', async () => {
    for (const url of ['javascript:alert(1)', 'ftp://example.com', 'not-a-url']) {
      const res = await agent.post('/api/bookmarks').send({ url });
      expect(res.status).toBe(400);
    }
  });

  it('删除分组后书签进入未分类', async () => {
    const tree = await agent.get('/api/bookmarks/tree');
    const rootGroup = tree.body.groups.find((item: { name: string }) => item.name === '开发');
    const bookmark = (await listBookmarks()).find((item) => item.title === 'Vue 3 文档');
    expect(bookmark).toBeTruthy();

    await agent.delete(`/api/bookmark-groups/${rootGroup.id}`).expect(204);

    const after = await listBookmarks({ scope: 'ungrouped' });
    const moved = after.find((item) => item.id === bookmark!.id);
    expect(moved?.groupId).toBeNull();
  });

  it('批量删除分组并级联子分组', async () => {
    const parent = await agent.post('/api/bookmark-groups').send({ name: '批量父' });
    const child = await agent
      .post('/api/bookmark-groups')
      .send({ name: '批量子', parentId: parent.body.id });
    const sibling = await agent.post('/api/bookmark-groups').send({ name: '批量兄弟' });

    const bookmark = await agent.post('/api/bookmarks').send({
      url: 'https://batch.example/',
      title: '批量子书签',
      groupId: child.body.id,
    });
    expect(bookmark.status).toBe(201);

    // 父和子同时选中时只删父级一次，子级由级联处理
    const res = await agent
      .post('/api/bookmark-groups/batch/delete')
      .send({ ids: [parent.body.id, child.body.id, sibling.body.id] });
    expect(res.status).toBe(200);
    expect(res.body.removed).toBe(3);

    const tree = await agent.get('/api/bookmarks/tree');
    expect(
      tree.body.groups.some((item: { name: string }) =>
        ['批量父', '批量子', '批量兄弟'].includes(item.name),
      ),
    ).toBe(false);

    const ungrouped = await listBookmarks({ scope: 'ungrouped' });
    expect(ungrouped.some((item) => item.id === bookmark.body.id)).toBe(true);
  });

  it('拒绝把分组移到自己下面', async () => {
    const parent = await agent.post('/api/bookmark-groups').send({ name: 'A' });
    const child = await agent
      .post('/api/bookmark-groups')
      .send({ name: 'B', parentId: parent.body.id });

    const res = await agent
      .patch(`/api/bookmark-groups/${parent.body.id}`)
      .send({ parentId: child.body.id });

    expect(res.status).toBe(400);
  });

  it('删除书签', async () => {
    const bookmark = (await listBookmarks())[0];
    expect(bookmark).toBeTruthy();

    await agent.delete(`/api/bookmarks/${bookmark!.id}`).expect(204);
    const after = await listBookmarks();
    expect(after.find((item) => item.id === bookmark!.id)).toBeUndefined();
  });

  it('导入浏览器书签、回收站与批量恢复', async () => {
    const html = `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<DL><p>
<DT><H3>导入测试</H3>
<DL><p>
<DT><A HREF="https://import.example/one">导入书签</A>
<DD>导入描述
</DL><p>
</DL><p>`;

    const imported = await agent
      .post('/api/bookmarks/import')
      .set('Content-Type', 'text/html')
      .send(html);
    expect(imported.status).toBe(200);
    expect(imported.body).toEqual({ groups: 1, bookmarks: 1, skipped: 0 });

    const tree = await agent.get('/api/bookmarks/tree');
    const group = tree.body.groups.find((item: { name: string }) => item.name === '导入测试');
    const bookmark = (await listBookmarks()).find((item) => item.title === '导入书签');
    expect(bookmark?.groupId).toBe(group.id);
    expect(bookmark?.description).toBe('导入描述');

    // 重复导入同一份文件不会再加一份
    const again = await agent
      .post('/api/bookmarks/import')
      .set('Content-Type', 'text/html')
      .send(html);
    expect(again.status).toBe(200);
    expect(again.body.bookmarks).toBe(0);
    expect(again.body.skipped).toBe(1);

    await agent
      .post('/api/bookmarks/trash')
      .send({ ids: [bookmark!.id] })
      .expect(200);
    expect((await listBookmarks()).find((item) => item.id === bookmark!.id)).toBeUndefined();

    const trash = await agent.get('/api/bookmarks/trash');
    expect(trash.body.items.some((item: { id: string }) => item.id === bookmark!.id)).toBe(true);

    await agent
      .post('/api/bookmarks/trash/restore')
      .send({ ids: [bookmark!.id] })
      .expect(200);
    expect((await listBookmarks()).some((item) => item.id === bookmark!.id)).toBe(true);

    await agent.post('/api/bookmarks/trash').send({ ids: [bookmark!.id] });
    await agent
      .post('/api/bookmarks/trash/purge')
      .send({ ids: [bookmark!.id] })
      .expect(200);
    await agent.delete(`/api/bookmark-groups/${group.id}`).expect(204);
  });

  it('服务端分页、排序和搜索', async () => {
    const group = await agent.post('/api/bookmark-groups').send({ name: '分页测试' });
    for (let index = 0; index < 65; index += 1) {
      await agent.post('/api/bookmarks').send({
        url: `https://paging.example/${index}`,
        title: `Paging ${String(index).padStart(2, '0')}`,
        groupId: group.body.id,
      });
    }

    const first = await agent.get('/api/bookmarks/list').query({
      scope: 'group',
      groupId: group.body.id,
      page: 1,
      pageSize: 60,
    });
    expect(first.body.total).toBe(65);
    expect(first.body.items).toHaveLength(60);
    expect(first.body.items[0].title).toBe('Paging 00');
    expect(first.body.items[59].title).toBe('Paging 59');

    const second = await agent.get('/api/bookmarks/list').query({
      scope: 'group',
      groupId: group.body.id,
      page: 2,
      pageSize: 60,
    });
    expect(second.body.total).toBe(65);
    expect(second.body.items).toHaveLength(5);
    expect(second.body.items[0].title).toBe('Paging 60');

    const cursorFirst = await agent.get('/api/bookmarks/list').query({
      scope: 'group',
      groupId: group.body.id,
      limit: 30,
    });
    expect(cursorFirst.body.nextCursor).toBeTruthy();
    const cursorSecond = await agent.get('/api/bookmarks/list').query({
      scope: 'group',
      groupId: group.body.id,
      limit: 30,
      cursor: cursorFirst.body.nextCursor,
    });
    expect(cursorSecond.body.nextCursor).toBeTruthy();
    expect(cursorFirst.body.items[0].title).toBe('Paging 00');
    expect(cursorSecond.body.items[0].title).toBe('Paging 30');
    expect(
      new Set(
        [...cursorFirst.body.items, ...cursorSecond.body.items].map(
          (item: { id: string }) => item.id,
        ),
      ).size,
    ).toBe(60);

    await agent
      .get('/api/bookmarks/list')
      .query({ scope: 'group', groupId: group.body.id, cursor: 'broken' })
      .expect(400);

    const search = await agent.get('/api/bookmarks/list').query({
      scope: 'all',
      q: 'Paging 64',
      page: 1,
      pageSize: 60,
    });
    expect(search.body.total).toBe(1);
    expect(search.body.items[0].title).toBe('Paging 64');

    const tree = await agent.get('/api/bookmarks/tree');
    expect(tree.body.counts.byGroup[group.body.id]).toBe(65);

    const all = await listBookmarks({ scope: 'group', groupId: group.body.id });
    const ids = all.map((item) => item.id);
    await agent.post('/api/bookmarks/trash').send({ ids });
    await agent.post('/api/bookmarks/trash/purge').send({ ids });

    const trash = await agent.get('/api/bookmarks/trash').query({ page: 1, pageSize: 50 });
    expect(trash.body.items.some((item: { id: string }) => ids.includes(item.id))).toBe(false);

    await agent.delete(`/api/bookmark-groups/${group.body.id}`).expect(204);
  });

  it('全部书签按新增时间倒序，编辑与移动不改变顺序', async () => {
    const prefix = `全部排序-${Date.now()}`;
    const created: Array<{ id: string; title: string }> = [];
    for (const label of ['A', 'B', 'C']) {
      await new Promise((resolve) => setTimeout(resolve, 5));
      const res = await agent.post('/api/bookmarks').send({
        url: `https://all-order.example/${prefix}/${label}`,
        title: `${prefix}-${label}`,
      });
      expect(res.status).toBe(201);
      created.push({ id: res.body.id, title: res.body.title });
    }

    const edited = await agent
      .patch(`/api/bookmarks/${created[0]!.id}`)
      .send({ title: `${prefix}-A-edit` });
    expect(edited.status).toBe(200);

    const group = await agent.post('/api/bookmark-groups').send({ name: `${prefix}-分组` });
    await agent
      .patch(`/api/bookmarks/${created[0]!.id}`)
      .send({ groupId: group.body.id })
      .expect(200);

    const first = await agent
      .get('/api/bookmarks/list')
      .query({ scope: 'all', q: prefix, page: 1, pageSize: 2 })
      .expect(200);
    expect(first.body.items.map((item: { title: string }) => item.title)).toEqual([
      `${prefix}-C`,
      `${prefix}-B`,
    ]);
    expect(first.body.nextCursor).toBeTruthy();

    const second = await agent
      .get('/api/bookmarks/list')
      .query({
        scope: 'all',
        q: prefix,
        page: 1,
        pageSize: 2,
        cursor: first.body.nextCursor,
      })
      .expect(200);
    expect(second.body.items.map((item: { title: string }) => item.title)).toEqual([
      `${prefix}-A-edit`,
    ]);
    expect(second.body.nextCursor).toBeNull();

    const ids = created.map((item) => item.id);
    await agent.post('/api/bookmarks/trash').send({ ids });
    await agent.post('/api/bookmarks/trash/purge').send({ ids });
    await agent.delete(`/api/bookmark-groups/${group.body.id}`).expect(204);
  });

  it('拖拽定位可以插到指定锚点前后', async () => {
    const group = await agent.post('/api/bookmark-groups').send({ name: '排序测试' });
    const created: Array<{ id: string }> = [];
    for (const name of ['A', 'B', 'C']) {
      const res = await agent
        .post('/api/bookmarks')
        .send({ url: `https://order.example/${name}`, title: name, groupId: group.body.id });
      created.push(res.body);
    }

    const placed = await agent
      .patch(`/api/bookmarks/${created[2]!.id}/position`)
      .send({ groupId: group.body.id, beforeId: created[0]!.id });
    expect(placed.status).toBe(200);

    const list = await listBookmarks({ scope: 'group', groupId: group.body.id });
    expect(list.map((item) => item.title)).toEqual(['C', 'A', 'B']);

    // 拖到自己身上应静默忽略，不应被追加到末尾
    await agent
      .patch(`/api/bookmarks/${created[2]!.id}/position`)
      .send({ groupId: group.body.id, beforeId: created[2]!.id })
      .expect(200);
    const afterSelf = await listBookmarks({ scope: 'group', groupId: group.body.id });
    expect(afterSelf.map((item) => item.title)).toEqual(['C', 'A', 'B']);

    const ids = afterSelf.map((item) => item.id);
    await agent.post('/api/bookmarks/trash').send({ ids });
    await agent.post('/api/bookmarks/trash/purge').send({ ids });
    await agent.delete(`/api/bookmark-groups/${group.body.id}`).expect(204);
  });

  it('多端并发编辑使用 updatedAt 乐观锁', async () => {
    const created = await agent
      .post('/api/bookmarks')
      .send({ url: 'https://conflict.example/', title: '冲突测试' });
    await new Promise((resolve) => setTimeout(resolve, 10));

    const first = await agent
      .patch(`/api/bookmarks/${created.body.id}`)
      .send({ title: '冲突测试 2', baseUpdatedAt: created.body.updatedAt });
    expect(first.status).toBe(200);

    const stale = await agent
      .patch(`/api/bookmarks/${created.body.id}`)
      .send({ title: '冲突测试 3', baseUpdatedAt: created.body.updatedAt });
    expect(stale.status).toBe(409);
    expect(stale.body.code).toBe('BOOKMARK_CONFLICT');

    await agent.post('/api/bookmarks/trash').send({ ids: [created.body.id] });
    await agent.post('/api/bookmarks/trash/purge').send({ ids: [created.body.id] });
  });

  it('分组层级超过 8 层会被拒绝', async () => {
    let parentId: string | null = null;
    let rootId = '';
    for (let depth = 1; depth <= 8; depth += 1) {
      const response = await agent
        .post('/api/bookmark-groups')
        .send({ name: `层级 ${depth}`, parentId });
      expect(response.status).toBe(201);
      const body = response.body as { id: string };
      parentId = body.id;
      if (depth === 1) rootId = body.id;
    }

    const tooDeep = await agent.post('/api/bookmark-groups').send({ name: '层级 9', parentId });
    expect(tooDeep.status).toBe(400);

    await agent.delete(`/api/bookmark-groups/${rootId}`).expect(204);
  });

  it('已有图标时按需解析直接跳转', async () => {
    const upload = await agent
      .post('/api/bookmarks/icon')
      .send({ data: PNG.toString('base64'), mime: 'image/png' });
    expect(upload.status).toBe(201);

    const created = await agent.post('/api/bookmarks').send({
      url: 'https://icon-resolve.example/',
      title: '图标解析测试',
      icon: upload.body.file,
    });
    expect(created.status).toBe(201);

    const resolved = await agent.get(`/api/bookmarks/${created.body.id}/icon`).redirects(0);
    expect(resolved.status).toBe(302);
    const location = resolved.headers.location as string;
    expect(location).toBe(`/api/bookmarks/icons/${upload.body.file}`);

    const icon = await agent.get(location);
    expect(icon.status).toBe(200);
    expect(icon.headers['content-type']).toContain('image/png');

    await purgeBookmark(created.body.id);
  });

  it('缺失图标抓取失败返回 404，并支持手动重试', async () => {
    const created = await memberAgent.post('/api/bookmarks').send({
      url: 'http://192.168.1.1/admin',
      title: '内网图标测试',
    });
    expect(created.status).toBe(201);

    const first = await memberAgent.get(`/api/bookmarks/${created.body.id}/icon`).redirects(0);
    expect(first.status).toBe(404);

    // 域名失败缓存生效，再请求仍然是 404
    const second = await memberAgent.get(`/api/bookmarks/${created.body.id}/icon`).redirects(0);
    expect(second.status).toBe(404);

    // 手动重试会绕过失败缓存重新尝试，内网地址仍然被 SSRF 拦截
    const retry = await memberAgent.post(`/api/bookmarks/${created.body.id}/icon`);
    expect(retry.status).toBe(404);

    await memberAgent.post('/api/bookmarks/trash').send({ ids: [created.body.id] });
    await memberAgent.post('/api/bookmarks/trash/purge').send({ ids: [created.body.id] });
  });

  it('图标接口校验文件名', async () => {
    const invalid = await agent.get(`/api/bookmarks/icons/${'a'.repeat(32)}.exe`);
    expect(invalid.status).toBe(400);

    const missing = await agent.get(`/api/bookmarks/icons/${'a'.repeat(64)}`);
    expect(missing.status).toBe(404);
  });
});

describe('书签评审修复回归', () => {
  it('标签按空白拆分并在读取时过滤空标签', async () => {
    const created = await agent.post('/api/bookmarks').send({
      url: 'https://tags.example/space',
      title: '标签空格测试',
      tags: ['alpha beta', ' gamma '],
    });
    expect(created.status).toBe(201);
    expect(created.body.tags).toEqual(['alpha', 'beta', 'gamma']);

    const search = await agent.get('/api/bookmarks/search').query({ q: 'beta' });
    expect(search.body.some((item: { id: string }) => item.id === created.body.id)).toBe(true);

    const updated = await agent.patch(`/api/bookmarks/${created.body.id}`).send({
      tags: ['one two', 'three'],
    });
    expect(updated.status).toBe(200);
    expect(updated.body.tags).toEqual(['one', 'two', 'three']);

    await purgeBookmark(created.body.id);
  });

  it('回收站搜索游标与搜索词绑定', async () => {
    const createdIds: string[] = [];
    for (const label of ['CursorAlpha', 'CursorBeta']) {
      const res = await agent.post('/api/bookmarks').send({
        url: `https://trash-cursor.example/${label}`,
        title: label,
      });
      expect(res.status).toBe(201);
      createdIds.push(res.body.id);
    }
    await agent.post('/api/bookmarks/trash').send({ ids: createdIds }).expect(200);

    const first = await agent.get('/api/bookmarks/trash').query({ q: 'Cursor', pageSize: 1 });
    expect(first.status).toBe(200);
    expect(first.body.items).toHaveLength(1);
    expect(first.body.nextCursor).toBeTruthy();

    const same = await agent.get('/api/bookmarks/trash').query({
      q: 'Cursor',
      pageSize: 1,
      cursor: first.body.nextCursor,
    });
    expect(same.status).toBe(200);
    expect(same.body.items).toHaveLength(1);
    expect(same.body.items[0].id).not.toBe(first.body.items[0].id);

    const other = await agent.get('/api/bookmarks/trash').query({
      q: 'CursorAlpha',
      pageSize: 1,
      cursor: first.body.nextCursor,
    });
    expect(other.status).toBe(400);
    expect(other.body.code).toBe('CURSOR_INVALID');

    await agent.post('/api/bookmarks/trash/purge').send({ ids: createdIds }).expect(200);
  });

  it('编辑书签切换分组时追加到目标分组末尾，同组编辑保持排序', async () => {
    const groupA = await agent.post('/api/bookmark-groups').send({ name: '切换源组' });
    const groupB = await agent.post('/api/bookmark-groups').send({ name: '切换目标组' });
    expect(groupA.status).toBe(201);
    expect(groupB.status).toBe(201);

    const a = await agent.post('/api/bookmarks').send({
      url: 'https://switch.example/a',
      title: 'A',
      groupId: groupA.body.id,
    });
    expect(a.status).toBe(201);
    await new Promise((resolve) => setTimeout(resolve, 5));
    const b1 = await agent.post('/api/bookmarks').send({
      url: 'https://switch.example/b1',
      title: 'B1',
      groupId: groupB.body.id,
    });
    await new Promise((resolve) => setTimeout(resolve, 5));
    const b2 = await agent.post('/api/bookmarks').send({
      url: 'https://switch.example/b2',
      title: 'B2',
      groupId: groupB.body.id,
    });
    expect(b1.status).toBe(201);
    expect(b2.status).toBe(201);

    const moved = await agent
      .patch(`/api/bookmarks/${a.body.id}`)
      .send({ groupId: groupB.body.id });
    expect(moved.status).toBe(200);
    let list = await listBookmarks({ scope: 'group', groupId: groupB.body.id });
    expect(list.map((item) => item.title)).toEqual(['B1', 'B2', 'A']);

    const edited = await agent
      .patch(`/api/bookmarks/${b1.body.id}`)
      .send({ title: 'B1-edit' });
    expect(edited.status).toBe(200);
    list = await listBookmarks({ scope: 'group', groupId: groupB.body.id });
    expect(list.map((item) => item.title)).toEqual(['B1-edit', 'B2', 'A']);

    await agent
      .post('/api/bookmarks/trash')
      .send({ ids: [a.body.id, b1.body.id, b2.body.id] });
    await agent
      .post('/api/bookmarks/trash/purge')
      .send({ ids: [a.body.id, b1.body.id, b2.body.id] });
    await agent.delete(`/api/bookmark-groups/${groupA.body.id}`).expect(204);
    await agent.delete(`/api/bookmark-groups/${groupB.body.id}`).expect(204);
  });

  it('分组部分移动追加到目标末尾，完整重排按传入顺序', async () => {
    const target = await agent.post('/api/bookmark-groups').send({ name: '移动目标' });
    const source = await agent.post('/api/bookmark-groups').send({ name: '移动来源' });
    expect(target.status).toBe(201);
    expect(source.status).toBe(201);

    const existingA = await agent
      .post('/api/bookmark-groups')
      .send({ name: 'Existing A', parentId: target.body.id });
    await new Promise((resolve) => setTimeout(resolve, 5));
    const existingB = await agent
      .post('/api/bookmark-groups')
      .send({ name: 'Existing B', parentId: target.body.id });
    await new Promise((resolve) => setTimeout(resolve, 5));
    const moved1 = await agent
      .post('/api/bookmark-groups')
      .send({ name: 'Moved 1', parentId: source.body.id });
    await new Promise((resolve) => setTimeout(resolve, 5));
    const moved2 = await agent
      .post('/api/bookmark-groups')
      .send({ name: 'Moved 2', parentId: source.body.id });

    const partial = await agent
      .post('/api/bookmark-groups/reorder')
      .send({ ids: [moved1.body.id, moved2.body.id], parentId: target.body.id });
    expect(partial.status).toBe(200);
    expect(partial.body.moved).toBe(2);

    type TreeGroup = { id: string; parentId: string | null; name: string; sortOrder: number };
    const childrenOf = async (parentId: string): Promise<TreeGroup[]> => {
      const tree = await agent.get('/api/bookmarks/tree').expect(200);
      return (tree.body.groups as TreeGroup[])
        .filter((group) => group.parentId === parentId)
        .sort(
          (a, b) =>
            a.sortOrder - b.sortOrder || a.name.localeCompare(b.name) || a.id.localeCompare(b.id),
        );
    };

    expect((await childrenOf(target.body.id)).map((group) => group.name)).toEqual([
      'Existing A',
      'Existing B',
      'Moved 1',
      'Moved 2',
    ]);

    const fullOrder = [moved2.body.id, existingB.body.id, moved1.body.id, existingA.body.id];
    const full = await agent
      .post('/api/bookmark-groups/reorder')
      .send({ ids: fullOrder, parentId: target.body.id });
    expect(full.status).toBe(200);
    expect((await childrenOf(target.body.id)).map((group) => group.id)).toEqual(fullOrder);

    await agent.delete(`/api/bookmark-groups/${target.body.id}`).expect(204);
    await agent.delete(`/api/bookmark-groups/${source.body.id}`).expect(204);
  });

  it('导入按实际新增数量校验上限，跳过重复/非法项并安全处理非法实体', async () => {
    const { bookmarkRepo } = await import('../src/db/repos/bookmark.repo.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    expect(admin).toBeTruthy();
    const beforeCount = bookmarkRepo.countAll(admin!.id);

    const html = `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<DL><p>
<DT><A HREF="https://import-limit.example/valid">Valid &#99999999; &amp; &#x110000; Entity</A>
<DD>desc &lt;ok&gt;
<DT><A HREF="https://import-limit.example/valid">Duplicate Same URL</A>
<DT><A HREF="http://user:pass@import-limit.example/bad">Bad Credentials</A>
</DL><p>`;

    const config = await agent.get('/api/admin/config').expect(200);
    const oldLimit = config.body.limits.bookmarks.count as number;
    try {
      await agent
        .put('/api/admin/config')
        .send({ limits: { bookmarks: { count: beforeCount + 1 } } })
        .expect(200);

      const imported = await agent
        .post('/api/bookmarks/import')
        .set('Content-Type', 'text/html')
        .send(html);
      expect(imported.status).toBe(200);
      expect(imported.body).toEqual({ groups: 0, bookmarks: 1, skipped: 2 });

      const found = (await listBookmarks()).find((item) =>
        item.url.startsWith('https://import-limit.example/valid'),
      );
      expect(found).toBeTruthy();
      expect(found!.title).toContain('Valid');
      expect(found!.title).toContain('&');
      expect(found!.title).toContain('Entity');
      expect(found!.description).toBe('desc <ok>');

      const over = await agent
        .post('/api/bookmarks/import')
        .set('Content-Type', 'text/html')
        .send(
          '<DL><p>\n<DT><A HREF="https://import-limit.example/over">Over Limit</A>\n</DL><p>',
        );
      expect(over.status).toBe(400);

      if (found) await purgeBookmark(found.id);
    } finally {
      await agent
        .put('/api/admin/config')
        .send({ limits: { bookmarks: { count: oldLimit } } })
        .expect(200);
    }
  });

  it('导入超大 data URI 图标会被忽略且不产生图标文件', async () => {
    const huge = `data:image/png;base64,${'A'.repeat(800_000)}`;
    const html = `<DL><p>
<DT><A HREF="https://import-icon-limit.example/" ICON="${huge}">Big Icon</A>
</DL><p>`;
    const imported = await agent
      .post('/api/bookmarks/import')
      .set('Content-Type', 'text/html')
      .send(html);
    expect(imported.status).toBe(200);
    expect(imported.body.bookmarks).toBe(1);

    const found = (await listBookmarks()).find(
      (item) => item.url === 'https://import-icon-limit.example/',
    );
    expect(found).toBeTruthy();
    expect(found!.icon).toBe('');
    if (found) await purgeBookmark(found.id);
  });

  it('拖拽无锚点或无效锚点会落到目标分组末尾', async () => {
    const group = await agent.post('/api/bookmark-groups').send({ name: '位置末尾测试' });
    const other = await agent.post('/api/bookmark-groups').send({ name: '位置其他分组' });
    const created: Array<{ id: string }> = [];
    for (const name of ['A', 'B', 'C']) {
      const res = await agent
        .post('/api/bookmarks')
        .send({ url: `https://place-end.example/${name}`, title: name, groupId: group.body.id });
      expect(res.status).toBe(201);
      created.push(res.body);
    }
    const external = await agent.post('/api/bookmarks').send({
      url: 'https://place-end.example/external',
      title: 'External',
      groupId: other.body.id,
    });

    const invalidAnchor = await agent
      .patch(`/api/bookmarks/${created[0]!.id}/position`)
      .send({ groupId: group.body.id, afterId: external.body.id });
    expect(invalidAnchor.status).toBe(200);
    let list = await listBookmarks({ scope: 'group', groupId: group.body.id });
    expect(list.map((item) => item.title)).toEqual(['B', 'C', 'A']);

    const noAnchor = await agent
      .patch(`/api/bookmarks/${created[1]!.id}/position`)
      .send({ groupId: group.body.id });
    expect(noAnchor.status).toBe(200);
    list = await listBookmarks({ scope: 'group', groupId: group.body.id });
    expect(list.map((item) => item.title)).toEqual(['C', 'A', 'B']);

    const ids = [...created.map((item) => item.id), external.body.id];
    await agent.post('/api/bookmarks/trash').send({ ids });
    await agent.post('/api/bookmarks/trash/purge').send({ ids });
    await agent.delete(`/api/bookmark-groups/${group.body.id}`).expect(204);
    await agent.delete(`/api/bookmark-groups/${other.body.id}`).expect(204);
  });

  it('分享复制先校验结构和深度，过滤非法 URL 与含空格标签', async () => {
    const { bookmarkService } = await import('../src/modules/bookmarks/service.js');
    const { bookmarkGroupRepo } = await import('../src/db/repos/bookmark.repo.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    expect(admin).toBeTruthy();

    const beforeGroups = bookmarkGroupRepo.countAll(admin!.id);
    expect(() =>
      bookmarkService.copySharedGroup(admin!.id, {
        rootId: 'missing-root',
        name: '坏分享',
        groups: [{ id: 'g1', parentId: null, name: 'G1' }],
        bookmarks: [],
      }),
    ).toThrow('分享分组结构不完整');
    expect(bookmarkGroupRepo.countAll(admin!.id)).toBe(beforeGroups);

    expect(() =>
      bookmarkService.copySharedGroup(admin!.id, {
        rootId: 'g1',
        name: '坏结构',
        groups: [
          { id: 'g1', parentId: null, name: 'G1' },
          { id: 'g2', parentId: 'ghost', name: 'G2' },
        ],
        bookmarks: [],
      }),
    ).toThrow('分享分组结构不完整');
    expect(bookmarkGroupRepo.countAll(admin!.id)).toBe(beforeGroups);

    const copied = bookmarkService.copySharedGroup(admin!.id, {
      rootId: 'g1',
      name: '合法分享副本',
      groups: [
        { id: 'g1', parentId: null, name: 'G1' },
        { id: 'g2', parentId: 'g1', name: 'G2' },
      ],
      bookmarks: [
        {
          groupId: 'g2',
          title: '分享合法书签',
          url: 'https://shared-copy.example/good',
          description: '',
          tags: ['shared tag'],
          createdAt: 0,
        },
        {
          groupId: 'g2',
          title: '分享非法书签',
          url: 'javascript:alert(1)',
          description: '',
          tags: [],
          createdAt: 0,
        },
      ],
    });
    expect(copied.bookmarks).toBe(1);

    const all = await listBookmarks();
    const saved = all.find(
      (item) => item.title === '分享合法书签' && item.url === 'https://shared-copy.example/good',
    );
    expect(saved).toBeTruthy();
    expect(saved!.tags).toEqual(['shared', 'tag']);
    expect(all.some((item) => item.url.startsWith('javascript:'))).toBe(false);

    await agent.delete(`/api/bookmark-groups/${copied.group.id}`).expect(204);
    if (saved) await purgeBookmark(saved.id);

    // 目标位置深度 7 + 分享子树高度 2 = 9 > 8，应在创建任何分组前拒绝
    let parentId: string | null = null;
    let depthRoot = '';
    for (let depth = 1; depth <= 7; depth += 1) {
      const res: { status: number; body: { id: string } } = await agent
        .post('/api/bookmark-groups')
        .send({ name: `复制深度 ${depth}-${Date.now()}`, parentId });
      expect(res.status).toBe(201);
      parentId = res.body.id;
      if (depth === 1) depthRoot = res.body.id;
    }
    const beforeDepth = bookmarkGroupRepo.countAll(admin!.id);
    expect(() =>
      bookmarkService.copySharedGroup(
        admin!.id,
        {
          rootId: 'r',
          name: '太深分享',
          groups: [
            { id: 'r', parentId: null, name: 'R' },
            { id: 'c', parentId: 'r', name: 'C' },
          ],
          bookmarks: [],
        },
        parentId,
      ),
    ).toThrow('分组层级最多');
    expect(bookmarkGroupRepo.countAll(admin!.id)).toBe(beforeDepth);
    await agent.delete(`/api/bookmark-groups/${depthRoot}`).expect(204);
  });

  it('图标预览按用户归属鉴权，保存书签后仍只允许本人使用', async () => {
    const { libraryService } = await import('../src/modules/library/service.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    expect(admin).toBeTruthy();

    const previewPng = Buffer.concat([PNG, Buffer.from('preview-icon')]);
    const upload = await agent
      .post('/api/bookmarks/icon')
      .send({ data: previewPng.toString('base64'), mime: 'image/png' });
    expect(upload.status).toBe(201);
    const file = upload.body.file as string;
    expect(libraryService.hasBookmarkIconPreview(admin!.id, file)).toBe(true);

    expect((await agent.get(`/api/bookmarks/icons/${file}`)).status).toBe(200);
    expect((await memberAgent.get(`/api/bookmarks/icons/${file}`)).status).toBe(404);

    const stolen = await memberAgent.post('/api/bookmarks').send({
      url: 'https://icon-owner.example/member',
      title: '偷用图标',
      icon: file,
    });
    expect(stolen.status).toBe(400);

    const created = await agent.post('/api/bookmarks').send({
      url: 'https://icon-owner.example/admin',
      title: '预览图标',
      icon: file,
    });
    expect(created.status).toBe(201);
    expect(created.body.icon).toBe(file);
    expect(libraryService.hasBookmarkIconPreview(admin!.id, file)).toBe(false);

    const resolved = await agent.get(`/api/bookmarks/${created.body.id}/icon`).redirects(0);
    expect(resolved.status).toBe(302);

    await purgeBookmark(created.body.id);
  });

  it('秒传书签图标登记预览归属，且不能跨用户读取', async () => {
    const { libraryService, blobPath } = await import('../src/modules/library/service.js');
    const { blockChallengeHash } = await import('../src/modules/library/hash.js');

    const instantPng = Buffer.concat([PNG, Buffer.from('instant-icon')]);
    const stored = await libraryService.storeBuffer(instantPng, 'image/png');

    const probe = await memberAgent
      .post('/api/library/probe')
      .send({ size: stored.size, quickHash: stored.quickHash });
    expect(probe.status).toBe(200);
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
        hash: await blockChallengeHash(
          blobPath(stored.hash),
          index,
          challenge.blockSize,
          challenge.nonce,
        ),
      });
    }
    const verify = await memberAgent
      .post('/api/library/challenge/verify')
      .send({ challengeId: challenge.id, responses });
    expect(verify.status).toBe(200);
    expect(verify.body.passed).toBe(true);

    const instant = await memberAgent.post('/api/library/instant-upload').send({
      challengeId: challenge.id,
      fullHash: stored.hash,
      purpose: 'bookmark-icon',
      meta: {},
    });
    expect(instant.status).toBe(200);
    expect(instant.body.matched).toBe(true);
    expect(instant.body.result.file).toBe(stored.hash);

    expect((await memberAgent.get(`/api/bookmarks/icons/${stored.hash}`)).status).toBe(200);
    expect((await agent.get(`/api/bookmarks/icons/${stored.hash}`)).status).toBe(404);

    const created = await memberAgent.post('/api/bookmarks').send({
      url: 'https://instant-icon.example/',
      title: '秒传图标',
      icon: stored.hash,
    });
    expect(created.status).toBe(201);

    await memberAgent.post('/api/bookmarks/trash').send({ ids: [created.body.id] }).expect(200);
    await memberAgent
      .post('/api/bookmarks/trash/purge')
      .send({ ids: [created.body.id] })
      .expect(200);
  });

  it('抓取图标保留自定义端口，抓取结果登记预览归属', async () => {
    const { createServer } = await import('node:http');
    const server = createServer((req, res) => {
      if (req.url === '/favicon.ico') {
        res.writeHead(200, { 'Content-Type': 'image/png' });
        res.end(PNG);
        return;
      }
      res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
      res.end(
        '<html><head><title>端口图标</title><link rel="icon" href="/favicon.ico"></head></html>',
      );
    });
    server.on('clientError', (_error, socket) => socket.destroy());
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
    const port = (server.address() as { port: number }).port;

    try {
      const url = `http://127.0.0.1:${port}/page`;
      const meta = await agent.post('/api/bookmarks/fetch').send({ url });
      expect(meta.status).toBe(200);
      expect(meta.body.icon).toMatch(/^[a-f0-9]{64}$/);
      expect((await agent.get(`/api/bookmarks/icons/${meta.body.icon}`)).status).toBe(200);
      expect((await memberAgent.get(`/api/bookmarks/icons/${meta.body.icon}`)).status).toBe(404);

      const created = await agent.post('/api/bookmarks').send({
        url,
        title: '端口图标',
        icon: meta.body.icon,
      });
      expect(created.status).toBe(201);

      const fetched = await agent.post(`/api/bookmarks/${created.body.id}/icon`);
      expect(fetched.status).toBe(200);
      expect(fetched.body.icon).toMatch(/^[a-f0-9]{64}$/);

      await purgeBookmark(created.body.id);
    } finally {
      server.close();
    }
  });

  it('书签图标接口接入按用户限流', async () => {
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const { hashPassword } = await import('../src/auth/password.js');
    const { ulid } = await import('../src/utils/id.js');

    userRepo.create({
      id: ulid(),
      username: 'bmk_rate',
      displayName: '限流成员',
      passwordHash: await hashPassword(PASSWORD),
      role: 'member',
    });
    const rateAgent = request.agent(app);
    await rateAgent
      .post('/api/auth/login')
      .send({ username: 'bmk_rate', password: PASSWORD })
      .expect(200);

    const config = await agent.get('/api/admin/config').expect(200);
    const original = config.body.rateLimits.bookmarkIconPerMinute as number;
    try {
      await agent
        .put('/api/admin/config')
        .send({ rateLimits: { bookmarkIconPerMinute: 1 } })
        .expect(200);
      const first = await rateAgent
        .post('/api/bookmarks/icon')
        .send({ data: PNG.toString('base64'), mime: 'image/png' });
      expect(first.status).toBe(201);
      const second = await rateAgent
        .post('/api/bookmarks/icon')
        .send({ data: PNG.toString('base64'), mime: 'image/png' });
      expect(second.status).toBe(429);
      expect(second.body.code).toBe('RATE_LIMITED');
    } finally {
      await agent
        .put('/api/admin/config')
        .send({ rateLimits: { bookmarkIconPerMinute: original } })
        .expect(200);
    }
  });
});
