import { createHash, randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import sharp from 'sharp';

import { hashPassword } from '../src/auth/password.js';
import { appPath } from '../src/config/paths.js';
import { env } from '../src/config/env.js';
import { closeDatabase, db, transaction } from '../src/db/client.js';
import { initDatabase } from '../src/db/index.js';
import { bookmarkGroupRepo } from '../src/db/repos/bookmark.repo.js';
import { chatRepo } from '../src/db/repos/chat.repo.js';
import { clipboardRepo } from '../src/db/repos/clipboard.repo.js';
import {
  fileDraftRepo,
  fileFavoriteRepo,
  fileHistoryRepo,
  fileRevisionRepo,
} from '../src/db/repos/file-extra.repo.js';
import { friendRepo } from '../src/db/repos/friend.repo.js';
import { musicRepo } from '../src/db/repos/music.repo.js';
import { noteRevisionRepo } from '../src/db/repos/note-revision.repo.js';
import { noteRepo } from '../src/db/repos/note.repo.js';
import { notebookRepo } from '../src/db/repos/notebook.repo.js';
import { notificationRepo } from '../src/db/repos/notification.repo.js';
import { reminderRepo } from '../src/db/repos/reminder.repo.js';
import {
  bookmarkHistoryRepo,
  searchEngineRepo,
  searchHistoryRepo,
  searchPreferenceRepo,
} from '../src/db/repos/search.repo.js';
import { sessionRepo } from '../src/db/repos/session.repo.js';
import { shareRepo } from '../src/db/repos/share.repo.js';
import { sshQuickGroupRepo, sshHistoryRepo } from '../src/db/repos/ssh-extra.repo.js';
import { subsonicRepo } from '../src/db/repos/subsonic.repo.js';
import { taskRepo } from '../src/db/repos/task.repo.js';
import { userRepo } from '../src/db/repos/user.repo.js';
import { avatarService } from '../src/modules/user/avatar.js';
import { bookmarkService } from '../src/modules/bookmarks/service.js';
import { chatService, ensureDirectConversation, ensureSelfConversation } from '../src/modules/chat/service.js';
import { groupService } from '../src/modules/chat/groups.js';
import { filesService } from '../src/modules/files/service.js';
import { ensureUserRoot, trashRoot } from '../src/modules/files/paths.js';
import { imageService } from '../src/modules/images/service.js';
import { libraryService } from '../src/modules/library/service.js';
import { noteService } from '../src/modules/notes/service.js';
import { sshQuickService } from '../src/modules/ssh/quick.js';
import { sshService } from '../src/modules/ssh/service.js';
import { wallpaperService } from '../src/modules/wallpapers/service.js';
import { wallpaperRepo } from '../src/db/repos/wallpaper.repo.js';
import { encryptSecret } from '../src/utils/security/secret.js';
import { pinyinSortKey } from '../src/utils/sortKey.js';
import { ulid } from '../src/utils/id.js';

/**
 * 生成一套覆盖项目主要功能的测试数据。
 *
 * 数据统一带 `测试数据` / `demo_` / `test-data` 前缀，默认只执行一次；
 * 重复执行需要 `--force`，会先清理上一次生成的测试数据再重新生成。
 * 用法：npm run seed:demo [-- --force]
 */

const FRIEND_COUNT = 32;
const STRANGER_COUNT = 32;
const DEMO_ADMIN_COUNT = 4;
const MAIN_MESSAGE_COUNT = 140;
const FRIEND_MESSAGE_CONVERSATIONS = 24;
const GROUP_COUNT = 6;
const GROUP_MESSAGE_COUNT = 18;
const NOTIFICATION_COUNT = 40;
const NOTEBOOK_ROOT_COUNT = 6;
const NOTE_COUNT = 90;
const NOTE_TRASH_COUNT = 10;
const NOTE_ARCHIVED_COUNT = 8;
const NESTED_NOTE_PARENT_COUNT = 12;
const BOOKMARK_GROUP_COUNT = 6;
const BOOKMARK_COUNT = 80;
const BOOKMARK_TRASH_COUNT = 12;
const FILE_COUNT = 90;
const FILE_SUBDIR_COUNT = 6;
const FILE_SUBDIR_FILES = 4;
const FILE_TRASH_COUNT = 8;
const IMAGE_COUNT = 40;
const IMAGE_TRASH_COUNT = 6;
const WALLPAPER_COUNT = 30;
const WALLPAPER_TRASH_COUNT = 4;
const TRACK_COUNT = 40;
const TRACK_TRASH_COUNT = 6;
const PUBLIC_TRACK_COUNT = 15;
const TRACK_COVER_COUNT = 16;
const TRACK_VIDEO_COUNT = 8;
const OWN_PLAYLIST_COUNT = 8;
const PUBLIC_PLAYLIST_COUNT = 12;
const REMINDER_COUNT = 40;
const SHARE_COUNT = 36;
const SESSION_COUNT = 12;
const LOG_COUNT = 160;
const SSH_GROUP_COUNT = 8;
const SSH_HOST_COUNT = 12;
const SSH_QUICK_GROUP_COUNT = 3;
const SSH_QUICK_COMMAND_PER_GROUP = 4;
const SSH_HISTORY_COUNT = 20;
const TASK_COUNT = 18;
const SEARCH_ENGINE_COUNT = 6;
const SEARCH_HISTORY_COUNT = 24;

const DEMO_PASSWORD = 'demo-pass-1234';
const DEMO_SHARE_PASSWORD = 'share-pass-1234';
const DEMO_FILE_DIR = 'test-data';
const DEMO_TAG = '测试数据';
const DEMO_TAG_PREFIX = `${DEMO_TAG}%`;
/** 兼容早期版本生成的数据，--force 时一并清理 */
const LEGACY_DEMO_FILE_DIR = 'virtual-list-demo';
const LEGACY_DEMO_TAG_PREFIX = '虚拟列表演示%';
const DAY = 24 * 60 * 60 * 1000;

type UserRow = NonNullable<ReturnType<typeof userRepo.findById>>;
type ImageFormat = 'jpeg' | 'png' | 'webp' | 'gif';

const FORMAT_MIME: Record<ImageFormat, string> = {
  jpeg: 'image/jpeg',
  png: 'image/png',
  webp: 'image/webp',
  gif: 'image/gif',
};

function pad(value: number, length = 3): string {
  return String(value).padStart(length, '0');
}

function formatCount(label: string, count: number | string): void {
  console.log(`  ${label.padEnd(14)} ${count}`);
}

function pick<T>(items: T[], index: number): T {
  if (items.length === 0) throw new Error('测试数据列表为空');
  const value = items[index % items.length];
  if (value === undefined) throw new Error('测试数据列表为空');
  return value;
}

function token(): string {
  return randomBytes(18).toString('base64url');
}

function demoRel(name: string): string {
  return `/${DEMO_FILE_DIR}/${name}`;
}

async function makeImage(
  width: number,
  height: number,
  hue: number,
  text: string,
  format: ImageFormat = 'jpeg',
): Promise<Buffer> {
  const fontSize = Math.max(10, Math.round(Math.min(width, height) / 8));
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}">
  <rect width="100%" height="100%" fill="hsl(${hue}, 62%, 58%)"/>
  <rect x="6%" y="6%" width="88%" height="88%" rx="24" fill="rgba(0,0,0,0.16)"/>
  <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central"
        font-family="Segoe UI, Arial, sans-serif" font-size="${fontSize}"
        font-weight="700" fill="#ffffff">${text}</text>
</svg>`;
  const pipeline = sharp(Buffer.from(svg));
  if (format === 'png') return pipeline.png().toBuffer();
  if (format === 'webp') return pipeline.webp({ quality: 82 }).toBuffer();
  if (format === 'gif') return pipeline.gif().toBuffer();
  return pipeline.jpeg({ quality: 82 }).toBuffer();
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

/** 生成带合法 ftyp 头的极简 MP4 容器，用于 MV 列表 / 权限 / 封面等界面测试 */
function makeMp4Stub(index: number): Buffer {
  const ftyp = Buffer.alloc(24);
  ftyp.writeUInt32BE(24, 0);
  ftyp.write('ftyp', 4, 'ascii');
  ftyp.write('isom', 8, 'ascii');
  ftyp.writeUInt32BE(512, 12);
  ftyp.write('isom', 16, 'ascii');
  ftyp.write('mp41', 20, 'ascii');

  const data = Buffer.from(`haven-demo-mv-${index}`, 'utf8');
  const mdat = Buffer.alloc(8 + data.length);
  mdat.writeUInt32BE(mdat.length, 0);
  mdat.write('mdat', 4, 'ascii');
  data.copy(mdat, 8);
  return Buffer.concat([ftyp, mdat]);
}

function messageContent(index: number): string {
  if (index % 37 === 0) {
    return `这是一条较长的测试消息（#${index}）。${'今天也要好好写代码，记得整理一下笔记和待办。'.repeat(5)}`;
  }
  if (index % 11 === 0) {
    return `第 ${index} 条 ${DEMO_TAG}消息：今天也要好好写代码，记得整理一下笔记和待办。`;
  }
  if (index % 23 === 0) {
    return `第 ${index} 条消息包含关键词 keyword-${index}，用于聊天记录搜索测试。`;
  }
  return `${DEMO_TAG}消息 #${index}`;
}

function groupMessageContent(index: number, senderName: string): string {
  if (index % 19 === 0) return `${senderName}：${DEMO_TAG}群聊长消息 ${index} ${'内容'.repeat(24)}`;
  if (index % 13 === 0) return `${senderName}：${DEMO_TAG}群聊讨论 #${index}`;
  return `${DEMO_TAG}群消息 #${index}`;
}

