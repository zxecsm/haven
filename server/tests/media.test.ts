import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'media-pass-123';
const PEER_PASSWORD = 'peer-pass-123';
const MANAGER_PASSWORD = 'manager-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;
let peerAgent: ReturnType<typeof request.agent>;
let managerAgent: ReturnType<typeof request.agent>;
let peerId = '';
let adminId = '';
let chatConversationId = '';
let selfConversationId = '';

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

const PNG_ALT = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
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

/** 生成与其它测试内容不同的 WAV：修改最后 4 字节 PCM 数据 */
function seededWavBuffer(seed: number): Buffer {
  const buffer = wavBuffer(1);
  buffer.writeUInt32LE(seed >>> 0, buffer.length - 4);
  return buffer;
}

/** 只需要 ftyp 头就能通过服务端的容器检测 */
function mp4Buffer(size = 2048, marker = 'A'): Buffer {
  const buffer = Buffer.alloc(size, marker.charCodeAt(0));
  buffer.writeUInt32BE(24, 0);
  buffer.write('ftyp', 4);
  buffer.write('isom', 8);
  buffer.write('isomavc1', 16);
  return buffer;
}

async function uploadMusicVideo(trackId: string, buffer: Buffer, name = 'mv.mp4') {
  const init = await agent.post('/api/uploads').send({
    purpose: 'music-video',
    trackId,
    name,
    size: buffer.length,
    mime: 'video/mp4',
  });
  expect(init.status).toBe(201);

  const id = init.body.id as string;
  await agent
    .patch(`/api/uploads/${id}?offset=0`)
    .set('content-type', 'application/octet-stream')
    .send(buffer)
    .expect(200);
  const completed = await agent.post(`/api/uploads/${id}/complete`).expect(200);
  return completed.body as { hasVideo: boolean; videoSize: number; videoUrl: string };
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-media-'));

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
  peerId = ulid();
  userRepo.create({
    id: peerId,
    username: 'peer',
    displayName: '测试好友',
    passwordHash: await hashPassword(PEER_PASSWORD),
    role: 'member',
  });

  peerAgent = request.agent(app);
  await peerAgent.post('/api/auth/login').send({ username: 'peer', password: PEER_PASSWORD });

  userRepo.create({
    id: ulid(),
    username: 'manager',
    displayName: '普通管理员',
    passwordHash: await hashPassword(MANAGER_PASSWORD),
    role: 'admin',
  });
  managerAgent = request.agent(app);
  await managerAgent
    .post('/api/auth/login')
    .send({ username: 'manager', password: MANAGER_PASSWORD });

  // 聊天只允许朋友之间进行，先完成一次好友申请与确认
  const friendRequest = await peerAgent
    .post('/api/chat/friends/requests')
    .send({ userId: adminId });
  const accepted = await agent
    .post(`/api/chat/friends/requests/${friendRequest.body.request.id}/accept`)
    .expect(200);
  chatConversationId = accepted.body.conversation.id as string;

  const conversations = await agent.get('/api/chat/conversations').expect(200);
  selfConversationId = (conversations.body.items as Array<{ id: string; self: boolean }>).find(
    (item) => item.self,
  )!.id;
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('壁纸', () => {
  let wallpaperId = '';
  let peerWallpaperId = '';

  it('上传、列表、读取、随机、重复提示和类型修改', async () => {
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '测试壁纸')
      .field('visibility', 'private')
      .attach('file', PNG, 'wall.png');

    expect(upload.status).toBe(201);
    expect(upload.body.width).toBe(1);
    expect(upload.body.height).toBe(1);
    expect(upload.body.visibility).toBe('private');
    expect(upload.body.ownerId).toBe(adminId);
    wallpaperId = upload.body.id;

    const list = await agent.get('/api/wallpapers').query({ type: 'desktop' });
    expect(list.body.items).toHaveLength(1);
    expect(list.body.total).toBe(1);
    expect(list.body.page).toBe(1);
    expect(list.body.pageSize).toBe(60);

    const thumb = await agent.get(`/api/wallpapers/thumb/${wallpaperId}`);
    expect(thumb.status).toBe(200);
    expect(thumb.headers['content-type']).toContain('image/webp');

    await agent.get('/api/wallpapers').query({ pageSize: 201 }).expect(400);

    const { wallpaperRepo } = await import('../src/db/repos/wallpaper.repo.js');
    const row = wallpaperRepo.findOwned(adminId, wallpaperId);
    expect(row?.path).toMatch(/^[a-f0-9]{64}$/);
    expect(existsSync(libraryFile(row?.path ?? ''))).toBe(true);

    const file = await agent.get(upload.body.url);
    expect(file.status).toBe(200);
    expect(file.headers['content-type']).toContain('image/png');

    const random = await agent.get('/api/wallpapers/random').query({ type: 'desktop' });
    expect(random.body.id).toBe(wallpaperId);

    const duplicate = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '重复壁纸')
      .attach('file', PNG, 'wall-copy.png');
    expect(duplicate.status).toBe(201);
    expect(duplicate.body.duplicate).toBe(true);
    expect(duplicate.body.id).toBe(wallpaperId);

    const changed = await agent
      .patch(`/api/wallpapers/${wallpaperId}`)
      .send({ type: 'mobile', title: '手机壁纸' });
    expect(changed.status).toBe(200);
    expect(changed.body.type).toBe('mobile');
    expect((await agent.get('/api/wallpapers').query({ type: 'mobile' })).body.items).toHaveLength(
      1,
    );
  });

  it('壁纸槽位按桌面/手机分开保存，删除后自动清空', async () => {
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '桌面槽位壁纸')
      .attach('file', PNG_ALT, 'desk-alt.png');
    expect(upload.status).toBe(201);
    const desktopId = upload.body.id as string;

    const initial = await agent.get('/api/wallpapers/slots').expect(200);
    expect(initial.body).toEqual({ desktop: null, mobile: null });

    const desktop = await agent
      .put('/api/wallpapers/slots/desktop')
      .send({ wallpaperId: desktopId })
      .expect(200);
    expect(desktop.body.desktop.id).toBe(desktopId);

    const mobile = await agent
      .put('/api/wallpapers/slots/mobile')
      .send({ wallpaperId })
      .expect(200);
    expect(mobile.body.mobile.id).toBe(wallpaperId);

    // 类型不匹配
    await agent.put('/api/wallpapers/slots/desktop').send({ wallpaperId }).expect(400);

    // 其他用户不能应用别人的私密壁纸
    await peerAgent
      .put('/api/wallpapers/slots/desktop')
      .send({ wallpaperId: desktopId })
      .expect(404);

    // 删除壁纸后对应槽位自动清空
    await agent.delete(`/api/wallpapers/${desktopId}`).expect(204);
    const afterDelete = await agent.get('/api/wallpapers/slots').expect(200);
    expect(afterDelete.body.desktop).toBeNull();
    expect(afterDelete.body.mobile.id).toBe(wallpaperId);

    await agent.put('/api/wallpapers/slots/mobile').send({ wallpaperId: null }).expect(200);
  });

  it('公开壁纸、收藏自动复制和复制到自己的壁纸库', async () => {
    expect(
      (await peerAgent.get('/api/wallpapers').query({ scope: 'public' })).body.items,
    ).toHaveLength(0);
    await peerAgent.get(`/api/wallpapers/file/${wallpaperId}`).expect(404);

    await agent.patch(`/api/wallpapers/${wallpaperId}`).send({ visibility: 'public' }).expect(200);

    expect(
      (await peerAgent.get('/api/wallpapers').query({ scope: 'public' })).body.items,
    ).toHaveLength(1);
    await peerAgent.get(`/api/wallpapers/file/${wallpaperId}`).expect(200);

    const favorite = await peerAgent
      .post(`/api/wallpapers/${wallpaperId}/favorite`)
      .send({ favorite: true });
    expect(favorite.status).toBe(200);
    expect(favorite.body.copied).toBe(true);
    expect(favorite.body.wallpaper.favorite).toBe(true);

    const peerMine = (await peerAgent.get('/api/wallpapers').query({ scope: 'mine' })).body.items;
    expect(peerMine).toHaveLength(1);
    peerWallpaperId = peerMine[0].id;
    expect(peerWallpaperId).not.toBe(wallpaperId);

    const favorites = await peerAgent.get('/api/wallpapers').query({ scope: 'favorites' });
    expect(favorites.body.items).toHaveLength(1);

    const copied = await peerAgent.post(`/api/wallpapers/${wallpaperId}/copy`).send({});
    expect(copied.status).toBe(200);
    expect(copied.body.duplicate).toBe(true);
    expect(copied.body.wallpaper.id).toBe(peerWallpaperId);

    await peerAgent
      .patch(`/api/wallpapers/${peerWallpaperId}`)
      .send({ title: '我的副本' })
      .expect(200);
    await agent.patch(`/api/wallpapers/${wallpaperId}`).send({ visibility: 'private' }).expect(200);
    await peerAgent.get(`/api/wallpapers/file/${wallpaperId}`).expect(404);
    await peerAgent.get('/api/wallpapers/file/' + peerWallpaperId).expect(200);
  });

  it('批量可见性只允许修改自己的壁纸', async () => {
    const own = await agent
      .post('/api/wallpapers/batch/visibility')
      .send({ ids: [wallpaperId], visibility: 'public' })
      .expect(200);
    expect(own.body).toEqual({ updated: 1, skipped: 0 });

    const denied = await agent
      .post('/api/wallpapers/batch/visibility')
      .send({ ids: [peerWallpaperId], visibility: 'public' })
      .expect(200);
    expect(denied.body).toEqual({ updated: 0, skipped: 1 });

    const peerMine = await peerAgent.get('/api/wallpapers').query({ scope: 'mine' });
    expect(
      peerMine.body.items.find((item: { id: string }) => item.id === peerWallpaperId).visibility,
    ).toBe('private');

    await agent
      .post('/api/wallpapers/batch/visibility')
      .send({ ids: [wallpaperId], visibility: 'private' })
      .expect(200);
  });

  it('普通管理员不能查看或删除其他用户的私密壁纸', async () => {
    await managerAgent.get(`/api/wallpapers/file/${peerWallpaperId}`).expect(404);
    await managerAgent.get('/api/wallpapers').query({ scope: 'all' }).expect(403);
    await managerAgent.delete(`/api/wallpapers/${peerWallpaperId}`).expect(403);
    // 超级管理员仍然可以查看
    await agent.get(`/api/wallpapers/file/${peerWallpaperId}`).expect(200);
  });

  it('超级管理员可以删除其他用户的壁纸', async () => {
    await agent.delete(`/api/wallpapers/${peerWallpaperId}`).expect(204);
    expect(
      (await peerAgent.get('/api/wallpapers').query({ scope: 'mine' })).body.items,
    ).toHaveLength(0);
  });

  it('拒绝非图片文件', async () => {
    const res = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .attach('file', Buffer.from('not an image'), 'bad.txt');

    expect(res.status).toBe(400);
  });
});

