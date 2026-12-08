import { constants } from 'node:fs';
import {
  access,
  copyFile,
  link,
  lstat,
  mkdir,
  readdir,
  rename,
  rm,
  stat,
  writeFile,
} from 'node:fs/promises';
import { dirname, join, relative } from 'node:path';
import { randomBytes, randomInt } from 'node:crypto';

import { getConfig } from '../../config/index.js';
import { appPath } from '../../config/paths.js';
import { db } from '../../db/client.js';
import {
  libraryBlobRepo,
  libraryItemRepo,
  libraryRefRepo,
  type LibraryItemRow,
} from '../../db/repos/library.repo.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { resolveRelative } from '../../utils/storage.js';
import { nowMs } from '../../utils/time.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';
import {
  CHALLENGE_BLOCK_BYTES,
  CHALLENGE_BLOCK_COUNT,
  blockChallengeHash,
  blockCount,
  fullHashBuffer,
  fullHashFile,
  quickHashBuffer,
  quickHashFile,
} from './hash.js';

function maxLibraryBytes(): number {
  return getConfig().uploads.library;
}

const CHALLENGE_TTL = 10 * 60 * 1000;
const HASH_PATTERN = /^[a-f0-9]{64}$/;

interface ChallengeState {
  id: string;
  userId: string;
  blobHash: string;
  size: number;
  nonce: string;
  indices: number[];
  createdAt: number;
  passed: boolean;
}

const challenges = new Map<string, ChallengeState>();

function libraryRoot(): string {
  return appPath('library');
}

function blobPath(hash: string): string {
  if (!HASH_PATTERN.test(hash)) throw AppError.badRequest('文件哈希格式不正确');
  return resolveRelative(
    libraryRoot(),
    `${hash.slice(0, 2)}/${hash.slice(2, 4)}/${hash.slice(4, 6)}/${hash}`,
  );
}

/** 清理文件库时先移到这个目录，避免误删无法恢复 */
function libraryTrashRoot(): string {
  return appPath('library_trash');
}

/** 删除超过保留天数的文件库清理临时目录 */
export async function cleanupLibraryTrash(): Promise<number> {
  const cutoff = Date.now() - getConfig().libraryTrash.retentionDays * 24 * 60 * 60 * 1000;
  let removed = 0;
  const entries = await readdir(libraryTrashRoot(), { withFileTypes: true }).catch(() => []);
  for (const entry of entries) {
    if (!entry.isDirectory()) continue;
    const abs = join(libraryTrashRoot(), entry.name);
    const info = await stat(abs).catch(() => null);
    if (!info || info.mtimeMs >= cutoff) continue;
    await rm(abs, { recursive: true, force: true }).catch(() => undefined);
    removed += 1;
  }
  return removed;
}

export interface LibraryTrashCleanupResult {
  removedDirs: number;
  removedFiles: number;
  freedBytes: number;
}

async function measureTree(
  path: string,
  signal: AbortSignal,
): Promise<{ files: number; bytes: number }> {
  throwIfAborted(signal);
  const info = await stat(path).catch(() => null);
  if (!info) return { files: 0, bytes: 0 };
  if (info.isFile()) return { files: 1, bytes: Number(info.size) };
  if (!info.isDirectory()) return { files: 0, bytes: 0 };

  const entries = await readdir(path, { withFileTypes: true }).catch(() => []);
  let files = 0;
  let bytes = 0;
  for (const entry of entries) {
    throwIfAborted(signal);
    const child = await measureTree(join(path, entry.name), signal);
    files += child.files;
    bytes += child.bytes;
  }
  return { files, bytes };
}

/** 手动彻底删除文件库清理临时目录，不保留任何宽限期 */
export async function emptyLibraryTrash(context: TaskContext): Promise<LibraryTrashCleanupResult> {
  const root = libraryTrashRoot();
  const result: LibraryTrashCleanupResult = {
    removedDirs: 0,
    removedFiles: 0,
    freedBytes: 0,
  };

  const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
  for (const entry of entries) {
    throwIfAborted(context.signal);
    const abs = join(root, entry.name);
    const measured = await measureTree(abs, context.signal);
    result.removedFiles += measured.files;
    result.freedBytes += measured.bytes;
    if (entry.isDirectory()) result.removedDirs += 1;

    context.set({ detail: `正在删除 ${entry.name}` });
    await rm(abs, { recursive: true, force: true }).catch(() => undefined);
    context.add({
      items: 1,
      files: measured.files,
      bytes: measured.bytes,
      detail: `已删除 ${entry.name}`,
    });
  }

  // 目录本身也删掉，下次清理文件库时会自动重建
  await rm(root, { recursive: true, force: true }).catch(() => undefined);
  context.set({ detail: '临时目录已清空' });
  return result;
}

