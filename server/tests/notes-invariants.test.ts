import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { Open } from 'unzipper';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'notes-pass-123';

let app: Express;
let dataDir: string;
let admin: ReturnType<typeof request.agent>;
let alice: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-notes-invariants-'));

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

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

describe('笔记不变量与权限回归', () => {
  it('只改 notebookId 时子笔记脱离旧父笔记，避免父子跨分类', async () => {
    const folderA = await admin.post('/api/notebooks').send({ name: '分类 A' }).expect(201);
    const folderB = await admin.post('/api/notebooks').send({ name: '分类 B' }).expect(201);
    const parent = await admin
      .post('/api/notes')
      .send({ title: '父笔记', content: 'p', notebookId: folderA.body.id })
      .expect(201);
    const child = await admin
      .post('/api/notes')
      .send({ title: '子笔记', content: 'c', parentNoteId: parent.body.id })
      .expect(201);
    expect(child.body.notebookId).toBe(folderA.body.id);
    expect(child.body.parentNoteId).toBe(parent.body.id);

    const updated = await admin
      .patch(`/api/notes/${child.body.id}`)
      .send({ notebookId: folderB.body.id })
      .expect(200);
    expect(updated.body.notebookId).toBe(folderB.body.id);
    expect(updated.body.parentNoteId).toBeNull();

    const tree = await admin.get('/api/notes/tree').expect(200);
    const node = tree.body.notes.find((item: { id: string }) => item.id === child.body.id);
    expect(node.notebookId).toBe(folderB.body.id);
    expect(node.parentNoteId).toBeNull();
  });

  it('草稿保留标签中的空格和 baseUpdatedAt，旧基准保存返回冲突', async () => {
    const created = await admin
      .post('/api/notes')
      .send({ title: '草稿基准', content: '第一版' })
      .expect(201);
    const id = created.body.id as string;
    const baseUpdatedAt = created.body.updatedAt as number;

    await admin
      .put(`/api/notes/${id}/draft`)
      .send({
        title: '草稿标题',
        content: '草稿正文',
        tags: ['含 空格'],
        baseUpdatedAt,
      })
      .expect(200);

    const draft = await admin.get(`/api/notes/${id}/draft`).expect(200);
    expect(draft.body.tags).toEqual(['含 空格']);
    expect(draft.body.baseUpdatedAt).toBe(baseUpdatedAt);

    await sleep(5);
    const serverSaved = await admin
      .patch(`/api/notes/${id}`)
      .send({ content: '服务端更新' })
      .expect(200);
    expect(serverSaved.body.updatedAt).toBeGreaterThan(baseUpdatedAt);

    const conflict = await admin
      .patch(`/api/notes/${id}`)
      .send({ content: '用旧基准保存', baseUpdatedAt })
      .expect(409);
    expect(conflict.body.code).toBe('NOTE_CONFLICT');

    const saved = await admin
      .patch(`/api/notes/${id}`)
      .send({ content: '用新基准保存', baseUpdatedAt: serverSaved.body.updatedAt })
      .expect(200);
    expect(saved.body.content).toBe('用新基准保存');
    const draftAfter = await admin.get(`/api/notes/${id}/draft`).expect(200);
    expect(draftAfter.body).toBeNull();
  });

  it('删除父笔记会清理整棵子树的草稿，但保留历史版本供恢复后查看', async () => {
    const parent = await admin
      .post('/api/notes')
      .send({ title: '历史父笔记', content: '初稿内容' })
      .expect(201);
    const parentId = parent.body.id as string;
    await sleep(5);
    await admin.patch(`/api/notes/${parentId}`).send({ content: '第二版内容' }).expect(200);

    const child = await admin
      .post('/api/notes')
      .send({ title: '历史子笔记', content: '', parentNoteId: parentId })
      .expect(201);
    const childId = child.body.id as string;

    await admin
      .put(`/api/notes/${parentId}/draft`)
      .send({ title: '父草稿', content: '父草稿正文', tags: [] })
      .expect(200);
    await admin
      .put(`/api/notes/${childId}/draft`)
      .send({ title: '子草稿', content: '子草稿正文', tags: [] })
      .expect(200);
    expect((await admin.get(`/api/notes/${childId}/draft`).expect(200)).body.content).toBe(
      '子草稿正文',
    );

    await admin.delete(`/api/notes/${parentId}`).expect(204);
    await admin.post('/api/notes/trash/restore').send({ id: parentId }).expect(200);

    const parentDraft = await admin.get(`/api/notes/${parentId}/draft`).expect(200);
    const childDraft = await admin.get(`/api/notes/${childId}/draft`).expect(200);
    expect(parentDraft.body).toBeNull();
    expect(childDraft.body).toBeNull();

    const revisions = await admin.get(`/api/notes/${parentId}/revisions`).expect(200);
    expect(revisions.body.items.length).toBeGreaterThanOrEqual(1);
    const revision = await admin
      .get(`/api/notes/revisions/${revisions.body.items[0].id}`)
      .expect(200);
    expect(revision.body.content).toBe('初稿内容');
  });

  it('恢复回收站笔记/分类前校验数量与层级上限，批量恢复跳过超限项', async () => {
    const anchor = await admin
      .post('/api/notes')
      .send({ title: '恢复上限锚点', content: '' })
      .expect(201);
    const trashedNote = await admin
      .post('/api/notes')
      .send({ title: '待恢复笔记', content: '' })
      .expect(201);
    const trashedNoteId = trashedNote.body.id as string;
    await admin.delete(`/api/notes/${trashedNoteId}`).expect(204);

    const folderRoot = await admin.post('/api/notebooks').send({ name: '待恢复分类' }).expect(201);
    await admin
      .post('/api/notebooks')
      .send({ name: '待恢复子分类', parentId: folderRoot.body.id })
      .expect(201);
    const folderRootId = folderRoot.body.id as string;
    await admin.delete(`/api/notebooks/${folderRootId}`).expect(204);

    try {
      await admin
        .put('/api/admin/config')
        .send({ limits: { notes: { direct: 1, depth: 1 } } })
        .expect(200);

      const noteDenied = await admin.post('/api/notes/trash/restore').send({ id: trashedNoteId });
      expect(noteDenied.status).toBe(400);
      expect(noteDenied.body.detail).toContain('上限');

      const folderDenied = await admin
        .post('/api/notebooks/restore-batch')
        .send({ ids: [folderRootId] })
        .expect(200);
      expect(folderDenied.body.restored).toBe(0);
      expect(folderDenied.body.skipped).toBe(1);

      const batch = await admin
        .post('/api/notes/trash/restore-batch')
        .send({ ids: [trashedNoteId] })
        .expect(200);
      expect(batch.body.restored).toBe(0);
      expect(batch.body.skipped).toBe(1);
    } finally {
      await admin
        .put('/api/admin/config')
        .send({ limits: { notes: { direct: 1000, depth: 8 } } })
        .expect(200);
    }

    await admin.post('/api/notes/trash/restore').send({ id: trashedNoteId }).expect(200);
    await admin
      .post('/api/notebooks/restore-batch')
      .send({ ids: [folderRootId] })
      .expect(200);
    const restoredAnchor = await admin.get(`/api/notes/${anchor.body.id}`).expect(200);
    expect(restoredAnchor.body.content).toBe('');
    const restoredNote = await admin.get(`/api/notes/${trashedNoteId}`).expect(200);
    expect(restoredNote.body.title).toBe('待恢复笔记');
  });

  it('跨用户访问笔记、草稿、历史和分类一律 404，批量操作不生效', async () => {
    const folder = await admin.post('/api/notebooks').send({ name: '管理员分类' }).expect(201);
    const note = await admin
      .post('/api/notes')
      .send({ title: '管理员笔记', content: '管理员内容', notebookId: folder.body.id })
      .expect(201);
    const noteId = note.body.id as string;
    await sleep(5);
    await admin.patch(`/api/notes/${noteId}`).send({ content: '管理员第二版' }).expect(200);
    const adminRevisions = await admin.get(`/api/notes/${noteId}/revisions`).expect(200);
    const revisionId = adminRevisions.body.items[0].id as string;

    await admin
      .put(`/api/notes/${noteId}/draft`)
      .send({ title: '管理员草稿', content: '管理员草稿正文', tags: [] })
      .expect(200);

    expect((await alice.get(`/api/notes/${noteId}`)).status).toBe(404);
    expect((await alice.patch(`/api/notes/${noteId}`).send({ content: '越权修改' })).status).toBe(
      404,
    );
    expect((await alice.delete(`/api/notes/${noteId}`)).status).toBe(404);
    expect((await alice.get(`/api/notes/${noteId}/draft`)).status).toBe(404);
    expect(
      (await alice.put(`/api/notes/${noteId}/draft`).send({ title: 'x', content: 'x', tags: [] }))
        .status,
    ).toBe(404);
    expect((await alice.get(`/api/notes/${noteId}/revisions`)).status).toBe(404);
    expect((await alice.get(`/api/notes/revisions/${revisionId}`)).status).toBe(404);
    expect(
      (await alice.patch(`/api/notebooks/${folder.body.id}`).send({ name: '越权' })).status,
    ).toBe(404);
    expect(
      (await alice.patch(`/api/notebooks/${folder.body.id}/position`).send({ parentId: null }))
        .status,
    ).toBe(404);
    expect((await alice.delete(`/api/notebooks/${folder.body.id}`)).status).toBe(404);

    await alice.delete(`/api/notes/${noteId}/draft`).expect(204);
    const adminDraft = await admin.get(`/api/notes/${noteId}/draft`).expect(200);
    expect(adminDraft.body.content).toBe('管理员草稿正文');

    const moved = await alice
      .post('/api/notes/batch/move')
      .send({ ids: [noteId], notebookId: null })
      .expect(200);
    expect(moved.body.moved).toBe(0);

    await admin.delete(`/api/notes/${noteId}`).expect(204);
    expect((await alice.post('/api/notes/trash/restore').send({ id: noteId })).status).toBe(404);
    expect((await admin.get(`/api/notes/${noteId}`)).status).toBe(404);
    await admin.post('/api/notes/trash/restore').send({ id: noteId }).expect(200);

    const after = await admin.get(`/api/notes/${noteId}`).expect(200);
    expect(after.body.content).toBe('管理员第二版');
  });

  it('清空回收站会连同已删分类及分类里的活跃笔记一起清除', async () => {
    const folder = await admin.post('/api/notebooks').send({ name: '清空回收站分类' }).expect(201);
    const folderNote = await admin
      .post('/api/notes')
      .send({ title: '分类内活跃笔记', content: 'inside', notebookId: folder.body.id })
      .expect(201);
    await admin.delete(`/api/notebooks/${folder.body.id}`).expect(204);

    const trashed = await admin
      .post('/api/notes')
      .send({ title: '普通回收站笔记', content: 'trash' })
      .expect(201);
    await admin.delete(`/api/notes/${trashed.body.id}`).expect(204);

    const emptied = await admin.delete('/api/notes/trash').expect(200);
    expect(emptied.body.removed).toBeGreaterThanOrEqual(2);

    const trash = await admin.get('/api/notes/trash').expect(200);
    expect(trash.body.items).toHaveLength(0);
    expect(trash.body.total).toBe(0);

    const tree = await admin.get('/api/notes/tree').expect(200);
    expect(tree.body.folders.some((item: { id: string }) => item.id === folder.body.id)).toBe(
      false,
    );
    expect(tree.body.notes.some((item: { id: string }) => item.id === folderNote.body.id)).toBe(
      false,
    );
    expect(tree.body.notes.some((item: { id: string }) => item.id === trashed.body.id)).toBe(false);
  });

  it('按 ids 导出只包含选中的笔记', async () => {
    const selected = await admin
      .post('/api/notes')
      .send({ title: '选中导出笔记', content: 'selected body' })
      .expect(201);
    await admin
      .post('/api/notes')
      .send({ title: '未选中导出笔记', content: 'other body' })
      .expect(201);

    const res = await admin
      .post('/api/notes/export')
      .send({ ids: [selected.body.id] })
      .buffer(true)
      .parse((stream, callback) => {
        const chunks: Buffer[] = [];
        stream.on('data', (chunk: Buffer) => chunks.push(chunk));
        stream.on('end', () => callback(null, Buffer.concat(chunks)));
      });
    expect(res.status).toBe(200);
    const archive = await Open.buffer(res.body as Buffer);
    expect(archive.files).toHaveLength(1);
    expect(archive.files[0]?.path).toContain('选中导出笔记');
    const content = (await archive.files[0]!.buffer()).toString('utf8');
    expect(content).toContain('selected body');
    expect(content).not.toContain('other body');
  });

  it('统计接口只算活跃笔记和未删除分类，回收站按删除根计数', async () => {
    await request(app).get('/api/notes/stats').expect(401);

    const initial = await alice.get('/api/notes/stats').expect(200);
    expect(initial.body).toEqual({ notes: 0, folders: 0, trashed: 0 });

    const folderA = await alice.post('/api/notebooks').send({ name: '统计分类 A' }).expect(201);
    await alice.post('/api/notebooks').send({ name: '统计分类 B' }).expect(201);
    const parent = await alice
      .post('/api/notes')
      .send({ title: '统计父笔记', content: '', notebookId: folderA.body.id })
      .expect(201);
    const child = await alice
      .post('/api/notes')
      .send({ title: '统计子笔记', content: '', parentNoteId: parent.body.id })
      .expect(201);
    await alice.post('/api/notes').send({ title: '未分类笔记', content: '' }).expect(201);

    // 子笔记虽挂在父笔记下，也计入活跃总数
    expect((await alice.get('/api/notes/stats').expect(200)).body).toEqual({
      notes: 3,
      folders: 2,
      trashed: 0,
    });

    await alice.delete(`/api/notes/${child.body.id}`).expect(204);
    expect((await alice.get('/api/notes/stats').expect(200)).body).toEqual({
      notes: 2,
      folders: 2,
      trashed: 1,
    });

    // 删除分类：分类里的活跃笔记不再可见，分类和已删笔记各算一个回收站根
    await alice.delete(`/api/notebooks/${folderA.body.id}`).expect(204);
    expect((await alice.get('/api/notes/stats').expect(200)).body).toEqual({
      notes: 1,
      folders: 1,
      trashed: 2,
    });

    await alice
      .post('/api/notebooks/restore-batch')
      .send({ ids: [folderA.body.id] })
      .expect(200);
    expect((await alice.get('/api/notes/stats').expect(200)).body).toEqual({
      notes: 2,
      folders: 2,
      trashed: 1,
    });

    await alice
      .post('/api/notes/trash/purge')
      .send({ ids: [child.body.id] })
      .expect(200);
    expect((await alice.get('/api/notes/stats').expect(200)).body).toEqual({
      notes: 2,
      folders: 2,
      trashed: 0,
    });

    // 别的用户的分类和笔记不影响 alice 的统计
    const adminStats = await admin.get('/api/notes/stats').expect(200);
    expect(adminStats.body.notes).toBeGreaterThan(2);
  });
});