describe('壁纸分页与批量', () => {
  const ids: string[] = [];

  it('按页返回并支持批量收藏、取消收藏和删除', async () => {
    for (let index = 0; index < 3; index += 1) {
      const res = await agent
        .post('/api/wallpapers/upload')
        .field('type', 'desktop')
        .field('title', `分页壁纸 ${index + 1}`)
        .attach('file', Buffer.concat([PNG, Buffer.from(`page-${index}`)]), `page-${index}.png`);
      expect(res.status).toBe(201);
      ids.push(res.body.id);
    }

    const first = await agent
      .get('/api/wallpapers')
      .query({ scope: 'mine', type: 'desktop', page: 1, pageSize: 2 });
    expect(first.body.total).toBe(3);
    expect(first.body.page).toBe(1);
    expect(first.body.pageSize).toBe(2);
    expect(first.body.items).toHaveLength(2);

    const second = await agent
      .get('/api/wallpapers')
      .query({ scope: 'mine', type: 'desktop', page: 2, pageSize: 2 });
    expect(second.body.items).toHaveLength(1);
    expect(second.body.items[0].id).not.toBe(first.body.items[0].id);

    const favorite = await agent
      .post('/api/wallpapers/batch/favorite')
      .send({ ids: ids.slice(0, 2), favorite: true });
    expect(favorite.status).toBe(200);
    expect(favorite.body.updated).toBe(2);

    const favorites = await agent
      .get('/api/wallpapers')
      .query({ scope: 'favorites', type: 'desktop', pageSize: 200 });
    expect(favorites.body.items.map((item: { id: string }) => item.id).sort()).toEqual(
      ids.slice(0, 2).sort(),
    );

    await agent
      .post('/api/wallpapers/batch/favorite')
      .send({ ids: ids.slice(0, 2), favorite: false })
      .expect(200);

    const removed = await agent
      .post('/api/wallpapers/batch/delete')
      .send({ ids: [ids[0], ids[1]] });
    expect(removed.body).toEqual({ removed: 2 });

    await agent
      .post('/api/wallpapers/batch/delete')
      .send({ ids: [ids[2]] })
      .expect(200);
  });

  it('批量操作超过 500 张会被拒绝', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const many = Array.from({ length: 501 }, () => ulid());
    await agent
      .post('/api/wallpapers/batch/favorite')
      .send({ ids: many, favorite: true })
      .expect(400);
  });
  it('壁纸回收站：恢复和彻底删除', async () => {
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '回收站壁纸')
      .attach('file', Buffer.concat([PNG, Buffer.from('trash-wallpaper')]), 'trash-wall.png');
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;
    const beforeTrash = (await agent.get('/api/wallpapers/counts').expect(200)).body
      .trash as number;

    await agent.delete(`/api/wallpapers/${id}`).expect(204);
    expect((await agent.get('/api/wallpapers/counts').expect(200)).body.trash).toBe(
      beforeTrash + 1,
    );
    expect(
      (await agent.get('/api/wallpapers').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);

    const trash = await agent.get('/api/wallpapers/trash').expect(200);
    expect(trash.body.items.some((item: { id: string }) => item.id === id)).toBe(true);
    await agent.get(`/api/wallpapers/thumb/${id}`).expect(200);

    await agent
      .post('/api/wallpapers/trash/restore')
      .send({ ids: [id] })
      .expect(200);
    expect((await agent.get('/api/wallpapers/counts').expect(200)).body.trash).toBe(beforeTrash);
    expect(
      (await agent.get('/api/wallpapers').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(true);

    await agent.delete(`/api/wallpapers/${id}`).expect(204);
    const purged = await agent
      .post('/api/wallpapers/trash/purge')
      .send({ ids: [id] })
      .expect(200);
    expect(purged.body.purged).toBe(1);
    expect((await agent.get('/api/wallpapers/counts').expect(200)).body.trash).toBe(beforeTrash);
    expect(
      (await agent.get('/api/wallpapers/trash')).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);
  });

  it('壁纸移入回收站后重新上传同内容会恢复原记录', async () => {
    const buffer = Buffer.concat([PNG, Buffer.from('wallpaper-reupload-same-hash')]);
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '重新上传壁纸')
      .attach('file', buffer, 'reupload-wall.png');
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;

    await agent.delete(`/api/wallpapers/${id}`).expect(204);
    expect(
      (await agent.get('/api/wallpapers/trash')).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(true);

    const again = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '重新上传壁纸 2')
      .attach('file', buffer, 'reupload-wall-2.png');
    expect(again.status).toBe(201);
    expect(again.body.id).toBe(id);
    expect(again.body.duplicate).toBe(true);
    expect(again.body.title).toBe('重新上传壁纸 2');

    expect(
      (await agent.get('/api/wallpapers').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(true);
    expect(
      (await agent.get('/api/wallpapers/trash')).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);

    await agent.delete(`/api/wallpapers/${id}`).expect(204);
    await agent
      .post('/api/wallpapers/trash/purge')
      .send({ ids: [id] })
      .expect(200);
  });

  it('彻底删除不会删掉活跃壁纸，回收站原图仅本人可预览', async () => {
    const buffer = Buffer.concat([PNG, Buffer.from('active-purge-guard')]);
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', '未进回收站')
      .attach('file', buffer, { filename: 'guard.png', contentType: 'image/png' });
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;

    const skipped = await agent
      .post('/api/wallpapers/trash/purge')
      .send({ ids: [id] })
      .expect(200);
    expect(skipped.body.purged).toBe(0);
    expect(
      (await agent.get('/api/wallpapers').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(true);

    await agent.delete(`/api/wallpapers/${id}`).expect(204);
    // 本人回收站可读原图，供预览使用；其他用户仍不可见
    await agent.get(`/api/wallpapers/file/${id}`).expect(200);
    await peerAgent.get(`/api/wallpapers/file/${id}`).expect(404);

    const purged = await agent
      .post('/api/wallpapers/trash/purge')
      .send({ ids: [id] })
      .expect(200);
    expect(purged.body.purged).toBe(1);
    await agent.get(`/api/wallpapers/file/${id}`).expect(404);
  });

  it('按真实内容决定响应 MIME，不信任客户端声明', async () => {
    const upload = await agent
      .post('/api/wallpapers/upload')
      .field('type', 'desktop')
      .field('title', 'MIME 校验')
      .attach('file', Buffer.concat([PNG, Buffer.from('mismatch-mime')]), {
        filename: 'fake.gif',
        contentType: 'image/gif',
      });
    expect(upload.status).toBe(201);
    const file = await agent.get(upload.body.url).expect(200);
    expect(file.headers['content-type']).toContain('image/png');
  });
});

describe('音乐', () => {
  let trackId = '';
  let peerTrackId = '';
  let playlistId = '';
  let copiedPlaylistId = '';

  it('上传 WAV 并解析时长', async () => {
    const res = await agent
      .post('/api/music/upload')
      .field('lyrics', '[00:00.00]测试歌词')
      .attach('file', wavBuffer(1), { filename: 'tone.wav', contentType: 'audio/wav' });

    expect(res.status).toBe(201);
    expect(res.body.visibility).toBe('private');
    expect(res.body.ownerId).toBe(adminId);
    expect(res.body.duration).toBeGreaterThan(0.5);
    expect(res.body.streamUrl).toContain('/api/music/stream/');
    trackId = res.body.id;

    // 文件库三级哈希路径
    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const row = musicRepo.findTrack(trackId);
    expect(row?.path).toMatch(/^[a-f0-9]{64}$/);
    expect(existsSync(libraryFile(row?.path ?? ''))).toBe(true);
  });

  it('普通管理员不能查看或删除其他用户的私密音乐', async () => {
    await managerAgent.get(`/api/music/tracks/${trackId}`).expect(404);
    await managerAgent.get(`/api/music/stream/${trackId}`).expect(404);
    await managerAgent.delete(`/api/music/tracks/${trackId}`).expect(403);
    expect(
      (await managerAgent.get('/api/music/tracks').query({ scope: 'all' })).body.items,
    ).toHaveLength(0);
    // 超级管理员仍然可以查看
    await agent.get(`/api/music/stream/${trackId}`).expect(200);
  });

  it('音频流支持 Range 分段请求，浏览器可以边下边播', async () => {
    const full = await agent.get(`/api/music/stream/${trackId}`).expect(200);
    expect(full.headers['accept-ranges']).toBe('bytes');
    // 音频内容按哈希寻址、永不变化，允许浏览器长期缓存已下载片段
    expect(full.headers['cache-control']).toContain('immutable');
    expect(full.headers['x-content-type-options']).toBe('nosniff');

    const partial = await agent
      .get(`/api/music/stream/${trackId}`)
      .set('Range', 'bytes=0-99')
      .expect(206);
    expect(partial.headers['content-range']).toMatch(/^bytes 0-99\/\d+$/);
    expect(partial.headers['content-length']).toBe('100');
    expect(partial.body.length).toBe(100);

    // 从中间取一段：拖动进度条时只请求缺失的部分
    const middle = await agent
      .get(`/api/music/stream/${trackId}`)
      .set('Range', 'bytes=100-199')
      .expect(206);
    expect(middle.headers['content-range']).toMatch(/^bytes 100-199\/\d+$/);
    expect(middle.body.length).toBe(100);
  });

  it('MV 走分片上传，支持 Range 播放、替换和删除，旧文件保留在文件库', async () => {
    const { musicRepo } = await import('../src/db/repos/music.repo.js');

    const first = mp4Buffer(2048, 'A');
    const created = await uploadMusicVideo(trackId, first);
    expect(created.hasVideo).toBe(true);
    expect(created.videoSize).toBe(first.length);
    expect(created.videoUrl).toContain('/api/music/video/');

    const firstRow = musicRepo.findTrack(trackId);
    expect(firstRow?.video_path).toMatch(/^[a-f0-9]{64}$/);
    expect(existsSync(libraryFile(firstRow?.video_path ?? ''))).toBe(true);

    const full = await agent.get(`/api/music/video/${trackId}`).expect(200);
    expect(full.headers['accept-ranges']).toBe('bytes');
    expect(full.headers['cache-control']).toContain('immutable');
    expect(full.headers['x-content-type-options']).toBe('nosniff');

    const partial = await agent
      .get(`/api/music/video/${trackId}`)
      .set('Range', 'bytes=0-99')
      .expect(206);
    expect(partial.headers['content-range']).toMatch(/^bytes 0-99\/\d+$/);
    expect(partial.body.length).toBe(100);

    // 私密歌曲的 MV 和音频一样，其他普通管理员不能访问
    await managerAgent.get(`/api/music/video/${trackId}`).expect(404);

    const second = mp4Buffer(4096, 'B');
    const replaced = await uploadMusicVideo(trackId, second, 'mv-2.mp4');
    expect(replaced.videoSize).toBe(second.length);

    const secondRow = musicRepo.findTrack(trackId);
    expect(secondRow?.video_path).not.toBe(firstRow?.video_path);
    // 替换只更新引用，旧 MV 保留在文件库中，之后仍可秒传复用
    expect(existsSync(libraryFile(firstRow?.video_path ?? ''))).toBe(true);

    const removed = await agent.delete(`/api/music/tracks/${trackId}/video`).expect(200);
    expect(removed.body.hasVideo).toBe(false);
    expect(removed.body.videoSize).toBe(0);
    await agent.get(`/api/music/video/${trackId}`).expect(404);
    expect(existsSync(libraryFile(secondRow?.video_path ?? ''))).toBe(true);
  });

  it('hasVideo 只返回带 MV 的歌曲，并按创建时间倒序分页', async () => {
    const { musicRepo } = await import('../src/db/repos/music.repo.js');

    const before = await agent
      .get('/api/music/tracks')
      .query({ scope: 'all', hasVideo: 1 })
      .expect(200);
    expect(before.body.items.every((item: { hasVideo: boolean }) => item.hasVideo)).toBe(true);

    const uploaded = await uploadMusicVideo(trackId, mp4Buffer(1024, 'C'), 'mv-filter.mp4');
    expect(uploaded.hasVideo).toBe(true);

    const filtered = await agent
      .get('/api/music/tracks')
      .query({ scope: 'all', hasVideo: 1, sort: 'created' })
      .expect(200);
    expect(filtered.body.items).toHaveLength(before.body.items.length + 1);
    expect(filtered.body.items.every((item: { hasVideo: boolean }) => item.hasVideo)).toBe(true);

    const counts = await agent.get('/api/music/tracks/counts').expect(200);
    expect(counts.body.videos).toBe(filtered.body.items.length);

    // 不带过滤时仍能看到所有歌曲
    const all = await agent.get('/api/music/tracks').query({ scope: 'all' }).expect(200);
    expect(all.body.items.some((item: { id: string }) => item.id === trackId)).toBe(true);

    await agent.delete(`/api/music/tracks/${trackId}/video`).expect(200);
    expect(musicRepo.findTrack(trackId)?.video_path).toBe('');
  });

  it('MV 只允许歌曲作者本人上传', async () => {
    const init = await managerAgent.post('/api/uploads').send({
      purpose: 'music-video',
      trackId,
      name: 'mv.mp4',
      size: 2048,
      mime: 'video/mp4',
    });
    expect(init.status).toBe(403);
  });

  it('MV 超过大小限制或格式不对时拒绝创建上传会话', async () => {
    const limit = await agent.get('/api/music/video-limit').expect(200);
    expect(limit.body.maxBytes).toBe(200 * 1024 * 1024);

    const tooBig = await agent.post('/api/uploads').send({
      purpose: 'music-video',
      trackId,
      name: 'too-big.mp4',
      size: 200 * 1024 * 1024 + 1,
      mime: 'video/mp4',
    });
    expect(tooBig.status).toBe(400);

    const wrongType = await agent.post('/api/uploads').send({
      purpose: 'music-video',
      trackId,
      name: 'video.avi',
      size: 2048,
      mime: 'video/x-msvideo',
    });
    expect(wrongType.status).toBe(400);
  });

  it('MV 大小上限跟随后台动态配置', async () => {
    const mb = 1024 * 1024;
    await agent
      .put('/api/admin/config')
      .send({ uploads: { musicVideo: 300 * mb } })
      .expect(200);
    try {
      const limit = await agent.get('/api/music/video-limit').expect(200);
      expect(limit.body.maxBytes).toBe(300 * mb);

      const init = await agent.post('/api/uploads').send({
        purpose: 'music-video',
        trackId,
        name: 'dynamic.mp4',
        size: 250 * mb,
        mime: 'video/mp4',
      });
      expect(init.status).toBe(201);
      await agent.delete(`/api/uploads/${init.body.id}`).expect(204);
    } finally {
      await agent
        .put('/api/admin/config')
        .send({ uploads: { musicVideo: 200 * mb } })
        .expect(200);
    }
  });

  it('每个用户拥有独立的歌曲信息', async () => {
    const mine = await agent.get('/api/music/tracks').query({ scope: 'mine' });
    expect(mine.body.items).toHaveLength(1);
    const all = await agent.get('/api/music/tracks').query({ scope: 'all' });
    expect(all.body.items).toHaveLength(1);

    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'mine' })).body.items,
    ).toHaveLength(0);
    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'all' })).body.items,
    ).toHaveLength(0);
    await peerAgent.get(`/api/music/tracks/${trackId}`).expect(404);
    await peerAgent.get(`/api/music/stream/${trackId}`).expect(404);

    const updated = await agent
      .post(`/api/music/tracks/${trackId}/edit`)
      .field('title', '测试音乐')
      .field('lyrics', '[00:00.00]新歌词')
      .field('visibility', 'public')
      .attach('cover', PNG, 'cover.png');

    expect(updated.status).toBe(200);
    expect(updated.body.title).toBe('测试音乐');
    expect(updated.body.visibility).toBe('public');
    expect(updated.body.lyrics).toContain('新歌词');
    expect(updated.body.coverUrl).toBeTruthy();

    const cover = await agent.get(updated.body.coverUrl);
    expect(cover.status).toBe(200);
    expect(cover.headers['content-type']).toContain('image/png');

    const coverThumb = await agent.get(`${updated.body.coverUrl}&size=256`);
    expect(coverThumb.status).toBe(200);
    expect(coverThumb.headers['content-type']).toContain('image/webp');

    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'all' })).body.items,
    ).toHaveLength(1);
    await peerAgent.get(`/api/music/tracks/${trackId}`).expect(200);
    await peerAgent.get(`/api/music/stream/${trackId}`).expect(200);
  });

  it('重复音频按用户各存一份，但复用文件库', async () => {
    const duplicate = await peerAgent
      .post('/api/music/upload')
      .attach('file', wavBuffer(1), { filename: 'tone-copy.wav', contentType: 'audio/wav' });

    expect(duplicate.status).toBe(201);
    expect(duplicate.body.duplicate).toBe(false);
    expect(duplicate.body.id).not.toBe(trackId);
    expect(duplicate.body.visibility).toBe('private');
    expect(duplicate.body.ownerId).toBe(peerId);
    peerTrackId = duplicate.body.id;

    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'mine' })).body.items,
    ).toHaveLength(1);
    expect((await agent.get('/api/music/tracks').query({ scope: 'all' })).body.items).toHaveLength(
      2,
    );

    const again = await peerAgent
      .post('/api/music/upload')
      .attach('file', wavBuffer(1), { filename: 'tone-copy-2.wav', contentType: 'audio/wav' });
    expect(again.status).toBe(201);
    expect(again.body.duplicate).toBe(true);
    expect(again.body.id).toBe(peerTrackId);

    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const adminRow = musicRepo.findTrack(trackId);
    const peerRow = musicRepo.findTrack(peerTrackId);
    expect(peerRow?.path).toBe(adminRow?.path);

    await peerAgent
      .patch(`/api/music/tracks/${peerTrackId}`)
      .send({ visibility: 'public' })
      .expect(200);
  });

  it('保存公开歌曲到自己的音乐库', async () => {
    const saved = await peerAgent.post(`/api/music/tracks/${trackId}/save`).expect(200);
    expect(saved.body.id).toBe(peerTrackId);
    expect(saved.body.ownerId).toBe(peerId);
    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === saved.body.id,
      ),
    ).toBe(true);
    await agent.post(`/api/music/tracks/${trackId}/save`).expect(404);
  });

  it('只有所有者可以编辑，管理员可以删除任何歌曲', async () => {
    await peerAgent.patch(`/api/music/tracks/${trackId}`).send({ title: '别人不能改' }).expect(403);
    await peerAgent.delete(`/api/music/tracks/${trackId}`).expect(403);

    await agent.delete(`/api/music/tracks/${peerTrackId}`).expect(204);
    expect(
      (await peerAgent.get('/api/music/tracks').query({ scope: 'mine' })).body.items,
    ).toHaveLength(0);

    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const remaining = musicRepo.findTrack(trackId);
    expect(existsSync(libraryFile(remaining?.path ?? ''))).toBe(true);
  });

  it('收藏按用户隔离', async () => {
    const favorite = await peerAgent
      .patch(`/api/music/tracks/${trackId}/favorite`)
      .send({ favorite: true });
    expect(favorite.status).toBe(200);
    expect(favorite.body.favorite).toBe(true);

    const adminView = await agent.get(`/api/music/tracks/${trackId}`);
    expect(adminView.body.favorite).toBe(false);

    const favorites = await peerAgent.get('/api/music/tracks').query({ scope: 'favorites' });
    expect(favorites.body.items.some((item: { id: string }) => item.id === trackId)).toBe(true);

    await peerAgent
      .patch(`/api/music/tracks/${trackId}/favorite`)
      .send({ favorite: false })
      .expect(200);
  });

  it('播放状态按用户保存并返回队列', async () => {
    const saved = await agent.put('/api/music/playback').send({
      trackId,
      queue: [trackId],
      position: 12.5,
      playing: true,
      repeat: 'all',
      shuffle: false,
      deviceId: 'device-a',
      deviceName: '桌面客户端',
    });

    expect(saved.status).toBe(200);
    expect(saved.body.track.id).toBe(trackId);
    expect(saved.body.queue).toHaveLength(1);
    expect(saved.body.position).toBeCloseTo(12.5);
    expect(saved.body.playing).toBe(true);
    expect(saved.body.deviceName).toBe('桌面客户端');

    const loaded = await agent.get('/api/music/playback');
    expect(loaded.body.track.id).toBe(trackId);
    expect(loaded.body.position).toBeCloseTo(12.5);

    const peerState = await peerAgent.get('/api/music/playback');
    expect(peerState.body.track).toBeNull();
    expect(peerState.body.queue).toHaveLength(0);

    const ignored = await agent.put('/api/music/playback').send({
      trackId,
      queue: [trackId],
      position: 20,
      playing: false,
      deviceId: 'device-b',
      deviceName: '手机客户端',
    });
    expect(ignored.body.deviceId).toBe('device-a');
    expect(ignored.body.playing).toBe(true);
    expect(ignored.body.position).toBeCloseTo(12.5);

    const paused = await agent.put('/api/music/playback').send({
      trackId,
      queue: [trackId],
      position: 20,
      playing: false,
      deviceId: 'device-b',
      deviceName: '手机客户端',
      claim: true,
    });
    expect(paused.body.playing).toBe(false);
    expect(paused.body.deviceId).toBe('device-b');

    // 设备异常退出后长时间没有心跳，读取时按暂停处理而不是无限“幽灵播放”
    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    musicRepo.savePlayback({
      userId: adminId,
      trackId,
      queue: JSON.stringify([trackId]),
      position: 5,
      playing: true,
      repeat: 'all',
      shuffle: false,
      deviceId: 'stale-device',
      deviceName: 'stale',
      now: Date.now() - 10 * 60 * 1000,
    });
    const stale = await agent.get('/api/music/playback').expect(200);
    expect(stale.body.playing).toBe(false);
  });

  it('远程控制目标不在线时返回冲突', async () => {
    const devices = await agent.get('/api/music/devices');
    expect(devices.status).toBe(200);
    expect(Array.isArray(devices.body.items)).toBe(true);

    const remote = await agent.post('/api/music/remote').send({
      targetDeviceId: 'offline-device',
      fromDeviceId: 'test-controller',
      fromDeviceName: '测试控制器',
      command: { type: 'play' },
    });
    expect(remote.status).toBe(409);
  });

  it('歌单公开、收藏、复制和权限', async () => {
    const playlist = await agent.post('/api/music/playlists').send({ name: '测试歌单' });
    expect(playlist.status).toBe(201);
    expect(playlist.body.visibility).toBe('private');
    playlistId = playlist.body.id;

    await agent.post(`/api/music/playlists/${playlistId}/tracks`).send({ trackId }).expect(200);

    const privateTracks = await agent.get(`/api/music/playlists/${playlistId}/tracks`);
    expect(privateTracks.body.items).toHaveLength(1);

    await peerAgent.get(`/api/music/playlists/${playlistId}`).expect(404);
    await peerAgent.get(`/api/music/playlists/${playlistId}/tracks`).expect(404);
    await peerAgent.post(`/api/music/playlists/${playlistId}/tracks`).send({ trackId }).expect(404);

    await agent
      .patch(`/api/music/playlists/${playlistId}`)
      .send({ visibility: 'public' })
      .expect(200);

    const publicDetail = await peerAgent.get(`/api/music/playlists/${playlistId}`);
    expect(publicDetail.status).toBe(200);
    expect(publicDetail.body.playlist.visibility).toBe('public');
    expect(publicDetail.body.playlist.ownerId).toBe(adminId);
    expect(publicDetail.body.tracks).toHaveLength(1);

    const favorite = await peerAgent
      .post(`/api/music/playlists/${playlistId}/favorite`)
      .send({ favorite: true });
    expect(favorite.status).toBe(200);
    expect(favorite.body.favorite).toBe(true);

    const publicList = await peerAgent.get('/api/music/playlists/public');
    const found = publicList.body.items.find((item: { id: string }) => item.id === playlistId);
    expect(found?.favorite).toBe(true);
    expect(found?.favoriteCount).toBe(1);

    const favoriteList = await peerAgent.get('/api/music/playlists/favorites');
    expect(favoriteList.body.total).toBe(1);
    expect(favoriteList.body.items[0].id).toBe(playlistId);
    const peerCounts = await peerAgent.get('/api/music/tracks/counts').expect(200);
    expect(peerCounts.body.favoritePlaylists).toBe(1);

    const ownPublicList = await agent.get('/api/music/playlists/public');
    expect(ownPublicList.body.items.some((item: { id: string }) => item.id === playlistId)).toBe(
      false,
    );

    const copied = await peerAgent.post(`/api/music/playlists/${playlistId}/copy`).send({});
    expect(copied.status).toBe(201);
    copiedPlaylistId = copied.body.id;
    expect(copied.body.visibility).toBe('private');

    const copiedTracks = await peerAgent.get(`/api/music/playlists/${copiedPlaylistId}/tracks`);
    expect(copiedTracks.body.items).toHaveLength(1);

    await agent
      .patch(`/api/music/playlists/${playlistId}`)
      .send({ visibility: 'private' })
      .expect(200);
    await peerAgent.get(`/api/music/playlists/${playlistId}`).expect(404);
    expect(
      (await peerAgent.get('/api/music/playlists/public')).body.items.some(
        (item: { id: string }) => item.id === playlistId,
      ),
    ).toBe(false);
    expect(
      (await peerAgent.get('/api/music/playlists/favorites')).body.items.some(
        (item: { id: string }) => item.id === playlistId,
      ),
    ).toBe(false);
  });

  it('歌单列表和收藏歌单支持游标分页', async () => {
    const created: string[] = [];
    for (let index = 0; index < 5; index += 1) {
      const res = await agent
        .post('/api/music/playlists')
        .send({ name: `分页歌单 ${index}`, visibility: 'public' });
      created.push(res.body.id as string);
    }

    const walked: string[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < 40; page += 1) {
      const res: request.Response = await agent
        .get('/api/music/playlists')
        .query({ limit: 2, ...(cursor ? { cursor } : {}) })
        .expect(200);
      walked.push(...res.body.items.map((item: { id: string }) => item.id));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }
    expect(new Set(walked).size).toBe(walked.length);
    expect(created.every((id) => walked.includes(id))).toBe(true);

    for (const id of created) {
      await peerAgent
        .post(`/api/music/playlists/${id}/favorite`)
        .send({ favorite: true })
        .expect(200);
    }

    const favoriteIds: string[] = [];
    cursor = null;
    for (let page = 0; page < 10; page += 1) {
      const res: request.Response = await peerAgent
        .get('/api/music/playlists/favorites')
        .query({ limit: 2, ...(cursor ? { cursor } : {}) })
        .expect(200);
      favoriteIds.push(...res.body.items.map((item: { id: string }) => item.id));
      cursor = res.body.nextCursor;
      if (!cursor) break;
    }
    expect(favoriteIds).toHaveLength(5);
    expect(new Set(favoriteIds)).toEqual(new Set(created));

    await agent.get('/api/music/playlists').query({ cursor: 'broken' }).expect(400);
    await peerAgent.get('/api/music/playlists/favorites').query({ cursor: 'broken' }).expect(400);
  });

  it('批量修改歌单可见性并删除', async () => {
    const first = await agent.post('/api/music/playlists').send({ name: '批量歌单一' });
    const second = await agent.post('/api/music/playlists').send({ name: '批量歌单二' });
    const firstId = first.body.id as string;
    const secondId = second.body.id as string;

    const published = await agent
      .post('/api/music/playlists/batch/visibility')
      .send({ ids: [firstId, secondId], visibility: 'public' })
      .expect(200);
    expect(published.body).toEqual({ updated: 2, skipped: 0 });

    const peerPlaylist = await peerAgent.post('/api/music/playlists').send({ name: '别人的歌单' });
    const peerPlaylistId = peerPlaylist.body.id as string;

    const denied = await agent
      .post('/api/music/playlists/batch/visibility')
      .send({ ids: [firstId, peerPlaylistId], visibility: 'private' })
      .expect(200);
    expect(denied.body).toEqual({ updated: 1, skipped: 1 });

    const removed = await agent
      .post('/api/music/playlists/batch/delete')
      .send({ ids: [firstId, secondId, peerPlaylistId] })
      .expect(200);
    expect(removed.body).toEqual({ removed: 2, skipped: 1 });

    await peerAgent.delete(`/api/music/playlists/${peerPlaylistId}`).expect(204);
  });

  it('批量修改歌曲可见性', async () => {
    const published = await agent
      .post('/api/music/tracks/batch/visibility')
      .send({ ids: [trackId], visibility: 'public' })
      .expect(200);
    expect(published.body).toEqual({ updated: 1, skipped: 0 });

    const detail = await peerAgent.get(`/api/music/tracks/${trackId}`).expect(200);
    expect(detail.body.visibility).toBe('public');

    const hidden = await agent
      .post('/api/music/tracks/batch/visibility')
      .send({ ids: [trackId], visibility: 'private' })
      .expect(200);
    expect(hidden.body).toEqual({ updated: 1, skipped: 0 });

    await peerAgent.get(`/api/music/tracks/${trackId}`).expect(404);
  });

  it('曲目移入回收站后重新上传同内容会恢复原记录', async () => {
    const buffer = wavBuffer(4);
    const upload = await agent
      .post('/api/music/upload')
      .attach('file', buffer, { filename: 'reupload-tone.wav', contentType: 'audio/wav' });
    expect(upload.status).toBe(201);
    const id = upload.body.id as string;

    await agent.delete(`/api/music/tracks/${id}`).expect(204);
    expect(
      (await agent.get('/api/music/tracks').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(false);

    const again = await agent
      .post('/api/music/upload')
      .attach('file', buffer, { filename: 'reupload-tone-2.wav', contentType: 'audio/wav' });
    expect(again.status).toBe(201);
    expect(again.body.id).toBe(id);
    expect(again.body.duplicate).toBe(true);
    expect(again.body.restored).toBe(true);
    expect(
      (await agent.get('/api/music/tracks').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === id,
      ),
    ).toBe(true);

    await agent.delete(`/api/music/tracks/${id}`).expect(204);
    await agent
      .post('/api/music/tracks/trash/purge')
      .send({ ids: [id] })
      .expect(200);
  });

  it('删除歌曲和歌单', async () => {
    await peerAgent.delete(`/api/music/playlists/${copiedPlaylistId}`).expect(204);
    await agent.delete(`/api/music/playlists/${playlistId}`).expect(204);
    await agent.delete(`/api/music/tracks/${trackId}`).expect(204);
    expect((await agent.get('/api/music/tracks').query({ scope: 'mine' })).body.items).toHaveLength(
      0,
    );

    const playback = await agent.get('/api/music/playback');
    expect(playback.body.track).toBeNull();
    expect(playback.body.playing).toBe(false);
  });
});