async function moveToQuarantine(
  source: string,
  relativePath: string,
  runDir: string,
): Promise<boolean> {
  const target = join(runDir, relativePath);
  await mkdir(dirname(target), { recursive: true });
  try {
    await rename(source, target);
  } catch {
    // 跨磁盘等无法 rename 的情况退化为复制后删除
    try {
      await copyFile(source, target);
      await rm(source, { force: true });
    } catch {
      return false;
    }
  }
  return true;
}

function cleanName(name: string): string {
  return (
    name
      .replace(/[\\/:*?"<>|\u0000-\u001f]/g, '')
      .replace(/\s+/g, ' ')
      .trim()
      .slice(0, 255) || '未命名文件'
  );
}

function cleanMime(mime: string | undefined): string {
  return (mime ?? '').split(';')[0]?.trim().slice(0, 120) || 'application/octet-stream';
}

function publicItem(row: LibraryItemRow) {
  return {
    id: row.id,
    name: row.name,
    mime: row.mime,
    size: row.size,
    hash: row.blob_hash,
    createdAt: row.created_at,
    url: `/api/library/files/${row.id}`,
    downloadUrl: `/api/library/files/${row.id}/download`,
  };
}

function cleanupChallenges(): void {
  const now = nowMs();
  for (const [id, challenge] of challenges) {
    if (now - challenge.createdAt > CHALLENGE_TTL) challenges.delete(id);
  }
}

function createItem(
  userId: string,
  blobHash: string,
  name: string,
  mime: string,
  size: number,
): LibraryItemRow {
  const item = libraryItemRepo.create({
    id: ulid(),
    userId,
    blobHash,
    name: cleanName(name),
    mime: cleanMime(mime),
    size,
    now: nowMs(),
  });

  libraryRefRepo.add({
    ownerType: 'library',
    ownerId: item.id,
    userId,
    blobHash,
    now: nowMs(),
  });

  return item;
}

export function isBlobHash(value: string): boolean {
  return HASH_PATTERN.test(value);
}

/**
 * 判断 blob 是否仍被任何业务数据引用。
 *
 * 不能只数 library_ref：历史数据或异常中断时可能出现“业务行还指着文件，
 * 但引用记录丢了”的情况，只看 ref 会把仍在使用的文件当垃圾清掉。
 */
export function blobInUse(hash: string): boolean {
  const row = db
    .prepare(
      `
      SELECT 1 FROM library_ref   WHERE blob_hash = ?
      UNION ALL SELECT 1 FROM library_item  WHERE blob_hash = ?
      UNION ALL SELECT 1 FROM chat_message  WHERE type <> 'text' AND content = ?
      UNION ALL SELECT 1 FROM music_track   WHERE path = ? OR cover = ?
      UNION ALL SELECT 1 FROM wallpaper     WHERE path = ?
      UNION ALL SELECT 1 FROM image_host    WHERE path = ?
      UNION ALL SELECT 1 FROM user          WHERE avatar = ?
      UNION ALL SELECT 1 FROM bookmark      WHERE icon = ?
      UNION ALL SELECT 1 FROM search_engine WHERE icon = ?
      `,
    )
    .get(hash, hash, hash, hash, hash, hash, hash, hash, hash, hash);
  return Boolean(row);
}

async function gcBlob(hash: string): Promise<void> {
  if (blobInUse(hash)) return;
  // 还有 library_ref 指向它时不能删，否则会撞上外键 RESTRICT
  if (libraryRefRepo.count(hash) > 0) return;

  await rm(blobPath(hash), { force: true }).catch(() => undefined);
  libraryBlobRepo.remove(hash);
}

async function setRef(
  ownerType: string,
  ownerId: string,
  userId: string,
  blobHash: string,
): Promise<void> {
  if (!libraryBlobRepo.findByHash(blobHash)) {
    throw AppError.badRequest('文件库内容不存在');
  }

  const previous = libraryRefRepo.find(ownerType, ownerId);
  libraryRefRepo.add({
    ownerType,
    ownerId,
    userId,
    blobHash,
    now: nowMs(),
  });
  if (previous && previous.blob_hash !== blobHash) {
    await gcBlob(previous.blob_hash);
  }
}

async function blobFileExists(path: string): Promise<boolean> {
  return access(path).then(
    () => true,
    () => false,
  );
}

async function storeBuffer(
  buffer: Buffer,
  mime: string,
): Promise<{ hash: string; quickHash: string; size: number }> {
  if (buffer.length === 0) throw AppError.badRequest('文件为空');

  const hash = await fullHashBuffer(buffer);
  const quickHash = await quickHashBuffer(buffer);
  const target = blobPath(hash);

  let blob = libraryBlobRepo.findByHash(hash);
  const missing = !(await blobFileExists(target));
  if (!blob || missing) {
    await mkdir(dirname(target), { recursive: true });
    if (!blob) {
      try {
        await writeFile(target, buffer, { flag: 'wx' });
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error;
      }

      try {
        blob = libraryBlobRepo.create({
          hash,
          quickHash,
          size: buffer.length,
          mime: cleanMime(mime),
          now: nowMs(),
        });
      } catch (error) {
        blob = libraryBlobRepo.findByHash(hash);
        if (!blob) throw error;
      }
    } else {
      // 数据库有记录但物理文件丢失：用本次内容补回
      await writeFile(target, buffer);
    }
  }

  return { hash, quickHash, size: buffer.length };
}

async function storePathWithHashes(
  tempPath: string,
  mime: string,
  hash: string,
  quickHash: string,
): Promise<{ hash: string; quickHash: string; size: number }> {
  const info = await stat(tempPath);
  const size = Number(info.size);
  if (size <= 0) throw AppError.badRequest('文件为空');

  let blob = libraryBlobRepo.findByHash(hash);
  const target = blobPath(hash);
  const missing = !(await blobFileExists(target));
  if (!blob || missing) {
    await mkdir(dirname(target), { recursive: true });

    if (!blob) {
      try {
        await link(tempPath, target);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'EEXIST') {
          try {
            await copyFile(tempPath, target, constants.COPYFILE_EXCL);
          } catch (copyError) {
            if ((copyError as NodeJS.ErrnoException).code !== 'EEXIST') throw copyError;
          }
        }
      }

      try {
        blob = libraryBlobRepo.create({
          hash,
          quickHash,
          size,
          mime: cleanMime(mime),
          now: nowMs(),
        });
      } catch (error) {
        blob = libraryBlobRepo.findByHash(hash);
        if (!blob) throw error;
      }
    } else {
      // 数据库有记录但物理文件丢失：用这次上传的内容补回
      try {
        await link(tempPath, target);
      } catch {
        await copyFile(tempPath, target);
      }
    }
  }

  await rm(tempPath, { force: true }).catch(() => undefined);
  return { hash, quickHash, size };
}

/** 把文件管理器里的现有文件复制进文件库，不移动/不修改源文件 */
async function storeFile(
  sourcePath: string,
  mime: string,
): Promise<{ hash: string; quickHash: string; size: number }> {
  const info = await stat(sourcePath);
  const size = Number(info.size);
  if (size <= 0) throw AppError.badRequest('文件为空');

  const quickHash = await quickHashFile(sourcePath);
  const hash = await fullHashFile(sourcePath);

  let blob = libraryBlobRepo.findByHash(hash);
  const target = blobPath(hash);
  const missing = !(await blobFileExists(target));
  if (!blob || missing) {
    await mkdir(dirname(target), { recursive: true });

    if (!blob) {
      try {
        await copyFile(sourcePath, target, constants.COPYFILE_EXCL);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error;
      }

      try {
        blob = libraryBlobRepo.create({
          hash,
          quickHash,
          size,
          mime: cleanMime(mime),
          now: nowMs(),
        });
      } catch (error) {
        blob = libraryBlobRepo.findByHash(hash);
        if (!blob) throw error;
      }
    } else {
      // 数据库有记录但物理文件丢失：用源文件补回
      await copyFile(sourcePath, target);
    }
  }

  return { hash, quickHash, size };
}

async function storeTemp(
  tempPath: string,
  mime: string,
): Promise<{ hash: string; quickHash: string; size: number }> {
  const info = await stat(tempPath);
  if (Number(info.size) <= 0) throw AppError.badRequest('文件为空');

  const quickHash = await quickHashFile(tempPath);
  const hash = await fullHashFile(tempPath);
  return storePathWithHashes(tempPath, mime, hash, quickHash);
}

/** 上传会话已经边收边算好 fullHash/quickHash，这里只负责链接入库 */
async function storeTempWithHash(
  tempPath: string,
  mime: string,
  hash: string,
  quickHash: string,
): Promise<{ hash: string; quickHash: string; size: number }> {
  return storePathWithHashes(tempPath, mime, hash, quickHash);
}

async function removeRef(ownerType: string, ownerId: string): Promise<void> {
  const ref = libraryRefRepo.find(ownerType, ownerId);
  if (!ref) return;
  libraryRefRepo.remove(ownerType, ownerId);
  await gcBlob(ref.blob_hash);
}

function refHash(ownerType: string, ownerId: string): string {
  return libraryRefRepo.find(ownerType, ownerId)?.blob_hash ?? '';
}

export interface LibrarySweepResult {
  removedRefs: number;
  removedChatRefs: number;
  removedBlobs: number;
  movedBytes: number;
  orphanFiles: number;
  missingFiles: number;
  removedDirs: number;
  trashDir: string;
}

const ORPHAN_REF_SQL: Record<string, string> = {
  chat: `owner_type = 'chat'
    AND NOT EXISTS (
      SELECT 1 FROM chat_message m
      WHERE m.type <> 'text' AND m.content = library_ref.blob_hash
    )`,
  music: `owner_type = 'music'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.path = library_ref.blob_hash
    )`,
  music_cover: `owner_type = 'music_cover'
    AND NOT EXISTS (
      SELECT 1 FROM music_track t
      WHERE t.id = library_ref.owner_id AND t.cover = library_ref.blob_hash
    )`,
  wallpaper: `owner_type = 'wallpaper'
    AND NOT EXISTS (
      SELECT 1 FROM wallpaper w
      WHERE w.id = library_ref.owner_id AND w.path = library_ref.blob_hash
    )`,
  image: `owner_type = 'image'
    AND NOT EXISTS (
      SELECT 1 FROM image_host i
      WHERE i.id = library_ref.owner_id AND i.path = library_ref.blob_hash
    )`,
  avatar: `owner_type = 'avatar'
    AND NOT EXISTS (
      SELECT 1 FROM user u
      WHERE u.id = library_ref.owner_id AND u.avatar = library_ref.blob_hash
    )`,
  bookmark_icon: `owner_type = 'bookmark_icon'
    AND NOT EXISTS (
      SELECT 1 FROM bookmark b
      WHERE b.id = library_ref.owner_id AND b.icon = library_ref.blob_hash
    )`,
  library: `owner_type = 'library'
    AND NOT EXISTS (
      SELECT 1 FROM library_item i
      WHERE i.id = library_ref.owner_id AND i.blob_hash = library_ref.blob_hash
    )`,
  search_engine_icon: `owner_type = 'search_engine_icon'
    AND NOT EXISTS (
      SELECT 1 FROM search_engine s
      WHERE s.id = library_ref.owner_id AND s.icon = library_ref.blob_hash
    )`,
};

/**
 * 自底向上删除空目录；只删超过宽限期的目录，避免和正在写入的 blob 抢跑。
 * 返回目录是否为空，以及删除数量。
 */
async function pruneEmptyDirs(
  dir: string,
  cutoff: number,
): Promise<{ empty: boolean; removed: number }> {
  const entries = await readdir(dir, { withFileTypes: true }).catch(() => []);
  let empty = true;
  let removed = 0;

  for (const entry of entries) {
    const abs = join(dir, entry.name);
    if (!entry.isDirectory()) {
      empty = false;
      continue;
    }

    const info = await lstat(abs).catch(() => null);
    if (!info || info.isSymbolicLink()) {
      empty = false;
      continue;
    }

    const child = await pruneEmptyDirs(abs, cutoff);
    removed += child.removed;
    if (!child.empty) empty = false;
  }

  if (!empty || dir === libraryRoot()) return { empty, removed };

  const info = await stat(dir).catch(() => null);
  if (!info || Number(info.mtimeMs) >= cutoff) return { empty: true, removed };

  await rm(dir, { recursive: true, force: true }).catch(() => undefined);
  return { empty: true, removed: removed + 1 };
}

/** 清理文件库：失效引用、无引用 blob、孤儿文件、空目录、旧版临时文件 */
export async function sweepLibrary(context: TaskContext): Promise<LibrarySweepResult> {
  const result: LibrarySweepResult = {
    removedRefs: 0,
    removedChatRefs: 0,
    removedBlobs: 0,
    movedBytes: 0,
    orphanFiles: 0,
    missingFiles: 0,
    removedDirs: 0,
    trashDir: '',
  };
  let trashDir = '';
  const runDir = (): string => {
    if (!trashDir) trashDir = join(libraryTrashRoot(), ulid());
    return trashDir;
  };

  const graceCutoff = nowMs() - 10 * 60 * 1000;

  for (const [type, where] of Object.entries(ORPHAN_REF_SQL)) {
    throwIfAborted(context.signal);
    context.set({ detail: `检查 ${type} 引用` });
    const removed = db
      .prepare(`DELETE FROM library_ref WHERE ${where} AND created_at < ?`)
      .run(graceCutoff).changes;
    result.removedRefs += removed;
    if (type === 'chat') result.removedChatRefs += removed;
    if (removed > 0) context.add({ items: removed, detail: `已清理 ${type} 失效引用` });
  }

  const zero = db
    .prepare(
      `SELECT hash, size FROM library_blob b
       WHERE b.created_at < ?
         AND NOT EXISTS (SELECT 1 FROM library_ref r WHERE r.blob_hash = b.hash)
         AND NOT EXISTS (SELECT 1 FROM library_item i WHERE i.blob_hash = b.hash)`,
    )
    .all(graceCutoff) as Array<{ hash: string; size: number }>;

  for (const blob of zero) {
    throwIfAborted(context.signal);
    // 选择和移动之间可能有新的秒传/引用写入，移动前再确认一次
    if (blobInUse(blob.hash)) continue;
    context.set({ detail: `移动无引用文件 ${blob.hash.slice(0, 12)}` });
    const source = blobPath(blob.hash);
    const moved = await moveToQuarantine(source, relative(libraryRoot(), source), runDir());
    if (!moved) continue;

    libraryBlobRepo.remove(blob.hash);
    result.removedBlobs += 1;
    result.movedBytes += Number(blob.size ?? 0);
    context.add({
      files: 1,
      bytes: Number(blob.size ?? 0),
      detail: `已移入临时目录 ${blob.hash.slice(0, 12)}`,
    });
  }
  result.trashDir = trashDir;

  const known = new Set(
    (db.prepare('SELECT hash FROM library_blob').all() as Array<{ hash: string }>).map(
      (row) => row.hash,
    ),
  );
  const onDisk = new Set<string>();

  const walk = async (dir: string): Promise<void> => {
    const entries = await readdir(dir, { withFileTypes: true }).catch(() => []);
    for (const entry of entries) {
      throwIfAborted(context.signal);
      const abs = join(dir, entry.name);
      if (entry.isDirectory()) {
        await walk(abs);
        continue;
      }
      if (!entry.isFile()) continue;
      onDisk.add(entry.name);

      if (known.has(entry.name)) continue;

      // 给正在落库的 blob 留一点缓冲，避免误删刚写入的文件
      const info = await stat(abs).catch(() => null);
      if (!info || nowMs() - Number(info.mtimeMs) < 10 * 60 * 1000) continue;
      context.set({ detail: `移动孤儿文件 ${entry.name.slice(0, 12)}` });
      const moved = await moveToQuarantine(abs, relative(libraryRoot(), abs), runDir());
      if (!moved) continue;
      result.orphanFiles += 1;
      result.movedBytes += Number(info.size);
      context.add({ files: 1, bytes: Number(info.size), detail: '已移入临时目录' });
    }
  };

  await walk(libraryRoot());
  result.missingFiles = [...known].filter((hash) => !onDisk.has(hash)).length;

  const pruned = await pruneEmptyDirs(libraryRoot(), graceCutoff);
  result.removedDirs = pruned.removed;

  result.trashDir = trashDir;
  context.set({ detail: '清理完成' });
  return result;
}

function blobMime(hash: string): string {
  return libraryBlobRepo.findByHash(hash)?.mime ?? 'application/octet-stream';
}

export const libraryService = {
  storeBuffer,
  storeFile,
  storeTemp,
  storeTempWithHash,
  setRef,
  removeRef,
  gcBlob,
  refHash,
  blobMime,
  isBlobHash,

  async probe(userId: string, size: number, quickHash: string) {
    cleanupChallenges();
    if (!Number.isInteger(size) || size <= 0 || size > maxLibraryBytes()) {
      throw AppError.badRequest('文件大小不正确');
    }
    if (!HASH_PATTERN.test(quickHash)) throw AppError.badRequest('简单哈希格式不正确');

    const blob = libraryBlobRepo.findByQuick(quickHash, size);
    if (!blob) return { match: false as const };

    const total = blockCount(blob.size);
    const wanted = Math.min(CHALLENGE_BLOCK_COUNT, total);
    const indices = new Set<number>();
    while (indices.size < wanted) {
      indices.add(randomInt(0, total));
    }

    const id = randomBytes(16).toString('hex');
    const nonce = randomBytes(16).toString('hex');
    challenges.set(id, {
      id,
      userId,
      blobHash: blob.hash,
      size: blob.size,
      nonce,
      indices: [...indices].sort((a, b) => a - b),
      createdAt: nowMs(),
      passed: false,
    });

    return {
      match: true as const,
      challenge: {
        id,
        nonce,
        blockSize: CHALLENGE_BLOCK_BYTES,
        indices: [...indices].sort((a, b) => a - b),
      },
    };
  },

  async verifyChallenge(
    userId: string,
    challengeId: string,
    responses: Array<{ index: number; hash: string }>,
  ): Promise<boolean> {
    cleanupChallenges();
    const challenge = challenges.get(challengeId);
    if (!challenge || challenge.userId !== userId) {
      throw AppError.badRequest('挑战不存在或已过期');
    }

    const expected = new Set(challenge.indices);
    const received = new Map<number, string>();
    for (const item of responses) {
      if (!expected.has(item.index)) {
        challenges.delete(challengeId);
        return false;
      }
      received.set(item.index, item.hash.toLowerCase());
    }
    if (received.size !== expected.size) {
      challenges.delete(challengeId);
      return false;
    }

    const blob = libraryBlobRepo.findByHash(challenge.blobHash);
    if (!blob) {
      challenges.delete(challengeId);
      return false;
    }
    const path = blobPath(blob.hash);

    for (const index of challenge.indices) {
      const actual = await blockChallengeHash(path, index, CHALLENGE_BLOCK_BYTES, challenge.nonce);
      if (actual !== received.get(index)) {
        challenges.delete(challengeId);
        return false;
      }
    }

    challenge.passed = true;
    return true;
  },

  async instant(userId: string, challengeId: string, fullHash: string, name: string, mime: string) {
    cleanupChallenges();
    const challenge = challenges.get(challengeId);
    if (!challenge || challenge.userId !== userId || !challenge.passed) {
      throw AppError.badRequest('挑战尚未通过或已过期');
    }

    challenges.delete(challengeId);

    if (!HASH_PATTERN.test(fullHash) || fullHash !== challenge.blobHash) {
      return { matched: false as const };
    }

    const blob = libraryBlobRepo.findByHash(fullHash);
    if (!blob) return { matched: false as const };

    const item = createItem(userId, blob.hash, name, mime, blob.size);
    return { matched: true as const, item: publicItem(item) };
  },

  /**
   * 秒传到具体业务目标前，先消费挑战并拿到 blob 信息。
   * 不创建文件库条目，文件库只作为内容寻址存储。
   */
  consumeChallenge(userId: string, challengeId: string, fullHash: string) {
    cleanupChallenges();
    const challenge = challenges.get(challengeId);
    if (!challenge || challenge.userId !== userId || !challenge.passed) {
      throw AppError.badRequest('挑战尚未通过或已过期');
    }

    challenges.delete(challengeId);

    if (!HASH_PATTERN.test(fullHash) || fullHash !== challenge.blobHash) {
      return null;
    }

    const blob = libraryBlobRepo.findByHash(fullHash);
    if (!blob) return null;

    return { hash: blob.hash, size: blob.size, mime: blob.mime };
  },

  list(userId: string) {
    return {
      items: libraryItemRepo.listByUser(userId).map(publicItem),
      stats: libraryItemRepo.stats(userId),
    };
  },

  stats(userId: string) {
    return libraryItemRepo.stats(userId);
  },

  file(userId: string, id: string) {
    const item = libraryItemRepo.findOwned(userId, id);
    if (!item) throw AppError.notFound('文件不存在');
    return {
      path: blobPath(item.blob_hash),
      name: item.name,
      mime: item.mime,
    };
  },

  async remove(userId: string, id: string): Promise<void> {
    const item = libraryItemRepo.findOwned(userId, id);
    if (!item) throw AppError.notFound('文件不存在');
    libraryItemRepo.remove(userId, id);

    const ref = libraryRefRepo.find('library', id);
    if (ref) {
      await removeRef('library', id);
    } else if (libraryBlobRepo.countItems(item.blob_hash) === 0) {
      await gcBlob(item.blob_hash);
    }
  },
};

export { blobPath, libraryRoot, maxLibraryBytes };
