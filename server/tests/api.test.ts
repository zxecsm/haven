import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

const PASSWORD = 'test-pass-123';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);
let app: Express;
let dataDir: string;
let cookie = '';

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-test-'));

  // 必须在 import 应用之前设置，env 模块在加载时读取
  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

async function login(): Promise<string> {
  const res = await request(app)
    .post('/api/auth/login')
    .send({ username: 'admin', password: PASSWORD });

  expect(res.status).toBe(200);
  const setCookie = res.headers['set-cookie'] as unknown as string[] | undefined;
  return setCookie?.[0]?.split(';')[0] ?? '';
}

describe('认证', () => {
  it('未登录访问 /api/users/me 返回 problem+json', async () => {
    const res = await request(app).get('/api/users/me');

    expect(res.status).toBe(401);
    expect(res.headers['content-type']).toContain('application/problem+json');
    expect(res.body.code).toBe('AUTH_REQUIRED');
    expect(typeof res.body.requestId).toBe('string');
  });

  it('密码错误返回 401，且不暴露用户是否存在', async () => {
    const res = await request(app)
      .post('/api/auth/login')
      .send({ username: 'admin', password: 'wrong-password' });

    expect(res.status).toBe(401);
    expect(res.body.code).toBe('AUTH_INVALID');
    expect(res.body.detail).toBe('用户名或密码错误');
  });

  it('跨站 Origin 的写请求被拒绝', async () => {
    const res = await request(app)
      .post('/api/auth/login')
      .set('Origin', 'http://evil.example.com')
      .send({ username: 'admin', password: PASSWORD });

    expect(res.status).toBe(403);
    expect(res.body.code).toBe('CSRF_ORIGIN');
  });

  it('登录成功后可获取当前用户', async () => {
    const res = await request(app)
      .post('/api/auth/login')
      .send({ username: 'admin', password: PASSWORD });

    expect(res.status).toBe(200);
    expect(res.body.user.username).toBe('admin');
    expect(res.body.user.passwordHash).toBeUndefined();

    const setCookie = res.headers['set-cookie'] as unknown as string[];
    expect(setCookie[0]).toContain('sid=');
    cookie = setCookie[0]?.split(';')[0] ?? '';

    const me = await request(app).get('/api/users/me').set('Cookie', cookie);
    expect(me.status).toBe(200);
    expect(me.body.id).toHaveLength(26);
    expect(me.body.displayName).toBe('管理员');
  });

  it('默认关闭注册', async () => {
    const res = await request(app)
      .post('/api/auth/register')
      .send({ username: 'stranger', password: 'stranger-pass-123' });
    expect(res.status).toBe(403);
  });

  it('退出登录后会话立即失效', async () => {
    const res = await request(app).post('/api/auth/logout').set('Cookie', cookie);
    expect(res.status).toBe(204);

    const me = await request(app).get('/api/users/me').set('Cookie', cookie);
    expect(me.status).toBe(401);

    cookie = await login();
  });
});

