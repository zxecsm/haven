import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'bulk-pass-123';
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;
let adminId = '';

async function createNote(title: string): Promise<string> {
  const res = await agent.post('/api/notes').send({ title, content: '' }).expect(201);
  return res.body.id as string;
}

async function seedTracks(count: number, prefix: string): Promise<string[]> {
  const { musicRepo } = await import('../src/db/repos/music.repo.js');
  const { transaction } = await import('../src/db/client.js');
  const { ulid } = await import('../src/utils/id.js');
  const now = Date.now();

  return transaction(() => {
    const ids: string[] = [];
    for (let index = 0; index < count; index += 1) {
      const id = ulid();
      musicRepo.createTrack({
        id,
        userId: adminId,
        title: `${prefix} ${index}`,
        artist: `${prefix} 艺人`,
        album: `${prefix} 专辑`,
        duration: 1,
        path: `bulk/${prefix}/${id}.mp3`,
        cover: '',
        lyrics: '',
        visibility: 'private',
        size: 1,
        titleSort: `${prefix} ${index}`,
        artistSort: `${prefix} 艺人`,
        albumSort: `${prefix} 专辑`,
        now: now + index,
      });
      ids.push(id);
    }
    return ids;
  });
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-bulk-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  const { userRepo } = await import('../src/db/repos/user.repo.js');
  adminId = userRepo.findByUsername('admin')?.id ?? '';

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD }).expect(200);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('统一批量操作', () => {
  it('limits.bulk 默认 5000，支持动态更新并立即校验边界', async () => {
    const { getConfig } = await import('../src/config/index.js');
    const { INTERNAL_BATCH_SIZE, chunkInternal, getBulkLimit } =
      await import('../src/utils/batch.js');

    expect(getConfig().limits.bulk).toBe(5000);
    expect(getBulkLimit()).toBe(5000);
    expect(INTERNAL_BATCH_SIZE).toBe(500);

    const chunks = chunkInternal(Array.from({ length: 1201 }, (_, index) => index));
    expect(chunks.map((chunk) => chunk.length)).toEqual([500, 500, 201]);
    expect(chunks.flat()).toEqual(Array.from({ length: 1201 }, (_, index) => index));

    const initial = await agent.get('/api/admin/config').expect(200);
    expect(initial.body.limits.bulk).toBe(5000);

    await agent
      .put('/api/admin/config')
      .send({ limits: { bulk: 0 } })
      .expect(400);
    await agent
      .put('/api/admin/config')
      .send({ limits: { bulk: 1_000_001 } })
      .expect(400);

    const ids = [
      await createNote('动态批量一'),
      await createNote('动态批量二'),
      await createNote('动态批量三'),
    ];

    try {
      const updated = await agent
        .put('/api/admin/config')
        .send({
          limits: {
            bulk: 2,
            clipboard: { maxMb: 3 },
            notifications: { max: 321 },
            tasks: { history: 45 },
            ssh: { hosts: 12, groups: 7 },
          },
          uploads: { avatar: 3 * 1024 * 1024, musicCover: 4 * 1024 * 1024 },
        })
        .expect(200);
      expect(updated.body.limits.bulk).toBe(2);
      expect(getBulkLimit()).toBe(2);
      const limits = await agent.get('/api/users/limits').expect(200);
      expect(limits.body).toEqual({
        bulk: 2,
        clipboardMaxMb: 3,
        notificationsMax: 321,
        tasksHistory: 45,
        sshHosts: 12,
        sshGroups: 7,
        avatarMaxBytes: 3 * 1024 * 1024,
        musicCoverMaxBytes: 4 * 1024 * 1024,
      });

      const denied = await agent.post('/api/notes/batch/delete').send({ ids });
      expect(denied.status).toBe(400);
      expect(denied.body.detail).toContain('一次最多操作 2 项');

      const before = await agent.get('/api/notes').query({ limit: 10 }).expect(200);
      expect(before.body.items).toHaveLength(3);
      expect(new Set(before.body.items.map((item: { id: string }) => item.id))).toEqual(
        new Set(ids),
      );

      // 调大后同一请求立即可用，不需要重启或重建路由
      await agent
        .put('/api/admin/config')
        .send({ limits: { bulk: 3 } })
        .expect(200);
      const deleted = await agent.post('/api/notes/batch/delete').send({ ids }).expect(200);
      expect(deleted.body).toEqual({ removed: 3 });
    } finally {
      await agent
        .put('/api/admin/config')
        .send({
          limits: {
            bulk: 5000,
            clipboard: { maxMb: 2 },
            notifications: { max: 1000 },
            tasks: { history: 100 },
            ssh: { hosts: 1000, groups: 200 },
          },
          uploads: { avatar: 5 * 1024 * 1024, musicCover: 5 * 1024 * 1024 },
        })
        .expect(200);
    }

    expect(getBulkLimit()).toBe(5000);
    expect((await agent.get('/api/users/limits').expect(200)).body).toEqual({
      bulk: 5000,
      clipboardMaxMb: 2,
      notificationsMax: 1000,
      tasksHistory: 100,
      sshHosts: 1000,
      sshGroups: 200,
      avatarMaxBytes: 5 * 1024 * 1024,
      musicCoverMaxBytes: 5 * 1024 * 1024,
    });
  });

  it('笔记批量移入回收站、恢复和彻底删除可跨 500 分片处理', async () => {
    const { noteRepo } = await import('../src/db/repos/note.repo.js');
    const { transaction } = await import('../src/db/client.js');
    const { ulid } = await import('../src/utils/id.js');
    const now = Date.now();
    const ids = transaction(() => {
      const created: string[] = [];
      for (let index = 0; index < 520; index += 1) {
        const id = ulid();
        noteRepo.create({
          id,
          userId: adminId,
          notebookId: null,
          parentNoteId: null,
          title: `批量笔记 ${index}`,
          content: '',
          excerpt: '',
          tagsText: '',
          sortOrder: index,
          now: now + index,
        });
        created.push(id);
      }
      return created;
    });

    const moved = await agent
      .post('/api/notes/batch/move')
      .send({ ids, notebookId: null })
      .expect(200);
    expect(moved.body.moved).toBe(520);
    expect(moved.body.notes).toHaveLength(520);

    const trashed = await agent.post('/api/notes/batch/delete').send({ ids }).expect(200);
    expect(trashed.body).toEqual({ removed: 520 });

    const restored = await agent.post('/api/notes/trash/restore-batch').send({ ids }).expect(200);
    expect(restored.body).toEqual({ restored: 520, skipped: 0 });

    await agent.post('/api/notes/batch/delete').send({ ids }).expect(200);
    const purged = await agent.post('/api/notes/trash/purge').send({ ids }).expect(200);
    expect(purged.body).toEqual({ purged: 520, skipped: 0 });
  });

  it('笔记批量移动按 ids 传入顺序排布并去重保留首次出现', async () => {
    const n1 = await createNote('排序笔记一');
    const n2 = await createNote('排序笔记二');
    const n3 = await createNote('排序笔记三');

    const moved = await agent
      .post('/api/notes/batch/move')
      .send({ ids: [n3, n1, n2, n3], notebookId: null })
      .expect(200);

    expect(moved.body.moved).toBe(3);
    expect(moved.body.notes.map((item: { id: string }) => item.id)).toEqual([n3, n1, n2]);
    const sortOrders = moved.body.notes.map((item: { sortOrder: number }) => item.sortOrder);
    expect(sortOrders[0] - sortOrders[1]).toBe(1024);
    expect(sortOrders[1] - sortOrders[2]).toBe(1024);

    // 列表按 sort_order DESC 排布，传入的第一个在最前面
    const listed = await agent.get('/api/notes').query({ limit: 10 }).expect(200);
    expect(listed.body.items.slice(0, 3).map((item: { id: string }) => item.id)).toEqual([
      n3,
      n1,
      n2,
    ]);
  });

  it('超过 500 条的批量写入保持顺序与去重，失败时不产生部分写入', async () => {
    const trackIds = await seedTracks(520, '批量顺序');
    const ordered = [...trackIds].reverse();
    const payload = [
      ...ordered.slice(0, 100),
      ordered[0]!,
      ...ordered.slice(100),
      ordered[ordered.length - 1]!,
    ];

    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: '超过五百首的歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;

    const added = await agent
      .post(`/api/music/playlists/${playlistId}/tracks/batch`)
      .send({ ids: payload })
      .expect(200);
    expect(added.body).toEqual({ added: 520, skipped: 0 });

    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    expect(musicRepo.playlistItemOrder(playlistId).map((item) => item.track_id)).toEqual(ordered);

    const detail = await agent.get(`/api/music/playlists/${playlistId}/tracks`).expect(200);
    expect(detail.body.items.map((item: { id: string }) => item.id)).toEqual(ordered);

    // SQL IN 查询跨越 500 条内部批次仍返回完整结果
    expect(musicRepo.findTracksForViewer(adminId, payload)).toHaveLength(520);

    // 其中一个 ID 不合法时整批失败，前面的合法歌曲不会落库
    const [extraTrackId] = await seedTracks(1, '批量原子性');
    const missingId = (await import('../src/utils/id.js')).ulid();
    await agent
      .post(`/api/music/playlists/${playlistId}/tracks/batch`)
      .send({ ids: [extraTrackId!, missingId] })
      .expect(404);
    expect(musicRepo.playlistItemOrder(playlistId)).toHaveLength(520);
    expect(
      musicRepo.playlistItemOrder(playlistId).some((item) => item.track_id === extraTrackId),
    ).toBe(false);
  });

  it('音乐歌单批量拖动按 ids 顺序重排并重写排序值', async () => {
    const trackIds = await seedTracks(4, '歌单拖动');
    const [a, b, c, d] = trackIds as [string, string, string, string];
    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const { ulid } = await import('../src/utils/id.js');

    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: '拖动排序歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;
    await agent
      .post(`/api/music/playlists/${playlistId}/tracks/batch`)
      .send({ ids: [a, b, c, d] })
      .expect(200);

    // 不指定锚点时移动到末尾，重复 id 只保留首次出现顺序
    await agent
      .patch(`/api/music/playlists/${playlistId}/tracks/position`)
      .send({ ids: [d, b, b] })
      .expect(200);

    expect(musicRepo.playlistItemOrder(playlistId)).toEqual([
      { track_id: a, sort_order: 1024 },
      { track_id: c, sort_order: 2048 },
      { track_id: d, sort_order: 3072 },
      { track_id: b, sort_order: 4096 },
    ]);

    // 指定 afterId 时整体插入到锚点之后，全部重写为 (index + 1) * 1024
    await agent
      .patch(`/api/music/playlists/${playlistId}/tracks/position`)
      .send({ ids: [b, a], afterId: d })
      .expect(200);

    expect(musicRepo.playlistItemOrder(playlistId)).toEqual([
      { track_id: c, sort_order: 1024 },
      { track_id: d, sort_order: 2048 },
      { track_id: b, sort_order: 3072 },
      { track_id: a, sort_order: 4096 },
    ]);

    const listed = await agent.get(`/api/music/playlists/${playlistId}/tracks`).expect(200);
    expect(listed.body.items.map((item: { id: string }) => item.id)).toEqual([c, d, b, a]);

    // 包含不存在的歌曲时整批失败，原顺序与排序值保持不变
    await agent
      .patch(`/api/music/playlists/${playlistId}/tracks/position`)
      .send({ ids: [c, ulid()] })
      .expect(404);
    expect(musicRepo.playlistItemOrder(playlistId)).toEqual([
      { track_id: c, sort_order: 1024 },
      { track_id: d, sort_order: 2048 },
      { track_id: b, sort_order: 3072 },
      { track_id: a, sort_order: 4096 },
    ]);
  });

  it('SSH 批量排序遵循传入顺序，导入超过 500 台主机可一次完成', async () => {
    const quickGroups: string[] = [];
    for (const title of ['快捷甲', '快捷乙', '快捷丙']) {
      const res = await agent.post('/api/ssh/quick/groups').send({ title }).expect(201);
      quickGroups.push(res.body.id as string);
    }
    const [qg1, qg2, qg3] = quickGroups as [string, string, string];
    await agent
      .post('/api/ssh/quick/groups/batch/position')
      .send({ ids: [qg3, qg1, qg2, qg1] })
      .expect(200);

    let quick = await agent.get('/api/ssh/quick').expect(200);
    expect(quick.body.groups.map((group: { id: string }) => group.id)).toEqual([qg3, qg1, qg2]);

    const commands: string[] = [];
    for (const title of ['命令一', '命令二', '命令三']) {
      const res = await agent
        .post('/api/ssh/quick/commands')
        .send({ groupId: qg1, title, command: `echo ${title}` })
        .expect(201);
      commands.push(res.body.id as string);
    }
    const [c1, c2, c3] = commands as [string, string, string];
    await agent
      .post('/api/ssh/quick/commands/batch/position')
      .send({ groupId: qg1, ids: [c3, c1, c2, c2] })
      .expect(200);
    quick = await agent.get('/api/ssh/quick').expect(200);
    expect(
      quick.body.groups
        .find((group: { id: string }) => group.id === qg1)
        .commands.map((item: { id: string }) => item.id),
    ).toEqual([c3, c1, c2]);

    const groups: string[] = [];
    for (const name of ['分组甲', '分组乙', '分组丙']) {
      const res = await agent.post('/api/ssh/groups').send({ name }).expect(201);
      groups.push(res.body.id as string);
    }
    const [g1, g2, g3] = groups as [string, string, string];
    await agent
      .post('/api/ssh/groups/batch/position')
      .send({ ids: [g3, g1, g2] })
      .expect(200);
    let tree = await agent.get('/api/ssh/tree').expect(200);
    expect(tree.body.groups.map((group: { id: string }) => group.id)).toEqual([g3, g1, g2]);

    const hosts: string[] = [];
    for (const title of ['主机一', '主机二', '主机三', '主机四']) {
      const res = await agent
        .post('/api/ssh/hosts')
        .send({
          title,
          host: '127.0.0.1',
          port: 22,
          username: 'root',
          authType: 'password',
          password: 'secret',
          groupId: g3,
        })
        .expect(201);
      hosts.push(res.body.id as string);
    }
    const [h1, h2, h3, h4] = hosts as [string, string, string, string];
    await agent
      .post('/api/ssh/hosts/batch/position')
      .send({ groupId: g3, ids: [h4, h2, h1, h3, h2] })
      .expect(200);
    tree = await agent.get('/api/ssh/tree').expect(200);
    expect(
      tree.body.hosts
        .filter((host: { groupId: string | null }) => host.groupId === g3)
        .map((host: { id: string }) => host.id),
    ).toEqual([h4, h2, h1, h3]);

    const importedHosts = Array.from({ length: 520 }, (_, index) => ({
      title: `批量导入主机-${String(index).padStart(3, '0')}`,
      host: `192.0.2.${(index % 250) + 1}`,
      port: 20_000 + index,
      username: 'root',
      authType: 'password' as const,
      password: 'bulk-secret',
      groupPath: ['批量导入分组'],
    }));
    const imported = await agent
      .post('/api/ssh/import')
      .send({
        format: 'haven-ssh',
        version: 1,
        hosts: {
          groups: [{ name: '批量导入分组', path: ['批量导入分组'] }],
          items: importedHosts,
        },
      })
      .expect(200);

    expect(imported.body.hostsImported).toBe(520);
    expect(imported.body.hostsSkipped).toBe(0);
    expect(imported.body.groupsCreated).toBe(1);

    tree = await agent.get('/api/ssh/tree').expect(200);
    expect(tree.body.groups.some((group: { name: string }) => group.name === '批量导入分组')).toBe(
      true,
    );
    expect(
      tree.body.hosts.filter((host: { title: string }) => host.title.startsWith('批量导入主机-')),
    ).toHaveLength(520);
  });

  it('批量设置歌曲可见性超过 999 首不会触发 SQLite 表达式深度上限', async () => {
    const trackIds = await seedTracks(1000, '批量可见性');
    const publicRes = await agent
      .post('/api/music/tracks/batch/visibility')
      .send({ ids: trackIds, visibility: 'public' })
      .expect(200);
    expect(publicRes.body).toEqual({ updated: 1000, skipped: 0 });

    const privateRes = await agent
      .post('/api/music/tracks/batch/visibility')
      .send({ ids: trackIds, visibility: 'private' })
      .expect(200);
    expect(privateRes.body).toEqual({ updated: 1000, skipped: 0 });
  });

  it('Subsonic 歌单列表返回超过 500 个完整歌单', async () => {
    const trackIds = await seedTracks(3, 'subsonic 批量');
    const playlist = await agent
      .post('/api/music/playlists')
      .send({ name: 'Subsonic 批量歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;
    await agent
      .post(`/api/music/playlists/${playlistId}/tracks/batch`)
      .send({ ids: trackIds })
      .expect(200);

    const { musicRepo } = await import('../src/db/repos/music.repo.js');
    const { transaction } = await import('../src/db/client.js');
    const { ulid } = await import('../src/utils/id.js');

    const before = musicRepo.countActivePlaylists(adminId);
    const extraCount = Math.max(505, 501 - before);
    const extraNames: string[] = [];
    transaction(() => {
      const now = Date.now();
      for (let index = 0; index < extraCount; index += 1) {
        const name = `Subsonic 额外歌单 ${String(index).padStart(3, '0')}`;
        extraNames.push(name);
        musicRepo.createPlaylist({
          id: ulid(),
          userId: adminId,
          name,
          visibility: 'private',
          sortOrder: 10_000 + index,
          now: now + index,
        });
      }
    });

    const account = await agent.post('/api/music/subsonic').expect(200);
    const password = account.body.password as string;
    const query = {
      u: 'admin',
      p: password,
      v: '1.16.1',
      c: 'haven-test',
      f: 'json',
    };

    const list = await agent.get('/rest/getPlaylists').query(query).expect(200);
    const payload = list.body['subsonic-response'];
    expect(payload.status).toBe('ok');
    const playlists = payload.playlists.playlist as Array<{ name: string; songCount: number }>;
    expect(playlists).toHaveLength(before + extraCount);
    expect(playlists.length).toBeGreaterThanOrEqual(501);

    const names = new Set(playlists.map((item) => item.name));
    expect(extraNames.every((name) => names.has(name))).toBe(true);
    expect(names.has('Subsonic 批量歌单')).toBe(true);
    expect(playlists.find((item) => item.name === 'Subsonic 批量歌单')?.songCount).toBe(3);

    const detail = await agent
      .get('/rest/getPlaylist')
      .query({ ...query, id: `pl-${playlistId}` })
      .expect(200);
    const detailPlaylist = detail.body['subsonic-response'].playlist;
    expect(detailPlaylist.songCount).toBe(3);
    expect(detailPlaylist.entry.map((entry: { id: string }) => entry.id)).toEqual(
      trackIds.map((id) => `tr-${id}`),
    );
  });
});
