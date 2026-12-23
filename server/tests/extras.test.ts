import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

const PASSWORD = 'extras-pass-123';
const PEER_PASSWORD = 'extras-peer-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;
let peerAgent: ReturnType<typeof request.agent>;
let adminId = '';

function libraryFile(hash: string): string {
  return join(
    dataDir,
    '.h_config',
    'library',
    hash.slice(0, 2),
    hash.slice(2, 4),
    hash.slice(4, 6),
    hash,
  );
}

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-extras-'));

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
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  userRepo.create({
    id: ulid(),
    username: 'peer2',
    displayName: '隔离用户',
    passwordHash: await hashPassword(PEER_PASSWORD),
    role: 'member',
  });

  peerAgent = request.agent(app);
  await peerAgent.post('/api/auth/login').send({ username: 'peer2', password: PEER_PASSWORD });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('待办', () => {
  it('创建待办、完成、编辑、删除', async () => {
    const created = await agent
      .post('/api/reminders')
      .send({ title: '写测试', note: '备注', dueAt: Date.now() + 3_600_000 });

    expect(created.status).toBe(201);
    expect(created.body.doneAt).toBeNull();
    expect(created.body).not.toHaveProperty('kind');
    const id = created.body.id as string;

    const toggled = await agent.post(`/api/reminders/${id}/toggle`);
    expect(toggled.status).toBe(200);
    expect(toggled.body.doneAt).toBeTypeOf('number');

    const edited = await agent
      .patch(`/api/reminders/${id}`)
      .send({ title: '写更多测试', pinned: true, note: '' });

    expect(edited.status).toBe(200);
    expect(edited.body.title).toBe('写更多测试');
    expect(edited.body.pinned).toBe(true);

    const pendingList = await agent.get('/api/reminders?scope=pending');
    expect(pendingList.body.items).toHaveLength(0);

    const doneList = await agent.get('/api/reminders?scope=done');
    expect(doneList.body.items).toHaveLength(1);

    await agent.delete(`/api/reminders/${id}`).expect(204);
    expect((await agent.get('/api/reminders?scope=pending')).body.items).toHaveLength(0);
    expect((await agent.get('/api/reminders?scope=done')).body.items).toHaveLength(0);
  });

  it('没有时间的待办也可以创建和完成', async () => {
    const created = await agent.post('/api/reminders').send({ title: '没有时间' });
    expect(created.status).toBe(201);
    expect(created.body.dueAt).toBeNull();

    const done = await agent.post(`/api/reminders/${created.body.id}/toggle`);
    expect(done.status).toBe(200);
    expect(done.body.doneAt).toBeTypeOf('number');

    await agent.delete(`/api/reminders/${created.body.id}`).expect(204);
  });

  it('摘要区分无期限与快到期待办', async () => {
    const created: string[] = [];
    const plain = await agent.post('/api/reminders').send({ title: '摘要-无期限' });
    const soon = await agent
      .post('/api/reminders')
      .send({ title: '摘要-快到期', dueAt: Date.now() + 3_600_000 });
    const later = await agent
      .post('/api/reminders')
      .send({ title: '摘要-还早', dueAt: Date.now() + 7 * 86_400_000 });
    created.push(plain.body.id as string, soon.body.id as string, later.body.id as string);

    const summary = await agent.get('/api/reminders/summary');
    expect(summary.body.pendingPlain).toBeGreaterThanOrEqual(1);
    expect(summary.body.pendingSoon).toBeGreaterThanOrEqual(1);
    // 7 天后的待办不算快到期，两个数量不应相等
    expect(summary.body.pendingDue).toBeGreaterThanOrEqual(summary.body.pendingSoon + 1);

    for (const id of created) {
      await agent.delete(`/api/reminders/${id}`).expect(204);
    }
  });

  it('到点会写入通知，重复调度不会重复发送', async () => {
    const created = await agent
      .post('/api/reminders')
      .send({ title: '到点提醒', dueAt: Date.now() - 1000 });

    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    expect(processDueReminders()).toBeGreaterThanOrEqual(1);
    expect(processDueReminders()).toBe(0);

    const notices = await agent.get('/api/notifications');
    const reminder = notices.body.items.find(
      (item: { kind: string; refId: string }) =>
        item.kind === 'reminder' && item.refId === created.body.id,
    );
    expect(reminder).toBeTruthy();
    expect(reminder.title).toBe('到点提醒');

    await agent.delete(`/api/reminders/${created.body.id}`).expect(204);
    await agent.delete('/api/notifications').expect(204);
  });

  it('不同用户的提醒互相隔离', async () => {
    const list = await peerAgent.get('/api/reminders?scope=pending');
    expect(list.body.items).toHaveLength(0);
    expect((await peerAgent.get('/api/reminders?scope=done')).body.items).toHaveLength(0);

    const created = await agent
      .post('/api/reminders')
      .send({ title: '隔离测试', dueAt: Date.now() + 86_400_000 });
    await peerAgent.delete(`/api/reminders/${created.body.id}`).expect(404);
    await agent.delete(`/api/reminders/${created.body.id}`).expect(204);
  });

  it('未完成按置顶、截止时间排序并支持游标分页', async () => {
    const base = Date.now() + 60_000;
    const dueLater = await agent
      .post('/api/reminders')
      .send({ title: '分页-稍后', dueAt: base + 2000 });
    const pinnedSoon = await agent
      .post('/api/reminders')
      .send({ title: '分页-置顶', dueAt: base + 1000, pinned: true });
    const noDue = await agent.post('/api/reminders').send({ title: '分页-无时间' });
    const dueLatest = await agent
      .post('/api/reminders')
      .send({ title: '分页-最晚', dueAt: base + 3000 });

    const first = await agent.get('/api/reminders?scope=pending&limit=2');
    expect(first.status).toBe(200);
    expect(first.body.items.map((item: { title: string }) => item.title)).toEqual([
      '分页-置顶',
      '分页-稍后',
    ]);
    expect(first.body.nextCursor).toBeTypeOf('string');

    const second = await agent
      .get('/api/reminders')
      .query({ scope: 'pending', limit: 2, cursor: first.body.nextCursor });
    expect(second.body.items.map((item: { title: string }) => item.title)).toEqual([
      '分页-最晚',
      '分页-无时间',
    ]);
    expect(second.body.nextCursor).toBeNull();

    const summary = await agent.get('/api/reminders/summary');
    expect(summary.body.pending).toBeGreaterThanOrEqual(4);

    for (const item of [dueLater, pinnedSoon, noDue, dueLatest]) {
      await agent.delete(`/api/reminders/${item.body.id}`).expect(204);
    }
  });

  it('未完成支持按期限视图分页并返回各视图数量', async () => {
    const base = Date.now() + 120_000;
    const created: string[] = [];
    for (let i = 0; i < 2; i += 1) {
      const due = await agent
        .post('/api/reminders')
        .send({ title: `视图-有期限 ${i}`, dueAt: base + i });
      const plain = await agent.post('/api/reminders').send({ title: `视图-无期限 ${i}` });
      created.push(due.body.id as string, plain.body.id as string);
    }

    const dueFirst = await agent
      .get('/api/reminders')
      .query({ scope: 'pending', group: 'due', limit: 1 });
    expect(dueFirst.status).toBe(200);
    expect(dueFirst.body.items).toHaveLength(1);
    expect(dueFirst.body.items[0].dueAt).toBeTypeOf('number');
    expect(dueFirst.body.nextCursor).toBeTypeOf('string');

    const dueSecond = await agent.get('/api/reminders').query({
      scope: 'pending',
      group: 'due',
      limit: 1,
      cursor: dueFirst.body.nextCursor,
    });
    expect(dueSecond.status).toBe(200);
    expect(dueSecond.body.items[0].dueAt).toBeTypeOf('number');
    expect(dueSecond.body.items[0].id).not.toBe(dueFirst.body.items[0].id);

    const plain = await agent.get('/api/reminders').query({
      scope: 'pending',
      group: 'plain',
      limit: 50,
    });
    expect(plain.status).toBe(200);
    expect(
      plain.body.items.every(
        (item: { dueAt: number | null; remindAt: number | null }) =>
          item.dueAt === null && item.remindAt === null,
      ),
    ).toBe(true);

    const mismatched = await agent.get('/api/reminders').query({
      scope: 'pending',
      group: 'plain',
      cursor: dueFirst.body.nextCursor,
    });
    expect(mismatched.status).toBe(400);

    const pageOne = await agent
      .get('/api/reminders')
      .query({ scope: 'pending', group: 'due', limit: 1, page: 1 });
    const pageTwo = await agent
      .get('/api/reminders')
      .query({ scope: 'pending', group: 'due', limit: 1, page: 2 });
    expect(pageOne.body.items[0].id).toBe(dueFirst.body.items[0].id);
    expect(pageTwo.body.items[0].id).not.toBe(pageOne.body.items[0].id);

    const summary = await agent.get('/api/reminders/summary');
    expect(summary.body.pendingDue + summary.body.pendingPlain).toBe(summary.body.pending);

    for (const id of created) {
      await agent.delete(`/api/reminders/${id}`).expect(204);
    }
  });

  it('批量完成、恢复和删除，超过单次上限会被拒绝', async () => {
    const ids: string[] = [];
    for (let i = 0; i < 3; i += 1) {
      const created = await agent
        .post('/api/reminders')
        .send({ title: `批量待办 ${i}`, dueAt: Date.now() + 60_000 + i });
      ids.push(created.body.id as string);
    }

    const completed = await agent
      .post('/api/reminders/batch')
      .send({ action: 'complete', ids: ids.slice(0, 2) });
    expect(completed.status).toBe(200);
    expect(completed.body.affected).toBe(2);

    const done = await agent.get('/api/reminders?scope=done');
    expect(done.body.items.map((item: { id: string }) => item.id)).toEqual(
      expect.arrayContaining(ids.slice(0, 2)),
    );

    const restored = await agent
      .post('/api/reminders/batch')
      .send({ action: 'uncomplete', ids: ids.slice(0, 2) });
    expect(restored.body.affected).toBe(2);

    const removed = await agent.post('/api/reminders/batch').send({ action: 'delete', ids });
    expect(removed.body.affected).toBe(3);

    const { ulid } = await import('../src/utils/id.js');
    const tooMany = Array.from({ length: 5001 }, () => ulid());
    await agent
      .post('/api/reminders/batch')
      .send({ action: 'delete', ids: tooMany })
      .expect(400);

    const summary = await agent.get('/api/reminders/summary');
    expect(summary.body.pending).toBe(0);
    expect(summary.body.done).toBe(0);
  });

  it('可以一键清空已完成待办', async () => {
    for (let i = 0; i < 2; i += 1) {
      const created = await agent.post('/api/reminders').send({ title: `清空已完成 ${i}` });
      await agent.post(`/api/reminders/${created.body.id}/toggle`).expect(200);
    }

    const cleared = await agent.delete('/api/reminders/completed');
    expect(cleared.status).toBe(200);
    expect(cleared.body.removed).toBe(2);

    const summary = await agent.get('/api/reminders/summary');
    expect(summary.body.done).toBe(0);
  });

  it('同时设置截止与提醒时间时按截止时间生效', async () => {
    const now = Date.now();
    const pastDue = await agent
      .post('/api/reminders')
      .send({ title: '截止优先-已到点', dueAt: now - 1000, remindAt: now + 3_600_000 });
    const pastRemind = await agent
      .post('/api/reminders')
      .send({ title: '截止优先-未到点', dueAt: now + 3_600_000, remindAt: now - 1000 });

    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    processDueReminders(now);

    const notices = await agent.get('/api/notifications');
    const refs = notices.body.items
      .filter((item: { kind: string }) => item.kind === 'reminder')
      .map((item: { refId: string }) => item.refId);
    expect(refs).toContain(pastDue.body.id);
    expect(refs).not.toContain(pastRemind.body.id);

    await agent.delete(`/api/reminders/${pastDue.body.id}`).expect(204);
    await agent.delete(`/api/reminders/${pastRemind.body.id}`).expect(204);
    await agent.delete('/api/notifications').expect(204);
  });

  it('编辑待办只在生效时间变化时重置提醒状态', async () => {
    const due = Date.now() - 1000;
    const created = await agent.post('/api/reminders').send({ title: '统一时间', remindAt: due });
    const id = created.body.id as string;
    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    const { reminderRepo } = await import('../src/db/repos/reminder.repo.js');

    expect(processDueReminders()).toBeGreaterThanOrEqual(1);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeTypeOf('number');

    // 仅把旧的 remind_at 归一化到 due_at，生效时间未变，不重复提醒
    await agent
      .patch(`/api/reminders/${id}`)
      .send({ dueAt: due, remindAt: null, title: '统一时间-改名' })
      .expect(200);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeTypeOf('number');

    // 真正修改生效时间后才重置提醒状态
    await agent
      .patch(`/api/reminders/${id}`)
      .send({ dueAt: due - 1000 })
      .expect(200);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeNull();

    await agent.delete(`/api/reminders/${id}`).expect(204);
    await agent.delete('/api/notifications').expect(204);
  });

  it('通知发送失败会释放抢占并在下轮重试', async () => {
    const created = await agent
      .post('/api/reminders')
      .send({ title: '失败重试', dueAt: Date.now() - 1000 });
    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    const { notificationService } = await import('../src/modules/notifications/service.js');

    const spy = vi.spyOn(notificationService, 'push').mockImplementationOnce(() => {
      throw new Error('push failed');
    });
    expect(processDueReminders()).toBe(0);
    spy.mockRestore();

    expect(processDueReminders()).toBeGreaterThanOrEqual(1);
    const notices = await agent.get('/api/notifications');
    expect(
      notices.body.items.some(
        (item: { kind: string; refId: string }) =>
          item.kind === 'reminder' && item.refId === created.body.id,
      ),
    ).toBe(true);

    await agent.delete(`/api/reminders/${created.body.id}`).expect(204);
    await agent.delete('/api/notifications').expect(204);
  });

  it('恢复已完成待办会重置提醒状态并重新提醒', async () => {
    const created = await agent
      .post('/api/reminders')
      .send({ title: '恢复重提醒', dueAt: Date.now() - 1000 });
    const id = created.body.id as string;
    const { processDueReminders } = await import('../src/modules/reminders/scheduler.js');
    const { reminderRepo } = await import('../src/db/repos/reminder.repo.js');

    expect(processDueReminders()).toBeGreaterThanOrEqual(1);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeTypeOf('number');

    // 单条切换：完成 → 恢复
    await agent.post(`/api/reminders/${id}/toggle`).expect(200);
    await agent.post(`/api/reminders/${id}/toggle`).expect(200);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeNull();
    expect(processDueReminders()).toBeGreaterThanOrEqual(1);

    // 批量恢复同样重置提醒状态
    await agent.post(`/api/reminders/${id}/toggle`).expect(200);
    await agent
      .post('/api/reminders/batch')
      .send({ action: 'uncomplete', ids: [id] })
      .expect(200);
    expect(reminderRepo.findOwned(adminId, id)?.notified_at).toBeNull();

    await agent.delete(`/api/reminders/${id}`).expect(204);
    await agent.delete('/api/notifications').expect(204);
  });

  it('批量恢复和单条恢复都受未完成上限限制', async () => {
    const { getConfig, updateConfig } = await import('../src/config/index.js');
    const previous = getConfig();
    updateConfig({
      limits: {
        ...previous.limits,
        reminders: { ...previous.limits.reminders, pending: 1 },
      },
    });
    try {
      const completed = await agent.post('/api/reminders').send({ title: '限额-已完成' });
      const doneId = completed.body.id as string;
      await agent.post(`/api/reminders/${doneId}/toggle`).expect(200);

      const active = await agent.post('/api/reminders').send({ title: '限额-未完成' });
      const activeId = active.body.id as string;

      const batchRestore = await agent
        .post('/api/reminders/batch')
        .send({ action: 'uncomplete', ids: [doneId] });
      expect(batchRestore.status).toBe(400);

      await agent.post(`/api/reminders/${doneId}/toggle`).expect(400);

      await agent.delete(`/api/reminders/${doneId}`).expect(204);
      await agent.delete(`/api/reminders/${activeId}`).expect(204);
    } finally {
      updateConfig({ limits: previous.limits });
    }
  });

  it('分页 cursor 与 page 不能同时传递', async () => {
    const created: string[] = [];
    for (let i = 0; i < 2; i += 1) {
      const item = await agent.post('/api/reminders').send({ title: `分页冲突 ${i}` });
      created.push(item.body.id as string);
    }
    const first = await agent.get('/api/reminders').query({ scope: 'pending', limit: 1 });
    const conflict = await agent.get('/api/reminders').query({
      scope: 'pending',
      limit: 1,
      cursor: first.body.nextCursor,
      page: 1,
    });
    expect(conflict.status).toBe(400);

    for (const id of created) {
      await agent.delete(`/api/reminders/${id}`).expect(204);
    }
  });
});

