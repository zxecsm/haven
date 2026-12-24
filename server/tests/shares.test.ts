import { mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'shares-pass-123';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);

function wavBuffer(seconds = 1): Buffer {
  const sampleRate = 8000;
  const samples = sampleRate * seconds;
  const dataSize = samples * 2;
  const buffer = Buffer.alloc(44 + dataSize);
  buffer.write('RIFF', 0);
  buffer.writeUInt32LE(36 + dataSize, 4);
  buffer.write('WAVE', 8);
  buffer.write('fmt ', 12);
  buffer.writeUInt32LE(16, 16);
  buffer.writeUInt16LE(1, 20);
  buffer.writeUInt16LE(1, 22);
  buffer.writeUInt32LE(sampleRate, 24);
  buffer.writeUInt32LE(sampleRate * 2, 28);
  buffer.writeUInt16LE(2, 32);
  buffer.writeUInt16LE(16, 34);
  buffer.write('data', 36);
  buffer.writeUInt32LE(dataSize, 40);
  return buffer;
}

let app: Express;
let dataDir: string;
let admin: ReturnType<typeof request.agent>;
let alice: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-shares-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  admin = request.agent(app);
  await admin.post('/api/auth/login').send({ username: 'admin', password: PASSWORD }).expect(200);
  await admin.put('/api/admin/config').send({ allowRegister: true }).expect(200);

  alice = request.agent(app);
  await alice
    .post('/api/auth/register')
    .send({ username: 'alice', password: 'alice-pass-123' })
    .expect(201);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('统一分享', () => {
  it('分享笔记：密码保护、解锁与取消', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '公开笔记', content: '# 标题\n\n正文内容', tags: ['测试'] })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, password: 'open-sesame', expiresHours: 24 })
      .expect(201);
    expect(share.body.hasPassword).toBe(true);
    expect(share.body.kind).toBe('note');

    const locked = await request(app).get(`/api/public/shares/${share.body.token}`);
    expect(locked.status).toBe(401);
    expect(locked.body.code).toBe('SHARE_PASSWORD');

    const wrong = await request(app)
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'wrong' });
    expect(wrong.status).toBe(401);

    const visitor = request.agent(app);
    const unlocked = await visitor
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'open-sesame' })
      .expect(200);
    expect(unlocked.body.note.content).toContain('正文内容');
    expect(unlocked.body.note.tags).toEqual(['测试']);

    // 解锁后的 Cookie 可以继续读取
    const again = await visitor.get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(again.body.note.title).toBe('公开笔记');
    expect(again.body.owner.username).toBe('admin');
    expect(again.body.owner.displayName.length).toBeGreaterThan(0);
    expect(again.body.owner.avatar).toBe('');

    // 密码分享的分享者头像在解锁前不可访问
    const lockedAvatar = await request(app).get(
      `/api/public/shares/${share.body.token}/owner/avatar`,
    );
    expect(lockedAvatar.status).toBe(401);
    expect(lockedAvatar.body.code).toBe('SHARE_PASSWORD');

    // 没有头像时返回 404，页面上会回退到昵称首字母
    const missingAvatar = await visitor.get(`/api/public/shares/${share.body.token}/owner/avatar`);
    expect(missingAvatar.status).toBe(404);

    await admin
      .post('/api/users/avatar')
      .attach('file', PNG, { filename: 'avatar.png', contentType: 'image/png' })
      .expect(201);

    const publicAvatar = await visitor.get(`/api/public/shares/${share.body.token}/owner/avatar`);
    expect(publicAvatar.status).toBe(200);
    expect(publicAvatar.headers['content-type']).toContain('image/webp');

    const refreshed = await visitor.get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(refreshed.body.owner.avatar).toContain(
      `/api/public/shares/${share.body.token}/owner/avatar`,
    );

    // 其他用户不能拿 admin 的笔记创建分享
    const forbidden = await alice.post('/api/shares').send({ kind: 'note', target: note.body.id });
    expect(forbidden.status).toBe(404);

    await admin.delete(`/api/shares/${share.body.id}`).expect(204);
    await admin.delete('/api/users/avatar').expect(200);
    expect((await request(app).get(`/api/public/shares/${share.body.token}`)).status).toBe(404);
  });

  it('分享书签分组：只包含分组内书签', async () => {
    const group = await admin.post('/api/bookmark-groups').send({ name: '分享分组' }).expect(201);
    await admin
      .post('/api/bookmarks')
      .send({ title: '示例站点', url: 'https://example.com/', groupId: group.body.id })
      .expect(201);
    const outside = await admin.post('/api/bookmark-groups').send({ name: '其他分组' }).expect(201);
    await admin
      .post('/api/bookmarks')
      .send({ title: '不该出现', url: 'https://example.org/', groupId: outside.body.id })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id })
      .expect(201);

    const info = await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(info.body.group.name).toBe('分享分组');
    expect(info.body.total).toBe(1);
    expect(info.body.bookmarks).toBeUndefined();
    expect(info.body.viewerIsOwner).toBe(false);

    const ownerInfo = await admin.get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(ownerInfo.body.viewerIsOwner).toBe(true);

    const page = await request(app)
      .get(`/api/public/shares/${share.body.token}/bookmarks`)
      .query({ page: 1, pageSize: 50 })
      .expect(200);
    expect(page.body.total).toBe(1);
    expect(page.body.items).toHaveLength(1);
    expect(page.body.items[0].title).toBe('示例站点');
  });

  it('分享书签分组：服务端分页且只包含分组子树', async () => {
    const group = await admin.post('/api/bookmark-groups').send({ name: '分页分组' }).expect(201);
    for (let index = 1; index <= 3; index += 1) {
      await admin
        .post('/api/bookmarks')
        .send({
          title: `分页书签 ${index}`,
          url: `https://page-${index}.example.com/`,
          groupId: group.body.id,
        })
        .expect(201);
    }
    const child = await admin
      .post('/api/bookmark-groups')
      .send({ name: '子分组', parentId: group.body.id })
      .expect(201);
    await admin
      .post('/api/bookmarks')
      .send({ title: '子分组书签', url: 'https://child.example.com/', groupId: child.body.id })
      .expect(201);
    const outside = await admin.post('/api/bookmark-groups').send({ name: '外部组' }).expect(201);
    await admin
      .post('/api/bookmarks')
      .send({ title: '外部书签', url: 'https://outside.example.com/', groupId: outside.body.id })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id })
      .expect(201);

    const info = await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(info.body.total).toBe(4);

    const first = await request(app)
      .get(`/api/public/shares/${share.body.token}/bookmarks`)
      .query({ page: 1, pageSize: 2 })
      .expect(200);
    expect(first.body.total).toBe(4);
    expect(first.body.items).toHaveLength(2);

    const second = await request(app)
      .get(`/api/public/shares/${share.body.token}/bookmarks`)
      .query({ page: 2, pageSize: 2 })
      .expect(200);
    expect(second.body.total).toBe(4);
    expect(second.body.items).toHaveLength(2);

    const all = await request(app)
      .get(`/api/public/shares/${share.body.token}/bookmarks`)
      .query({ page: 1, pageSize: 50 })
      .expect(200);
    const titles = all.body.items.map((item: { title: string }) => item.title);
    expect(titles).toContain('子分组书签');
    expect(titles).not.toContain('外部书签');

    const seen: string[] = [];
    let cursor: string | null = null;
    for (let guard = 0; guard < 10; guard += 1) {
      const params: Record<string, unknown> = { limit: 2 };
      if (cursor) params.cursor = cursor;
      const res = await request(app)
        .get(`/api/public/shares/${share.body.token}/bookmarks`)
        .query(params)
        .expect(200);
      seen.push(...res.body.items.map((item: { title: string }) => item.title));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }
    expect(cursor).toBeNull();
    expect(seen).toHaveLength(4);
    expect(new Set(seen).size).toBe(4);

    await request(app)
      .get(`/api/public/shares/${share.body.token}/bookmarks`)
      .query({ cursor: 'broken' })
      .expect(400);
  });

  it('分享书签分组：分页接口受密码保护', async () => {
    const group = await admin.post('/api/bookmark-groups').send({ name: '密码分组' }).expect(201);
    await admin
      .post('/api/bookmarks')
      .send({ title: '密码书签', url: 'https://secret.example.com/', groupId: group.body.id })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id, password: 'bookmark-pass' })
      .expect(201);

    const denied = await request(app).get(`/api/public/shares/${share.body.token}/bookmarks`);
    expect(denied.status).toBe(401);

    const visitor = request.agent(app);
    await visitor
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'bookmark-pass' })
      .expect(200);
    const page = await visitor.get(`/api/public/shares/${share.body.token}/bookmarks`).expect(200);
    expect(page.body.items[0].title).toBe('密码书签');
  });

  it('目录分享不能通过符号链接读取分享目录之外的文件', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'escape-share' }).expect(201);
    await admin.post('/api/files/dir').send({ path: '/', name: 'escape-private' }).expect(201);
    writeFileSync(join(dataDir, 'escape-private', 'secret.txt'), 'private secret', 'utf8');
    try {
      symlinkSync('../escape-private', join(dataDir, 'escape-share', 'link'), 'dir');
    } catch {
      return; // Windows 无权限创建符号链接时跳过
    }
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/escape-share' })
      .expect(201);

    await request(app)
      .get(`/api/public/shares/${share.body.token}`)
      .query({ path: 'link' })
      .expect(404);
    await request(app)
      .get(`/api/public/shares/${share.body.token}/download`)
      .query({ path: 'link/secret.txt' })
      .expect(404);
  });

  it('分享目录：服务器分页', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'page-share' }).expect(201);
    for (let index = 1; index <= 3; index += 1) {
      await admin
        .post('/api/files/file')
        .send({ path: '/page-share', name: `page-${index}.txt`, content: `page ${index}` })
        .expect(201);
    }
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/page-share' })
      .expect(201);

    const first = await request(app)
      .get(`/api/public/shares/${share.body.token}`)
      .query({ page: 1, pageSize: 2 })
      .expect(200);
    expect(first.body.total).toBe(3);
    expect(first.body.entries).toHaveLength(2);

    const second = await request(app)
      .get(`/api/public/shares/${share.body.token}`)
      .query({ page: 2, pageSize: 2 })
      .expect(200);
    expect(second.body.total).toBe(3);
    expect(second.body.entries).toHaveLength(1);

    const seen: string[] = [];
    let cursor: string | null = null;
    for (let guard = 0; guard < 10; guard += 1) {
      const params: Record<string, unknown> = { limit: 2 };
      if (cursor) params.cursor = cursor;
      const res = await request(app)
        .get(`/api/public/shares/${share.body.token}`)
        .query(params)
        .expect(200);
      seen.push(...res.body.entries.map((entry: { name: string }) => entry.name));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }
    expect(cursor).toBeNull();
    expect(seen.sort()).toEqual(['page-1.txt', 'page-2.txt', 'page-3.txt']);
  });

  it('保存公开分享到自己的空间：笔记、书签、文件', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '分享笔记保存', content: '保存后的正文', tags: ['分享'] })
      .expect(201);
    const noteShare = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    const savedNote = await alice
      .post(`/api/public/shares/${noteShare.body.token}/save`)
      .expect(200);
    expect(savedNote.body.kind).toBe('note');

    const group = await admin
      .post('/api/bookmark-groups')
      .send({ name: '保存书签分组' })
      .expect(201);
    const child = await admin
      .post('/api/bookmark-groups')
      .send({ name: '保存书签子分组', parentId: group.body.id })
      .expect(201);
    const sourceBookmark = await admin
      .post('/api/bookmarks')
      .send({ title: '保存书签', url: 'https://save.example.com/', groupId: child.body.id })
      .expect(201);
    const bookmarkShare = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id })
      .expect(201);

    const savedGroup = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .expect(200);
    expect(savedGroup.body.kind).toBe('bookmarks');
    expect(savedGroup.body.bookmarks).toBe(1);

    const savedSingle = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .send({ bookmarkId: sourceBookmark.body.id })
      .expect(200);
    expect(savedSingle.body.kind).toBe('bookmark');

    await admin.post('/api/files/dir').send({ path: '/', name: 'save-share' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/save-share', name: 'saved.txt', content: 'saved content' })
      .expect(201);
    const fileShare = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/save-share/saved.txt' })
      .expect(201);
    const savedFile = await alice
      .post(`/api/public/shares/${fileShare.body.token}/save`)
      .expect(200);
    expect(savedFile.body.kind).toBe('file');

    await admin.post('/api/files/dir').send({ path: '/', name: 'save-dir' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/save-dir', name: 'inside.txt', content: 'inside' })
      .expect(201);
    const dirShare = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/save-dir' })
      .expect(201);
    const entrySave = await alice
      .post(`/api/public/shares/${dirShare.body.token}/save`)
      .send({ entryPath: 'inside.txt' })
      .expect(200);
    expect(entrySave.body.kind).toBe('file');
    const dirSave = await alice.post(`/api/public/shares/${dirShare.body.token}/save`).expect(200);
    expect(dirSave.body.kind).toBe('task');

    let taskStatus = '';
    for (let attempt = 0; attempt < 50; attempt += 1) {
      const task = await alice.get(`/api/tasks/${dirSave.body.task.id}`).expect(200);
      taskStatus = task.body.status;
      if (taskStatus === 'done' || taskStatus === 'error') break;
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    expect(taskStatus).toBe('done');

    const aliceNotes = await alice.get('/api/notes').expect(200);
    expect(
      aliceNotes.body.items.some((item: { id: string }) => item.id === savedNote.body.note.id),
    ).toBe(true);
    const aliceBookmarks = await alice.get('/api/bookmarks/list').query({
      scope: 'all',
      page: 1,
      pageSize: 100,
    });
    expect(
      aliceBookmarks.body.items.some((item: { title: string }) => item.title === '保存书签'),
    ).toBe(true);
    const aliceTree = await alice.get('/api/bookmarks/tree').expect(200);
    expect(
      aliceTree.body.groups.some((item: { name: string }) => item.name === '保存书签子分组'),
    ).toBe(true);
    const aliceFiles = await alice.get('/api/files/list').query({ path: '/' }).expect(200);
    expect(
      aliceFiles.body.entries.some((item: { name: string }) => item.name === 'saved.txt'),
    ).toBe(true);
    expect(aliceFiles.body.entries.some((item: { name: string }) => item.name === 'save-dir')).toBe(
      true,
    );
    expect(
      aliceFiles.body.entries.some((item: { name: string }) => item.name === 'inside.txt'),
    ).toBe(true);
  });

  it('保存分享到指定目标分组或分类，并校验目标归属', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '目标分类笔记分享', content: '正文' })
      .expect(201);
    const noteShare = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    const aliceNotebook = await alice
      .post('/api/notebooks')
      .send({ name: '保存目标分类' })
      .expect(201);
    const adminNotebook = await admin
      .post('/api/notebooks')
      .send({ name: '管理员分类' })
      .expect(201);

    const savedNote = await alice
      .post(`/api/public/shares/${noteShare.body.token}/save`)
      .send({ notebookId: aliceNotebook.body.id })
      .expect(200);
    expect(savedNote.body.note.notebookId).toBe(aliceNotebook.body.id);

    const rejectedNote = await alice
      .post(`/api/public/shares/${noteShare.body.token}/save`)
      .send({ notebookId: adminNotebook.body.id });
    expect(rejectedNote.status).toBe(400);

    const group = await admin
      .post('/api/bookmark-groups')
      .send({ name: '目标书签分享' })
      .expect(201);
    const child = await admin
      .post('/api/bookmark-groups')
      .send({ name: '目标书签子分组', parentId: group.body.id })
      .expect(201);
    const sourceBookmark = await admin
      .post('/api/bookmarks')
      .send({ title: '指定分组保存', url: 'https://target.example.com/', groupId: child.body.id })
      .expect(201);
    const bookmarkShare = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id })
      .expect(201);
    const aliceGroup = await alice
      .post('/api/bookmark-groups')
      .send({ name: '保存目标分组' })
      .expect(201);
    const adminGroup = await admin
      .post('/api/bookmark-groups')
      .send({ name: '管理员分组' })
      .expect(201);

    const savedBookmark = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .send({ bookmarkId: sourceBookmark.body.id, groupId: aliceGroup.body.id })
      .expect(200);
    expect(savedBookmark.body.bookmark.groupId).toBe(aliceGroup.body.id);

    const savedGroup = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .send({ groupId: aliceGroup.body.id })
      .expect(200);
    expect(savedGroup.body.group.parentId).toBe(aliceGroup.body.id);

    const rejectedBookmark = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .send({ bookmarkId: sourceBookmark.body.id, groupId: adminGroup.body.id });
    expect(rejectedBookmark.status).toBe(400);

    const rejectedGroup = await alice
      .post(`/api/public/shares/${bookmarkShare.body.token}/save`)
      .send({ groupId: adminGroup.body.id });
    expect(rejectedGroup.status).toBe(400);
  });

  it('保存分享需要登录', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '未登录保存', content: '正文' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    const denied = await request(app).post(`/api/public/shares/${share.body.token}/save`);
    expect(denied.status).toBe(401);
  });

  it('保存分享需要先解锁密码', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '需要解锁才能保存', content: '正文' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, password: 'save-pass' })
      .expect(201);
    const denied = await alice.post(`/api/public/shares/${share.body.token}/save`);
    expect(denied.status).toBe(401);

    const visitor = request.agent(app);
    await visitor
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'save-pass' })
      .expect(200);
    await visitor
      .post('/api/auth/login')
      .send({ username: 'alice', password: 'alice-pass-123' })
      .expect(200);
    await visitor.post(`/api/public/shares/${share.body.token}/save`).expect(200);
  });

  it('访问自己的密码分享：解锁后识别为分享者且不能保存', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '自己的密码分享', content: '正文' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, password: 'owner-pass' })
      .expect(201);

    const locked = await admin.get(`/api/public/shares/${share.body.token}`);
    expect(locked.status).toBe(401);
    expect(locked.body.code).toBe('SHARE_PASSWORD');

    const unlocked = await admin
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'owner-pass' })
      .expect(200);
    expect(unlocked.body.viewerIsOwner).toBe(true);

    const again = await admin.get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(again.body.viewerIsOwner).toBe(true);

    const ownSave = await admin.post(`/api/public/shares/${share.body.token}/save`);
    expect(ownSave.status).toBe(400);
  });

  it('分享歌单：可见性进入公开信息', async () => {
    const playlist = await admin
      .post('/api/music/playlists')
      .send({ name: '可见性歌单', visibility: 'public' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'playlist', target: playlist.body.id })
      .expect(201);
    const info = await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(info.body.playlist.visibility).toBe('public');
  });

  it('分享歌单：默认不带私有歌曲', async () => {
    const playlist = await admin
      .post('/api/music/playlists')
      .send({ name: '分享歌单', visibility: 'private' })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'playlist', target: playlist.body.id })
      .expect(201);

    const info = await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(info.body.playlist.name).toBe('分享歌单');
    expect(info.body.tracks).toEqual([]);
  });

  it('分享文件：密码解锁后可列目录和下载', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'secret' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/secret', name: 'inside.txt', content: 'inside secret' })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/secret', password: 'file-pass' })
      .expect(201);

    const denied = await request(app).get(`/api/public/shares/${share.body.token}/download`).query({
      path: 'inside.txt',
    });
    expect(denied.status).toBe(401);

    const visitor = request.agent(app);
    await visitor
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'file-pass' })
      .expect(200);

    const info = await visitor.get(`/api/public/shares/${share.body.token}`).expect(200);
    expect(info.body.entries.map((item: { name: string }) => item.name)).toContain('inside.txt');

    const file = await visitor
      .get(`/api/public/shares/${share.body.token}/download`)
      .query({ path: 'inside.txt' })
      .expect(200);
    expect(file.text).toBe('inside secret');
  });

  it('登录用户输入密码解锁目录分享不会把用户 ID 当作分页游标', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'authed-dir-share' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/authed-dir-share', name: 'hello.txt', content: 'hello' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/authed-dir-share', password: 'dir-pass' })
      .expect(201);

    const unlocked = await alice
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'dir-pass' })
      .expect(200);
    expect(unlocked.body.entries.map((item: { name: string }) => item.name)).toContain('hello.txt');
  });

  it('无密码文件分享可作为公开直链（CORS + 可缓存）', async () => {
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/secret/inside.txt', expiresHours: null })
      .expect(201);
    expect(share.body.hasPassword).toBe(false);

    const direct = await request(app)
      .get(`/api/public/shares/${share.body.token}/download`)
      .expect(200);
    expect(direct.text).toBe('inside secret');
    expect(direct.headers['access-control-allow-origin']).toBe('*');
    expect(direct.headers['cross-origin-resource-policy']).toBe('cross-origin');
    expect(direct.headers['cache-control']).toContain('public');

    const locked = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/secret/inside.txt', password: 'file-pass-2' })
      .expect(201);
    const denied = await request(app).get(`/api/public/shares/${locked.body.token}/download`);
    expect(denied.status).toBe(401);
    expect(denied.headers['access-control-allow-origin']).toBeUndefined();
  });

  it('公开接口：随机壁纸与 API Key', async () => {
    await admin
      .post('/api/wallpapers/upload')
      .field('title', '公开壁纸')
      .field('visibility', 'public')
      .attach('file', PNG, { filename: 'wall.png', contentType: 'image/png' })
      .expect(201);

    const rotated = await admin.post('/api/admin/public-api/rotate').expect(200);
    const token = rotated.body.token as string;

    await admin
      .put('/api/admin/config')
      .send({ publicApi: { enabled: true, allowAnonymous: false } })
      .expect(200);

    const denied = await request(app).get('/api/public/wallpapers/random');
    expect(denied.status).toBe(401);

    // 默认直接返回图片文件，`<img src>` 拿来就能用
    const direct = await request(app)
      .get('/api/public/wallpapers/random')
      .set('X-API-Key', token)
      .expect(200);
    expect(direct.headers['content-type']).toContain('image/');
    expect(direct.headers['cache-control']).toBe('no-store');
    // 公开接口常被外部站点直接引用，不能被 CORP: same-origin 拦掉
    expect(direct.headers['access-control-allow-origin']).toBe('*');
    expect(direct.headers['cross-origin-resource-policy']).toBe('cross-origin');

    const random = await request(app)
      .get('/api/public/wallpapers/random')
      .query({ format: 'json' })
      .set('Authorization', `Bearer ${token}`)
      .expect(200);
    expect(random.body.title).toBe('公开壁纸');
    expect(random.body.url).toContain('/api/public/wallpapers/');
    // 公开接口常被外部站点直接引用，不能被 CORP: same-origin 拦掉
    expect(random.headers['access-control-allow-origin']).toBe('*');
    expect(random.headers['cross-origin-resource-policy']).toBe('cross-origin');

    const image = await request(app).get(random.body.url).set('X-API-Key', token).expect(200);
    expect(image.headers['content-type']).toContain('image/');
    expect(image.headers['cross-origin-resource-policy']).toBe('cross-origin');

    // 关闭接口后匿名也不会暴露
    await admin
      .put('/api/admin/config')
      .send({ publicApi: { enabled: false } })
      .expect(200);
    expect((await request(app).get('/api/public/wallpapers/random')).status).toBe(404);
  });

  it('列表：服务端分页、筛选与月度统计', async () => {
    const base = await admin.get('/api/shares').query({ page: 1, pageSize: 20 }).expect(200);
    expect(base.body.page).toBe(1);
    expect(base.body.pageSize).toBe(20);
    expect(base.body.monthly.limit).toBe(100);

    const note = await admin
      .post('/api/notes')
      .send({ title: '分页笔记', content: '分页测试' })
      .expect(201);
    const ids: string[] = [];
    for (let index = 0; index < 3; index += 1) {
      const share = await admin
        .post('/api/shares')
        .send({ kind: 'note', target: note.body.id })
        .expect(201);
      ids.push(share.body.id);
    }

    const first = await admin.get('/api/shares').query({ page: 1, pageSize: 2 }).expect(200);
    expect(first.body.items).toHaveLength(2);
    expect(first.body.total).toBe(base.body.total + 3);
    expect(first.body.monthly.used).toBe(base.body.monthly.used + 3);

    const second = await admin.get('/api/shares').query({ page: 2, pageSize: 2 }).expect(200);
    expect(second.body.items).toHaveLength(2);
    expect(second.body.page).toBe(2);

    const cursorFirst = await admin.get('/api/shares').query({ limit: 2 }).expect(200);
    expect(cursorFirst.body.nextCursor).toBeTruthy();
    const cursorSecond = await admin
      .get('/api/shares')
      .query({ limit: 2, cursor: cursorFirst.body.nextCursor })
      .expect(200);
    expect(
      new Set(
        [...cursorFirst.body.items, ...cursorSecond.body.items].map(
          (item: { id: string }) => item.id,
        ),
      ).size,
    ).toBe(4);
    await admin.get('/api/shares').query({ cursor: 'broken' }).expect(400);

    const filtered = await admin
      .get('/api/shares')
      .query({ kind: 'note', page: 1, pageSize: 100 })
      .expect(200);
    expect(filtered.body.items.every((item: { kind: string }) => item.kind === 'note')).toBe(true);

    // kinds 支持合并筛选：笔记分类和普通笔记放到同一个标签页
    const mergedNotes = await admin
      .get('/api/shares')
      .query({ kinds: 'note,notebook', page: 1, pageSize: 100 })
      .expect(200);
    expect(
      mergedNotes.body.items.every(
        (item: { kind: string }) => item.kind === 'note' || item.kind === 'notebook',
      ),
    ).toBe(true);

    await admin
      .get('/api/shares')
      .query({ kinds: 'note,unknown', page: 1, pageSize: 20 })
      .expect(400);

    // kind=file 同时包含文件和文件夹，不应该出现笔记
    const files = await admin
      .get('/api/shares')
      .query({ kind: 'file', page: 1, pageSize: 100 })
      .expect(200);
    expect(
      files.body.items.every(
        (item: { kind: string }) => item.kind === 'file' || item.kind === 'dir',
      ),
    ).toBe(true);

    await admin.delete('/api/shares/batch').send({ ids }).expect(200);
  });

  it('月度上限：达到后拒绝创建，0 表示不限制', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '限额笔记', content: '限额测试' })
      .expect(201);

    await admin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 1 } })
      .expect(200);
    const rejected = await admin.post('/api/shares').send({ kind: 'note', target: note.body.id });
    expect(rejected.status).toBe(400);
    expect(rejected.body.detail).toContain('本月最多创建');

    await admin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 0 } })
      .expect(200);
    const allowed = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    await admin.delete(`/api/shares/${allowed.body.id}`).expect(204);

    await admin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 100 } })
      .expect(200);
  });

  it('撤销分享不会释放当月配额', async () => {
    const quotaUser = request.agent(app);
    await quotaUser
      .post('/api/auth/register')
      .send({ username: 'quota_user', password: 'quota-pass-123' })
      .expect(201);

    const note = await quotaUser
      .post('/api/notes')
      .send({ title: '配额笔记', content: '配额测试' })
      .expect(201);

    await admin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 1 } })
      .expect(200);

    const first = await quotaUser
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    await quotaUser.delete(`/api/shares/${first.body.id}`).expect(204);

    const second = await quotaUser.post('/api/shares').send({ kind: 'note', target: note.body.id });
    expect(second.status).toBe(400);
    expect(second.body.detail).toContain('本月最多创建');

    await admin
      .put('/api/admin/config')
      .send({ shares: { monthlyLimit: 100 } })
      .expect(200);
  });

  it('停用用户后公开分享不可访问，启用后恢复', async () => {
    const disabledUser = request.agent(app);
    await disabledUser
      .post('/api/auth/register')
      .send({ username: 'disabled_share_user', password: 'disabled-pass-123' })
      .expect(201);
    const me = await disabledUser.get('/api/users/me').expect(200);
    const note = await disabledUser
      .post('/api/notes')
      .send({ title: '停用分享笔记', content: '停用测试' })
      .expect(201);
    const share = await disabledUser
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);

    await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
    await admin
      .patch(`/api/admin/users/${me.body.id}/status`)
      .send({ status: 'disabled' })
      .expect(200);
    await request(app).get(`/api/public/shares/${share.body.token}`).expect(404);

    await admin
      .patch(`/api/admin/users/${me.body.id}/status`)
      .send({ status: 'active' })
      .expect(200);
    await request(app).get(`/api/public/shares/${share.body.token}`).expect(200);
  });

  it('编辑分享：有效期、密码与权限', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '可编辑笔记', content: '编辑测试' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, expiresHours: 24 })
      .expect(201);
    const before = share.body.expiresAt as number;

    const updated = await admin
      .patch(`/api/shares/${share.body.id}`)
      .send({ expiresHours: 48, password: 'new-pass' })
      .expect(200);
    expect(updated.body.hasPassword).toBe(true);
    expect(updated.body.expiresAt).toBeGreaterThan(before);

    const wrong = await request(app)
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'wrong-pass' });
    expect(wrong.status).toBe(401);
    await request(app)
      .post(`/api/public/shares/${share.body.token}/unlock`)
      .send({ password: 'new-pass' })
      .expect(200);

    const cleared = await admin
      .patch(`/api/shares/${share.body.id}`)
      .send({ password: '', expiresHours: null })
      .expect(200);
    expect(cleared.body.hasPassword).toBe(false);
    expect(cleared.body.expiresAt).toBeNull();

    const forbidden = await alice.patch(`/api/shares/${share.body.id}`).send({ expiresHours: 1 });
    expect(forbidden.status).toBe(404);
  });

  it('批量取消：只删除自己的分享', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '批量笔记', content: '批量测试' })
      .expect(201);
    const first = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    const second = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);

    const aliceNote = await alice
      .post('/api/notes')
      .send({ title: '别人的笔记', content: '不能被删除' })
      .expect(201);
    const aliceShare = await alice
      .post('/api/shares')
      .send({ kind: 'note', target: aliceNote.body.id })
      .expect(201);

    const result = await admin
      .delete('/api/shares/batch')
      .send({ ids: [first.body.id, second.body.id, aliceShare.body.id] })
      .expect(200);
    expect(result.body.revoked).toBe(2);

    expect((await request(app).get(`/api/public/shares/${first.body.token}`)).status).toBe(404);
    expect((await request(app).get(`/api/public/shares/${aliceShare.body.token}`)).status).toBe(
      200,
    );
  });

  it('文件或目录改名后自动撤销旧路径的分享', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'revoke-dir' }).expect(201);
    await admin.post('/api/files/dir').send({ path: '/revoke-dir', name: 'sub' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/revoke-dir/sub', name: 'a.txt', content: 'a' })
      .expect(201);

    const dirShare = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/revoke-dir' })
      .expect(201);
    const fileShare = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/revoke-dir/sub/a.txt' })
      .expect(201);

    await admin
      .patch('/api/files/rename')
      .send({ path: '/revoke-dir/sub/a.txt', name: 'b.txt' })
      .expect(200);
    expect((await request(app).get(`/api/public/shares/${fileShare.body.token}`)).status).toBe(404);
    // 目录本身没改名，目录分享仍然有效
    expect((await request(app).get(`/api/public/shares/${dirShare.body.token}`)).status).toBe(200);

    await admin
      .patch('/api/files/rename')
      .send({ path: '/revoke-dir', name: 'revoke-dir2' })
      .expect(200);
    expect((await request(app).get(`/api/public/shares/${dirShare.body.token}`)).status).toBe(404);

    const list = await admin.get('/api/shares').query({ kind: 'file', pageSize: 100 }).expect(200);
    const ids = list.body.items.map((item: { id: string }) => item.id);
    expect(ids).not.toContain(fileShare.body.id);
    expect(ids).not.toContain(dirShare.body.id);
  });

  it('覆盖已有文件时撤销目标路径的分享', async () => {
    await admin.post('/api/files/dir').send({ path: '/', name: 'ow-share-src' }).expect(201);
    await admin.post('/api/files/dir').send({ path: '/', name: 'ow-share-dst' }).expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/ow-share-src', name: 'same.txt', content: 'new content' })
      .expect(201);
    await admin
      .post('/api/files/file')
      .send({ path: '/ow-share-dst', name: 'same.txt', content: 'old content' })
      .expect(201);

    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/ow-share-dst/same.txt' })
      .expect(201);
    expect((await request(app).get(`/api/public/shares/${share.body.token}`)).status).toBe(200);

    const copied = await admin
      .post('/api/files/copy')
      .send({ paths: ['/ow-share-src/same.txt'], to: '/ow-share-dst', conflict: 'overwrite' })
      .expect(202);
    for (let attempt = 0; attempt < 200; attempt += 1) {
      const task = await admin.get(`/api/tasks/${copied.body.task.id}`).expect(200);
      if (task.body.status !== 'queued' && task.body.status !== 'running') {
        expect(task.body.status).toBe('done');
        break;
      }
      await new Promise((resolve) => setTimeout(resolve, 20));
    }

    expect((await request(app).get(`/api/public/shares/${share.body.token}`)).status).toBe(404);
  });

  it('删除父笔记或笔记分类时撤销子树内笔记分享', async () => {
    const parent = await admin
      .post('/api/notes')
      .send({ title: '分享父笔记', content: '父' })
      .expect(201);
    const child = await admin
      .post('/api/notes')
      .send({ title: '分享子笔记', content: '子', parentNoteId: parent.body.id })
      .expect(201);
    const childShare = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: child.body.id })
      .expect(201);
    await admin.delete(`/api/notes/${parent.body.id}`).expect(204);
    expect((await request(app).get(`/api/public/shares/${childShare.body.token}`)).status).toBe(
      404,
    );

    const folder = await admin.post('/api/notebooks').send({ name: '分享分类' }).expect(201);
    const note = await admin
      .post('/api/notes')
      .send({ title: '分类内笔记', content: '内容', notebookId: folder.body.id })
      .expect(201);
    const noteShare = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id })
      .expect(201);
    const notebookShare = await admin
      .post('/api/shares')
      .send({ kind: 'notebook', target: folder.body.id })
      .expect(201);
    await admin.delete(`/api/notebooks/${folder.body.id}`).expect(204);
    expect((await request(app).get(`/api/public/shares/${noteShare.body.token}`)).status).toBe(404);
    expect((await request(app).get(`/api/public/shares/${notebookShare.body.token}`)).status).toBe(
      404,
    );
  });

  it('分享有效期不能超过系统上限，且拒绝分享根目录', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '有效期上限', content: '内容' })
      .expect(201);
    await admin
      .put('/api/admin/config')
      .send({ limits: { shares: { maxExpireDays: 1 } } })
      .expect(200);
    const rejected = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, expiresHours: 48 });
    expect(rejected.status).toBe(400);
    const ok = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, expiresHours: 24 })
      .expect(201);
    const limits = await admin.get('/api/shares/limits').expect(200);
    expect(limits.body.maxExpireDays).toBe(1);
    await admin.delete(`/api/shares/${ok.body.id}`).expect(204);
    await admin
      .put('/api/admin/config')
      .send({ limits: { shares: { maxExpireDays: 365 } } })
      .expect(200);

    const root = await admin.post('/api/shares').send({ kind: 'file', target: '/' });
    expect(root.status).toBe(400);
  });

  it('密码分享支持通过请求头访问下载接口', async () => {
    await admin
      .post('/api/files/file')
      .send({ path: '/', name: 'header-pass.txt', content: 'header' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'file', target: '/header-pass.txt', password: 'header-pass' })
      .expect(201);
    const ok = await request(app)
      .get(`/api/public/shares/${share.body.token}/download`)
      .set('x-share-password', 'header-pass')
      .expect(200);
    expect(ok.text).toBe('header');
    const bad = await request(app)
      .get(`/api/public/shares/${share.body.token}/download`)
      .set('x-share-password', 'wrong');
    expect(bad.status).toBe(401);
  });

  it('保存单个书签与书签分组时保留来源图标', async () => {
    const iconUpload = await admin
      .post('/api/bookmarks/icon')
      .send({
        data: Buffer.concat([PNG, Buffer.from('share-icon')]).toString('base64'),
        mime: 'image/png',
      })
      .expect(201);
    const icon = iconUpload.body.file as string;
    const group = await admin.post('/api/bookmark-groups').send({ name: '图标分享组' }).expect(201);
    const sourceBookmark = await admin
      .post('/api/bookmarks')
      .send({
        title: '带图标书签',
        url: 'https://icon-share.example.com/',
        groupId: group.body.id,
        icon,
      })
      .expect(201);
    expect(sourceBookmark.body.icon).toBe(icon);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'bookmark_group', target: group.body.id })
      .expect(201);

    const savedSingle = await alice
      .post(`/api/public/shares/${share.body.token}/save`)
      .send({ bookmarkId: sourceBookmark.body.id })
      .expect(200);
    expect(savedSingle.body.bookmark.icon).toBe(icon);

    const savedGroup = await alice.post(`/api/public/shares/${share.body.token}/save`).expect(200);
    expect(savedGroup.body.bookmarks).toBe(1);
    const aliceBookmarks = await alice
      .get('/api/bookmarks/list')
      .query({ scope: 'all', page: 1, pageSize: 100 })
      .expect(200);
    const copied = aliceBookmarks.body.items.find(
      (item: { title: string }) => item.title === '带图标书签',
    );
    expect(copied?.icon).toBe(icon);
  });

  it('保存单曲到无效目标歌单失败时不会先把歌曲复制进音乐库', async () => {
    const playlist = await admin
      .post('/api/music/playlists')
      .send({ name: '源歌单', visibility: 'private' })
      .expect(201);
    const uploaded = await admin
      .post('/api/music/upload')
      .field('playlistId', playlist.body.id)
      .attach('file', wavBuffer(1), { filename: 'share-track.wav', contentType: 'audio/wav' })
      .expect(201);
    const share = await admin
      .post('/api/shares')
      .send({ kind: 'playlist', target: playlist.body.id, allowPrivateTracks: true })
      .expect(201);

    const before = await alice.get('/api/music/tracks').query({ scope: 'mine' }).expect(200);
    const failed = await alice
      .post(`/api/public/shares/${share.body.token}/save`)
      .send({ trackId: uploaded.body.id, playlistId: '01ARZ3NDEKTSV4RRFFQ69G5FAV' });
    expect(failed.status).toBe(404);
    const after = await alice.get('/api/music/tracks').query({ scope: 'mine' }).expect(200);
    expect(after.body.items.length).toBe(before.body.items.length);
  });

  it('有效期上限跟随配置支持超过 365 天', async () => {
    const note = await admin
      .post('/api/notes')
      .send({ title: '长有效期', content: '内容' })
      .expect(201);
    await admin
      .put('/api/admin/config')
      .send({ limits: { shares: { maxExpireDays: 400 } } })
      .expect(200);
    const created = await admin
      .post('/api/shares')
      .send({ kind: 'note', target: note.body.id, expiresHours: 400 * 24 })
      .expect(201);
    await admin.delete(`/api/shares/${created.body.id}`).expect(204);
    await admin
      .put('/api/admin/config')
      .send({ limits: { shares: { maxExpireDays: 365 } } })
      .expect(200);
  });
});