describe('笔记与搜索', () => {
  it('创建笔记返回 201 和完整数据', async () => {
    const res = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({
        title: '数据库性能优化清单',
        content: '# 索引\n\n查询计划里出现全表扫描时，先补索引。\n\nSQLite 需要 ANALYZE。',
        tags: ['性能', 'SQLite'],
      });

    expect(res.status).toBe(201);
    expect(res.body.id).toHaveLength(26);
    expect(res.body.tags).toEqual(['性能', 'SQLite']);
    expect(res.body.excerpt).not.toContain('#');
  });

  it('拖拽定位会更新笔记手动顺序', async () => {
    const first = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '排序锚点 A', content: 'a' });
    const second = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '排序锚点 B', content: 'b' });
    expect(first.status).toBe(201);
    expect(second.status).toBe(201);

    await request(app)
      .patch(`/api/notes/${second.body.id}/position`)
      .set('Cookie', cookie)
      .send({ afterId: first.body.id })
      .expect(200);

    const list = await request(app).get('/api/notes').query({ limit: 100 }).set('Cookie', cookie);
    const titles = list.body.items.map((item: { title: string }) => item.title);
    const indexA = titles.indexOf('排序锚点 A');
    const indexB = titles.indexOf('排序锚点 B');
    expect(indexA).toBeGreaterThanOrEqual(0);
    expect(indexB).toBe(indexA + 1);

    // 拖到自己身上应原样保持，不应被追加到末尾
    await request(app)
      .patch(`/api/notes/${first.body.id}/position`)
      .set('Cookie', cookie)
      .send({ beforeId: first.body.id })
      .expect(200);
    const afterSelf = await request(app)
      .get('/api/notes')
      .query({ limit: 100 })
      .set('Cookie', cookie);
    const selfTitles = afterSelf.body.items.map((item: { title: string }) => item.title);
    expect(selfTitles.indexOf('排序锚点 B')).toBe(selfTitles.indexOf('排序锚点 A') + 1);
  });

  it('3 个字符以上走 FTS5 全文搜索', async () => {
    const res = await request(app).get('/api/notes').query({ q: '性能优化' }).set('Cookie', cookie);

    expect(res.status).toBe(200);
    expect(res.body.items.length).toBeGreaterThan(0);
    expect(res.body.items[0].snippet).toContain('<mark>');
  });

  it('1~2 个字符回退到 LIKE 搜索', async () => {
    const res = await request(app).get('/api/notes').query({ q: '索引' }).set('Cookie', cookie);

    expect(res.status).toBe(200);
    expect(res.body.items.length).toBeGreaterThan(0);
  });

  it('多端同时编辑时用 baseUpdatedAt 拦截覆盖', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '并发笔记', content: 'v1' });

    const base = created.body.updatedAt;
    const first = await request(app)
      .patch(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ content: 'v2', baseUpdatedAt: base });
    expect(first.status).toBe(200);

    const stale = await request(app)
      .patch(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ content: 'v3-stale', baseUpdatedAt: base });
    expect(stale.status).toBe(409);
    expect(stale.body.code).toBe('NOTE_CONFLICT');

    const force = await request(app)
      .patch(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ content: 'v3' });
    expect(force.status).toBe(200);
    expect(force.body.content).toBe('v3');
  });

  it('更新标题后 FTS 索引同步', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '临时标题', content: '关于向量数据库的笔记' });

    expect(created.status).toBe(201);

    await request(app)
      .patch(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ title: '向量检索方案' })
      .expect(200);

    const stale = await request(app)
      .get('/api/notes')
      .query({ q: '临时标题' })
      .set('Cookie', cookie);
    expect(stale.body.items).toHaveLength(0);

    const fresh = await request(app)
      .get('/api/notes')
      .query({ q: '向量检索' })
      .set('Cookie', cookie);
    expect(fresh.body.items.length).toBeGreaterThan(0);
  });

  it('按标签过滤列表', async () => {
    const res = await request(app).get('/api/notes').query({ tag: '性能' }).set('Cookie', cookie);

    expect(res.status).toBe(200);
    expect(res.body.items.length).toBeGreaterThan(0);
    expect(res.body.items[0].tags).toContain('性能');
  });

  it('列表使用游标分页', async () => {
    for (let i = 0; i < 3; i += 1) {
      await request(app)
        .post('/api/notes')
        .set('Cookie', cookie)
        .send({ title: `分页笔记 ${i}`, content: '用于验证游标分页' });
    }

    const first = await request(app).get('/api/notes').query({ limit: 2 }).set('Cookie', cookie);
    expect(first.status).toBe(200);
    expect(first.body.items).toHaveLength(2);
    expect(first.body.nextCursor).toBeTruthy();

    const second = await request(app)
      .get('/api/notes')
      .query({ limit: 2, cursor: first.body.nextCursor })
      .set('Cookie', cookie);

    expect(second.status).toBe(200);
    expect(second.body.items[0].id).not.toBe(first.body.items[0].id);
  });

  it('删除后从列表和详情中消失（软删除）', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '待删除笔记', content: 'abc' });

    await request(app).delete(`/api/notes/${created.body.id}`).set('Cookie', cookie).expect(204);

    await request(app).get(`/api/notes/${created.body.id}`).set('Cookie', cookie).expect(404);
  });
});