describe('图床', () => {
  it('上传、公开直链、列表、删除', async () => {
    const upload = await agent
      .post('/api/images/upload')
      .field('title', '测试图')
      .attach('file', PNG, { filename: 'pixel.png', contentType: 'image/png' });

    expect(upload.status).toBe(201);
    expect(upload.body.width).toBe(1);
    expect(upload.body.url).toBe(`/i/${upload.body.id}`);
    expect(upload.body.markdown).toContain(`/i/${upload.body.id}`);

    // 图床文件进入文件库三级哈希路径
    const { imageRepo } = await import('../src/db/repos/image.repo.js');
    const row = imageRepo.findOwned(adminId, upload.body.id);
    expect(row?.path).toMatch(/^[a-f0-9]{64}$/);
    expect(existsSync(libraryFile(row?.path ?? ''))).toBe(true);

    // 公开直链不需要登录
    const file = await request(app).get(upload.body.url);
    expect(file.status).toBe(200);
    expect(file.headers['content-type']).toContain('image/png');
    expect(file.headers['cache-control']).toContain('immutable');
    // 公开图床要能被别的站点直接引用（helmet 默认 CORP: same-origin 会被浏览器拦掉）
    expect(file.headers['cross-origin-resource-policy']).toBe('cross-origin');

    const list = await agent.get('/api/images');
    expect(list.body.items).toHaveLength(1);
    expect(list.body.total).toBe(1);
    expect(list.body.page).toBe(1);
    expect(list.body.pageSize).toBe(60);

    const thumb = await agent.get(`/api/images/thumb/${upload.body.id}`);
    expect(thumb.status).toBe(200);
    expect(thumb.headers['content-type']).toContain('image/webp');
    await peerAgent.get(`/api/images/thumb/${upload.body.id}`).expect(404);

    const publicThumb = await request(app).get(`/i/${upload.body.id}/thumb`);
    expect(publicThumb.status).toBe(200);
    expect(publicThumb.headers['content-type']).toContain('image/webp');
    expect(publicThumb.headers['cross-origin-resource-policy']).toBe('cross-origin');

    await agent.get('/api/images').query({ pageSize: 201 }).expect(400);

    const duplicate = await agent
      .post('/api/images/upload')
      .field('title', '重复图片')
      .attach('file', PNG, { filename: 'pixel-copy.png', contentType: 'image/png' });
    expect(duplicate.status).toBe(201);
    expect(duplicate.body.duplicate).toBe(true);
    expect(duplicate.body.id).toBe(upload.body.id);

    expect((await peerAgent.get('/api/images')).body.items).toHaveLength(0);
    const peerUpload = await peerAgent
      .post('/api/images/upload')
      .field('title', '好友图片')
      .attach('file', PNG, { filename: 'peer-pixel.png', contentType: 'image/png' });
    expect(peerUpload.status).toBe(201);
    expect(peerUpload.body.duplicate).toBe(false);
    expect(peerUpload.body.id).not.toBe(upload.body.id);

    const peerRow = imageRepo.find(peerUpload.body.id);
    expect(peerRow?.path).toBe(row?.path);
    expect((await peerAgent.get('/api/images')).body.items).toHaveLength(1);
    expect((await agent.get('/api/images')).body.items).toHaveLength(1);

    await peerAgent.delete(`/api/images/${peerUpload.body.id}`).expect(204);
    expect((await peerAgent.get('/api/images')).body.items).toHaveLength(0);
    expect((await request(app).get(peerUpload.body.url)).status).toBe(404);

    await agent.delete(`/api/images/${upload.body.id}`).expect(204);
    expect((await agent.get('/api/images')).body.items).toHaveLength(0);
    expect((await request(app).get(upload.body.url)).status).toBe(404);
  });

  it('分页、批量删除和批次上限', async () => {
    const ids: string[] = [];
    for (let index = 0; index < 3; index += 1) {
      const res = await agent
        .post('/api/images/upload')
        .field('title', `分页图片 ${index + 1}`)
        .attach('file', Buffer.concat([PNG, Buffer.from(`image-page-${index}`)]), {
          filename: `image-page-${index}.png`,
          contentType: 'image/png',
        });
      expect(res.status).toBe(201);
      ids.push(res.body.id);
    }

    const first = await agent.get('/api/images').query({ page: 1, pageSize: 2 });
    expect(first.body.total).toBe(3);
    expect(first.body.page).toBe(1);
    expect(first.body.pageSize).toBe(2);
    expect(first.body.items).toHaveLength(2);

    const second = await agent.get('/api/images').query({ page: 2, pageSize: 2 });
    expect(second.body.items).toHaveLength(1);
    expect(second.body.items[0].id).not.toBe(first.body.items[0].id);

    const { ulid } = await import('../src/utils/id.js');
    const tooMany = Array.from({ length: 5001 }, () => ulid());
    await agent.post('/api/images/batch/delete').send({ ids: tooMany }).expect(400);

    // 超过旧版 500 条上限但未超过默认上限时，后端去重后一次处理
    const removed = await agent
      .post('/api/images/batch/delete')
      .send({ ids: Array.from({ length: 600 }, (_, i) => ids[i % ids.length]) });
    expect(removed.body).toEqual({ removed: 3 });
    expect((await agent.get('/api/images')).body.items).toHaveLength(0);
  });

  it('回收站：恢复和彻底删除', async () => {
    const upload = await agent
      .post('/api/images/upload')
      .field('title', '回收站图片')
      .attach('file', Buffer.concat([PNG, Buffer.from('trash-image')]), {
        filename: 'trash-image.png',
        contentType: 'image/png',
      });
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;
    const beforeTrash = (await agent.get('/api/images/counts').expect(200)).body.trash as number;

    await agent.delete(`/api/images/${id}`).expect(204);
    expect((await agent.get('/api/images/counts').expect(200)).body.trash).toBe(beforeTrash + 1);
    expect((await agent.get('/api/images')).body.items).toHaveLength(0);
    expect((await request(app).get(`/i/${id}`)).status).toBe(404);
    // 本人回收站可通过认证接口读取原图预览，其他用户不行
    expect((await agent.get(`/api/images/file/${id}`)).status).toBe(200);
    await peerAgent.get(`/api/images/file/${id}`).expect(404);

    const trash = await agent.get('/api/images/trash').expect(200);
    expect(trash.body.items.some((item: { id: string }) => item.id === id)).toBe(true);

    await agent
      .post('/api/images/trash/restore')
      .send({ ids: [id] })
      .expect(200);
    expect((await agent.get('/api/images/counts').expect(200)).body.trash).toBe(beforeTrash);
    expect(
      (await agent.get('/api/images')).body.items.some((item: { id: string }) => item.id === id),
    ).toBe(true);
    expect((await request(app).get(`/i/${id}`)).status).toBe(200);

    await agent.delete(`/api/images/${id}`).expect(204);
    const purged = await agent
      .post('/api/images/trash/purge')
      .send({ ids: [id] })
      .expect(200);
    expect(purged.body.purged).toBe(1);
    expect((await agent.get('/api/images/counts').expect(200)).body.trash).toBe(beforeTrash);
    expect(
      (await agent.get('/api/images/trash')).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);
  });

  it('移入回收站后重新上传同内容会恢复原图片', async () => {
    const buffer = Buffer.concat([PNG, Buffer.from('image-reupload-same-hash')]);
    const upload = await agent
      .post('/api/images/upload')
      .field('title', '重新上传图片')
      .attach('file', buffer, { filename: 'reupload-image.png', contentType: 'image/png' });
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;

    await agent.delete(`/api/images/${id}`).expect(204);
    expect((await request(app).get(`/i/${id}`)).status).toBe(404);

    const again = await agent
      .post('/api/images/upload')
      .field('title', '重新上传图片 2')
      .attach('file', buffer, { filename: 'reupload-image-2.png', contentType: 'image/png' });
    expect(again.status).toBe(201);
    expect(again.body.id).toBe(id);
    expect(again.body.duplicate).toBe(true);
    expect(again.body.title).toBe('重新上传图片 2');
    expect((await request(app).get(`/i/${id}`)).status).toBe(200);
    expect(
      (await agent.get('/api/images/trash')).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);

    await agent.delete(`/api/images/${id}`).expect(204);
    await agent
      .post('/api/images/trash/purge')
      .send({ ids: [id] })
      .expect(200);
  });

  it('拒绝伪装成图片的文件', async () => {
    const res = await agent.post('/api/images/upload').attach('file', Buffer.from('not an image'), {
      filename: 'bad.png',
      contentType: 'image/png',
    });

    expect(res.status).toBe(400);
  });

  it('按真实内容决定图床 MIME，不信任客户端声明', async () => {
    const upload = await agent
      .post('/api/images/upload')
      .field('title', 'MIME 校验')
      .attach('file', Buffer.concat([PNG, Buffer.from('image-mismatch-mime')]), {
        filename: 'fake.gif',
        contentType: 'image/gif',
      })
      .expect(201);
    expect(upload.body.mime).toBe('image/png');
    const file = await request(app).get(upload.body.url).expect(200);
    expect(file.headers['content-type']).toContain('image/png');
    await agent.delete(`/api/images/${upload.body.id}`).expect(204);
    await agent
      .post('/api/images/trash/purge')
      .send({ ids: [upload.body.id] })
      .expect(200);
  });
});

