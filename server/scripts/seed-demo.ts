import { createHash, randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import sharp from 'sharp';

import { appPath } from '../src/config/paths.js';
import { env } from '../src/config/env.js';
import { hashPassword } from '../src/auth/password.js';
import { closeDatabase, transaction } from '../src/db/client.js';
import { initDatabase } from '../src/db/index.js';
import {
  bookmarkGroupRepo,
  bookmarkRepo,
  type BookmarkGroupRow,
} from '../src/db/repos/bookmark.repo.js';
import { chatRepo } from '../src/db/repos/chat.repo.js';
import { friendRepo } from '../src/db/repos/friend.repo.js';
import { musicRepo } from '../src/db/repos/music.repo.js';
import { notificationRepo } from '../src/db/repos/notification.repo.js';
import { sessionRepo } from '../src/db/repos/session.repo.js';
import { shareRepo } from '../src/db/repos/share.repo.js';
import { userRepo } from '../src/db/repos/user.repo.js';
import { ensureDirectConversation } from '../src/modules/chat/service.js';
import { ensureUserRoot } from '../src/modules/files/paths.js';
import { bookmarkService } from '../src/modules/bookmarks/service.js';
import { imageService } from '../src/modules/images/service.js';
import { libraryService } from '../src/modules/library/service.js';
import { noteService } from '../src/modules/notes/service.js';
import { wallpaperService } from '../src/modules/wallpapers/service.js';
import { pinyinSortKey } from '../src/utils/sortKey.js';
import { ulid } from '../src/utils/id.js';

/**
 * 生成一组命名空间化的演示数据，用于人工测试各页面的虚拟列表 / 游标翻页。
 *
 * 数据都带 `demo_` / `虚拟列表演示` 前缀；默认只执行一次，重复执行需要 `--force`。
 * 用法：npm run seed:demo [-- --force]
 */

const FRIEND_COUNT = 220;
const STRANGER_COUNT = 120;
const MAIN_MESSAGE_COUNT = 620;
const NOTIFICATION_COUNT = 260;
const NOTE_COUNT = 240;
const NOTE_TRASH_COUNT = 30;
const BOOKMARK_GROUP_COUNT = 8;
const BOOKMARK_COUNT = 280;
const BOOKMARK_TRASH_COUNT = 40;
const FILE_COUNT = 320;
const IMAGE_COUNT = 180;
const IMAGE_TRASH_COUNT = 25;
const WALLPAPER_COUNT = 100;
const WALLPAPER_TRASH_COUNT = 20;
const TRACK_COUNT = 160;
const TRACK_TRASH_COUNT = 25;
const PUBLIC_TRACK_COUNT = 30;
const PUBLIC_PLAYLIST_COUNT = 60;
const SHARE_COUNT = 120;
const SESSION_COUNT = 60;
const LOG_COUNT = 800;

const DEMO_PASSWORD = 'demo-pass-1234';
const DEMO_FILE_DIR = 'virtual-list-demo';
const DEMO_NOTE_TAG = '虚拟列表演示';
const DAY = 24 * 60 * 60 * 1000;

type UserRow = NonNullable<ReturnType<typeof userRepo.findById>>;

function pad(value: number, length = 3): string {
  return String(value).padStart(length, '0');
}

function formatCount(label: string, count: number): void {
  console.log(`  ${label.padEnd(12)} ${count}`);
}

async function makePng(width: number, height: number, hue: number, text: string): Promise<Buffer> {
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">
  <rect width="100%" height="100%" fill="hsl(${hue}, 62%, 58%)"/>
  <rect x="6%" y="6%" width="88%" height="88%" rx="24" fill="rgba(0,0,0,0.16)"/>
  <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central"
        font-family="Segoe UI, Arial, sans-serif" font-size="${Math.round(Math.min(width, height) / 8)}"
        font-weight="700" fill="#ffffff">${text}</text>
</svg>`;
  return sharp(Buffer.from(svg)).jpeg({ quality: 82 }).toBuffer();
}

/** 生成一段可播放的单声道 WAV，用于音乐列表 / 播放器测试 */
function makeWav(frequency: number, seconds = 1.2): Buffer {
  const sampleRate = 8000;
  const samples = Math.floor(sampleRate * seconds);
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
  for (let index = 0; index < samples; index += 1) {
    const envelope = Math.min(1, index / 200, (samples - index) / 400);
    const sample = Math.sin((2 * Math.PI * frequency * index) / sampleRate) * 7000 * envelope;
    buffer.writeInt16LE(Math.round(sample), 44 + index * 2);
  }
  return buffer;
}

function messageContent(index: number): string {
  if (index % 37 === 0) {
    return `这是一条用于测试虚拟列表不定高的长消息（#${index}）。`.repeat(8);
  }
  if (index % 11 === 0) {
    return `第 ${index} 条演示消息：今天也要好好写代码，记录一下虚拟列表滚动位置。`;
  }
  return `演示消息 #${index}`;
}