describe('笔记树', () => {
  it('文件夹 + 笔记 + 子笔记，/tree 返回层级关系', async () => {
    const folder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '项目资料' });
    expect(folder.status).toBe(201);

    const parent = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '父笔记', content: 'top', notebookId: folder.body.id });
    expect(parent.status).toBe(201);

    const child = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '子笔记', content: 'child', parentNoteId: parent.body.id });

    expect(child.status).toBe(201);
    expect(child.body.parentNoteId).toBe(parent.body.id);
    // 子笔记自动继承父笔记所在文件夹
    expect(child.body.notebookId).toBe(folder.body.id);

    const tree = await request(app).get('/api/notes/tree').set('Cookie', cookie);
    expect(tree.status).toBe(200);
    expect(tree.body.folders.map((item: { id: string }) => item.id)).toContain(folder.body.id);

    const childNode = tree.body.notes.find((item: { id: string }) => item.id === child.body.id);
    expect(childNode.parentNoteId).toBe(parent.body.id);
  });

  it('懒加载树按层返回子分类和子笔记，并能取祖先路径', async () => {
    const rootFolder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '懒加载根分类' });

    const childFolder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '懒加载子分类', parentId: rootFolder.body.id });

    const rootNote = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '懒加载顶层笔记', content: '', notebookId: rootFolder.body.id });

    const childNote = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '懒加载子笔记', content: '', parentNoteId: rootNote.body.id });

    const rootPage = await request(app)
      .get('/api/notes/tree/children')
      .query({ parentType: 'root', limit: 50 })
      .set('Cookie', cookie);
    expect(rootPage.status).toBe(200);
    expect(
      rootPage.body.folders.some(
        (item: { id: string; hasChildren: boolean }) =>
          item.id === rootFolder.body.id && item.hasChildren,
      ),
    ).toBe(true);

    const folderPage = await request(app)
      .get('/api/notes/tree/children')
      .query({ parentType: 'folder', parentId: rootFolder.body.id })
      .set('Cookie', cookie);
    expect(folderPage.status).toBe(200);
    expect(
      folderPage.body.folders.some((item: { id: string }) => item.id === childFolder.body.id),
    ).toBe(true);
    expect(
      folderPage.body.notes.some(
        (item: { id: string; hasChildren: boolean }) =>
          item.id === rootNote.body.id && item.hasChildren,
      ),
    ).toBe(true);

    const notePage = await request(app)
      .get('/api/notes/tree/children')
      .query({ parentType: 'note', parentId: rootNote.body.id })
      .set('Cookie', cookie);
    expect(notePage.body.notes.some((item: { id: string }) => item.id === childNote.body.id)).toBe(
      true,
    );

    const path = await request(app)
      .get(`/api/notes/tree/path/${childNote.body.id}`)
      .set('Cookie', cookie);
    expect(path.status).toBe(200);
    expect(path.body.folders.map((item: { id: string }) => item.id)).toEqual([rootFolder.body.id]);
    expect(path.body.notes.map((item: { id: string }) => item.id)).toEqual([rootNote.body.id]);
  });

  it('笔记搜索支持 50 条一页翻页', async () => {
    const keyword = '懒加载分页关键词xyz';
    for (let i = 0; i < 55; i += 1) {
      await request(app)
        .post('/api/notes')
        .set('Cookie', cookie)
        .send({ title: `分页笔记 ${i}`, content: `${keyword} ${i}` });
    }

    const first = await request(app)
      .get('/api/notes')
      .query({ q: keyword, limit: 50 })
      .set('Cookie', cookie);
    expect(first.status).toBe(200);
    expect(first.body.items).toHaveLength(50);
    expect(first.body.nextCursor).toBeTruthy();

    const second = await request(app)
      .get('/api/notes')
      .query({ q: keyword, limit: 50, cursor: first.body.nextCursor })
      .set('Cookie', cookie);
    expect(second.status).toBe(200);
    expect(second.body.items).toHaveLength(5);
    expect(second.body.nextCursor).toBeNull();
  });

  it('笔记和分类都有最大层级限制', async () => {
    const rootFolder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '层级测试分类' });
    expect(rootFolder.status).toBe(201);

    let parentFolder = rootFolder.body.id as string;
    for (let i = 0; i < 7; i += 1) {
      const child = await request(app)
        .post('/api/notebooks')
        .set('Cookie', cookie)
        .send({ name: `层级分类 ${i}`, parentId: parentFolder });
      expect(child.status).toBe(201);
      parentFolder = child.body.id as string;
    }

    const tooDeepFolder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '超过层级', parentId: parentFolder });
    expect(tooDeepFolder.status).toBe(400);

    const rootNote = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '层级笔记 0', content: 'depth' });
    expect(rootNote.status).toBe(201);

    let parentNote = rootNote.body.id as string;
    for (let i = 1; i <= 7; i += 1) {
      const child = await request(app)
        .post('/api/notes')
        .set('Cookie', cookie)
        .send({ title: `层级笔记 ${i}`, parentNoteId: parentNote });
      expect(child.status).toBe(201);
      parentNote = child.body.id as string;
    }

    const tooDeepNote = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '超过层级笔记', parentNoteId: parentNote });
    expect(tooDeepNote.status).toBe(400);

    await request(app)
      .delete(`/api/notebooks/${rootFolder.body.id}`)
      .set('Cookie', cookie)
      .expect(204);
    await request(app).delete(`/api/notes/${rootNote.body.id}`).set('Cookie', cookie).expect(204);
  });

  it('可以分享笔记分类，公开页按需读取目录和笔记', async () => {
    const folder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '公开分享分类' });

    const child = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '公开分享子分类', parentId: folder.body.id });

    const note = await request(app).post('/api/notes').set('Cookie', cookie).send({
      title: '公开分享笔记',
      content: '# 公开内容\n\n这是分享分类里的笔记。',
      notebookId: child.body.id,
    });

    const childNote = await request(app).post('/api/notes').set('Cookie', cookie).send({
      title: '公开分享子笔记',
      content: '子笔记内容',
      parentNoteId: note.body.id,
    });
    expect(childNote.status).toBe(201);

    const share = await request(app)
      .post('/api/shares')
      .set('Cookie', cookie)
      .send({ kind: 'notebook', target: folder.body.id, expiresHours: null });
    expect(share.status).toBe(201);
    expect(share.body.kind).toBe('notebook');

    const info = await request(app).get(`/api/public/shares/${share.body.token}`);
    expect(info.status).toBe(200);
    expect(info.body.notebook.id).toBe(folder.body.id);

    const rootChildren = await request(app).get(
      `/api/public/shares/${share.body.token}/notebook/children`,
    );
    expect(rootChildren.status).toBe(200);
    expect(
      rootChildren.body.folders.some((item: { id: string }) => item.id === child.body.id),
    ).toBe(true);

    const childChildren = await request(app)
      .get(`/api/public/shares/${share.body.token}/notebook/children`)
      .query({ folderId: child.body.id });
    expect(childChildren.body.notes.some((item: { id: string }) => item.id === note.body.id)).toBe(
      true,
    );

    const noteChildren = await request(app)
      .get(`/api/public/shares/${share.body.token}/notebook/children`)
      .query({ folderId: note.body.id });
    expect(noteChildren.status).toBe(200);
    expect(
      noteChildren.body.notes.some((item: { id: string }) => item.id === childNote.body.id),
    ).toBe(true);

    const outsideFolder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '未分享分类' });
    const outsideNote = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '未分享笔记', notebookId: outsideFolder.body.id });
    const deniedChildren = await request(app)
      .get(`/api/public/shares/${share.body.token}/notebook/children`)
      .query({ folderId: outsideNote.body.id });
    expect(deniedChildren.status).toBe(404);

    const content = await request(app).get(
      `/api/public/shares/${share.body.token}/notebook/notes/${note.body.id}`,
    );
    expect(content.status).toBe(200);
    expect(content.body.note.content).toContain('公开内容');
  });

  it('拒绝把笔记移动到自己的子笔记下', async () => {
    const parent = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '环检测父级', content: '' });

    const child = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '环检测子级', content: '', parentNoteId: parent.body.id });

    const res = await request(app)
      .patch(`/api/notes/${parent.body.id}`)
      .set('Cookie', cookie)
      .send({ parentNoteId: child.body.id });

    expect(res.status).toBe(400);
    expect(res.body.detail).toBe('不能把笔记移动到自己的子笔记下');
  });

  it('文件夹可改名，删除后整个分类进入回收站，恢复后笔记回来', async () => {
    const folder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '临时文件夹' });

    const note = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '文件夹里的笔记', content: '', notebookId: folder.body.id });

    const renamed = await request(app)
      .patch(`/api/notebooks/${folder.body.id}`)
      .set('Cookie', cookie)
      .send({ name: '改名后的文件夹' });
    expect(renamed.status).toBe(200);
    expect(renamed.body.name).toBe('改名后的文件夹');

    await request(app).delete(`/api/notebooks/${folder.body.id}`).set('Cookie', cookie).expect(204);

    // 分类进回收站后，里面的笔记暂时不可访问，也不在树里
    await request(app).get(`/api/notes/${note.body.id}`).set('Cookie', cookie).expect(404);
    const tree = await request(app).get('/api/notes/tree').set('Cookie', cookie);
    expect(tree.body.folders.some((item: { id: string }) => item.id === folder.body.id)).toBe(
      false,
    );
    expect(tree.body.notes.some((item: { id: string }) => item.id === note.body.id)).toBe(false);

    const trash = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    const entry = trash.body.items.find(
      (item: { kind: string; title: string }) =>
        item.kind === 'folder' && item.title === '改名后的文件夹',
    );
    expect(entry).toBeTruthy();
    expect(entry.childCount).toBe(1);

    await request(app)
      .post('/api/notebooks/restore-batch')
      .set('Cookie', cookie)
      .send({ ids: [folder.body.id] })
      .expect(200);
    const after = await request(app)
      .get(`/api/notes/${note.body.id}`)
      .set('Cookie', cookie)
      .expect(200);
    expect(after.body.notebookId).toBe(folder.body.id);

    // 再删除并彻底删除分类：笔记也一起永久删除
    await request(app).delete(`/api/notebooks/${folder.body.id}`).set('Cookie', cookie).expect(204);
    await request(app)
      .post('/api/notebooks/purge')
      .set('Cookie', cookie)
      .send({ ids: [folder.body.id] })
      .expect(200);
    await request(app).get(`/api/notes/${note.body.id}`).set('Cookie', cookie).expect(404);
  });

  it('笔记保存历史可以对比和恢复', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '历史测试', content: '第一版内容' });
    expect(created.status).toBe(201);

    await request(app)
      .patch(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ content: '第二版内容' })
      .expect(200);

    const revisions = await request(app)
      .get(`/api/notes/${created.body.id}/revisions`)
      .set('Cookie', cookie);
    expect(revisions.status).toBe(200);
    expect(revisions.body.items.length).toBeGreaterThanOrEqual(1);

    const detail = await request(app)
      .get(`/api/notes/revisions/${revisions.body.items[0].id}`)
      .set('Cookie', cookie);
    expect(detail.status).toBe(200);
    expect(detail.body.content).toBe('第一版内容');
  });

  it('草稿只保存草稿，手动保存才写历史', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '草稿测试', content: '初始内容' });
    expect(created.status).toBe(201);
    const id = created.body.id as string;

    await request(app)
      .put(`/api/notes/${id}/draft`)
      .set('Cookie', cookie)
      .send({ title: '草稿标题', content: '草稿内容', tags: ['草稿'] })
      .expect(200);

    const draft = await request(app).get(`/api/notes/${id}/draft`).set('Cookie', cookie);
    expect(draft.body.content).toBe('草稿内容');

    const revisionsBefore = await request(app)
      .get(`/api/notes/${id}/revisions`)
      .set('Cookie', cookie);
    expect(revisionsBefore.body.items).toHaveLength(0);

    await request(app)
      .patch(`/api/notes/${id}`)
      .set('Cookie', cookie)
      .send({ content: '手动保存内容' })
      .expect(200);

    const revisionsAfter = await request(app)
      .get(`/api/notes/${id}/revisions`)
      .set('Cookie', cookie);
    expect(revisionsAfter.body.items.length).toBe(1);

    const draftAfter = await request(app).get(`/api/notes/${id}/draft`).set('Cookie', cookie);
    expect(draftAfter.body).toBeNull();
  });

  it('导入 Markdown 并导出 ZIP', async () => {
    const imported = await request(app)
      .post('/api/notes/import')
      .set('Cookie', cookie)
      .send({
        files: [
          {
            name: '导入测试.md',
            content: '---\ntitle: "导入标题"\ntags: ["导入", "测试"]\n---\n\n导入的正文',
          },
        ],
      });
    expect(imported.status).toBe(200);
    expect(imported.body.imported).toBe(1);

    const found = await request(app)
      .get('/api/notes')
      .query({ q: '导入标题' })
      .set('Cookie', cookie);
    expect(found.body.items.some((item: { title: string }) => item.title === '导入标题')).toBe(
      true,
    );

    const exported = await request(app).get('/api/notes/export').set('Cookie', cookie);
    expect(exported.status).toBe(200);
    expect(exported.headers['content-type']).toContain('zip');
  });

  it('分类搜索返回命中项及祖先，count 可探测规模且 LIKE 已转义', async () => {
    const root = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '搜索祖先根' });
    const middle = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '搜索中间层', parentId: root.body.id });
    const leaf = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '唯一叶子词', parentId: middle.body.id });

    const found = await request(app)
      .get('/api/notebooks')
      .query({ q: '唯一叶子词' })
      .set('Cookie', cookie);
    expect(found.status).toBe(200);
    const foundIds = found.body.map((item: { id: string }) => item.id);
    expect(foundIds).toEqual(expect.arrayContaining([root.body.id, middle.body.id, leaf.body.id]));

    const count = await request(app).get('/api/notebooks/count').set('Cookie', cookie);
    expect(count.status).toBe(200);
    expect(count.body.total).toBeGreaterThanOrEqual(3);

    const percent = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '百分%号' });
    const escaped = await request(app)
      .get('/api/notebooks')
      .query({ q: '%' })
      .set('Cookie', cookie);
    expect(escaped.body.map((item: { id: string }) => item.id)).toEqual([percent.body.id]);
  });

  it('分类拖拽定位支持同级排序、跨级移动与层级校验', async () => {
    const create = (name: string, parentId?: string) =>
      request(app)
        .post('/api/notebooks')
        .set('Cookie', cookie)
        .send({ name, ...(parentId ? { parentId } : {}) });

    const a = await create('定位测试 A').expect(201);
    const b = await create('定位测试 B').expect(201);
    const c = await create('定位测试 C').expect(201);
    const tracked = new Set<string>([a.body.id, b.body.id, c.body.id]);

    const idsOf = async (parentId: string | null): Promise<string[]> => {
      const res = await request(app).get('/api/notebooks').set('Cookie', cookie).expect(200);
      return res.body
        .filter(
          (item: { id: string; parentId: string | null }) =>
            item.parentId === parentId && tracked.has(item.id),
        )
        .map((item: { id: string }) => item.id);
    };

    expect(await idsOf(null)).toEqual([a.body.id, b.body.id, c.body.id]);

    const movedBefore = await request(app)
      .patch(`/api/notebooks/${c.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: null, beforeId: a.body.id })
      .expect(200);
    expect(movedBefore.body.folder.parentId).toBeNull();
    expect(movedBefore.body.siblings.map((item: { id: string }) => item.id)).toEqual(
      expect.arrayContaining([a.body.id, b.body.id, c.body.id]),
    );
    expect(await idsOf(null)).toEqual([c.body.id, a.body.id, b.body.id]);

    await request(app)
      .patch(`/api/notebooks/${a.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: null, afterId: b.body.id })
      .expect(200);
    expect(await idsOf(null)).toEqual([c.body.id, b.body.id, a.body.id]);

    const childA = await create('定位测试 A 子级', a.body.id).expect(201);
    tracked.add(childA.body.id);
    expect(await idsOf(a.body.id)).toEqual([childA.body.id]);

    // 跨级拖到根层级指定分类之前
    const crossLevel = await request(app)
      .patch(`/api/notebooks/${childA.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: null, beforeId: c.body.id })
      .expect(200);
    expect(crossLevel.body.folder.parentId).toBeNull();
    expect(await idsOf(null)).toEqual([childA.body.id, c.body.id, b.body.id, a.body.id]);

    // 放进另一个分类内部（无锚点时追加到同级末尾）
    await request(app)
      .patch(`/api/notebooks/${a.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: b.body.id })
      .expect(200);
    expect(await idsOf(null)).toEqual([childA.body.id, c.body.id, b.body.id]);
    expect(await idsOf(b.body.id)).toEqual([a.body.id]);

    const childB = await create('定位测试 B 子级', b.body.id).expect(201);
    tracked.add(childB.body.id);
    await request(app)
      .patch(`/api/notebooks/${childB.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: b.body.id, beforeId: a.body.id })
      .expect(200);
    expect(await idsOf(b.body.id)).toEqual([childB.body.id, a.body.id]);

    // 不能把父分类移进自己的后代
    await request(app)
      .patch(`/api/notebooks/${b.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: a.body.id })
      .expect(400);

    // 拖到自身锚点不产生变化
    await request(app)
      .patch(`/api/notebooks/${c.body.id}/position`)
      .set('Cookie', cookie)
      .send({ parentId: null, beforeId: c.body.id })
      .expect(200);
    expect(await idsOf(null)).toEqual([childA.body.id, c.body.id, b.body.id]);

    await request(app).delete(`/api/notebooks/${b.body.id}`).set('Cookie', cookie).expect(204);
    await request(app).delete(`/api/notebooks/${c.body.id}`).set('Cookie', cookie).expect(204);
    await request(app).delete(`/api/notebooks/${childA.body.id}`).set('Cookie', cookie).expect(204);
  });
});