describe('音乐批量与排序', () => {
  let firstId = '';
  let secondId = '';
  let thirdId = '';
  let listId = '';
  const extraPlaylistIds: string[] = [];

  it('上传三首歌曲并设置封面', async () => {
    const uploads = await Promise.all(
      [1, 2, 3].map((seconds) =>
        agent.post('/api/music/upload').attach('file', wavBuffer(seconds), {
          filename: `tone-${seconds}.wav`,
          contentType: 'audio/wav',
        }),
      ),
    );

    for (const res of uploads) {
      expect(res.status).toBe(201);
    }
    firstId = uploads[0]!.body.id;
    secondId = uploads[1]!.body.id;
    thirdId = uploads[2]!.body.id;

    await agent
      .post(`/api/music/tracks/${firstId}/edit`)
      .field('title', '第一首')
      .attach('cover', PNG, 'first.png')
      .expect(200);
    await agent
      .post(`/api/music/tracks/${thirdId}/edit`)
      .field('title', '第三首')
      .attach('cover', PNG, 'third.png')
      .expect(200);
  });

  it('曲库游标分页支持最近与标题排序', async () => {
    const first = await agent.get('/api/music/tracks').query({
      scope: 'mine',
      limit: 2,
      sort: 'recent',
    });
    expect(first.body.nextCursor).toBeTruthy();
    const second = await agent.get('/api/music/tracks').query({
      scope: 'mine',
      limit: 2,
      sort: 'recent',
      cursor: first.body.nextCursor,
    });
    const recentIds = [...first.body.items, ...second.body.items].map(
      (item: { id: string }) => item.id,
    );
    expect(new Set(recentIds).size).toBe(3);
    expect(second.body.nextCursor).toBeNull();

    for (const sort of ['title', 'artist', 'album']) {
      const head = await agent
        .get('/api/music/tracks')
        .query({ scope: 'mine', limit: 2, sort })
        .expect(200);
      expect(head.body.nextCursor).toBeTruthy();
      const tail = await agent
        .get('/api/music/tracks')
        .query({ scope: 'mine', limit: 2, sort, cursor: head.body.nextCursor })
        .expect(200);
      const ids = [...head.body.items, ...tail.body.items].map((item: { id: string }) => item.id);
      expect(new Set(ids).size).toBe(3);
    }

    await agent.get('/api/music/tracks').query({ cursor: 'broken' }).expect(400);
  });

  it('批量加入歌单并返回封面和数量', async () => {
    const playlist = await agent.post('/api/music/playlists').send({ name: '排序歌单' });
    expect(playlist.status).toBe(201);
    listId = playlist.body.id;
    expect(playlist.body.trackCount).toBe(0);
    expect(playlist.body.coverUrl).toBe('');

    const added = await agent
      .post(`/api/music/playlists/${listId}/tracks/batch`)
      .send({ ids: [firstId, secondId, thirdId] });
    expect(added.status).toBe(200);
    expect(added.body).toEqual({ added: 3, skipped: 0 });

    const again = await agent
      .post(`/api/music/playlists/${listId}/tracks/batch`)
      .send({ ids: [firstId, thirdId] });
    expect(again.body).toEqual({ added: 0, skipped: 2 });

    const listed = await agent.get('/api/music/playlists');
    const summary = listed.body.items.find((item: { id: string }) => item.id === listId) as {
      trackCount: number;
      coverUrl: string;
    };
    expect(summary.trackCount).toBe(3);
    expect(summary.coverUrl).toContain(`/api/music/cover/${firstId}`);

    const detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      firstId,
      secondId,
      thirdId,
    ]);
    expect(detail.body.playlist.coverUrl).toContain(`/api/music/cover/${firstId}`);
  });

  it('拖拽定位歌曲并更新歌单封面', async () => {
    await agent
      .patch(`/api/music/playlists/${listId}/tracks/${thirdId}/position`)
      .send({ beforeId: firstId })
      .expect(200);

    let detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      thirdId,
      firstId,
      secondId,
    ]);
    expect(detail.body.playlist.coverUrl).toContain(`/api/music/cover/${thirdId}`);

    await agent
      .patch(`/api/music/playlists/${listId}/tracks/${thirdId}/position`)
      .send({ afterId: secondId })
      .expect(200);

    detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      firstId,
      secondId,
      thirdId,
    ]);

    await agent
      .patch(`/api/music/playlists/${listId}/tracks/${firstId}/position`)
      .send({ afterId: thirdId })
      .expect(200);

    detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      secondId,
      thirdId,
      firstId,
    ]);
    // 第一首（第二首）没有封面时直接回退默认图标，不向后查找
    expect(detail.body.playlist.coverUrl).toBe('');

    // 拖到自己身上应静默忽略，不应被追加到末尾
    await agent
      .patch(`/api/music/playlists/${listId}/tracks/${secondId}/position`)
      .send({ beforeId: secondId })
      .expect(200);
    detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      secondId,
      thirdId,
      firstId,
    ]);

    await agent
      .patch(`/api/music/playlists/${listId}/tracks/${firstId}/position`)
      .send({ beforeId: secondId })
      .expect(200);
  });

  it('新加入歌单的歌曲排在最前且批量保持传入顺序', async () => {
    const created = await agent
      .post('/api/music/playlists')
      .send({ name: '置顶排序歌单' })
      .expect(201);
    const id = created.body.id as string;

    await agent.post(`/api/music/playlists/${id}/tracks`).send({ trackId: firstId }).expect(200);
    let detail = await agent.get(`/api/music/playlists/${id}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([firstId]);
    expect(detail.body.playlist.coverUrl).toContain(`/api/music/cover/${firstId}`);

    await agent
      .post(`/api/music/playlists/${id}/tracks/batch`)
      .send({ ids: [secondId, thirdId] })
      .expect(200);
    detail = await agent.get(`/api/music/playlists/${id}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      secondId,
      thirdId,
      firstId,
    ]);

    await agent.delete(`/api/music/playlists/${id}/tracks/${secondId}`).expect(200);
    detail = await agent.get(`/api/music/playlists/${id}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([thirdId, firstId]);
    expect(detail.body.playlist.coverUrl).toContain(`/api/music/cover/${thirdId}`);

    await agent.post(`/api/music/playlists/${id}/tracks`).send({ trackId: secondId }).expect(200);
    detail = await agent.get(`/api/music/playlists/${id}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([
      secondId,
      thirdId,
      firstId,
    ]);

    await agent.delete(`/api/music/playlists/${id}`).expect(204);
    await agent
      .post('/api/music/playlists/trash/purge')
      .send({ ids: [id] })
      .expect(200);
  });

  it('歌单拖拽排序', async () => {
    for (const name of ['排序甲', '排序乙', '排序丙']) {
      const res = await agent.post('/api/music/playlists').send({ name });
      extraPlaylistIds.push(res.body.id);
    }

    const [a, b, c] = extraPlaylistIds as [string, string, string];
    await agent.patch(`/api/music/playlists/${c}/position`).send({ beforeId: a }).expect(200);

    let items = (await agent.get('/api/music/playlists')).body.items as Array<{ id: string }>;
    const order = items.map((item) => item.id);
    expect(order.indexOf(c)).toBeLessThan(order.indexOf(a));
    expect(order.indexOf(a)).toBeLessThan(order.indexOf(b));

    await agent.patch(`/api/music/playlists/${c}/position`).send({ afterId: b }).expect(200);
    items = (await agent.get('/api/music/playlists')).body.items as Array<{ id: string }>;
    const nextOrder = items.map((item) => item.id);
    expect(nextOrder.indexOf(a)).toBeLessThan(nextOrder.indexOf(b));
    expect(nextOrder.indexOf(b)).toBeLessThan(nextOrder.indexOf(c));
  });

  it('批量收藏、移除和删除', async () => {
    await agent
      .post('/api/music/tracks/batch/favorite')
      .send({ ids: [firstId, secondId], favorite: true })
      .expect(200);

    const favorites = await agent.get('/api/music/tracks').query({ scope: 'favorites' });
    expect(favorites.body.items.map((track: { id: string }) => track.id).sort()).toEqual(
      [firstId, secondId].sort(),
    );

    const firstPage = await agent
      .get('/api/music/tracks')
      .query({ scope: 'favorites', limit: 1 })
      .expect(200);
    expect(firstPage.body.items).toHaveLength(1);
    expect(firstPage.body.nextCursor).toBeTruthy();
    const secondPage = await agent
      .get('/api/music/tracks')
      .query({ scope: 'favorites', limit: 1, cursor: firstPage.body.nextCursor })
      .expect(200);
    expect(secondPage.body.items).toHaveLength(1);
    expect(secondPage.body.items[0].id).not.toBe(firstPage.body.items[0].id);

    const removed = await agent
      .post(`/api/music/playlists/${listId}/tracks/batch-remove`)
      .send({ ids: [firstId, secondId] });
    expect(removed.body).toEqual({ removed: 2 });

    const detail = await agent.get(`/api/music/playlists/${listId}`);
    expect(detail.body.playlist.trackCount).toBe(1);

    const deleted = await agent
      .post('/api/music/tracks/batch/delete')
      .send({ ids: [firstId, secondId] });
    expect(deleted.body).toEqual({ removed: 2 });

    const remaining = await agent.get('/api/music/tracks').query({ scope: 'mine' });
    expect(remaining.body.items.map((track: { id: string }) => track.id)).toEqual([thirdId]);
  });

  it('批量操作超过 500 首会被拒绝', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const ids = Array.from({ length: 501 }, () => ulid());
    const res = await agent.post('/api/music/tracks/batch/favorite').send({ ids, favorite: true });
    expect(res.status).toBe(400);
    expect(res.body.detail).toContain('500');
  });

  it('播放队列上限跟随单歌单上限（默认 2000 首）', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const over = Array.from({ length: 2001 }, () => ulid());
    const rejected = await agent
      .put('/api/music/playback')
      .send({ queue: over, deviceId: 'test-device' });
    expect(rejected.status).toBe(400);

    const accepted = await agent
      .put('/api/music/playback')
      .send({ queue: [thirdId], deviceId: 'test-device', claim: true });
    expect(accepted.status).toBe(200);
    expect(accepted.body.queue).toHaveLength(1);
  });

  it('播放队列读取不会截断到 500 首', async () => {
    const { ulid } = await import('../src/utils/id.js');
    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const now = Date.now();
    const ids = Array.from({ length: 520 }, (_, index) => {
      const id = ulid();
      musicRepo.createTrack({
        id,
        userId: adminId,
        title: `队列歌曲 ${index + 1}`,
        artist: '',
        album: '',
        duration: 1,
        path: `tests/queue-${index + 1}.mp3`,
        cover: '',
        lyrics: '',
        visibility: 'private',
        size: 1,
        titleSort: `队列歌曲 ${index + 1}`,
        artistSort: '',
        albumSort: '',
        now,
      });
      return id;
    });

    try {
      const saved = await agent
        .put('/api/music/playback')
        .send({ queue: ids, deviceId: 'queue-device', claim: true })
        .expect(200);
      expect(saved.body.queue).toHaveLength(ids.length);

      const loaded = await agent.get('/api/music/playback').expect(200);
      expect(loaded.body.queue).toHaveLength(ids.length);
      expect(loaded.body.queue[ids.length - 1].id).toBe(ids[ids.length - 1]);
    } finally {
      for (const id of ids) musicRepo.removeTrack(id);
      await agent
        .put('/api/music/playback')
        .send({ queue: [], deviceId: 'queue-device', claim: true })
        .expect(200);
    }
  });

  it('音乐回收站：歌曲和歌单独立恢复', async () => {
    const upload = await agent
      .post('/api/music/upload')
      .attach('file', wavBuffer(1), { filename: 'trash-tone.wav', contentType: 'audio/wav' });
    expect(upload.status).toBe(201);
    const trashTrackId = upload.body.id as string;
    await agent
      .post(`/api/music/tracks/${trashTrackId}/edit`)
      .attach('cover', PNG, 'trash-cover.png')
      .expect(200);
    await uploadMusicVideo(trashTrackId, mp4Buffer(1024, 'T'), 'trash-mv.mp4');
    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const trashVideoHash = musicRepo.findTrack(trashTrackId)?.video_path ?? '';
    expect(existsSync(libraryFile(trashVideoHash))).toBe(true);
    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: '回收站测试歌单' })
      .expect(201);
    await agent
      .post(`/api/music/playlists/${playlist.body.id}/tracks`)
      .send({ trackId: trashTrackId })
      .expect(200);

    await agent.delete(`/api/music/tracks/${trashTrackId}`).expect(204);
    const hiddenPlaylist = await agent.get(`/api/music/playlists/${playlist.body.id}`).expect(200);
    expect(hiddenPlaylist.body.tracks).toHaveLength(0);
    expect(
      (await agent.get('/api/music/tracks/trash')).body.items.some(
        (item: { id: string }) => item.id === trashTrackId,
      ),
    ).toBe(true);
    await agent.get(`/api/music/cover/${trashTrackId}`).query({ size: 128 }).expect(200);
    await peerAgent.get(`/api/music/cover/${trashTrackId}`).expect(404);
    // 软删除后音频和 MV 都不再对外提供，但文件仍然保留，恢复后还能播放
    await agent.get(`/api/music/video/${trashTrackId}`).expect(404);
    expect(existsSync(libraryFile(trashVideoHash))).toBe(true);

    await agent
      .post('/api/music/tracks/trash/restore')
      .send({ ids: [trashTrackId] })
      .expect(200);
    await agent.get(`/api/music/video/${trashTrackId}`).expect(200);
    const restoredPlaylist = await agent
      .get(`/api/music/playlists/${playlist.body.id}`)
      .expect(200);
    expect(restoredPlaylist.body.tracks.map((item: { id: string }) => item.id)).toContain(
      trashTrackId,
    );

    await agent.delete(`/api/music/tracks/${trashTrackId}`).expect(204);
    await agent.delete(`/api/music/playlists/${playlist.body.id}`).expect(204);
    expect(
      (await agent.get('/api/music/playlists/trash')).body.items.some(
        (item: { id: string }) => item.id === playlist.body.id,
      ),
    ).toBe(true);

    await agent
      .post('/api/music/playlists/trash/purge')
      .send({ ids: [playlist.body.id] })
      .expect(200);
    expect(
      (await agent.get('/api/music/tracks/trash')).body.items.some(
        (item: { id: string }) => item.id === trashTrackId,
      ),
    ).toBe(true);

    await agent
      .post('/api/music/tracks/trash/restore')
      .send({ ids: [trashTrackId] })
      .expect(200);
    expect(
      (await agent.get('/api/music/tracks').query({ scope: 'mine' })).body.items.some(
        (item: { id: string }) => item.id === trashTrackId,
      ),
    ).toBe(true);

    await agent.delete(`/api/music/tracks/${trashTrackId}`).expect(204);
    await agent
      .post('/api/music/tracks/trash/purge')
      .send({ ids: [trashTrackId] })
      .expect(200);
    // 彻底删除只释放引用，文件库文件仍保留，由超级管理员手动清理
    expect(existsSync(libraryFile(trashVideoHash))).toBe(true);
  });

  it('上传歌曲可直接加入指定歌单，重复歌曲也会加入，非法歌单拒绝上传', async () => {
    const target = await agent
      .post('/api/music/playlists')
      .send({ name: '上传直入歌单' })
      .expect(201);
    const targetId = target.body.id as string;
    const duplicateTarget = await agent
      .post('/api/music/playlists')
      .send({ name: '重复歌曲目标歌单' })
      .expect(201);
    const duplicateTargetId = duplicateTarget.body.id as string;

    const buffer = seededWavBuffer(0x51a7);
    const first = await agent
      .post('/api/music/upload')
      .field('visibility', 'public')
      .field('playlistId', targetId)
      .attach('file', buffer, { filename: 'direct-playlist.wav', contentType: 'audio/wav' });
    expect(first.status).toBe(201);
    expect(first.body.visibility).toBe('public');
    expect(first.body.duplicate).toBe(false);

    let detail = await agent.get(`/api/music/playlists/${targetId}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([first.body.id]);
    expect(detail.body.playlist.trackCount).toBe(1);

    // 重复歌曲再次上传到另一个歌单：不新增曲目，但会加入目标歌单
    const duplicate = await agent
      .post('/api/music/upload')
      .field('playlistId', duplicateTargetId)
      .attach('file', buffer, { filename: 'direct-playlist-again.wav', contentType: 'audio/wav' });
    expect(duplicate.status).toBe(201);
    expect(duplicate.body.id).toBe(first.body.id);
    expect(duplicate.body.duplicate).toBe(true);
    detail = await agent.get(`/api/music/playlists/${duplicateTargetId}`).expect(200);
    expect(detail.body.tracks.map((track: { id: string }) => track.id)).toEqual([first.body.id]);

    // 不存在的歌单、他人的歌单都应拒绝上传，且不创建曲目
    await agent
      .post('/api/music/upload')
      .field('playlistId', 'not-a-playlist')
      .attach('file', seededWavBuffer(0x6001), {
        filename: 'invalid-playlist.wav',
        contentType: 'audio/wav',
      })
      .expect(404);
    await peerAgent
      .post('/api/music/upload')
      .field('playlistId', targetId)
      .attach('file', seededWavBuffer(0x6002), {
        filename: 'peer-wrong-playlist.wav',
        contentType: 'audio/wav',
      })
      .expect(404);
    const peerTracks = await peerAgent
      .get('/api/music/tracks')
      .query({ scope: 'mine' })
      .expect(200);
    expect(
      peerTracks.body.items.some(
        (item: { title: string }) => item.title === 'peer-wrong-playlist',
      ),
    ).toBe(false);

    await agent.delete(`/api/music/tracks/${first.body.id}`).expect(204);
    await agent
      .post('/api/music/tracks/trash/purge')
      .send({ ids: [first.body.id] })
      .expect(200);
    for (const id of [targetId, duplicateTargetId]) {
      await agent.delete(`/api/music/playlists/${id}`).expect(204);
      await agent.post('/api/music/playlists/trash/purge').send({ ids: [id] }).expect(200);
    }
  });

  it('counts 返回歌曲与歌单回收站数量', async () => {
    const upload = await agent
      .post('/api/music/upload')
      .attach('file', seededWavBuffer(0x7001), {
        filename: 'counts-trash.wav',
        contentType: 'audio/wav',
      });
    expect(upload.status).toBe(201);
    const trackId = upload.body.id as string;
    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: '回收站计数歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;

    const before = await agent.get('/api/music/tracks/counts').expect(200);
    await agent.delete(`/api/music/tracks/${trackId}`).expect(204);
    await agent.delete(`/api/music/playlists/${playlistId}`).expect(204);

    const afterDelete = await agent.get('/api/music/tracks/counts').expect(200);
    expect(afterDelete.body.trashTracks).toBe(before.body.trashTracks + 1);
    expect(afterDelete.body.trashPlaylists).toBe(before.body.trashPlaylists + 1);

    await agent
      .post('/api/music/tracks/trash/restore')
      .send({ ids: [trackId] })
      .expect(200);
    await agent
      .post('/api/music/playlists/trash/restore')
      .send({ ids: [playlistId] })
      .expect(200);
    const afterRestore = await agent.get('/api/music/tracks/counts').expect(200);
    expect(afterRestore.body.trashTracks).toBe(before.body.trashTracks);
    expect(afterRestore.body.trashPlaylists).toBe(before.body.trashPlaylists);

    await agent.delete(`/api/music/tracks/${trackId}`).expect(204);
    await agent
      .post('/api/music/tracks/trash/purge')
      .send({ ids: [trackId] })
      .expect(200);
    await agent.delete(`/api/music/playlists/${playlistId}`).expect(204);
    await agent
      .post('/api/music/playlists/trash/purge')
      .send({ ids: [playlistId] })
      .expect(200);
  });

  it('清理批量测试数据', async () => {
    for (const id of extraPlaylistIds) {
      await agent.delete(`/api/music/playlists/${id}`).expect(204);
    }
    await agent.delete(`/api/music/playlists/${listId}`).expect(204);
    await agent.delete(`/api/music/tracks/${thirdId}`).expect(204);
  });
});

describe('聊天', () => {
  it('发送消息、未读数、联系人', async () => {
    const sent = await peerAgent
      .post(`/api/chat/conversations/${chatConversationId}/messages`)
      .send({ type: 'text', text: '你好，管理员' });

    expect(sent.status).toBe(201);
    expect(sent.body.mine).toBe(true);

    const contacts = await agent.get('/api/chat/conversations');
    const contact = contacts.body.items.find(
      (item: { id: string }) => item.id === chatConversationId,
    );
    expect(contact.unread).toBe(1);
    expect(contact.lastMessage.content).toBe('你好，管理员');

    const messages = await agent.get(`/api/chat/conversations/${chatConversationId}/messages`);
    expect(messages.body.items).toHaveLength(1);
    expect(messages.body.items[0].mine).toBe(false);

    await agent.post(`/api/chat/conversations/${chatConversationId}/read`).expect(200);
    const after = await agent.get('/api/chat/conversations');
    expect(
      after.body.items.find((item: { id: string }) => item.id === chatConversationId).unread,
    ).toBe(0);
  });

  it('断点续传上传图片并发送图片消息', async () => {
    const init = await peerAgent.post('/api/uploads').send({
      purpose: 'chat',
      kind: 'image',
      name: 'pic.png',
      mime: 'image/png',
      size: PNG.length,
    });

    expect(init.status).toBe(201);
    const uploadId = init.body.id as string;

    const chunk = await peerAgent
      .patch(`/api/uploads/${uploadId}`)
      .query({ offset: 0 })
      .set('Content-Type', 'application/octet-stream')
      .send(PNG);

    expect(chunk.body.offset).toBe(PNG.length);

    const upload = await peerAgent.post(`/api/uploads/${uploadId}/complete`);
    expect(upload.status).toBe(200);
    expect(upload.body.key).toMatch(/^[a-f0-9]{64}$/);

    // 聊天附件进入文件库三级哈希路径
    const key = upload.body.key as string;
    expect(existsSync(libraryFile(key))).toBe(true);

    const sent = await peerAgent
      .post(`/api/chat/conversations/${chatConversationId}/messages`)
      .send({
        type: 'image',
        key,
        name: 'pic.png',
      });

    expect(sent.status).toBe(201);

    const file = await agent.get(sent.body.fileUrl);
    expect(file.status).toBe(200);
    expect(file.headers['content-type']).toContain('image/png');
    expect(String(file.headers['content-disposition'])).toMatch(/^inline/);
    expect(sent.body.size).toBe(PNG.length);
    expect(sent.body.thumbUrl).toBe(sent.body.fileUrl);

    // download=1 强制以附件下载
    const download = await agent.get(`${sent.body.fileUrl}?download=1`);
    expect(download.status).toBe(200);
    expect(String(download.headers['content-disposition'])).toMatch(/^attachment/);

    // 非会话参与者不能读取聊天附件
    await managerAgent.get(`/api/chat/file/${key}`).expect(404);
    await managerAgent.get(`/api/chat/thumb/${key}`).expect(404);

    const thumb = await agent.get(`/api/chat/thumb/${key}`);
    expect(thumb.status).toBe(200);
    expect(thumb.headers['content-type']).toContain('image/webp');

    // 断点下载
    const partial = await agent.get(sent.body.fileUrl).set('Range', 'bytes=0-7');
    expect(partial.status).toBe(206);
    expect(partial.headers['content-range']).toBe(`bytes 0-7/${PNG.length}`);
  });

  it('允许给自己发消息（文件传输助手）', async () => {
    const res = await agent
      .post(`/api/chat/conversations/${selfConversationId}/messages`)
      .send({ type: 'text', text: 'self note' });
    expect(res.status).toBe(201);

    const contacts = await agent.get('/api/chat/conversations');
    const self = contacts.body.items.find((item: { id: string }) => item.id === selfConversationId);
    expect(self.self).toBe(true);
    expect(self.lastMessage.content).toBe('self note');
  });

  it('聊天草稿会保存到服务器，发送消息后清空', async () => {
    const saved = await peerAgent
      .patch(`/api/chat/conversations/${chatConversationId}/draft`)
      .send({ content: '还没发完的草稿' });
    expect(saved.status).toBe(200);
    expect(saved.body.content).toBe('还没发完的草稿');

    const fetched = await peerAgent.get(`/api/chat/conversations/${chatConversationId}/draft`);
    expect(fetched.body.content).toBe('还没发完的草稿');

    const contacts = await peerAgent.get('/api/chat/conversations');
    const admin = contacts.body.items.find(
      (item: { id: string }) => item.id === chatConversationId,
    );
    expect(admin.draft).toBe('还没发完的草稿');

    await peerAgent
      .post(`/api/chat/conversations/${chatConversationId}/messages`)
      .send({ type: 'text', text: '发出去了' })
      .expect(201);

    const cleared = await peerAgent.get(`/api/chat/conversations/${chatConversationId}/draft`);
    expect(cleared.body.content).toBe('');
  });
});

describe('音乐删除后续播', () => {
  it('删除当前歌曲后只从队列移除该曲并接着播放下一首', async () => {
    const uploads = await Promise.all(
      [0x9101, 0x9102, 0x9103].map((seed) =>
        agent
          .post('/api/music/upload')
          .attach('file', seededWavBuffer(seed), {
            filename: `playback-${seed}.wav`,
            contentType: 'audio/wav',
          }),
      ),
    );
    const ids = uploads.map((res) => res.body.id as string);
    const [firstId, secondId, thirdId] = ids as [string, string, string];
    try {
      await agent
        .put('/api/music/playback')
        .send({
          trackId: secondId,
          queue: ids,
          position: 10,
          playing: true,
          repeat: 'all',
          shuffle: false,
          deviceId: 'delete-device',
          deviceName: '删除测试端',
          claim: true,
        })
        .expect(200);

      // 删除非当前歌曲：当前歌曲与进度不受影响，只从队列移除被删歌曲
      await agent.delete(`/api/music/tracks/${firstId}`).expect(204);
      const afterRemovedQueueTrack = await agent.get('/api/music/playback').expect(200);
      expect(afterRemovedQueueTrack.body.track.id).toBe(secondId);
      expect(afterRemovedQueueTrack.body.queue.map((track: { id: string }) => track.id)).toEqual([
        secondId,
        thirdId,
      ]);
      expect(afterRemovedQueueTrack.body.position).toBeCloseTo(10);
      expect(afterRemovedQueueTrack.body.playing).toBe(true);

      // 删除当前歌曲：按原队列顺序接续下一首并保持播放状态
      await agent.delete(`/api/music/tracks/${secondId}`).expect(204);
      const afterRemovedCurrent = await agent.get('/api/music/playback').expect(200);
      expect(afterRemovedCurrent.body.track.id).toBe(thirdId);
      expect(afterRemovedCurrent.body.queue.map((track: { id: string }) => track.id)).toEqual([
        thirdId,
      ]);
      expect(afterRemovedCurrent.body.position).toBe(0);
      expect(afterRemovedCurrent.body.playing).toBe(true);
    } finally {
      for (const id of ids) {
        await agent.delete(`/api/music/tracks/${id}`);
        await agent.post('/api/music/tracks/trash/purge').send({ ids: [id] });
      }
      await agent
        .put('/api/music/playback')
        .send({
          trackId: null,
          queue: [],
          deviceId: 'delete-device',
          claim: true,
        })
        .catch(() => undefined);
    }
  });
});