describe('SSH 配置', () => {
  let groupId = '';
  let childGroupId = '';
  let hostId = '';

  it('创建分组与主机，凭据加密保存', async () => {
    const group = await agent.post('/api/ssh/groups').send({ name: '生产环境' });
    expect(group.status).toBe(201);
    groupId = group.body.id;

    const child = await agent.post('/api/ssh/groups').send({ name: '上海机房', parentId: groupId });
    expect(child.status).toBe(201);
    childGroupId = child.body.id;

    const host = await agent.post('/api/ssh/hosts').send({
      title: '测试机',
      host: '192.0.2.10',
      port: 2222,
      username: 'root',
      authType: 'password',
      password: 'plain-secret',
      groupId: childGroupId,
    });

    expect(host.status).toBe(201);
    expect(host.body.hasSecret).toBe(true);
    expect(host.body.groupId).toBe(childGroupId);
    expect(JSON.stringify(host.body)).not.toContain('plain-secret');
    hostId = host.body.id;

    // 数据库中只存密文
    const { sshHostRepo } = await import('../src/db/repos/ssh.repo.js');
    const { decryptSecret } = await import('../src/utils/security/secret.js');
    const raw = sshHostRepo.findOwned(adminId, hostId);
    expect(raw).toBeTruthy();
    expect(raw?.secret).not.toContain('plain-secret');
    expect(decryptSecret<{ password: string }>(raw?.secret ?? '').password).toBe('plain-secret');
  });

  it('树结构、编辑与迁移分组', async () => {
    const tree = await agent.get('/api/ssh/tree');
    expect(tree.body.groups).toHaveLength(2);
    expect(tree.body.hosts).toHaveLength(1);

    const updated = await agent
      .patch(`/api/ssh/hosts/${hostId}`)
      .send({ title: '测试机 2', groupId });

    expect(updated.status).toBe(200);
    expect(updated.body.title).toBe('测试机 2');
    expect(updated.body.groupId).toBe(groupId);
    // 未提交新密码时保留原凭据
    expect(updated.body.hasSecret).toBe(true);

    const renamed = await agent.patch(`/api/ssh/groups/${childGroupId}`).send({ name: '上海二区' });
    expect(renamed.status).toBe(200);
    expect(renamed.body.name).toBe('上海二区');
  });

  it('拒绝非法参数与循环分组', async () => {
    const badPort = await agent.post('/api/ssh/hosts').send({
      title: '坏端口',
      host: 'example.com',
      port: 70000,
      username: 'root',
      authType: 'password',
      password: 'x',
    });
    expect(badPort.status).toBe(400);

    const unknownGroup = await agent
      .post('/api/ssh/groups')
      .send({ name: '子组', parentId: groupId });
    const cycle = await agent
      .patch(`/api/ssh/groups/${groupId}`)
      .send({ parentId: unknownGroup.body.id });
    expect(cycle.status).toBe(400);
  });

  it('不同用户看不到别人的主机', async () => {
    expect((await peerAgent.get('/api/ssh/tree')).body.hosts).toHaveLength(0);
    expect((await peerAgent.get('/api/ssh/tree')).body.groups).toHaveLength(0);
  });

  it('删除主机与分组', async () => {
    await agent.delete(`/api/ssh/hosts/${hostId}`).expect(204);
    await agent.delete(`/api/ssh/groups/${groupId}`).expect(204);
    const tree = await agent.get('/api/ssh/tree');
    expect(tree.body.hosts).toHaveLength(0);
    // 删除父分组时子分组级联删除
    expect(tree.body.groups).toHaveLength(0);
  });
});