describe('笔记回收站与批量操作', () => {
  it('删除后进入回收站，可恢复，也可彻底删除', async () => {
    const created = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '回收站笔记', content: 'x' });
    await request(app).delete(`/api/notes/${created.body.id}`).set('Cookie', cookie).expect(204);

    const trash = await request(app).get('/api/notes/trash').set('Cookie', cookie).expect(200);
    expect(trash.body.items.some((item: { id: string }) => item.id === created.body.id)).toBe(true);

    await request(app)
      .post('/api/notes/trash/restore')
      .set('Cookie', cookie)
      .send({ id: created.body.id })
      .expect(200);
    const detail = await request(app)
      .get(`/api/notes/${created.body.id}`)
      .set('Cookie', cookie)
      .expect(200);
    expect(detail.body.title).toBe('回收站笔记');

    await request(app).delete(`/api/notes/${created.body.id}`).set('Cookie', cookie).expect(204);
    await request(app)
      .delete(`/api/notes/trash/${created.body.id}`)
      .set('Cookie', cookie)
      .expect(204);
    const after = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    expect(after.body.items.some((item: { id: string }) => item.id === created.body.id)).toBe(
      false,
    );
  });

  it('批量移动、批量删除，超过单次上限会被拒绝', async () => {
    const folder = await request(app)
      .post('/api/notebooks')
      .set('Cookie', cookie)
      .send({ name: '批量目标' });
    const first = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '批量 A', content: '' });
    const second = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '批量 B', content: '' });
    const ids = [first.body.id, second.body.id];

    const movedRes = await request(app)
      .post('/api/notes/batch/move')
      .set('Cookie', cookie)
      .send({ ids, notebookId: folder.body.id })
      .expect(200);
    expect(movedRes.body.moved).toBe(2);
    expect(movedRes.body.notes).toHaveLength(2);
    expect(
      movedRes.body.notes.every(
        (note: { notebookId: string | null }) => note.notebookId === folder.body.id,
      ),
    ).toBe(true);

    const tree = await request(app).get('/api/notes/tree').set('Cookie', cookie);
    const moved = tree.body.notes.filter((note: { id: string }) => ids.includes(note.id));
    expect(moved.every((note: { notebookId: string }) => note.notebookId === folder.body.id)).toBe(
      true,
    );

    await request(app)
      .post('/api/notes/batch/delete')
      .set('Cookie', cookie)
      .send({ ids })
      .expect(200);
    const trash = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    expect(trash.body.items.filter((note: { id: string }) => ids.includes(note.id))).toHaveLength(
      2,
    );

    const tooMany = Array.from({ length: 5001 }, () => first.body.id);
    await request(app)
      .post('/api/notes/batch/delete')
      .set('Cookie', cookie)
      .send({ ids: tooMany })
      .expect(400);

    await request(app).delete('/api/notes/trash').set('Cookie', cookie).expect(200);
  });

  it('删除父笔记时整棵子树在回收站只算一条记录', async () => {
    const parent = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '树父', content: '' });
    const child = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '树子', content: '', parentNoteId: parent.body.id });
    await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '树孙', content: '', parentNoteId: child.body.id });

    await request(app).delete(`/api/notes/${parent.body.id}`).set('Cookie', cookie).expect(204);

    const trash = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    const entry = trash.body.items.find((note: { title: string }) => note.title === '树父');
    expect(entry).toBeTruthy();
    expect(entry.childCount).toBe(2);
    expect(trash.body.items.some((note: { title: string }) => note.title === '树子')).toBe(false);
    expect(trash.body.items.some((note: { title: string }) => note.title === '树孙')).toBe(false);

    await request(app)
      .post('/api/notes/trash/restore')
      .set('Cookie', cookie)
      .send({ id: parent.body.id })
      .expect(200);
    const tree = await request(app).get('/api/notes/tree').set('Cookie', cookie);
    const titles = tree.body.notes.map((note: { title: string }) => note.title);
    expect(titles).toContain('树父');
    expect(titles).toContain('树子');
    expect(titles).toContain('树孙');

    await request(app).delete(`/api/notes/${parent.body.id}`).set('Cookie', cookie).expect(204);
    const again = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    const root = again.body.items.find((note: { title: string }) => note.title === '树父');
    await request(app).delete(`/api/notes/trash/${root.id}`).set('Cookie', cookie).expect(204);
    const after = await request(app).get('/api/notes/tree').set('Cookie', cookie);
    expect(
      after.body.notes.some((note: { title: string }) =>
        ['树父', '树子', '树孙'].includes(note.title),
      ),
    ).toBe(false);
  });

  it('回收站批量恢复与批量彻底删除', async () => {
    const created: Array<{ id: string }> = [];
    for (let index = 0; index < 3; index += 1) {
      const note = await request(app)
        .post('/api/notes')
        .set('Cookie', cookie)
        .send({ title: `回收分页 ${index}`, content: '' });
      created.push(note.body);
      await request(app).delete(`/api/notes/${note.body.id}`).set('Cookie', cookie).expect(204);
    }

    const first = await request(app).get('/api/notes/trash').set('Cookie', cookie).expect(200);
    const batchItems = first.body.items.filter((note: { title: string }) =>
      note.title.startsWith('回收分页'),
    );
    expect(batchItems).toHaveLength(3);
    expect(first.body.total).toBeGreaterThanOrEqual(3);

    const restoreIds = batchItems.slice(0, 2).map((note: { id: string }) => note.id);
    const restored = await request(app)
      .post('/api/notes/trash/restore-batch')
      .set('Cookie', cookie)
      .send({ ids: restoreIds })
      .expect(200);
    expect(restored.body.restored).toBe(2);

    const remaining = await request(app).get('/api/notes/trash').set('Cookie', cookie);
    const purgeIds = remaining.body.items
      .filter((note: { title: string }) => note.title.startsWith('回收分页'))
      .map((note: { id: string }) => note.id);
    const purged = await request(app)
      .post('/api/notes/trash/purge')
      .set('Cookie', cookie)
      .send({ ids: purgeIds })
      .expect(200);
    expect(purged.body.purged).toBe(1);

    await request(app).delete('/api/notes/trash').set('Cookie', cookie).expect(200);
  });

  it('选中笔记导出 ZIP', async () => {
    const note = await request(app)
      .post('/api/notes')
      .set('Cookie', cookie)
      .send({ title: '导出选中', content: '# haven' });
    const res = await request(app)
      .post('/api/notes/export')
      .set('Cookie', cookie)
      .send({ ids: [note.body.id] });
    expect(res.status).toBe(200);
    expect(res.headers['content-type']).toContain('zip');
  });
});