/** 清理上一次由本脚本生成的测试数据，只删除带测试命名空间的内容 */
async function cleanupPreviousDemoData(adminId: string): Promise<void> {
  const refRemovals: Array<[string, string]> = [];

  /* 聊天会话与附件 */
  const demoUserIds = new Set(
    (
      db
        .prepare(
          `SELECT id FROM user
           WHERE username LIKE 'demo_friend_%'
              OR username LIKE 'demo_stranger_%'
              OR username LIKE 'demo_admin_%'`,
        )
        .all() as Array<{ id: string }>
    ).map((row) => row.id),
  );
  const conversations = db
    .prepare('SELECT id, type, name, direct_key, avatar FROM chat_conversation')
    .all() as Array<{ id: string; type: string; name: string; direct_key: string; avatar: string }>;
  const conversationIds = new Set<string>();
  for (const conversation of conversations) {
    if (
      conversation.type === 'group' &&
      (conversation.name.startsWith(DEMO_TAG) || conversation.name.startsWith('虚拟列表演示'))
    ) {
      conversationIds.add(conversation.id);
    }
    if (conversation.direct_key) {
      const members = conversation.direct_key.split(':');
      if (members.some((id) => demoUserIds.has(id))) conversationIds.add(conversation.id);
    }
  }
  const attachmentKeys = new Set<string>();
  const attachmentQuery = db.prepare(
    "SELECT DISTINCT content FROM chat_message WHERE conversation_id = ? AND type NOT IN ('text', 'system')",
  );
  for (const id of conversationIds) {
    const conversation = conversations.find((item) => item.id === id);
    if (conversation?.avatar) attachmentKeys.add(conversation.avatar);
    for (const row of attachmentQuery.all(id) as Array<{ content: string }>) {
      attachmentKeys.add(row.content);
    }
    db.prepare('DELETE FROM chat_conversation WHERE id = ?').run(id);
  }
  const chatRefInUse = db.prepare(
    `SELECT 1 FROM chat_message
       WHERE type NOT IN ('text', 'system') AND content = ?
     UNION ALL
     SELECT 1 FROM chat_conversation WHERE avatar = ?
     LIMIT 1`,
  );
  for (const key of attachmentKeys) {
    if (!libraryService.isBlobHash(key)) continue;
    if (chatRefInUse.get(key, key)) continue;
    await libraryService.removeRef('chat', key).catch(() => undefined);
  }

  /* 测试用户（级联清理好友、会话成员、通知、会话等） */
  const demoOwnerBlobs = db
    .prepare(
      `SELECT DISTINCT r.blob_hash
       FROM library_ref r
       JOIN user u ON u.id = r.user_id
       WHERE u.username LIKE 'demo_friend_%'
          OR u.username LIKE 'demo_stranger_%'
          OR u.username LIKE 'demo_admin_%'`,
    )
    .all() as Array<{ blob_hash: string }>;
  db.prepare(
    `DELETE FROM user
     WHERE username LIKE 'demo_friend_%'
        OR username LIKE 'demo_stranger_%'
        OR username LIKE 'demo_admin_%'`,
  ).run();
  for (const row of demoOwnerBlobs) {
    await libraryService.gcBlob(row.blob_hash).catch(() => undefined);
  }

  /* 笔记 / 分类 / 标签 */
  const noteRows = db
    .prepare('SELECT id FROM note WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const deleteNote = db.prepare('DELETE FROM note WHERE id = ?');
  for (const row of noteRows) deleteNote.run(row.id);
  db.prepare(
    'DELETE FROM notebook WHERE user_id = ? AND (name LIKE ? OR name LIKE ?)',
  ).run(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX);
  db.prepare('DELETE FROM tag WHERE user_id = ? AND id NOT IN (SELECT tag_id FROM note_tag)').run(
    adminId,
  );

  /* 书签 / 分组 */
  const bookmarkRows = db
    .prepare('SELECT id FROM bookmark WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const deleteBookmark = db.prepare('DELETE FROM bookmark WHERE id = ?');
  for (const row of bookmarkRows) {
    deleteBookmark.run(row.id);
    refRemovals.push(['bookmark_icon', row.id]);
  }
  db.prepare('DELETE FROM bmk_group WHERE user_id = ? AND (name LIKE ? OR name LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );

  /* 文件管理器：测试目录、收藏、历史、草稿、版本和回收站 */
  const trashRows = db
    .prepare(
      `SELECT id, trash_path FROM file_trash
       WHERE user_id = ? AND (original_path LIKE ? OR original_path LIKE ?)`,
    )
    .all(adminId, `/${DEMO_FILE_DIR}%`, `/${LEGACY_DEMO_FILE_DIR}%`) as Array<{
    id: string;
    trash_path: string;
  }>;
  const trashDir = trashRoot(adminId);
  for (const row of trashRows) {
    rmSync(join(trashDir, row.trash_path), { recursive: true, force: true });
    db.prepare('DELETE FROM file_trash WHERE id = ?').run(row.id);
  }
  const userRoot = await ensureUserRoot(adminId);
  for (const dir of [DEMO_FILE_DIR, LEGACY_DEMO_FILE_DIR]) {
    const exactPath = `/${dir}`;
    const childPath = `/${dir}/%`;
    for (const table of ['file_favorite', 'file_history', 'file_draft', 'file_revision']) {
      db.prepare(
        `DELETE FROM ${table} WHERE user_id = ? AND (path = ? OR path LIKE ?)`,
      ).run(adminId, exactPath, childPath);
    }
    rmSync(join(userRoot, dir), { recursive: true, force: true });
  }

  /* 图床 */
  const imageRows = db
    .prepare('SELECT id FROM image_host WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const deleteImage = db.prepare('DELETE FROM image_host WHERE id = ?');
  for (const row of imageRows) {
    deleteImage.run(row.id);
    refRemovals.push(['image', row.id]);
  }

  /* 壁纸 */
  const wallpaperRows = db
    .prepare('SELECT id FROM wallpaper WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const wallpaperIds = new Set(wallpaperRows.map((row) => row.id));
  const owner = userRepo.findById(adminId);
  if (owner?.desktop_wallpaper_id && wallpaperIds.has(owner.desktop_wallpaper_id)) {
    userRepo.setWallpaperSlot(adminId, 'desktop', null);
  }
  if (owner?.mobile_wallpaper_id && wallpaperIds.has(owner.mobile_wallpaper_id)) {
    userRepo.setWallpaperSlot(adminId, 'mobile', null);
  }
  const deleteWallpaper = db.prepare('DELETE FROM wallpaper WHERE id = ?');
  for (const row of wallpaperRows) {
    deleteWallpaper.run(row.id);
    refRemovals.push(['wallpaper', row.id]);
  }

  /* 音乐 */
  const trackRows = db
    .prepare('SELECT id FROM music_track WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const deleteTrack = db.prepare('DELETE FROM music_track WHERE id = ?');
  for (const row of trackRows) {
    deleteTrack.run(row.id);
    refRemovals.push(['music', row.id], ['music_cover', row.id], ['music_video', row.id]);
  }
  db.prepare('DELETE FROM music_playlist WHERE user_id = ? AND (name LIKE ? OR name LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );

  /* 待办 / 通知 / 分享 */
  db.prepare('DELETE FROM reminder WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );
  db.prepare(
    `DELETE FROM notification
     WHERE user_id = ?
       AND (title LIKE ? OR title LIKE ? OR payload LIKE ?)`,
  ).run(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX, '%"demo":true%');
  db.prepare('DELETE FROM share WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );

  /* 终端 */
  db.prepare('DELETE FROM ssh_host WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );
  db.prepare('DELETE FROM ssh_group WHERE user_id = ? AND (name LIKE ? OR name LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );
  db.prepare('DELETE FROM ssh_quick_group WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );
  db.prepare(
    'DELETE FROM ssh_quick_command WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)',
  ).run(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX);

  /* 任务 */
  db.prepare('DELETE FROM task WHERE user_id = ? AND (title LIKE ? OR title LIKE ?)').run(
    adminId,
    DEMO_TAG_PREFIX,
    LEGACY_DEMO_TAG_PREFIX,
  );

  /* 搜索 */
  const engineRows = db
    .prepare('SELECT id FROM search_engine WHERE user_id = ? AND (name LIKE ? OR name LIKE ?)')
    .all(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX) as Array<{ id: string }>;
  const deleteEngine = db.prepare('DELETE FROM search_engine WHERE id = ?');
  for (const row of engineRows) {
    deleteEngine.run(row.id);
    refRemovals.push(['search_engine_icon', row.id]);
  }
  db.prepare(
    `DELETE FROM search_history
     WHERE user_id = ? AND (query LIKE ? OR query LIKE ? OR query LIKE ?)`,
  ).run(adminId, DEMO_TAG_PREFIX, LEGACY_DEMO_TAG_PREFIX, 'https://example.com/demo/%');
  db.prepare('DELETE FROM search_preference WHERE user_id = ?').run(adminId);

  /* 会话 */
  db.prepare("DELETE FROM session WHERE user_id = ? AND user_agent LIKE 'DemoBrowser/%'").run(
    adminId,
  );

  /* 统一移除已经失效的 library_ref，并让文件库回收无引用 blob */
  for (const [type, id] of refRemovals) {
    await libraryService.removeRef(type, id).catch(() => undefined);
  }

  console.log('已清理上一次生成的测试数据');
}

function cleanForwardUrl(): string {
  return 'http://127.0.0.1:9/demo-webhook';
}

async function main(): Promise<void> {
  await initDatabase();

  const force = process.argv.includes('--force');
  const marker = appPath('demo-seed.json');
  if (existsSync(marker) && !force) {
    console.log(`测试数据已存在：${marker}`);
    console.log('如需重新生成，使用：npm run seed:demo -- --force');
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
  if (existsSync(marker) && force) {
    console.log('开始清理旧的测试数据…\n');
    await cleanupPreviousDemoData(adminId);
  }

  const passwordHash = await hashPassword(DEMO_PASSWORD);
  const sharePasswordHash = await hashPassword(DEMO_SHARE_PASSWORD);
  console.log(`数据目录：${env.dataDir}`);
  console.log(`管理账号：${admin.username} (${admin.display_name})`);
  console.log('开始生成测试数据…\n');

  /* 0. 管理员资料 / 头像 / 通知设置 */
  await avatarService.save(
    adminId,
    await makeImage(256, 256, 210, 'ADMIN', 'png'),
    'image/png',
  );
  userRepo.updateProfile(adminId, {
    stealth: false,
    allowRemoteLogin: true,
    forwardEnabled: false,
    forwardUrl: cleanForwardUrl(),
    forwardMethod: 'POST',
    forwardHeaders: JSON.stringify({ 'X-Demo': 'haven' }),
    forwardBody: '{"title":"{{title}}","text":"{{text}}","event":"{{event}}"}',
    forwardContentType: 'application/json',
    forwardKinds: 'chat,presence,reminder',
    receiveEnabled: true,
    receiveToken: `demo-receive-${adminId.slice(-8).toLowerCase()}`,
  });
  formatCount('管理员资料', 1);

  /* 1. 用户 / 好友 / 陌生人 / 管理员 / 好友申请 */
  const friends: UserRow[] = [];
  const strangers: UserRow[] = [];
  const demoAdmins: UserRow[] = [];
  transaction(() => {
    for (let index = 1; index <= DEMO_ADMIN_COUNT; index += 1) {
      const username = `demo_admin_${pad(index)}`;
      const row =
        userRepo.findByUsername(username) ??
        userRepo.create({
          id: ulid(),
          username,
          displayName: `${DEMO_TAG}管理员 ${pad(index)}`,
          passwordHash,
          role: 'admin',
        });
      demoAdmins.push(row);
    }

    for (let index = 1; index <= FRIEND_COUNT; index += 1) {
      const username = `demo_friend_${pad(index)}`;
      const row =
        userRepo.findByUsername(username) ??
        userRepo.create({
          id: ulid(),
          username,
          displayName: `${DEMO_TAG}好友 ${pad(index)}`,
          passwordHash,
          role: 'member',
        });
      friends.push(row);
      friendRepo.addFriend(adminId, row.id, now - index * 60_000);
      friendRepo.addFriend(row.id, adminId, now - index * 60_000);
      if (index % 5 === 0) {
        friendRepo.updateRemark(adminId, row.id, `备注 ${pad(index)}`);
      }
      if (index % 7 === 0) {
        friendRepo.setMuted(adminId, row.id, true);
      }
      if (index % 13 === 0) {
        userRepo.updateProfile(row.id, { stealth: true });
      }
      ensureDirectConversation(adminId, row.id);
    }

    for (let index = 1; index <= STRANGER_COUNT; index += 1) {
      const username = `demo_stranger_${pad(index)}`;
      const row =
        userRepo.findByUsername(username) ??
        userRepo.create({
          id: ulid(),
          username,
          displayName: `${DEMO_TAG}搜索用户 ${pad(index)}`,
          passwordHash,
          role: 'member',
        });
      strangers.push(row);
      if (index > STRANGER_COUNT - 24) userRepo.setStatus(row.id, 'disabled');
    }
  });
  for (let index = 0; index < Math.min(12, friends.length); index += 1) {
    const friend = friends[index]!;
    await avatarService.save(
      friend.id,
      await makeImage(160, 160, (index * 31) % 360, `F${pad(index + 1, 2)}`, 'png'),
      'image/png',
    );
  }
  if (demoAdmins[DEMO_ADMIN_COUNT - 1]) {
    userRepo.setStatus(demoAdmins[DEMO_ADMIN_COUNT - 1]!.id, 'disabled');
  }

  const friendRequestIds: string[] = [];
  transaction(() => {
    // 发给管理员的待处理申请
    for (let index = 0; index < 12; index += 1) {
      const from = pick(strangers, index);
      const request = friendRepo.createRequest({
        id: ulid(),
        fromId: from.id,
        toId: adminId,
        now: now - (index + 1) * 3_600_000,
      });
      friendRequestIds.push(request.id);
    }
    // 管理员发出、等待对方确认的申请
    for (let index = 12; index < 20; index += 1) {
      const to = pick(strangers, index);
      const request = friendRepo.createRequest({
        id: ulid(),
        fromId: adminId,
        toId: to.id,
        now: now - (index + 1) * 3_600_000,
      });
      friendRequestIds.push(request.id);
    }
    // 历史已拒绝 / 已取消申请
    for (let index = 20; index < 30; index += 1) {
      const to = pick(strangers, index);
      const request = friendRepo.createRequest({
        id: ulid(),
        fromId: adminId,
        toId: to.id,
        now: now - (index + 1) * DAY,
      });
      friendRepo.updateRequestStatus(
        request.id,
        index % 2 === 0 ? 'rejected' : 'cancelled',
        now - index * DAY + 3_600_000,
      );
    }
    // 已经是好友的历史已通过申请
    for (let index = 0; index < 6; index += 1) {
      const friend = pick(friends, index + 1);
      const request = friendRepo.createRequest({
        id: ulid(),
        fromId: friend.id,
        toId: adminId,
        now: now - (index + 8) * DAY,
      });
      friendRepo.updateRequestStatus(request.id, 'accepted', now - (index + 8) * DAY + 60_000);
    }
  });
  formatCount('用户', DEMO_ADMIN_COUNT + FRIEND_COUNT + STRANGER_COUNT);
  formatCount('好友/陌生人', `${FRIEND_COUNT}/${STRANGER_COUNT}`);
  formatCount('好友申请', friendRequestIds.length + 16);

  /* 2. 聊天：文件传输助手 / 单聊 / 群聊 / 附件 / 草稿 / 清空 / 撤回 */
  const chatImageBuffer = await makeImage(640, 420, 24, 'CHAT IMG', 'png');
  const chatImageStored = await libraryService.storeBuffer(chatImageBuffer, 'image/png');
  await libraryService.setRef('chat', chatImageStored.hash, adminId, chatImageStored.hash);

  const chatFileStored = await libraryService.storeBuffer(
    Buffer.from(`${DEMO_TAG}聊天附件\n这是一段用于测试文件消息的文本内容。\n`, 'utf8'),
    'text/plain',
  );
  await libraryService.setRef('chat', chatFileStored.hash, adminId, chatFileStored.hash);

  const chatVoiceBuffer = makeWav(440, 1.2);
  const chatVoiceStored = await libraryService.storeBuffer(chatVoiceBuffer, 'audio/wav');
  await libraryService.setRef('chat', chatVoiceStored.hash, adminId, chatVoiceStored.hash);

  const groupAvatarBuffer = await makeImage(256, 256, 330, 'GROUP', 'png');
  const groupAvatarStored = await libraryService.storeBuffer(groupAvatarBuffer, 'image/png');
  await libraryService.setRef('chat', groupAvatarStored.hash, adminId, groupAvatarStored.hash);

  const selfConversation = ensureSelfConversation(adminId);
  transaction(() => {
    let lastId = '';
    let lastAt = now;
    for (let index = 1; index <= 12; index += 1) {
      const at = now - (12 - index) * 90_000;
      const type =
        index % 6 === 0 ? 'file' : index % 7 === 0 ? 'image' : 'text';
      const row = chatRepo.insertMessage({
        id: ulid(),
        conversationId: selfConversation.id,
        fromId: adminId,
        type,
        content:
          type === 'file'
            ? chatFileStored.hash
            : type === 'image'
              ? chatImageStored.hash
              : `${DEMO_TAG}文件传输助手消息 #${index}`,
        meta: type === 'file' ? '测试附件.txt' : type === 'image' ? '测试图片.png' : '',
        duration: 0,
        now: at,
      });
      lastId = row.id;
      lastAt = at;
    }
    chatRepo.touchThread({
      userId: adminId,
      conversationId: selfConversation.id,
      peerId: adminId,
      messageId: lastId,
      at: lastAt,
      unreadDelta: 0,
    });
  });

  const seedDirectConversation = (
    peer: UserRow,
    count: number,
    startAt: number,
    options: { attachments?: boolean; unread?: number } = {},
  ): void => {
    const conversation = ensureDirectConversation(adminId, peer.id);
    transaction(() => {
      let lastId = '';
      let lastAt = startAt;
      const insertedIds: string[] = [];
      for (let index = 1; index <= count; index += 1) {
        const mine = index % 3 === 0;
        const at = startAt + index * 61_000;
        const useAttachment = options.attachments && index % 41 === 0;
        const useVoice = options.attachments && index % 67 === 0;
        let type: 'text' | 'image' | 'file' | 'voice' = 'text';
        let content = messageContent(index);
        let meta = '';
        let duration = 0;
        if (useAttachment) {
          type = index % 82 === 0 ? 'image' : 'file';
          content = type === 'image' ? chatImageStored.hash : chatFileStored.hash;
          meta = type === 'image' ? '测试图片.png' : '测试附件.txt';
        } else if (useVoice) {
          type = 'voice';
          content = chatVoiceStored.hash;
          meta = '语音.wav';
          duration = 1.2;
        }
        const row = chatRepo.insertMessage({
          id: ulid(),
          conversationId: conversation.id,
          fromId: mine ? adminId : peer.id,
          type,
          content,
          meta,
          duration,
          now: at,
        });
        insertedIds.push(row.id);
        lastId = row.id;
        lastAt = at;
      }
      if (options.attachments && insertedIds.length > 2) {
        const recallId = insertedIds[Math.floor(insertedIds.length / 2)]!;
        chatRepo.recallMessage(recallId, `${admin.display_name || admin.username} 撤回了一条消息`);
      }
      chatRepo.touchThread({
        userId: adminId,
        conversationId: conversation.id,
        peerId: peer.id,
        messageId: lastId,
        at: lastAt,
        unreadDelta: 0,
      });
      chatRepo.touchThread({
        userId: peer.id,
        conversationId: conversation.id,
        peerId: adminId,
        messageId: lastId,
        at: lastAt,
        unreadDelta: 0,
      });
      if (options.unread && options.unread > 0) {
        db.prepare(
          'UPDATE chat_thread SET unread = ? WHERE user_id = ? AND conversation_id = ?',
        ).run(options.unread, adminId, conversation.id);
      } else {
        chatRepo.markThreadRead(adminId, conversation.id, now);
      }
      chatRepo.updateConversation(conversation.id, { now: lastAt });
    });
  };

  const mainFriend = friends[0]!;
  seedDirectConversation(mainFriend, MAIN_MESSAGE_COUNT, now - MAIN_MESSAGE_COUNT * 61_000, {
    attachments: true,
  });

  const directConversationIds: string[] = [selfConversation.id];
  for (let index = 1; index <= FRIEND_MESSAGE_CONVERSATIONS; index += 1) {
    const friend = pick(friends, index);
    const count = 2 + (index % 7);
    const startAt = now - index * DAY - 4 * 3_600_000;
    seedDirectConversation(friend, count, startAt, {
      attachments: index % 9 === 0,
      unread: index % 4 === 0 ? 0 : (index % 5) + 1,
    });
    const conversation = ensureDirectConversation(adminId, friend.id);
    directConversationIds.push(conversation.id);
    if (index % 11 === 0) {
      chatRepo.saveDraft(adminId, conversation.id, `${DEMO_TAG}草稿：稍后再回复 ${index}`, now);
    }
  }
  for (let index = 1; index <= 4; index += 1) {
    const conversation = pick(directConversationIds, index + 2);
    chatRepo.saveDraft(adminId, conversation, `${DEMO_TAG}待发送草稿 ${index}`, now - index * 60_000);
  }

  // 清空一个群 / 单聊视图，保留其它会话用于展示不同状态
  {
    const clearedPeer = pick(friends, 110);
    const clearedConversation = ensureDirectConversation(adminId, clearedPeer.id);
    seedDirectConversation(clearedPeer, 6, now - 40 * DAY, {});
    chatService.clear(adminId, clearedConversation.id);
  }

  const groupIds: string[] = [];
  const groupNames: string[] = [];
  for (let index = 1; index <= GROUP_COUNT; index += 1) {
    const ownerIsFriend = index % 4 === 0;
    const owner = ownerIsFriend ? pick(friends, index * 3) : admin;
    const ownerId = owner.id;
    const memberCount = 5 + ((index * 5) % 12);
    const memberIds: string[] = [];
    if (ownerIsFriend) memberIds.push(adminId);
    for (let offset = 0; offset < memberCount; offset += 1) {
      const candidate = pick(friends, index * 5 + offset);
      if (candidate.id !== ownerId && !memberIds.includes(candidate.id)) {
        memberIds.push(candidate.id);
      }
    }
    const name = `${DEMO_TAG}群聊 ${pad(index)}`;
    const created = groupService.create(ownerId, { name, memberIds });
    const groupId = created.id;
    groupIds.push(groupId);
    groupNames.push(name);

    if (index === 1) {
      groupService.update(adminId, groupId, {
        announcement: `${DEMO_TAG}群公告：欢迎测试群聊、群昵称、群文件和消息搜索。`,
        avatar: groupAvatarStored.hash,
      });
      const extra = pick(friends, 1);
      if (!memberIds.includes(extra.id) && extra.id !== adminId) {
        groupService.addMembers(adminId, groupId, [extra.id]);
        groupService.removeMember(adminId, groupId, extra.id);
      }
    } else if (index % 3 === 0) {
      const inviter = ownerIsFriend ? ownerId : adminId;
      const extra = pick(strangers, index);
      if (extra.status === 'active') {
        groupService.addMembers(inviter, groupId, [extra.id]);
      }
    }
    if (index % 5 === 0) groupService.setMuted(adminId, groupId, true);
    if (index % 6 === 0) {
      const target = pick(friends, index * 2);
      if (target.id !== adminId) {
        groupService.setMemberNickname(adminId, groupId, adminId, `${DEMO_TAG}我 ${pad(index)}`);
        try {
          chatRepo.setMemberRole(groupId, target.id, 'admin');
        } catch {
          // 目标可能不在群里
        }
      }
    }
    const activeMembers = chatRepo.listActiveMemberIds(groupId);
    transaction(() => {
      let lastId = '';
      let lastAt = now - index * DAY;
      for (let messageIndex = 1; messageIndex <= GROUP_MESSAGE_COUNT; messageIndex += 1) {
        const at = now - index * DAY - (GROUP_MESSAGE_COUNT - messageIndex) * 120_000;
        const senderId = pick(activeMembers, messageIndex + index);
        const sender = userRepo.findById(senderId);
        const senderName = sender?.display_name || sender?.username || '群成员';
        const type =
          messageIndex === Math.floor(GROUP_MESSAGE_COUNT / 2) && index % 2 === 0
            ? 'image'
            : messageIndex === Math.floor(GROUP_MESSAGE_COUNT / 3) && index % 3 === 0
              ? 'file'
              : 'text';
        const row = chatRepo.insertMessage({
          id: ulid(),
          conversationId: groupId,
          fromId: senderId,
          type,
          content:
            type === 'image'
              ? chatImageStored.hash
              : type === 'file'
                ? chatFileStored.hash
                : groupMessageContent(messageIndex, senderName),
          meta: type === 'image' ? '群图片.png' : type === 'file' ? '群文件.txt' : '',
          duration: 0,
          now: at,
        });
        lastId = row.id;
        lastAt = at;
      }
      for (const memberId of activeMembers) {
        const peerId =
          chatRepo.findConversation(groupId)?.type === 'direct'
            ? pick(activeMembers, 0)
            : null;
        chatRepo.touchThread({
          userId: memberId,
          conversationId: groupId,
          peerId,
          messageId: lastId,
          at: lastAt,
          unreadDelta: 0,
        });
      }
      if (index % 2 === 0) {
        db.prepare(
          'UPDATE chat_thread SET unread = ? WHERE user_id = ? AND conversation_id = ?',
        ).run((index % 7) + 1, adminId, groupId);
      } else {
        chatRepo.markThreadRead(adminId, groupId, now);
      }
      chatRepo.updateConversation(groupId, { now: lastAt });
      if (index % 7 === 0) {
        chatRepo.saveDraft(adminId, groupId, `${DEMO_TAG}群聊草稿 ${index}`, now);
      }
    });
  }
  formatCount(
    '聊天消息',
    MAIN_MESSAGE_COUNT +
      FRIEND_MESSAGE_CONVERSATIONS * 5 +
      12 +
      GROUP_COUNT * GROUP_MESSAGE_COUNT,
  );
  formatCount('群聊', GROUP_COUNT);

  /* 3. 通知（未读 / 已读 / 多种类型） */
  transaction(() => {
    const kinds = ['chat', 'friend', 'reminder', 'share', 'system', 'clipboard'] as const;
    const apps: Record<(typeof kinds)[number], string> = {
      chat: 'chat',
      friend: 'chat',
      reminder: 'reminders',
      share: 'shares',
      system: 'system',
      clipboard: '',
    };
    for (let index = 1; index <= NOTIFICATION_COUNT; index += 1) {
      const at = now - index * 5 * 60_000;
      const kind = pick([...kinds], index);
      const title = `${DEMO_TAG}通知 ${pad(index)} ${kind}`;
      const body =
        index % 9 === 0
          ? `${DEMO_TAG}第 ${index} 条长通知：${'用于测试通知面板的换行与详情展示。'.repeat(4)}`
          : `${DEMO_TAG}第 ${index} 条通知，类型 ${kind}，用于测试筛选和列表展示。`;
      const row = notificationRepo.insert({
        id: ulid(),
        userId: adminId,
        kind,
        title,
        body,
        app: apps[kind],
        payload: JSON.stringify({
          demo: true,
          index,
          kind,
          ...(kind === 'chat' ? { conversationId: pick(groupIds, index) } : {}),
          ...(kind === 'share' ? { shareId: ulid() } : {}),
        }),
        dedupeKey: '',
        refType: kind === 'chat' ? 'chat' : kind === 'friend' ? 'friend' : '',
        refId: kind === 'chat' ? pick(groupIds, index) : '',
        now: at,
      });
      if (index % 2 === 0) {
        notificationRepo.markRead(row.id, adminId, at + 30_000);
      }
    }
  });
  formatCount('通知', NOTIFICATION_COUNT);

  /* 4. 笔记：分类树 / 子笔记 / 归档 / 回收站 / 草稿 / 历史版本 */
  const notebooks: Array<{ id: string; name: string }> = [];
  const rootNotebooks: Array<{ id: string; name: string }> = [];
  const allNotebookRows: Array<{ id: string; name: string }> = [];
  for (let index = 1; index <= NOTEBOOK_ROOT_COUNT; index += 1) {
    const row = notebookRepo.create({
      id: ulid(),
      userId: adminId,
      parentId: null,
      name: `${DEMO_TAG}分类 ${pad(index)}`,
      sortOrder: index * 1024,
    });
    rootNotebooks.push({ id: row.id, name: row.name });
    allNotebookRows.push({ id: row.id, name: row.name });
  }
  for (let index = 0; index < 2; index += 1) {
    const parent = rootNotebooks[index]!;
    for (let childIndex = 1; childIndex <= 3; childIndex += 1) {
      const child = notebookRepo.create({
        id: ulid(),
        userId: adminId,
        parentId: parent.id,
        name: `${DEMO_TAG}子分类 ${pad(index + 1)}-${pad(childIndex)}`,
        sortOrder: childIndex * 1024,
      });
      allNotebookRows.push({ id: child.id, name: child.name });
    }
  }
  const deletedRoot = notebookRepo.create({
    id: ulid(),
    userId: adminId,
    parentId: null,
    name: `${DEMO_TAG}已删除分类`,
    sortOrder: 99 * 1024,
  });
  const deletedChild = notebookRepo.create({
    id: ulid(),
    userId: adminId,
    parentId: deletedRoot.id,
    name: `${DEMO_TAG}已删除子分类`,
    sortOrder: 1024,
  });
  // 回收站分类及其中的笔记：笔记本身保持 active，分类恢复后重新可见
  for (let index = 1; index <= 3; index += 1) {
    noteService.create(
      adminId,
      {
        title: `${DEMO_TAG}已删除分类下的笔记 ${pad(index)}`,
        content: `# 已删除分类中的笔记 ${index}\n\n用于测试分类回收站恢复后笔记重新出现。`,
        notebookId: index % 2 === 0 ? deletedChild.id : deletedRoot.id,
        tags: [DEMO_TAG, '回收站分类'],
      },
      false,
      false,
    );
  }
  notebookRepo.softDeleteSubtree(deletedRoot.id, adminId, now - 2 * DAY);

  const noteIds: string[] = [];
  const noteDetails: Array<{
    id: string;
    title: string;
    content: string;
    tags: string[];
    notebookId: string | null;
  }> = [];
  const noteTagNames = ['技术', '生活', '读书', '工作', '灵感'];
  for (let index = 1; index <= NOTE_COUNT; index += 1) {
    const notebook = index % 17 === 0 ? null : pick(allNotebookRows, index * 3);
    const tags = [
      DEMO_TAG,
      `分组${(index % 10) + 1}`,
      pick(noteTagNames, index),
      ...(index % 4 === 0 ? [`标签-${index % 7}`] : []),
    ];
    const contentVariants = [
      `# ${DEMO_TAG}笔记 ${index}\n\n${'这是一段用于测试搜索和正文展示的内容。'.repeat(3 + (index % 5))}`,
      `# ${DEMO_TAG}笔记 ${index}\n\n## 小节\n\n- 第一项\n- 第二项\n\n\`\`\`ts\nconst demo = ${index};\nconsole.log(demo);\n\`\`\``,
      `# ${DEMO_TAG}笔记 ${index}\n\n> 引用内容\n\n支持 **粗体**、*斜体*、[链接](https://example.com/demo/${index}) 和表格。\n\n| 列 | 值 |\n| --- | --- |\n| 序号 | ${index} |`,
    ];
    const content = pick(contentVariants, index);
    const note = noteService.create(
      adminId,
      {
        title: `${DEMO_TAG}笔记 ${pad(index)}`,
        content,
        notebookId: notebook?.id ?? null,
        tags,
      },
      false,
      false,
    );
    noteIds.push(note.id);
    noteDetails.push({
      id: note.id,
      title: note.title,
      content,
      tags,
      notebookId: notebook?.id ?? null,
    });
  }
  // 子笔记（嵌套树 + 懒加载）
  const childNoteIds: string[] = [];
  for (let index = 0; index < NESTED_NOTE_PARENT_COUNT; index += 1) {
    const parent = noteDetails[index * 7 % noteDetails.length]!;
    for (let childIndex = 1; childIndex <= 2; childIndex += 1) {
      const child = noteService.create(
        adminId,
        {
          title: `${DEMO_TAG}子笔记 ${pad(index + 1)}-${childIndex}`,
          content: `# ${DEMO_TAG}子笔记 ${index + 1}-${childIndex}\n\n父笔记：${parent.title}`,
          parentNoteId: parent.id,
          tags: [DEMO_TAG, '子笔记'],
        },
        false,
        false,
      );
      childNoteIds.push(child.id);
    }
  }
  // 部分归档 / 置顶
  const archivedIds = new Set<string>();
  for (let index = 0; index < NOTE_ARCHIVED_COUNT; index += 1) {
    const note = noteDetails[(index * 19 + 5) % noteDetails.length]!;
    if (!archivedIds.has(note.id)) {
      archivedIds.add(note.id);
      noteRepo.update(note.id, adminId, { status: 'archived', now: now - index * 3_600_000 });
    }
  }
  for (let index = 0; index < 12; index += 1) {
    const note = noteDetails[(index * 23 + 7) % noteDetails.length]!;
    db.prepare('UPDATE note SET pinned = 1 WHERE id = ?').run(note.id);
  }
  // 回收站
  let noteTrashed = 0;
  for (const note of noteDetails) {
    if (noteTrashed >= NOTE_TRASH_COUNT) break;
    if (archivedIds.has(note.id)) continue;
    noteService.remove(adminId, note.id);
    noteTrashed += 1;
  }
  const activeNotes = noteDetails.filter(
    (item) => !archivedIds.has(item.id) && noteRepo.findById(adminId, item.id) !== null,
  );
  // 草稿
  for (let index = 0; index < Math.min(14, activeNotes.length); index += 1) {
    const note = activeNotes[(index * 13) % activeNotes.length]!;
    noteService.saveDraft(adminId, note.id, {
      title: `${note.title}（草稿）`,
      content: `${note.content}\n\n## 草稿修改\n\n尚未保存到正文的修改内容。`,
      tags: [...note.tags, '草稿'],
    });
  }
  // 历史版本
  for (let index = 0; index < Math.min(30, activeNotes.length); index += 1) {
    const note = activeNotes[(index * 11) % activeNotes.length]!;
    for (let revision = 1; revision <= 3; revision += 1) {
      const content = `${note.content}\n\n历史版本 v${revision}（${new Date(now - revision * DAY).toISOString()}）`;
      noteRevisionRepo.insert({
        id: ulid(),
        userId: adminId,
        noteId: note.id,
        title: `${note.title} v${revision}`,
        content,
        size: Buffer.byteLength(content, 'utf8'),
        now: now - (revision + index) * 3_600_000,
      });
    }
  }
  formatCount('笔记', NOTE_COUNT + childNoteIds.length + 3);
  formatCount('笔记分类', allNotebookRows.length + 2);

  /* 5. 书签分组 / 书签 / 回收站 / 图标 / 打开历史 */
  const bookmarkGroupIds: Array<{ id: string; name: string }> = [];
  for (let index = 1; index <= BOOKMARK_GROUP_COUNT; index += 1) {
    const row = bookmarkGroupRepo.create({
      id: ulid(),
      userId: adminId,
      parentId: null,
      name: `${DEMO_TAG}分组 ${pad(index)}`,
      sortOrder: index * 1024,
      now,
    });
    bookmarkGroupIds.push({ id: row.id, name: row.name });
  }
  for (let index = 0; index < 3; index += 1) {
    const parent = bookmarkGroupIds[index]!;
    const child = bookmarkGroupRepo.create({
      id: ulid(),
      userId: adminId,
      parentId: parent.id,
      name: `${DEMO_TAG}子分组 ${pad(index + 1)}`,
      sortOrder: 1024,
      now,
    });
    bookmarkGroupIds.push({ id: child.id, name: child.name });
  }

  const iconHashes: string[] = [];
  for (let index = 1; index <= 12; index += 1) {
    const buffer = await makeImage(64, 64, (index * 31) % 360, `I${pad(index, 2)}`, 'png');
    const stored = await libraryService.storeBuffer(buffer, 'image/png');
    iconHashes.push(stored.hash);
  }

  const bookmarkIds: string[] = [];
  for (let index = 1; index <= BOOKMARK_COUNT; index += 1) {
    const group =
      index % 23 === 0 ? null : pick(bookmarkGroupIds, index * 3);
    const icon = index % 4 === 0 ? pick(iconHashes, index) : '';
    const bookmark = await bookmarkService.create(adminId, {
      title: `${DEMO_TAG}书签 ${pad(index)}`,
      url: `https://example.com/demo/${index}`,
      groupId: group?.id ?? null,
      description: `${DEMO_TAG}书签描述 ${index}：用于测试书签搜索、分组和分享。`,
      tags: [DEMO_TAG, `标签${index % 9}`, ...(index % 5 === 0 ? ['置顶测试'] : [])],
      icon,
    });
    bookmarkIds.push(bookmark.id);
    if (index % 29 === 0) {
      db.prepare('UPDATE bookmark SET pinned = 1 WHERE id = ?').run(bookmark.id);
    }
  }
  const bookmarkIdsToTrash = bookmarkIds.filter((_, index) => index % 8 === 3).slice(0, BOOKMARK_TRASH_COUNT);
  bookmarkService.trash(adminId, bookmarkIdsToTrash);
  const activeBookmarkIds = bookmarkIds.filter((id) => !bookmarkIdsToTrash.includes(id));
  for (let index = 0; index < Math.min(40, activeBookmarkIds.length); index += 1) {
    bookmarkHistoryRepo.upsert({
      userId: adminId,
      bookmarkId: activeBookmarkIds[(index * 7) % activeBookmarkIds.length]!,
      now: now - index * 7 * 60_000,
    });
  }
  formatCount('书签', BOOKMARK_COUNT);
  formatCount('书签分组', bookmarkGroupIds.length);

  /* 6. 文件管理器：多种类型文件 / 嵌套目录 / 收藏 / 历史 / 草稿 / 版本 / 回收站 */
  const fileRoot = await ensureUserRoot(adminId);
  const demoDir = join(fileRoot, DEMO_FILE_DIR);
  rmSync(demoDir, { recursive: true, force: true });
  mkdirSync(demoDir, { recursive: true });

  const binarySamples: Array<{ ext: string; buffer: Buffer }> = [
    { ext: 'jpg', buffer: await makeImage(640, 420, 12, 'FILE IMG', 'jpeg') },
    { ext: 'png', buffer: await makeImage(640, 420, 120, 'FILE PNG', 'png') },
    { ext: 'webp', buffer: await makeImage(480, 320, 220, 'FILE WEBP', 'webp') },
    { ext: 'gif', buffer: await makeImage(240, 160, 300, 'FILE GIF', 'gif') },
    { ext: 'wav', buffer: makeWav(330, 0.8) },
    { ext: 'mp4', buffer: makeMp4Stub(999) },
  ];

  const textFileEntries: Array<{ rel: string; name: string; content: string }> = [];
  for (let index = 1; index <= FILE_COUNT; index += 1) {
    let name = '';
    let content: string | Buffer = '';
    if (index % 12 === 10) {
      const sample = pick(binarySamples, index);
      name = `测试媒体-${pad(index)}.${sample.ext}`;
      content = sample.buffer;
    } else if (index % 12 === 11) {
      name = `测试图片-${pad(index)}.svg`;
      content = `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200"><rect width="100%" height="100%" fill="hsl(${index % 360},60%,55%)"/><text x="50%" y="50%" text-anchor="middle" dominant-baseline="central" font-size="28" fill="#fff">${index}</text></svg>`;
    } else {
      const kind = index % 10;
      const extMap = ['txt', 'md', 'json', 'js', 'ts', 'html', 'css', 'csv', 'log', 'yml'];
      const ext = extMap[kind] ?? 'txt';
      name = `测试文件-${pad(index)}.${ext}`;
      if (ext === 'md') {
        content = `# ${DEMO_TAG} Markdown ${index}\n\n- 列表项 A\n- 列表项 B\n\n\`\`\`js\nconsole.log(${index});\n\`\`\`\n`;
      } else if (ext === 'json') {
        content = `${JSON.stringify({ demo: true, index, tags: [DEMO_TAG, 'json'] }, null, 2)}\n`;
      } else if (ext === 'js' || ext === 'ts') {
        content = `// ${DEMO_TAG} ${index}\nexport const demo${index} = ${index};\nconsole.log(demo${index});\n`;
      } else if (ext === 'html') {
        content = `<!doctype html><html><head><meta charset="utf-8"><title>${DEMO_TAG} ${index}</title></head><body><h1>${index}</h1></body></html>\n`;
      } else if (ext === 'css') {
        content = `.demo-${index} { color: hsl(${index % 360}, 60%, 50%); padding: ${index % 24}px; }\n`;
      } else if (ext === 'csv') {
        content = `id,name,note\n${index},demo-${index},${DEMO_TAG}\n1,example,test\n`;
      } else if (ext === 'log') {
        content = Array.from(
          { length: 20 },
          (_, row) => `2026-01-01T00:00:${String(row).padStart(2, '0')}Z ${DEMO_TAG} log ${index}-${row}`,
        ).join('\n');
      } else if (ext === 'yml') {
        content = `demo: true\nindex: ${index}\nname: ${DEMO_TAG}\nitems:\n  - one\n  - two\n`;
      } else {
        content = `${DEMO_TAG}文件 ${index}\n${'内容 '.repeat(index % 40)}\n`;
      }
    }
    writeFileSync(join(demoDir, name), content);
    textFileEntries.push({
      rel: demoRel(name),
      name,
      content: typeof content === 'string' ? content : '',
    });
  }
  writeFileSync(
    join(demoDir, 'README.md'),
    `# ${DEMO_TAG}文件目录\n\n- 支持在线编辑与历史版本\n- 支持收藏、最近打开和回收站\n`,
    'utf8',
  );
  writeFileSync(join(demoDir, '中文 文件名.txt'), `${DEMO_TAG}中文和空格文件名\n`, 'utf8');
  writeFileSync(join(demoDir, '空文件.txt'), '', 'utf8');
  writeFileSync(
    join(demoDir, 'config.json'),
    JSON.stringify({ demo: true, name: DEMO_TAG, count: FILE_COUNT }, null, 2),
    'utf8',
  );
  writeFileSync(join(demoDir, '大日志.log'), `${DEMO_TAG} 大日志\n${'log line\n'.repeat(5000)}`, 'utf8');

  for (let index = 1; index <= FILE_SUBDIR_COUNT; index += 1) {
    const sub = join(demoDir, `子目录-${pad(index)}`);
    mkdirSync(sub, { recursive: true });
    for (let inner = 1; inner <= FILE_SUBDIR_FILES; inner += 1) {
      writeFileSync(
        join(sub, `文件-${pad(inner)}.txt`),
        `${DEMO_TAG}子目录 ${index} / 文件 ${inner}\n`,
        'utf8',
      );
    }
  }
  const nestedDir = join(demoDir, '子目录-001', '嵌套目录');
  mkdirSync(nestedDir, { recursive: true });
  for (let index = 1; index <= 4; index += 1) {
    writeFileSync(join(nestedDir, `深层文件-${pad(index)}.md`), `# 深层文件 ${index}\n`, 'utf8');
  }

  const textFiles = textFileEntries.filter((entry) => entry.content.length > 0);
  for (let index = 0; index < 20; index += 1) {
    const entry = textFiles[(index * 17) % textFiles.length]!;
    fileFavoriteRepo.insert({
      id: ulid(),
      userId: adminId,
      path: entry.rel,
      name: entry.name,
      kind: 'file',
      now: now - index * 3_600_000,
    });
  }
  fileFavoriteRepo.insert({
    id: ulid(),
    userId: adminId,
    path: `/${DEMO_FILE_DIR}`,
    name: DEMO_FILE_DIR,
    kind: 'dir',
    now: now - 60_000,
  });
  for (let index = 0; index < 50; index += 1) {
    const entry = textFiles[(index * 23) % textFiles.length]!;
    fileHistoryRepo.upsert({
      id: ulid(),
      userId: adminId,
      path: entry.rel,
      name: entry.name,
      kind: 'file',
      now: now - index * 4 * 60_000,
      limit: 100,
    });
  }
  for (let index = 0; index < 8; index += 1) {
    const entry = textFiles[(index * 13) % textFiles.length]!;
    const draftContent = `${entry.content}\n\n// ${DEMO_TAG}未保存草稿 ${index}\n`;
    fileDraftRepo.save({
      userId: adminId,
      path: entry.rel,
      content: draftContent,
      size: Buffer.byteLength(draftContent, 'utf8'),
      now: now - index * 30 * 60_000,
    });
  }
  for (let index = 0; index < 20; index += 1) {
    const entry = textFiles[(index * 19) % textFiles.length]!;
    for (let revision = 1; revision <= 3; revision += 1) {
      const content = `${entry.content}\n// ${DEMO_TAG}历史版本 v${revision}\n`;
      fileRevisionRepo.insert({
        id: ulid(),
        userId: adminId,
        path: entry.rel,
        name: entry.name,
        content,
        size: Buffer.byteLength(content, 'utf8'),
        now: now - (revision + index) * 3_600_000,
      });
    }
  }

  // 文件回收站：真实移动文件到 .h_trash，保证恢复 / 彻底删除可测试
  const trashItemPaths: string[] = [];
  for (let index = 1; index <= FILE_TRASH_COUNT; index += 1) {
    if (index % 5 === 0) {
      const dirName = `待删除目录-${pad(index)}`;
      const absDir = join(demoDir, dirName);
      mkdirSync(absDir, { recursive: true });
      for (let inner = 1; inner <= 2; inner += 1) {
        writeFileSync(join(absDir, `内部文件-${inner}.txt`), `${DEMO_TAG}回收站目录内文件\n`, 'utf8');
      }
      trashItemPaths.push(demoRel(dirName));
    } else {
      const fileName = `待删除文件-${pad(index)}.txt`;
      writeFileSync(join(demoDir, fileName), `${DEMO_TAG}待删除文件 ${index}\n`, 'utf8');
      trashItemPaths.push(demoRel(fileName));
    }
  }
  await filesService.trash(adminId, trashItemPaths);
  formatCount(
    '文件',
    FILE_COUNT + FILE_SUBDIR_COUNT * FILE_SUBDIR_FILES + 4 + 5,
  );
  formatCount('文件回收站', FILE_TRASH_COUNT);

  /* 7. 图床（多格式 / 回收站） */
  const imageIds: string[] = [];
  const formats: ImageFormat[] = ['jpeg', 'png', 'webp', 'gif'];
  const dimensions: Array<[number, number]> = [
    [1200, 800],
    [800, 600],
    [480, 320],
    [320, 480],
    [600, 600],
  ];
  for (let index = 1; index <= IMAGE_COUNT; index += 1) {
    const format = pick(formats, index);
    const [width, height] = pick(dimensions, index);
    const buffer = await makeImage(width, height, (index * 37) % 360, `IMG ${pad(index)}`, format);
    const saved = await imageService.save(
      adminId,
      buffer,
      FORMAT_MIME[format],
      `${DEMO_TAG}图片 ${pad(index)}`,
    );
    imageIds.push(saved.id);
  }
  const imagesToTrash = imageIds.filter((_, index) => index % 8 === 2).slice(0, IMAGE_TRASH_COUNT);
  for (const id of imagesToTrash) await imageService.remove(adminId, id);
  formatCount('图床图片', IMAGE_COUNT);

  /* 8. 壁纸（桌面 / 移动 / 公开 / 私有 / 收藏 / 回收站 / 当前应用） */
  const wallpaperRecords: Array<{
    id: string;
    type: 'desktop' | 'mobile';
    visibility: 'public' | 'private';
  }> = [];
  for (let index = 1; index <= WALLPAPER_COUNT; index += 1) {
    const desktop = index % 3 !== 0;
    const format = pick(['jpeg', 'png', 'webp'] as ImageFormat[], index);
    const buffer = await makeImage(
      desktop ? 1280 : 720,
      desktop ? 720 : 1280,
      (index * 53) % 360,
      `WALL ${pad(index)}`,
      format,
    );
    const visibility = index % 4 === 0 ? 'public' : 'private';
    const type = desktop ? 'desktop' : 'mobile';
    const saved = await wallpaperService.save(
      adminId,
      buffer,
      FORMAT_MIME[format],
      `${DEMO_TAG}壁纸 ${pad(index)}`,
      type,
      visibility,
    );
    wallpaperRecords.push({
      id: saved.id,
      type: saved.type,
      visibility: saved.visibility,
    });
  }
  const wallpapersToTrash = new Set(
    [...wallpaperRecords]
      .reverse()
      .filter((_, index) => index % 5 === 2)
      .slice(0, WALLPAPER_TRASH_COUNT)
      .map((item) => item.id),
  );
  for (const item of wallpaperRecords) {
    if (wallpapersToTrash.has(item.id)) await wallpaperService.remove(adminId, item.id);
  }
  const activeWallpapers = wallpaperRecords.filter((item) => !wallpapersToTrash.has(item.id));
  for (let index = 0; index < activeWallpapers.length; index += 1) {
    const item = activeWallpapers[index]!;
    if (index % 7 === 0) {
      wallpaperRepo.setFavorite(adminId, item.id, true, now - index * 60_000);
    }
  }
  const desktopWallpaper = activeWallpapers.find(
    (item) => item.type === 'desktop' && item.visibility === 'private',
  );
  const mobileWallpaper = activeWallpapers.find(
    (item) => item.type === 'mobile' && item.visibility === 'private',
  );
  if (desktopWallpaper) userRepo.setWallpaperSlot(adminId, 'desktop', desktopWallpaper.id);
  if (mobileWallpaper) userRepo.setWallpaperSlot(adminId, 'mobile', mobileWallpaper.id);
  formatCount('壁纸', WALLPAPER_COUNT);
  formatCount('当前壁纸', `${desktopWallpaper ? 1 : 0}/${mobileWallpaper ? 1 : 0}`);

  /* 9. 音乐：曲目 / 封面 / MV / 歌词 / 收藏 / 歌单 / 播放状态 / Subsonic / 回收站 */
  const trackIds: string[] = [];
  const publicTrackIds: string[] = [];
  const activeTrackIds: string[] = [];
  for (let index = 1; index <= TRACK_COUNT; index += 1) {
    const seconds = index % 2 === 0 ? 1.2 : 1.5;
    const wav = makeWav(220 + ((index * 17) % 440), seconds);
    const stored = await libraryService.storeBuffer(wav, 'audio/wav');
    let coverHash = '';
    if (index <= TRACK_COVER_COUNT) {
      const coverFormat = pick(['jpeg', 'png', 'webp'] as ImageFormat[], index);
      const coverBuffer = await makeImage(
        320,
        320,
        (index * 47) % 360,
        `COVER ${pad(index)}`,
        coverFormat,
      );
      const coverStored = await libraryService.storeBuffer(coverBuffer, FORMAT_MIME[coverFormat]);
      coverHash = coverStored.hash;
    }
    let videoHash = '';
    let videoSize = 0;
    if (index <= TRACK_VIDEO_COUNT) {
      const videoStored = await libraryService.storeBuffer(
        makeMp4Stub(index),
        'video/mp4',
      );
      videoHash = videoStored.hash;
      videoSize = videoStored.size;
    }
    const visibility = index <= PUBLIC_TRACK_COUNT ? 'public' : 'private';
    const lyrics =
      index % 4 === 0
        ? ''
        : `[00:00.00]${DEMO_TAG}歌词 ${index}\n[00:00.00]Demo lyric line ${index}\n[00:01.00]第二句歌词\n[00:01.00]Second line`;
    const id = ulid();
    const artist = `${DEMO_TAG}歌手 ${pad((index % 12) + 1)}`;
    const album = `${DEMO_TAG}专辑 ${pad((index % 8) + 1)}`;
    const track = musicRepo.createTrack({
      id,
      userId: adminId,
      title: `${DEMO_TAG}曲目 ${pad(index)}`,
      artist,
      album,
      duration: seconds,
      path: stored.hash,
      cover: coverHash,
      videoPath: videoHash,
      videoSize,
      lyrics,
      visibility,
      size: stored.size,
      titleSort: pinyinSortKey(`${DEMO_TAG}曲目 ${pad(index)}`),
      artistSort: pinyinSortKey(artist),
      albumSort: pinyinSortKey(album),
      now: now - index * 7 * 60_000,
    });
    await libraryService.setRef('music', id, adminId, stored.hash);
    if (coverHash) await libraryService.setRef('music_cover', id, adminId, coverHash);
    if (videoHash) await libraryService.setRef('music_video', id, adminId, videoHash);
    trackIds.push(track.id);
    activeTrackIds.push(track.id);
    if (visibility === 'public') publicTrackIds.push(track.id);
    if (index % 7 === 0) musicRepo.setFavorite(adminId, track.id, true, now - index * 60_000);
  }
  const tracksToTrash = new Set(
    [...trackIds].reverse().filter((_, index) => index % 2 === 0).slice(0, TRACK_TRASH_COUNT),
  );
  for (const id of tracksToTrash) {
    musicRepo.softDeleteTrack(id, now - 3_600_000);
    const idx = activeTrackIds.indexOf(id);
    if (idx >= 0) activeTrackIds.splice(idx, 1);
  }

  const ownPlaylistIds: string[] = [];
  for (let index = 1; index <= OWN_PLAYLIST_COUNT; index += 1) {
    const playlist = musicRepo.createPlaylist({
      id: ulid(),
      userId: adminId,
      name: `${DEMO_TAG}我的歌单 ${pad(index)}`,
      visibility: index % 3 === 0 ? 'public' : 'private',
      sortOrder: index * 1024,
      now: now - index * 9 * 60_000,
    });
    const sourceTrackIds = index <= 10 ? publicTrackIds : activeTrackIds;
    const start = (index * 4) % Math.max(1, sourceTrackIds.length - 8);
    const size = Math.min(5 + (index % 10), sourceTrackIds.length);
    musicRepo.addPlaylistTracks(playlist.id, sourceTrackIds.slice(start, start + size));
    ownPlaylistIds.push(playlist.id);
  }
  for (const id of ownPlaylistIds.slice(-4)) {
    musicRepo.softDeletePlaylist(adminId, id, now - 3_600_000);
  }

  const publicPlaylistIds: string[] = [];
  for (let index = 1; index <= PUBLIC_PLAYLIST_COUNT; index += 1) {
    const owner = pick(friends, 1 + (index % 8));
    const playlist = musicRepo.createPlaylist({
      id: ulid(),
      userId: owner.id,
      name: `${DEMO_TAG}公开歌单 ${pad(index)}`,
      visibility: 'public',
      sortOrder: index * 1024,
      now: now - index * 11 * 60_000,
    });
    const start = (index * 3) % Math.max(1, publicTrackIds.length - 8);
    const size = 3 + (index % 6);
    musicRepo.addPlaylistTracks(
      playlist.id,
      publicTrackIds.slice(start, start + size),
    );
    publicPlaylistIds.push(playlist.id);
    if (index % 5 === 0) {
      musicRepo.setPlaylistFavorite(adminId, playlist.id, true, now - index * 60_000);
    }
    // 其它用户也收藏一部分歌单，测试 favorite_count 排序
    for (let fan = 0; fan < index % 4; fan += 1) {
      musicRepo.setPlaylistFavorite(pick(friends, index + fan + 1).id, playlist.id, true, now);
    }
  }
  if (activeTrackIds.length > 0) {
    musicRepo.savePlayback({
      userId: adminId,
      trackId: activeTrackIds[0]!,
      queue: JSON.stringify(activeTrackIds.slice(0, 12)),
      position: 0.45,
      playing: true,
      repeat: 'all',
      shuffle: true,
      deviceId: 'demo-seed-device',
      deviceName: '测试播放器',
      now,
    });
  }
  subsonicRepo.upsertAccount({
    userId: adminId,
    passwordEnc: encryptSecret({ password: DEMO_PASSWORD }),
    enabled: true,
    now,
  });
  formatCount('音乐曲目', TRACK_COUNT);
  formatCount('我的/公开歌单', `${OWN_PLAYLIST_COUNT}/${PUBLIC_PLAYLIST_COUNT}`);

  /* 10. 待办 / 倒计时（未完成、已过期、快到期、无期限、已完成、置顶） */
  for (let index = 1; index <= REMINDER_COUNT; index += 1) {
    const kind = index % 6;
    const title = `${DEMO_TAG}待办 ${pad(index)}`;
    const note = `${DEMO_TAG}待办备注 ${index}`;
    let dueAt: number | null = null;
    let remindAt: number | null = null;
    if (kind === 0) dueAt = now + (index + 1) * 3_600_000;
    else if (kind === 1) dueAt = now - (index % 12 + 1) * 3_600_000;
    else if (kind === 2) remindAt = now + (index % 48) * 3_600_000;
    else if (kind === 3) {
      dueAt = null;
      remindAt = null;
    } else if (kind === 4) {
      dueAt = now + (index % 20) * 3_600_000;
      remindAt = now + (index % 10) * 3_600_000;
    } else {
      dueAt = now - index * 3_600_000;
    }
    const pinned = index % 17 === 0;
    const row = reminderRepo.create({
      id: ulid(),
      userId: adminId,
      title,
      note,
      dueAt,
      remindAt,
      pinned,
      now: now - index * 10 * 60_000,
    });
    if (kind === 5) {
      reminderRepo.update(row.id, { doneAt: now - index * 5 * 60_000 }, now);
    } else if (kind === 1 && index % 4 === 1) {
      reminderRepo.update(row.id, { notifiedAt: now - 30 * 60_000 }, now);
    }
  }
  formatCount('待办', REMINDER_COUNT);

  /* 11. 分享：所有类型 / 密码 / 过期 / 撤销 / 访问统计 */
  const shareKinds = ['note', 'notebook', 'bookmark_group', 'playlist', 'file', 'dir'] as const;
  const activeNoteIds = activeNotes.map((item) => item.id);
  for (let index = 1; index <= SHARE_COUNT; index += 1) {
    const kind = pick([...shareKinds], index);
    let targetId = '';
    let title = '';
    switch (kind) {
      case 'note': {
        targetId = pick(activeNoteIds, index * 3);
        title = `${DEMO_TAG}笔记分享 ${pad(index)}`;
        break;
      }
      case 'notebook': {
        targetId = pick(allNotebookRows, index).id;
        title = `${DEMO_TAG}分类分享 ${pad(index)}`;
        break;
      }
      case 'bookmark_group': {
        targetId = pick(bookmarkGroupIds, index).id;
        title = `${DEMO_TAG}书签组分享 ${pad(index)}`;
        break;
      }
      case 'playlist': {
        // 分享只能指向分享者自己的歌单，因此使用管理员的歌单
        const shareableOwnIds = ownPlaylistIds.slice(0, Math.max(1, ownPlaylistIds.length - 4));
        targetId = pick(shareableOwnIds, index);
        title = `${DEMO_TAG}歌单分享 ${pad(index)}`;
        break;
      }
      case 'file': {
        targetId = pick(textFiles, index * 7).rel;
        title = `${DEMO_TAG}文件分享 ${pad(index)}`;
        break;
      }
      case 'dir':
      default: {
        targetId = `/${DEMO_FILE_DIR}`;
        title = `${DEMO_TAG}目录分享 ${pad(index)}`;
        break;
      }
    }
    const createdAt = now - index * 13 * 60_000;
    const row = shareRepo.insert({
      id: ulid(),
      userId: adminId,
      kind,
      targetId,
      token: token(),
      title,
      passwordHash: index % 13 === 0 ? sharePasswordHash : '',
      allowPrivateTracks: kind === 'playlist' && index % 4 === 0,
      expiresAt: index % 17 === 0 ? now - DAY : index % 19 === 0 ? now + 7 * DAY : null,
      now: createdAt,
    });
    if (index % 4 === 0) {
      shareRepo.touch(row.id, now - index * 60_000);
      if (index % 8 === 0) shareRepo.touch(row.id, now - index * 30_000);
    }
    if (kind === 'file' || kind === 'dir') {
      if (index % 3 === 0) shareRepo.countDownload(row.id, now - index * 45_000);
    }
    if (index % 37 === 0) {
      shareRepo.remove(adminId, row.id, now - 2 * DAY);
    }
  }
  // 额外固定几个典型分享：文件、目录、笔记、分类、书签分组、公开歌单
  shareRepo.insert({
    id: ulid(),
    userId: adminId,
    kind: 'file',
    targetId: pick(textFiles, 0).rel,
    token: token(),
    title: `${DEMO_TAG}文件分享`,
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
    title: `${DEMO_TAG}目录分享`,
    passwordHash: '',
    allowPrivateTracks: false,
    expiresAt: null,
    now: now - 30_000,
  });
  shareRepo.insert({
    id: ulid(),
    userId: adminId,
    kind: 'notebook',
    targetId: rootNotebooks[0]!.id,
    token: token(),
    title: `${DEMO_TAG}笔记分类分享`,
    passwordHash: sharePasswordHash,
    allowPrivateTracks: false,
    expiresAt: null,
    now: now - 20_000,
  });
  shareRepo.insert({
    id: ulid(),
    userId: adminId,
    kind: 'bookmark_group',
    targetId: bookmarkGroupIds[0]!.id,
    token: token(),
    title: `${DEMO_TAG}书签分组分享`,
    passwordHash: '',
    allowPrivateTracks: false,
    expiresAt: null,
    now: now - 10_000,
  });
  shareRepo.insert({
    id: ulid(),
    userId: adminId,
    kind: 'playlist',
    targetId: pick(ownPlaylistIds, 0),
    token: token(),
    title: `${DEMO_TAG}公开歌单分享`,
    passwordHash: '',
    allowPrivateTracks: true,
    expiresAt: now + 30 * DAY,
    now: now - 5_000,
  });
  formatCount('分享', SHARE_COUNT + 5);

  /* 12. 搜索：引擎 / 当前引擎 / 历史（搜索词 + 直接网址） / 书签打开历史已在上方写入 */
  const engineDefs = [
    { name: `${DEMO_TAG} Bing`, letter: 'B', color: '#0aa1e0', url: 'https://www.bing.com/search?q={query}' },
    { name: `${DEMO_TAG} Google`, letter: 'G', color: '#4285f4', url: 'https://www.google.com/search?q={query}' },
    { name: `${DEMO_TAG} Baidu`, letter: '百', color: '#2932e1', url: 'https://www.baidu.com/s?wd={query}' },
    { name: `${DEMO_TAG} DuckDuckGo`, letter: 'D', color: '#de5833', url: 'https://duckduckgo.com/?q={query}' },
    { name: `${DEMO_TAG} GitHub`, letter: 'G', color: '#24292f', url: 'https://github.com/search?q={query}' },
    { name: `${DEMO_TAG} Bilibili`, letter: 'B', color: '#fb7299', url: 'https://search.bilibili.com/all?keyword={query}' },
  ];
  const searchEngines: Array<{ id: string; name: string }> = [];
  for (let index = 0; index < SEARCH_ENGINE_COUNT; index += 1) {
    const def = pick(engineDefs, index);
    const iconBuffer = await makeImage(64, 64, (index * 60) % 360, def.letter, 'png');
    const iconStored = await libraryService.storeBuffer(iconBuffer, 'image/png');
    const row = searchEngineRepo.create({
      id: ulid(),
      userId: adminId,
      name: def.name,
      letter: def.letter,
      color: def.color,
      url: def.url,
      icon: iconStored.hash,
      sortOrder: (index + 1) * 1024,
      now: now - index * 60_000,
    });
    await libraryService.setRef('search_engine_icon', row.id, adminId, iconStored.hash);
    searchEngines.push({ id: row.id, name: row.name });
  }
  searchPreferenceRepo.set(adminId, pick(searchEngines, 1).id);
  for (let index = 1; index <= SEARCH_HISTORY_COUNT; index += 1) {
    const at = now - index * 9 * 60_000;
    if (index % 4 === 0) {
      searchHistoryRepo.upsert({
        id: ulid(),
        userId: adminId,
        query: `https://example.com/demo/page-${index}`,
        engineId: null,
        engineName: '',
        kind: 'url',
        now: at,
      });
    } else {
      const engine = pick(searchEngines, index);
      searchHistoryRepo.upsert({
        id: ulid(),
        userId: adminId,
        query: `${DEMO_TAG} 搜索关键词 ${pad(index)}`,
        engineId: engine.id,
        engineName: engine.name,
        kind: 'search',
        now: at,
      });
    }
  }
  formatCount('搜索引擎', SEARCH_ENGINE_COUNT);
  formatCount('搜索历史', SEARCH_HISTORY_COUNT);

  /* 13. 终端：嵌套分组 / 密码与私钥主机 / 快捷命令 / 命令历史 */
  const sshGroups: Array<{ id: string; name: string }> = [];
  const sshRootGroups: Array<{ id: string; name: string }> = [];
  for (let index = 1; index <= 6; index += 1) {
    const group = sshService.createGroup(adminId, `${DEMO_TAG}分组 ${pad(index)}`, null);
    sshRootGroups.push({ id: group.id, name: group.name });
    sshGroups.push({ id: group.id, name: group.name });
  }
  for (let index = 0; index < SSH_GROUP_COUNT - 6; index += 1) {
    const parent = pick(sshRootGroups, index);
    const group = sshService.createGroup(
      adminId,
      `${DEMO_TAG}子分组 ${pad(index + 1)}`,
      parent.id,
    );
    sshGroups.push({ id: group.id, name: group.name });
  }
  for (let index = 1; index <= SSH_HOST_COUNT; index += 1) {
    const group = index % 5 === 0 ? null : pick(sshGroups, index);
    const authType = index % 3 === 0 ? 'key' : 'password';
    sshService.createHost(adminId, {
      title: `${DEMO_TAG}主机 ${pad(index)}`,
      host: `10.20.${Math.floor(index / 250)}.${((index * 7) % 250) + 1}`,
      port: index % 4 === 0 ? 2222 + (index % 5) : 22,
      username: pick(['root', 'ubuntu', 'admin', 'deploy', 'ecan'], index),
      authType,
      password: authType === 'password' ? `demo-ssh-pass-${index}` : undefined,
      privateKey:
        authType === 'key'
          ? `-----BEGIN OPENSSH PRIVATE KEY-----\n${DEMO_TAG}占位私钥 ${index}\n-----END OPENSSH PRIVATE KEY-----\n`
          : undefined,
      passphrase: authType === 'key' && index % 2 === 0 ? 'demo-key-pass' : undefined,
      groupId: group?.id ?? null,
    });
  }
  const sshQuickGroups: Array<{ id: string }> = [];
  for (let index = 1; index <= SSH_QUICK_GROUP_COUNT; index += 1) {
    const group = sshQuickService.createGroup(adminId, `${DEMO_TAG}快捷分组 ${pad(index)}`);
    sshQuickGroups.push({ id: group.id });
    if (index === 1) {
      db.prepare('UPDATE ssh_quick_group SET is_default = 1 WHERE id = ?').run(group.id);
    }
    for (let commandIndex = 1; commandIndex <= SSH_QUICK_COMMAND_PER_GROUP; commandIndex += 1) {
      sshQuickService.createCommand(adminId, {
        groupId: group.id,
        title: `${DEMO_TAG}命令 ${pad(index)}-${commandIndex}`,
        command: `echo demo-${index}-${commandIndex} && uname -a`,
        enter: (index + commandIndex) % 2 === 0,
      });
    }
  }
  for (let index = 1; index <= SSH_HISTORY_COUNT; index += 1) {
    sshHistoryRepo.add({
      id: ulid(),
      userId: adminId,
      command: `echo demo-ssh-history-${index}`,
      now: now - index * 36_000,
    });
  }
  formatCount('SSH 主机/分组', `${SSH_HOST_COUNT}/${SSH_GROUP_COUNT}`);
  formatCount('快捷命令', `${SSH_QUICK_GROUP_COUNT}/${SSH_QUICK_GROUP_COUNT * SSH_QUICK_COMMAND_PER_GROUP}`);

  /* 14. 剪贴板 */
  const clipboardText = `${DEMO_TAG}剪贴板内容\n支持多行文本、中文和较长内容。\n${'重复内容 '.repeat(20)}`;
  clipboardRepo.save({
    userId: adminId,
    text: clipboardText,
    source: 'demo-seed',
    now,
  });
  formatCount('剪贴板', 1);

  /* 15. 任务中心（全部状态） */
  const taskStatuses = ['queued', 'running', 'done', 'error', 'cancelled', 'interrupted'] as const;
  const taskApps = ['files', 'library', 'system'] as const;
  const taskTypes = ['upload', 'copy', 'delete', 'sweep', 'scan', 'offline-download'] as const;
  const taskTitles = ['上传文件', '复制目录', '删除文件', '清理文件库', '扫描目录', '离线下载'];
  for (let index = 1; index <= TASK_COUNT; index += 1) {
    const status = pick([...taskStatuses], index);
    const createdAt = now - index * 5 * 60_000;
    const filesTotal = 10 + (index % 40);
    const bytesTotal = filesTotal * 1024 * 1024;
    const progress =
      status === 'done'
        ? 1
        : status === 'queued'
          ? 0
          : status === 'running'
            ? 0.4
            : status === 'cancelled' || status === 'interrupted'
              ? 0.25
              : 0.15;
    taskRepo.insert({
      id: ulid(),
      userId: adminId,
      app: pick([...taskApps], index),
      type: pick([...taskTypes], index),
      title: `${DEMO_TAG}任务 ${pad(index)} ${pick(taskTitles, index)}`,
      detail: status === 'done' ? '任务已完成' : status === 'error' ? '处理失败' : '处理中',
      status,
      filesDone: Math.floor(filesTotal * progress),
      filesTotal,
      bytesDone: Math.floor(bytesTotal * progress),
      bytesTotal,
      itemsDone: Math.floor((index % 10) * progress),
      itemsTotal: index % 10,
      error: status === 'error' ? `测试错误：第 ${index} 个文件处理失败` : '',
      result: status === 'done' ? JSON.stringify({ demo: true, index, copied: filesTotal }) : null,
      createdAt,
      startedAt: status === 'queued' ? null : createdAt + 1000,
      finishedAt:
        status === 'queued' || status === 'running' ? null : createdAt + 30_000 + (index % 10) * 1000,
    });
  }
  formatCount('任务', TASK_COUNT);

  /* 16. 登录会话 */
  transaction(() => {
    for (let index = 1; index <= SESSION_COUNT; index += 1) {
      sessionRepo.insert({
        id: ulid(),
        userId: adminId,
        tokenHash: createHash('sha256').update(randomBytes(24)).digest('hex'),
        expiresAt:
          index % 10 === 0 ? now - DAY : now + (7 + (index % 30)) * DAY,
        userAgent: `DemoBrowser/${index} (${index % 2 === 0 ? 'Windows' : 'macOS'})`,
        ip: `10.0.${index % 255}.${(index * 7) % 255}`,
      });
    }
  });
  formatCount('会话', SESSION_COUNT);

  /* 17. 管理员日志 / 访问日志 */
  const logDir = appPath('logs');
  mkdirSync(logDir, { recursive: true });
  const lines: string[] = [];
  const levels = [30, 30, 30, 40, 20, 30, 50];
  const devices = [
    'Windows · Chrome',
    'Windows · Edge',
    'macOS · Safari',
    'Android · Chrome',
    'iOS · Safari',
    'curl',
    'Symfonium',
  ];
  const userAgents = [
    'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36',
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 Version/17.0 Safari/605.1.15',
    'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36',
    'curl/8.7.1',
    'Symfonium/2.0 (Android)',
  ];
  const logPaths = [
    '/api/notes',
    '/api/bookmarks',
    '/api/files',
    '/api/images',
    '/api/wallpapers',
    '/api/music/tracks',
    '/api/chat/conversations',
    '/api/reminders',
    '/api/shares',
    '/api/ssh/hosts',
    '/api/admin/overview',
    '/api/search/engines',
    '/rest/ping',
    '/i/demo',
  ];
  for (let index = 1; index <= LOG_COUNT; index += 1) {
    const at = now - index * 20_000;
    const isAdminAction = index % 23 === 0;
    const level = isAdminAction ? 40 : pick(levels, index);
    const statusCode = level >= 50 ? 500 : index % 19 === 0 ? 404 : index % 13 === 0 ? 401 : 200;
    const device = pick(devices, index);
    const userAgent = pick(userAgents, index);
    lines.push(
      JSON.stringify({
        level,
        time: at,
        pid: process.pid,
        hostname: 'demo-seed',
        app: 'haven',
        msg: isAdminAction ? '管理员操作：demo.seed' : 'request completed',
        userId: index % 5 === 0 ? adminId : undefined,
        device,
        userAgent,
        ...(isAdminAction ? { adminId, fields: ['demo'], targetIds: [ulid()] } : {}),
        req: {
          id: `demo-${index}`,
          method: index % 3 === 0 ? 'POST' : index % 5 === 0 ? 'DELETE' : 'GET',
          url: pick(logPaths, index * 3),
          query: index % 4 === 0 ? { page: String((index % 5) + 1), limit: '50' } : {},
          params: index % 7 === 0 ? { id: ulid() } : {},
          ip: `192.168.1.${(index % 200) + 20}`,
          headers: {
            'user-agent': userAgent,
            'content-type': index % 3 === 0 ? 'application/json' : undefined,
          },
        },
        res: { statusCode, headers: {} },
        responseTime: (index * 37) % 300,
        ...(level >= 50
          ? {
              err: {
                type: 'Error',
                message: `测试错误 #${index}`,
                stack: `Error: 测试错误 #${index}\n    at demo-seed.ts:${index}`,
              },
            }
          : {}),
      }),
    );
  }
  writeFileSync(join(logDir, 'demo-seed.log'), `${lines.join('\n')}\n`, 'utf8');
  formatCount('日志', LOG_COUNT);

  /* 18. 写入标记与输出摘要 */
  const summary = {
    seededAt: new Date(now).toISOString(),
    dataDir: env.dataDir,
    admin: admin.username,
    password: DEMO_PASSWORD,
    sharePassword: DEMO_SHARE_PASSWORD,
    subsonicUsername: admin.username,
    subsonicPassword: DEMO_PASSWORD,
    filesDir: `/${DEMO_FILE_DIR}`,
    counts: {
      admins: DEMO_ADMIN_COUNT,
      friends: FRIEND_COUNT,
      strangers: STRANGER_COUNT,
      friendRequests: friendRequestIds.length + 16,
      directConversations: FRIEND_COUNT + 1,
      groups: GROUP_COUNT,
      chatMessages:
        MAIN_MESSAGE_COUNT + FRIEND_MESSAGE_CONVERSATIONS * 5 + 12 + GROUP_COUNT * GROUP_MESSAGE_COUNT,
      notifications: NOTIFICATION_COUNT,
      notebooks: allNotebookRows.length + 2,
      notes: NOTE_COUNT + childNoteIds.length + 3,
      bookmarks: BOOKMARK_COUNT,
      bookmarkGroups: bookmarkGroupIds.length,
      files: FILE_COUNT + FILE_SUBDIR_COUNT * FILE_SUBDIR_FILES + 4 + 5,
      fileTrash: FILE_TRASH_COUNT,
      images: IMAGE_COUNT,
      wallpapers: WALLPAPER_COUNT,
      tracks: TRACK_COUNT,
      playlists: OWN_PLAYLIST_COUNT + PUBLIC_PLAYLIST_COUNT,
      reminders: REMINDER_COUNT,
      shares: SHARE_COUNT + 5,
      searchEngines: SEARCH_ENGINE_COUNT,
      searchHistory: SEARCH_HISTORY_COUNT,
      sshHosts: SSH_HOST_COUNT,
      sshGroups: SSH_GROUP_COUNT,
      sshQuickGroups: SSH_QUICK_GROUP_COUNT,
      tasks: TASK_COUNT,
      sessions: SESSION_COUNT,
      logs: LOG_COUNT,
    },
    // 保留旧字段，方便脚本或文档读取
    friends: FRIEND_COUNT,
    strangers: STRANGER_COUNT,
    chatMessages:
      MAIN_MESSAGE_COUNT + FRIEND_MESSAGE_CONVERSATIONS * 5 + 12 + GROUP_COUNT * GROUP_MESSAGE_COUNT,
    notes: NOTE_COUNT + childNoteIds.length + 3,
    bookmarks: BOOKMARK_COUNT,
    files: FILE_COUNT + FILE_SUBDIR_COUNT * FILE_SUBDIR_FILES + 4 + 5,
    images: IMAGE_COUNT,
    wallpapers: WALLPAPER_COUNT,
    tracks: TRACK_COUNT,
    shares: SHARE_COUNT + 5,
    sessions: SESSION_COUNT,
    logs: LOG_COUNT,
  };
  writeFileSync(marker, `${JSON.stringify(summary, null, 2)}\n`, 'utf8');

  console.log(`\n完成。测试数据目录：${env.dataDir}`);
  console.log(`测试账号密码：${DEMO_PASSWORD}（demo_friend_001、demo_stranger_001 等）`);
  console.log(`分享密码：${DEMO_SHARE_PASSWORD}（部分带密码的分享）`);
  console.log(`Subsonic 账号：${admin.username} / ${DEMO_PASSWORD}`);
  console.log(`文件列表测试目录：/${DEMO_FILE_DIR}`);
  console.log(`种子标记已写入：${marker}`);
  closeDatabase();
}

main().catch((error) => {
  console.error(error);
  closeDatabase();
  process.exitCode = 1;
});