async function main(): Promise<void> {
  await initDatabase();

  const force = process.argv.includes('--force');
  const marker = appPath('demo-seed.json');
  if (existsSync(marker) && !force) {
    console.log(`演示数据已存在：${marker}`);
    console.log('如需再次追加，使用：npm run seed:demo -- --force');
    closeDatabase();
    return;
  }

  const admin =
    userRepo.findByUsername('admin') ??
    userRepo.listActive().find((row) => row.is_superadmin === 1) ??
    userRepo.listActive()[0];
  if (!admin) throw new Error('没有可用的管理员账号，请先启动一次服务创建初始管理员');

  const adminId = admin.id;
  const now = Date.now();
  const passwordHash = await hashPassword(DEMO_PASSWORD);
  console.log(`数据目录：${env.dataDir}`);
  console.log(`演示账号：${admin.username} (${admin.display_name})`);
  console.log('开始生成演示数据…\n');

  /* 1. 用户 / 好友 / 陌生人 */
  const friends: UserRow[] = [];
  const strangers: UserRow[] = [];
  transaction(() => {
    for (let index = 1; index <= FRIEND_COUNT; index += 1) {
      const username = `demo_friend_${pad(index)}`;
      const row =
        userRepo.findByUsername(username) ??
        userRepo.create({
          id: ulid(),
          username,
          displayName: `演示好友 ${pad(index)}`,
          passwordHash,
          role: 'member',
        });
      friends.push(row);
      friendRepo.addFriend(adminId, row.id, now);
      friendRepo.addFriend(row.id, adminId, now);
      ensureDirectConversation(adminId, row.id);
    }

    for (let index = 1; index <= STRANGER_COUNT; index += 1) {
      const username = `demo_stranger_${pad(index)}`;
      const row =
        userRepo.findByUsername(username) ??
        userRepo.create({
          id: ulid(),
          username,
          displayName: `搜索演示用户 ${pad(index)}`,
          passwordHash,
          role: 'member',
        });
      strangers.push(row);
    }
  });
  for (const row of strangers.slice(0, 12)) userRepo.setStatus(row.id, 'disabled');
  formatCount('用户', FRIEND_COUNT + STRANGER_COUNT);

  /* 2. 聊天消息 */
  const seedConversation = (peer: UserRow, count: number, startAt: number): void => {
    transaction(() => {
      const conversation = ensureDirectConversation(adminId, peer.id);
      let lastId = '';
      let lastAt = startAt;
      for (let index = 0; index < count; index += 1) {
        const mine = index % 3 === 0;
        const at = startAt + index * 61_000;
        const row = chatRepo.insertMessage({
          id: ulid(),
          conversationId: conversation.id,
          fromId: mine ? adminId : peer.id,
          type: 'text',
          content: messageContent(index + 1),
          meta: '',
          duration: 0,
          now: at,
        });
        lastId = row.id;
        lastAt = at;
      }

      chatRepo.touchThread({
        userId: adminId,
        conversationId: conversation.id,
        peerId: peer.id,
        messageId: lastId,
        at: lastAt,
        unreadDelta: Math.min(9, count),
      });
      chatRepo.touchThread({
        userId: peer.id,
        conversationId: conversation.id,
        peerId: adminId,
        messageId: lastId,
        at: lastAt,
        unreadDelta: 0,
      });
      chatRepo.markThreadRead(adminId, conversation.id, now);
    });
  };

  const mainFriend = friends[0]!;
  seedConversation(mainFriend, MAIN_MESSAGE_COUNT, now - MAIN_MESSAGE_COUNT * 61_000);
  for (const [index, friend] of friends.slice(1, 31).entries()) {
    seedConversation(friend, 3 + (index % 4), now - (index + 1) * DAY - 3_600_000);
  }
  formatCount('聊天消息', MAIN_MESSAGE_COUNT + 30 * 4);

  /* 3. 通知 */
  transaction(() => {
    for (let index = 1; index <= NOTIFICATION_COUNT; index += 1) {
      const at = now - index * 5 * 60_000;
      notificationRepo.insert({
        id: ulid(),
        userId: adminId,
        kind: index % 5 === 0 ? 'reminder' : index % 3 === 0 ? 'share' : 'demo',
        title: `演示通知 ${pad(index)}`,
        body: `用于测试通知面板虚拟列表的第 ${index} 条通知，内容长度会有些变化。`,
        app: 'system',
        payload: JSON.stringify({ demo: true, index }),
        dedupeKey: '',
        refType: 'demo',
        refId: '',
        now: at,
      });
    }
  });
  formatCount('通知', NOTIFICATION_COUNT);

  /* 4. 笔记（含回收站） */
  const noteIds: string[] = [];
  for (let index = 1; index <= NOTE_COUNT; index += 1) {
    const note = noteService.create(
      adminId,
      {
        title: `${DEMO_NOTE_TAG}笔记 ${pad(index)}`,
        content: `# 虚拟列表演示 ${index}\n\n${'这是一段用于测试搜索和滚动加载的正文。'.repeat(3 + (index % 5))}`,
        tags: [DEMO_NOTE_TAG, `分组${index % 6}`],
      },
      false,
    );
    noteIds.push(note.id);
  }
  for (const id of noteIds.slice(0, NOTE_TRASH_COUNT)) noteService.remove(adminId, id);
  formatCount('笔记', NOTE_COUNT);

  /* 5. 书签分组 / 书签（含回收站） */
  const groups: BookmarkGroupRow[] = [];
  for (let index = 1; index <= BOOKMARK_GROUP_COUNT; index += 1) {
    const row = bookmarkGroupRepo.create({
      id: ulid(),
      userId: adminId,
      parentId: null,
      name: `${DEMO_NOTE_TAG}分组 ${pad(index)}`,
      sortOrder: index * 1024,
      now,
    });
    groups.push(row);
  }

  const bookmarkIds: string[] = [];
  for (let index = 1; index <= BOOKMARK_COUNT; index += 1) {
    const group = groups[(index - 1) % groups.length]!;
    const bookmark = await bookmarkService.create(adminId, {
      title: `${DEMO_NOTE_TAG}书签 ${pad(index)}`,
      url: `https://example.com/demo/${index}`,
      groupId: group.id,
      description: `用于测试书签虚拟列表的第 ${index} 条演示数据。`,
      tags: [DEMO_NOTE_TAG, `标签${index % 9}`],
      icon: '',
    });
    bookmarkIds.push(bookmark.id);
  }
  bookmarkService.trash(adminId, bookmarkIds.slice(0, BOOKMARK_TRASH_COUNT));
  formatCount('书签', BOOKMARK_COUNT);
  formatCount('书签分组', BOOKMARK_GROUP_COUNT);

  /* 6. 文件 */
  const fileRoot = await ensureUserRoot(adminId);
  const demoDir = join(fileRoot, DEMO_FILE_DIR);
  mkdirSync(demoDir, { recursive: true });
  for (let index = 1; index <= FILE_COUNT; index += 1) {
    const name = index % 10 === 0 ? `演示图片-${pad(index)}.svg` : `演示文件-${pad(index)}.txt`;
    const content =
      index % 10 === 0
        ? `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200"><rect width="100%" height="100%" fill="hsl(${index % 360},60%,55%)"/><text x="50%" y="50%" text-anchor="middle" dominant-baseline="central" font-size="28" fill="#fff">${index}</text></svg>`
        : `虚拟列表演示文件 ${index}\n${'内容 '.repeat(index % 40)}\n`;
    writeFileSync(join(demoDir, name), content, 'utf8');
  }
  for (let index = 1; index <= 12; index += 1) {
    const sub = join(demoDir, `子目录-${pad(index)}`);
    mkdirSync(sub, { recursive: true });
    for (let inner = 1; inner <= 8; inner += 1) {
      writeFileSync(
        join(sub, `文件-${pad(inner)}.txt`),
        `子目录 ${index} / 文件 ${inner}\n`,
        'utf8',
      );
    }
  }
  formatCount('文件', FILE_COUNT);

  /* 7. 图床（含回收站） */
  const imageIds: string[] = [];
  for (let index = 1; index <= IMAGE_COUNT; index += 1) {
    const buffer = await makePng(480, 320, (index * 37) % 360, `IMG ${pad(index)}`);
    const saved = await imageService.save(
      adminId,
      buffer,
      'image/jpeg',
      `${DEMO_NOTE_TAG}图片 ${pad(index)}`,
    );
    imageIds.push(saved.id);
  }
  for (const id of imageIds.slice(0, IMAGE_TRASH_COUNT)) await imageService.remove(adminId, id);
  formatCount('图床图片', IMAGE_COUNT);

  /* 8. 壁纸（含回收站） */
  const wallpaperIds: string[] = [];
  for (let index = 1; index <= WALLPAPER_COUNT; index += 1) {
    const desktop = index % 3 !== 0;
    const buffer = await makePng(
      desktop ? 1280 : 720,
      desktop ? 720 : 1280,
      (index * 53) % 360,
      `WALL ${pad(index)}`,
    );
    const saved = await wallpaperService.save(
      adminId,
      buffer,
      'image/jpeg',
      `${DEMO_NOTE_TAG}壁纸 ${pad(index)}`,
      desktop ? 'desktop' : 'mobile',
      index % 4 === 0 ? 'public' : 'private',
    );
    wallpaperIds.push(saved.id);
  }
  for (const id of wallpaperIds.slice(0, WALLPAPER_TRASH_COUNT)) {
    await wallpaperService.remove(adminId, id);
  }
  formatCount('壁纸', WALLPAPER_COUNT);

  /* 9. 音乐（曲目 / 歌单 / 回收站） */
  const trackIds: string[] = [];
  const publicTrackIds: string[] = [];
  for (let index = 1; index <= TRACK_COUNT; index += 1) {
    const wav = makeWav(220 + ((index * 17) % 440), 1.2);
    const stored = await libraryService.storeBuffer(wav, 'audio/wav');
    const id = ulid();
    await libraryService.setRef('music', id, adminId, stored.hash);
    const visibility = index <= PUBLIC_TRACK_COUNT ? 'public' : 'private';
    musicRepo.createTrack({
      id,
      userId: adminId,
      title: `${DEMO_NOTE_TAG}曲目 ${pad(index)}`,
      artist: `演示歌手 ${pad((index % 12) + 1)}`,
      album: `演示专辑 ${pad((index % 8) + 1)}`,
      duration: 1.2,
      path: stored.hash,
      cover: '',
      lyrics: `[00:00.00]虚拟列表演示歌词 ${index}`,
      visibility,
      size: stored.size,
      titleSort: pinyinSortKey(`${DEMO_NOTE_TAG}曲目 ${pad(index)}`),
      artistSort: pinyinSortKey(`演示歌手 ${pad((index % 12) + 1)}`),
      albumSort: pinyinSortKey(`演示专辑 ${pad((index % 8) + 1)}`),
      now: now - index * 7 * 60_000,
    });
    trackIds.push(id);
    if (visibility === 'public') publicTrackIds.push(id);
  }
  for (const id of trackIds.slice(-TRACK_TRASH_COUNT)) {
    musicRepo.softDeleteTrack(id, now - 3_600_000);
  }

  const playlistOwner = friends[1] ?? mainFriend;
  for (let index = 1; index <= PUBLIC_PLAYLIST_COUNT; index += 1) {
    const playlist = musicRepo.createPlaylist({
      id: ulid(),
      userId: playlistOwner.id,
      name: `${DEMO_NOTE_TAG}公开歌单 ${pad(index)}`,
      visibility: 'public',
      sortOrder: index * 1024,
      now: now - index * 11 * 60_000,
    });
    const start = (index * 3) % Math.max(1, publicTrackIds.length - 3);
    musicRepo.addPlaylistTracks(playlist.id, publicTrackIds.slice(start, start + 3));
  }
  formatCount('音乐曲目', TRACK_COUNT);
  formatCount('公开歌单', PUBLIC_PLAYLIST_COUNT);

  /* 10. 公开分享 */
  const token = (): string => randomBytes(18).toString('base64url');
  transaction(() => {
    for (let index = 1; index <= SHARE_COUNT; index += 1) {
      const noteId = noteIds[index % noteIds.length]!;
      shareRepo.insert({
        id: ulid(),
        userId: adminId,
        kind: 'note',
        targetId: noteId,
        token: token(),
        title: `${DEMO_NOTE_TAG}分享 ${pad(index)}`,
        passwordHash: '',
        allowPrivateTracks: false,
        expiresAt: null,
        now: now - index * 13 * 60_000,
      });
    }

    const bigGroup = groups[0]!;
    shareRepo.insert({
      id: ulid(),
      userId: adminId,
      kind: 'bookmark_group',
      targetId: bigGroup.id,
      token: token(),
      title: `${DEMO_NOTE_TAG}书签分享`,
      passwordHash: '',
      allowPrivateTracks: false,
      expiresAt: null,
      now: now - 60_000,
    });

    shareRepo.insert({
      id: ulid(),
      userId: adminId,
      kind: 'dir',
      targetId: `/${DEMO_FILE_DIR}`,
      token: token(),
      title: `${DEMO_NOTE_TAG}目录分享`,
      passwordHash: '',
      allowPrivateTracks: false,
      expiresAt: null,
      now: now - 30_000,
    });
  });
  formatCount('分享', SHARE_COUNT + 2);

  /* 11. 登录会话 */
  transaction(() => {
    for (let index = 1; index <= SESSION_COUNT; index += 1) {
      sessionRepo.insert({
        id: ulid(),
        userId: adminId,
        tokenHash: createHash('sha256').update(randomBytes(24)).digest('hex'),
        expiresAt: now + 30 * DAY,
        userAgent: `DemoBrowser/${index} (${index % 2 === 0 ? 'Windows' : 'macOS'})`,
        ip: `10.0.${index % 255}.${(index * 7) % 255}`,
      });
    }
  });
  formatCount('会话', SESSION_COUNT);

  /* 12. 管理员日志 */
  const logDir = appPath('logs');
  mkdirSync(logDir, { recursive: true });
  const lines: string[] = [];
  const levels = [30, 30, 30, 40, 20];
  for (let index = 1; index <= LOG_COUNT; index += 1) {
    const at = now - index * 20_000;
    const level = levels[index % levels.length]!;
    lines.push(
      JSON.stringify({
        level,
        time: at,
        pid: process.pid,
        hostname: 'demo-seed',
        msg: index % 7 === 0 ? '管理员操作：demo.seed' : 'request completed',
        req: {
          id: `demo-${index}`,
          method: index % 3 === 0 ? 'POST' : 'GET',
          url: `/api/demo/virtual-list/${index}`,
          query: {},
          params: {},
          headers: { 'user-agent': 'demo-seed' },
        },
        res: { statusCode: index % 9 === 0 ? 500 : 200, headers: {} },
        responseTime: index % 120,
      }),
    );
  }
  writeFileSync(join(logDir, 'demo-seed.log'), `${lines.join('\n')}\n`, 'utf8');
  formatCount('管理员日志', LOG_COUNT);

  writeFileSync(
    marker,
    `${JSON.stringify(
      {
        seededAt: new Date(now).toISOString(),
        dataDir: env.dataDir,
        password: DEMO_PASSWORD,
        friends: FRIEND_COUNT,
        strangers: STRANGER_COUNT,
        chatMessages: MAIN_MESSAGE_COUNT,
        notes: NOTE_COUNT,
        bookmarks: BOOKMARK_COUNT,
        files: FILE_COUNT,
        images: IMAGE_COUNT,
        wallpapers: WALLPAPER_COUNT,
        tracks: TRACK_COUNT,
        shares: SHARE_COUNT + 2,
        sessions: SESSION_COUNT,
        logs: LOG_COUNT,
      },
      null,
      2,
    )}\n`,
    'utf8',
  );

  console.log(`\n完成。演示数据目录：${env.dataDir}`);
  console.log(`演示账号密码：${DEMO_PASSWORD}（用户名 demo_friend_001 等）`);
  console.log(`文件列表测试目录：/${DEMO_FILE_DIR}`);
  closeDatabase();
}

main().catch((error) => {
  console.error(error);
  closeDatabase();
  process.exitCode = 1;
});