describe('搜索窗口', () => {
  it('默认只有 Bing，且不能删除最后一个引擎', async () => {
    const list = await request(app).get('/api/search/engines').set('Cookie', cookie);
    expect(list.status).toBe(200);
    expect(list.body.items).toHaveLength(1);
    expect(list.body.items[0].name).toBe('Bing');
    expect(list.body.currentEngineId).toBe(list.body.items[0].id);
    expect(list.body.limits).toEqual({ engines: 20, history: 100 });

    await request(app)
      .delete(`/api/search/engines/${list.body.items[0].id}`)
      .set('Cookie', cookie)
      .expect(400);
  });

  it('搜索引擎增改删和当前引擎保存', async () => {
    const created = await request(app).post('/api/search/engines').set('Cookie', cookie).send({
      name: '测试引擎',
      letter: 'T',
      color: '#112233',
      url: 'https://example.com/search?q={query}',
    });
    expect(created.status).toBe(201);
    expect(created.body.name).toBe('测试引擎');

    await request(app)
      .put('/api/search/current-engine')
      .set('Cookie', cookie)
      .send({ engineId: created.body.id })
      .expect(200);

    const list = await request(app).get('/api/search/engines').set('Cookie', cookie);
    expect(list.body.currentEngineId).toBe(created.body.id);

    await request(app)
      .patch(`/api/search/engines/${created.body.id}`)
      .set('Cookie', cookie)
      .send({ name: '测试引擎 2' })
      .expect(200);

    await request(app)
      .delete(`/api/search/engines/${created.body.id}`)
      .set('Cookie', cookie)
      .expect(204);

    const after = await request(app).get('/api/search/engines').set('Cookie', cookie);
    expect(after.body.items).toHaveLength(1);
    expect(after.body.items[0].name).toBe('Bing');
  });

  it('搜索引擎图标可以上传和读取', async () => {
    const upload = await request(app)
      .post('/api/search/icons')
      .set('Cookie', cookie)
      .send({ data: PNG.toString('base64'), mime: 'image/png' });
    expect(upload.status).toBe(201);
    expect(upload.body.file).toMatch(/^[a-f0-9]{64}$/);

    await request(app)
      .post('/api/search/engines')
      .set('Cookie', cookie)
      .send({
        name: '图标测试',
        url: 'https://example.com/?q={query}',
        icon: upload.body.file,
      })
      .expect(201);

    const icon = await request(app)
      .get(`/api/search/icons/${upload.body.file}`)
      .set('Cookie', cookie);
    expect(icon.status).toBe(200);
    expect(icon.headers['content-type']).toContain('image/png');

    const engine = (
      await request(app).get('/api/search/engines').set('Cookie', cookie)
    ).body.items.find((item: { name: string }) => item.name === '图标测试');
    await request(app)
      .patch(`/api/search/engines/${engine.id}`)
      .set('Cookie', cookie)
      .send({ icon: '' })
      .expect(200);
    await request(app)
      .get(`/api/search/icons/${upload.body.file}`)
      .set('Cookie', cookie)
      .expect(404);
  });

  it('搜索历史去重并支持清空', async () => {
    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: 'haven 搜索' })
      .expect(204);
    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: 'haven 搜索' })
      .expect(204);
    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: '另一个关键词' })
      .expect(204);

    const list = await request(app).get('/api/search/history').set('Cookie', cookie);
    expect(list.status).toBe(200);
    expect(list.body.items[0].query).toBe('另一个关键词');
    expect(
      list.body.items.filter((item: { query: string }) => item.query === 'haven 搜索'),
    ).toHaveLength(1);

    await request(app).delete('/api/search/history').set('Cookie', cookie).expect(204);
    const empty = await request(app).get('/api/search/history').set('Cookie', cookie);
    expect(empty.body.items).toHaveLength(0);
  });

  it('搜索历史读取上限跟随配置，默认返回 50 条', async () => {
    await request(app).delete('/api/search/history').set('Cookie', cookie).expect(204);
    for (let index = 0; index < 55; index += 1) {
      await request(app)
        .post('/api/search/history')
        .set('Cookie', cookie)
        .send({ query: `批量历史 ${index}` })
        .expect(204);
    }

    const page = await request(app).get('/api/search/history').set('Cookie', cookie).expect(200);
    expect(page.body.items).toHaveLength(50);
    expect(page.body.items[0].query).toBe('批量历史 54');

    const more = await request(app)
      .get('/api/search/history?limit=100')
      .set('Cookie', cookie)
      .expect(200);
    expect(more.body.items).toHaveLength(55);

    await request(app).get('/api/search/history?limit=101').set('Cookie', cookie).expect(400);

    await request(app)
      .post('/api/search/history')
      .set('Cookie', cookie)
      .send({ query: '长'.repeat(201) })
      .expect(400);
    await request(app).delete('/api/search/history').set('Cookie', cookie).expect(204);
  });

  it('书签搜索支持 limit 和最长 100 字关键词', async () => {
    const ids: string[] = [];
    for (let index = 0; index < 3; index += 1) {
      const created = await request(app)
        .post('/api/bookmarks')
        .set('Cookie', cookie)
        .send({ url: `https://limit-search.example/${index}`, title: `limit-search-${index}` });
      expect(created.status).toBe(201);
      ids.push(created.body.id as string);
    }

    const limited = await request(app)
      .get('/api/bookmarks/search?q=limit-search&limit=2')
      .set('Cookie', cookie)
      .expect(200);
    expect(limited.body).toHaveLength(2);

    await request(app).post('/api/bookmarks/trash').set('Cookie', cookie).send({ ids }).expect(200);
    await request(app)
      .post('/api/bookmarks/trash/purge')
      .set('Cookie', cookie)
      .send({ ids })
      .expect(200);

    await request(app)
      .get('/api/bookmarks/search')
      .query({ q: '长'.repeat(101) })
      .set('Cookie', cookie)
      .expect(400);
  });

  it('书签打开历史只显示仍存在的书签', async () => {
    const bookmark = await request(app)
      .post('/api/bookmarks')
      .set('Cookie', cookie)
      .send({ url: 'https://history.example/', title: '历史书签' });
    expect(bookmark.status).toBe(201);

    await request(app)
      .post('/api/search/bookmark-history')
      .set('Cookie', cookie)
      .send({ bookmarkId: bookmark.body.id })
      .expect(204);

    const list = await request(app).get('/api/search/bookmark-history').set('Cookie', cookie);
    expect(list.body.items[0].bookmarkId).toBe(bookmark.body.id);

    await request(app)
      .post('/api/bookmarks/trash')
      .set('Cookie', cookie)
      .send({ ids: [bookmark.body.id] })
      .expect(200);

    const hidden = await request(app).get('/api/search/bookmark-history').set('Cookie', cookie);
    expect(
      hidden.body.items.some(
        (item: { bookmarkId: string }) => item.bookmarkId === bookmark.body.id,
      ),
    ).toBe(false);

    await request(app)
      .post('/api/bookmarks/trash/purge')
      .set('Cookie', cookie)
      .send({ ids: [bookmark.body.id] })
      .expect(200);
  });
});

describe('健康检查', () => {
  it('健康检查接口已移除', async () => {
    const res = await request(app).get('/api/healthz');

    expect(res.status).toBe(404);
  });
});

describe('持久化登录', () => {
  it('关闭数据库并重新创建应用（等同服务重启）后，旧 Cookie 仍然有效', async () => {
    const sessionCookie = await login();

    // 模拟进程重启：关库、清空模块缓存、重新初始化
    const { closeDatabase } = await import('../src/db/client.js');
    closeDatabase();
    vi.resetModules();

    const { createApp } = await import('../src/app.js');
    app = await createApp();

    const me = await request(app).get('/api/users/me').set('Cookie', sessionCookie);
    expect(me.status).toBe(200);
    expect(me.body.username).toBe('admin');
  });
});
