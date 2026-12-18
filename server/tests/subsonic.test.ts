import { createHash } from 'node:crypto';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const PASSWORD = 'subsonic-admin-pass';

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
let agent: ReturnType<typeof request.agent>;
let subsonicPassword = '';
let trackId = '';
let secondTrackId = '';
let albumId = '';
let artistId = '';

function auth(extra: Record<string, string | number | undefined> = {}) {
  return {
    u: 'admin',
    p: subsonicPassword,
    v: '1.16.1',
    c: 'haven-test',
    f: 'json',
    ...extra,
  };
}

function tokenAuth(salt: string, extra: Record<string, string | number | undefined> = {}) {
  const token = createHash('md5').update(`${subsonicPassword}${salt}`).digest('hex');
  return {
    u: 'admin',
    t: token,
    s: salt,
    v: '1.16.1',
    c: 'haven-test',
    f: 'json',
    ...extra,
  };
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-subsonic-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });

  const created = await agent.post('/api/music/subsonic').expect(200);
  subsonicPassword = created.body.password as string;

  const first = await agent
    .post('/api/music/upload')
    .attach('file', wavBuffer(1), { filename: 'one.wav', contentType: 'audio/wav' });
  expect(first.status).toBe(201);
  trackId = first.body.id as string;
  await agent.patch(`/api/music/tracks/${trackId}`).send({
    title: 'First Song',
    artist: 'Test Artist',
    album: 'Test Album',
    lyrics: '[ar:Test Artist]\n[00:00.00]第一句\n[00:01.50]第二句\n[00:01.50]翻译',
  });

  const second = await agent
    .post('/api/music/upload')
    .attach('file', wavBuffer(2), { filename: 'two.wav', contentType: 'audio/wav' });
  expect(second.status).toBe(201);
  secondTrackId = second.body.id as string;
  await agent.patch(`/api/music/tracks/${secondTrackId}`).send({
    title: 'Second Song',
    artist: 'Test Artist',
    album: 'Test Album',
    lyrics: '纯文本第一行\n纯文本第二行',
  });
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('Subsonic API', () => {
  it('ping 支持明文、token 和 enc 三种凭据', async () => {
    const plain = await agent.get('/rest/ping.view').query(auth());
    expect(plain.status).toBe(200);
    expect(plain.body['subsonic-response'].status).toBe('ok');
    expect(plain.body['subsonic-response'].version).toBe('1.16.1');

    const token = await agent.get('/rest/ping').query(tokenAuth('abc123'));
    expect(token.body['subsonic-response'].status).toBe('ok');

    const encoded = Buffer.from(subsonicPassword, 'utf8').toString('hex');
    const enc = await agent.get('/rest/ping').query({
      ...auth(),
      p: `enc:${encoded}`,
    });
    expect(enc.body['subsonic-response'].status).toBe('ok');
  });

  it('错误密码返回 HTTP 200 + 错误码 40', async () => {
    const res = await agent.get('/rest/ping').query({ ...auth(), p: 'wrong' });
    expect(res.status).toBe(200);
    expect(res.body['subsonic-response'].status).toBe('failed');
    expect(res.body['subsonic-response'].error.code).toBe(40);
  });

  it('客户端可以重复使用同一组 token + salt，且不会触发失败锁定', async () => {
    const creds = tokenAuth('reused-salt');
    for (let i = 0; i < 25; i += 1) {
      const res = await agent.get('/rest/ping').query(creds);
      expect(res.body['subsonic-response'].status).toBe('ok');
    }
  });

  it('音乐文件夹、艺人和专辑层级', async () => {
    const folders = await agent.get('/rest/getMusicFolders').query(auth());
    expect(folders.body['subsonic-response'].musicFolders.musicFolder).toHaveLength(1);

    const artists = await agent.get('/rest/getArtists').query(auth());
    const groups = artists.body['subsonic-response'].artists.index;
    const artist = groups.flatMap((group: { artist: unknown[] }) => group.artist)[0] as {
      id: string;
      name: string;
      albumCount: number;
    };
    expect(artist.name).toBe('Test Artist');
    expect(artist.albumCount).toBe(1);
    artistId = artist.id;

    const detail = await agent.get('/rest/getArtist').query(auth({ id: artistId }));
    expect(detail.body['subsonic-response'].artist.album).toHaveLength(1);
    albumId = detail.body['subsonic-response'].artist.album[0].id as string;
    expect(detail.body['subsonic-response'].artist.album[0].name).toBe('Test Album');

    const list = await agent
      .get('/rest/getAlbumList2')
      .query(auth({ type: 'alphabeticalByName', size: 10 }));
    expect(list.body['subsonic-response'].albumList2.album).toHaveLength(1);

    const album = await agent.get('/rest/getAlbum').query(auth({ id: albumId }));
    expect(album.body['subsonic-response'].album.song).toHaveLength(2);
    expect(album.body['subsonic-response'].album.songCount).toBe(2);

    const directory = await agent.get('/rest/getMusicDirectory').query(auth({ id: '-1' }));
    expect(directory.body['subsonic-response'].directory.child.length).toBeGreaterThan(0);

    const artistDirectory = await agent
      .get('/rest/getMusicDirectory')
      .query(auth({ id: artistId }));
    expect(artistDirectory.body['subsonic-response'].directory.child).toHaveLength(1);

    const song = await agent.get('/rest/getSong').query(auth({ id: `tr-${trackId}` }));
    expect(song.body['subsonic-response'].song.title).toBe('First Song');
    expect(song.body['subsonic-response'].song.albumId).toBe(albumId);
  });

  it('歌词：声明 OpenSubsonic 扩展并返回同步逐行歌词', async () => {
    const ext = await agent.get('/rest/getOpenSubsonicExtensions').query(auth());
    expect(ext.body['subsonic-response'].openSubsonicExtensions).toEqual([
      { name: 'songLyrics', versions: [1] },
    ]);

    const synced = await agent.get('/rest/getLyricsBySongId').query(auth({ id: `tr-${trackId}` }));
    const lyrics = synced.body['subsonic-response'].lyricsList.structuredLyrics[0];
    expect(lyrics.synced).toBe(true);
    expect(lyrics.line).toEqual([
      { start: 0, value: '第一句' },
      { start: 1500, value: '第二句\n翻译' },
    ]);

    // 旧接口保留原始 LRC，带时间标签的客户端仍可自行解析。
    const legacy = await agent.get('/rest/getLyrics').query(auth({ id: `tr-${trackId}` }));
    expect(legacy.body['subsonic-response'].lyrics.value).toContain('[00:01.50]第二句');

    const plain = await agent
      .get('/rest/getLyricsBySongId')
      .query(auth({ id: `tr-${secondTrackId}` }));
    const plainLyrics = plain.body['subsonic-response'].lyricsList.structuredLyrics[0];
    expect(plainLyrics.synced).toBe(false);
    expect(plainLyrics.line).toEqual([{ value: '纯文本第一行' }, { value: '纯文本第二行' }]);
  });

  it('搜索、随机歌曲和流派空列表', async () => {
    const search = await agent
      .get('/rest/search3')
      .query(auth({ query: 'First', songCount: 10, albumCount: 10, artistCount: 10 }));
    const result = search.body['subsonic-response'].searchResult3;
    expect(result.song).toHaveLength(1);
    expect(result.song[0].title).toBe('First Song');

    const random = await agent.get('/rest/getRandomSongs').query(auth({ size: 2 }));
    expect(random.body['subsonic-response'].randomSongs.song).toHaveLength(2);

    const genres = await agent.get('/rest/getGenres').query(auth());
    expect(genres.body['subsonic-response'].genres.genre).toEqual([]);
  });

  it('音频流支持 Range 和下载', async () => {
    const full = await agent.get('/rest/stream').query(auth({ id: `tr-${trackId}` }));
    expect(full.status).toBe(200);
    expect(full.headers['accept-ranges']).toBe('bytes');
    expect(full.headers['content-type']).toContain('audio/wav');

    const range = await agent
      .get('/rest/stream')
      .set('Range', 'bytes=0-99')
      .query(auth({ id: `tr-${trackId}` }));
    expect(range.status).toBe(206);
    expect(range.headers['content-range']).toContain('bytes 0-99/');

    const download = await agent.get('/rest/download').query(auth({ id: `tr-${trackId}` }));
    expect(download.status).toBe(200);
    expect(download.headers['content-disposition']).toContain('attachment');
  });

  it('封面：带凭据可读，匿名只看公开歌曲', async () => {
    const edited = await agent
      .post(`/api/music/tracks/${trackId}/edit`)
      .field('title', 'First Song')
      .field('artist', 'Test Artist')
      .field('album', 'Test Album')
      .attach('cover', PNG, { filename: 'cover.png', contentType: 'image/png' });
    expect(edited.status).toBe(200);

    const authed = await agent.get('/rest/getCoverArt').query(auth({ id: `tr-${trackId}` }));
    expect(authed.status).toBe(200);
    expect(authed.headers['content-type']).toContain('image/png');

    const hidden = await agent.get('/rest/getCoverArt').query({ id: `tr-${trackId}` });
    expect(hidden.status).toBe(404);

    await agent.patch(`/api/music/tracks/${trackId}`).send({ visibility: 'public' });
    const anonymous = await agent.get('/rest/getCoverArt').query({ id: `tr-${trackId}` });
    expect(anonymous.status).toBe(200);
    expect(anonymous.headers['content-type']).toContain('image/png');
  });

  it('收藏与星级列表', async () => {
    await agent
      .get('/rest/star')
      .query(auth({ id: `tr-${trackId}` }))
      .expect(200);

    const starred = await agent.get('/rest/getStarred2').query(auth());
    expect(starred.body['subsonic-response'].starred2.song).toHaveLength(1);

    await agent
      .get('/rest/unstar')
      .query(auth({ id: `tr-${trackId}` }))
      .expect(200);
    const empty = await agent.get('/rest/getStarred2').query(auth());
    expect(empty.body['subsonic-response'].starred2.song).toHaveLength(0);
  });

  it('歌单创建、读取、修改和删除', async () => {
    const created = await agent
      .get('/rest/createPlaylist')
      .query(auth({ name: 'Subsonic List', songId: `tr-${trackId}` }));
    expect(created.status).toBe(200);
    const playlist = created.body['subsonic-response'].playlist;
    expect(playlist.name).toBe('Subsonic List');
    expect(playlist.songCount).toBe(1);
    const id = playlist.id as string;

    const list = await agent.get('/rest/getPlaylists').query(auth());
    expect(list.body['subsonic-response'].playlists.playlist).toHaveLength(1);

    await agent
      .get('/rest/updatePlaylist')
      .query(auth({ playlistId: id, name: 'Renamed', songIdToAdd: `tr-${secondTrackId}` }))
      .expect(200);

    const detail = await agent.get('/rest/getPlaylist').query(auth({ id }));
    expect(detail.body['subsonic-response'].playlist.name).toBe('Renamed');
    expect(detail.body['subsonic-response'].playlist.songCount).toBe(2);

    await agent.get('/rest/updatePlaylist').query(auth({ playlistId: id, songIndexToRemove: 0 }));
    const afterRemove = await agent.get('/rest/getPlaylist').query(auth({ id }));
    expect(afterRemove.body['subsonic-response'].playlist.songCount).toBe(1);

    await agent.get('/rest/deletePlaylist').query(auth({ id })).expect(200);
    const afterDelete = await agent.get('/rest/getPlaylists').query(auth());
    expect(afterDelete.body['subsonic-response'].playlists.playlist).toHaveLength(0);
  });

  it('XML 响应和扫描状态', async () => {
    const xml = await agent.get('/rest/getMusicFolders').query({ ...auth(), f: 'xml' });
    expect(xml.status).toBe(200);
    expect(xml.headers['content-type']).toContain('application/xml');
    expect(xml.text).toContain('<subsonic-response');
    expect(xml.text).toContain('musicFolders');

    const status = await agent.get('/rest/getScanStatus').query(auth());
    expect(status.body['subsonic-response'].scanStatus.scanning).toBe(false);
    expect(status.body['subsonic-response'].scanStatus.count).toBeGreaterThanOrEqual(2);
  });

  it('密钥轮换后 Subsonic 凭据仍然可用', async () => {
    const rotated = await agent.post('/api/admin/secret-key/rotate').expect(200);
    expect(rotated.body.reencrypted).toBeGreaterThanOrEqual(1);

    const ping = await agent.get('/rest/ping').query(auth());
    expect(ping.body['subsonic-response'].status).toBe('ok');
  });

  it('停用和删除凭据后无法再认证', async () => {
    await agent.patch('/api/music/subsonic').send({ enabled: false }).expect(200);
    const disabled = await agent.get('/rest/ping').query(auth());
    expect(disabled.body['subsonic-response'].status).toBe('failed');

    await agent.patch('/api/music/subsonic').send({ enabled: true }).expect(200);
    await agent.delete('/api/music/subsonic').expect(200);

    const deleted = await agent.get('/rest/ping').query(auth());
    expect(deleted.body['subsonic-response'].status).toBe('failed');
  });

  it('连续多次错误密码会触发短时锁定', async () => {
    const rotated = await agent.post('/api/music/subsonic').expect(200);
    subsonicPassword = rotated.body.password as string;

    // 先成功认证一次，清空之前测试累计的失败计数。
    const fresh = await agent.get('/rest/ping').query(auth());
    expect(fresh.body['subsonic-response'].status).toBe('ok');

    for (let i = 0; i < 20; i += 1) {
      const res = await agent.get('/rest/ping').query({ ...auth(), p: 'wrong' });
      expect(res.body['subsonic-response'].status).toBe('failed');
    }

    const locked = await agent.get('/rest/ping').query(auth());
    expect(locked.body['subsonic-response'].status).toBe('failed');
    expect(locked.body['subsonic-response'].error.code).toBe(40);
  });
});
