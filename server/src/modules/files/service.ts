import { randomUUID } from 'node:crypto';
import { createReadStream, createWriteStream, type Dirent } from 'node:fs';
import {
  chmod,
  copyFile,
  lchown,
  lstat,
  mkdir,
  readdir,
  readFile,
  readlink,
  rename,
  rm,
  stat,
  symlink,
  writeFile,
} from 'node:fs/promises';
import { basename, dirname, isAbsolute, join } from 'node:path';
import { Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';

import { env } from '../../config/env.js';
import { appPath } from '../../config/paths.js';
import { trashRepo } from '../../db/repos/trash.repo.js';
import { fileDraftRepo, fileRevisionRepo } from '../../db/repos/file-extra.repo.js';
import { mapLimit } from '../../utils/async.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { moveFileExclusive, movePath } from '../../utils/fs.js';
import { ulid } from '../../utils/id.js';
import {
  collectQuarantineGarbage,
  deleteTree,
  disposeEntries,
  PURGE_DIR_NAME,
  releaseStaged,
  stageForDelete,
  type StagedEntry,
} from './dispose.js';
import {
  textMaxBytes,
  assertCanCreateAt,
  assertReadableName,
  assertValidName,
  baseName,
  describeChild,
  describeEntry,
  ensureTrashRoot,
  extensionOf,
  isProbablyTextFile,
  isReservedName,
  isWithinRoot,
  joinRel,
  joinRelRead,
  mimeOf,
  parentRel,
  normalizeRelRead,
  resolveExisting,
  resolveExistingDir,
  resolveNewTarget,
  resolveNewTargetRead,
  trashRoot,
  type ResolvedPath,
} from './paths.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';
import { revokeFileSharesForPaths } from '../shares/cleanup.js';
import { bumpFilesRevision, getFilesRevision } from './revision.js';

export type FileKind = 'file' | 'dir';

export interface FileTreeEntry {
  name: string;
  path: string;
  kind: FileKind;
}

export interface FileTreePage {
  items: FileTreeEntry[];
  nextCursor: string | null;
}

export interface FileEntry {
  name: string;
  path: string;
  kind: FileKind;
  size: number;
  mtime: number;
  /** 创建时间（Windows/部分文件系统可用；不可用时等于 0） */
  birthtime: number;
  /** 元数据变更时间 */
  ctime: number;
  mime: string;
  ext: string;
  isText: boolean;
  /** 三位八进制权限，如 644 */
  mode: string;
  /** rw-r--r-- */
  modeText: string;
  uid: number;
  gid: number;
  /** 硬链接数 */
  nlink: number;
  isSymlink: boolean;
  /** 普通文件且 nlink > 1 */
  hardLink: boolean;
  linkTarget?: string;
  linkTargetType: 'file' | 'dir' | 'unknown';
  /** 链接目标在用户根目录之外或链接已失效 */
  linkExternal: boolean;
  /** 上传时因同名被跳过（仅上传返回） */
  wasSkipped?: boolean;
}

/** 秒传大文件改为后台复制，先返回这个占位结果 */
export interface PendingFileCopy {
  pending: true;
  /** 目标目录（相对路径），用来判断要不要刷新 */
  path: string;
  name: string;
  size: number;
  /** 后台复制任务；接口返回前必须剥掉 */
  job: Promise<FileEntry>;
}

/** 超过这个大小的秒传文件放后台复制，避免请求卡几十分钟 */
export const COPY_ASYNC_BYTES = 64 * 1024 * 1024;

function permissionText(mode: number): string {
  const bits = [
    [0o400, 'r'],
    [0o200, 'w'],
    [0o100, 'x'],
    [0o040, 'r'],
    [0o020, 'w'],
    [0o010, 'x'],
    [0o004, 'r'],
    [0o002, 'w'],
    [0o001, 'x'],
  ] as const;

  return bits.map(([bit, char]) => (mode & bit ? char : '-')).join('');
}

const TEXT_CACHE_MAX = 5000;
const textCache = new Map<string, boolean>();

/** 列表里每个文件都要判断是否文本；用 path+size+mtime 做键，重复浏览不再读盘 */
function cachedTextKind(abs: string, size: number, mtime: number, name: string): Promise<boolean> {
  const key = `${abs}\u0000${size}\u0000${mtime}`;
  const cached = textCache.get(key);
  if (cached !== undefined) return Promise.resolve(cached);

  return isProbablyTextFile(abs, size, name).then((value) => {
    if (textCache.size >= TEXT_CACHE_MAX) textCache.clear();
    textCache.set(key, value);
    return value;
  });
}

export async function toEntry(
  resolved: ResolvedPath,
  name?: string,
  follow = true,
): Promise<FileEntry | null> {
  const info = resolved.stat;
  if (!info) return null;

  const isSymlink = info.isSymbolicLink();
  const target = resolved.targetStat;
  const external = resolved.external;
  // 外部/失效链接统一按文件展示，但不暴露目标大小
  const kind: FileKind = follow && !external && target?.isDirectory() ? 'dir' : 'file';
  const displayName = name ?? baseName(resolved.rel);
  const size = kind === 'file' ? Number((!follow && isSymlink ? info : target)?.size ?? 0) : 0;
  const mode = Number(info.mode) & 0o777;
  const effective = external || !follow ? info : (target ?? info);
  const mtime = Number(effective.mtimeMs);
  const birthtime = Number(effective.birthtimeMs ?? 0);
  const ctime = Number(effective.ctimeMs ?? 0);

  return {
    name: displayName,
    path: resolved.rel,
    kind,
    size,
    mtime,
    birthtime,
    ctime,
    mime: kind === 'dir' ? 'inode/directory' : mimeOf(displayName),
    ext: kind === 'dir' ? '' : extensionOf(displayName),
    isText:
      kind === 'file' && follow && !external && !!target
        ? await cachedTextKind(resolved.real, size, mtime, displayName)
        : false,
    mode: mode.toString(8).padStart(3, '0'),
    modeText: permissionText(mode),
    uid: Number(info.uid ?? 0),
    gid: Number(info.gid ?? 0),
    nlink: Number(info.nlink ?? 1),
    isSymlink,
    hardLink: !isSymlink && info.isFile() && Number(info.nlink ?? 1) > 1,
    ...(resolved.linkTarget && !external ? { linkTarget: resolved.linkTarget } : {}),
    linkTargetType: !external && target ? (target.isDirectory() ? 'dir' : 'file') : 'unknown',
    linkExternal: external,
  };
}

/** 列出目录时使用的唯一文件名（同名加 (2)、(3)… 保留扩展名） */
async function uniqueNameIn(dirAbs: string, name: string): Promise<string> {
  let index = 1;
  let candidate = name;
  while (await lstat(join(dirAbs, candidate)).catch(() => null)) {
    index += 1;
    const dot = name.lastIndexOf('.');
    candidate =
      dot > 0 ? `${name.slice(0, dot)} (${index})${name.slice(dot)}` : `${name} (${index})`;
  }
  return candidate;
}

export type FileSortKey = 'name' | 'size' | 'mtime' | 'ctime';
export type FileSortDir = 'asc' | 'desc';

interface FileListOptions {
  page: number;
  pageSize: number;
  sort: FileSortKey;
  dir: FileSortDir;
  q: string;
  showHidden: boolean;
  cursor?: string;
}

interface CachedListing {
  key: string;
  expiresAt: number;
  entries: FileEntry[];
  rev: string;
}

const LIST_CACHE_MAX = 8;
const LIST_CACHE_TTL = 30_000;
const listCache = new Map<string, CachedListing>();

function cacheKey(userId: string, rel: string, rev: string): string {
  // 纳入用户文件修订号：任何写操作 bump 后旧缓存立即失效，
  // 避免子文件内容/大小/时间变化后（父目录 mtime 不变）30 秒内仍返回陈旧数据
  return `${userId}\u0000${rel}\u0000${rev}\u0000${getFilesRevision(userId)}`;
}

function pruneListCache(): void {
  const now = Date.now();
  for (const [key, value] of listCache) {
    if (value.expiresAt <= now) listCache.delete(key);
  }
  while (listCache.size > LIST_CACHE_MAX) {
    const oldest = listCache.keys().next().value;
    if (!oldest) break;
    listCache.delete(oldest);
  }
}

function compareEntries(a: FileEntry, b: FileEntry, sort: FileSortKey, dir: FileSortDir): number {
  const sign = dir === 'asc' ? 1 : -1;
  if (a.kind !== b.kind) return (a.kind === 'dir' ? -1 : 1) * sign;

  let result = 0;
  if (sort === 'name') result = a.name.localeCompare(b.name, 'zh-CN');
  else if (sort === 'size') result = a.size - b.size;
  else if (sort === 'ctime') result = a.ctime - b.ctime;
  else result = a.mtime - b.mtime;

  if (result === 0) result = a.name.localeCompare(b.name, 'zh-CN');
  return result * sign;
}

/** 名称排序只需目录标记和名称，避免为了游标 stat 整页之外的文件 */
function direntForCompare(dirent: Dirent): FileEntry {
  return {
    kind: dirent.isDirectory() ? 'dir' : 'file',
    name: dirent.name,
    size: 0,
    ctime: 0,
    mtime: 0,
  } as FileEntry;
}

function readFileCursor(raw: string, scope: string): FileEntry {
  const values = decodeCursor(raw, scope);
  if (
    !values ||
    values.length !== 5 ||
    (values[0] !== 'dir' && values[0] !== 'file') ||
    typeof values[1] !== 'string' ||
    typeof values[2] !== 'number' ||
    typeof values[3] !== 'number' ||
    typeof values[4] !== 'number'
  ) {
    throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
  }

  return {
    kind: values[0],
    name: values[1],
    size: values[2],
    ctime: values[3],
    mtime: values[4],
  } as FileEntry;
}

function encodeFileCursor(scope: string, entry: FileEntry): string {
  return encodeCursor(scope, [entry.kind, entry.name, entry.size, entry.ctime, entry.mtime]);
}

function visibleName(
  parentRelValue: string,
  name: string,
  q: string,
  showHidden: boolean,
): boolean {
  if (parentRelValue === '/' && isReservedName(name)) return false;
  if (!showHidden && name.startsWith('.')) return false;
  if (q && !name.toLowerCase().includes(q)) return false;
  return safeChildRel(parentRelValue, name) !== null;
}

/** 原子写：先写同目录临时文件，再 rename 覆盖，避免中途失败留下半个文件 */
async function atomicWrite(abs: string, content: string): Promise<void> {
  const tmp = join(dirname(abs), `.upload-${randomUUID()}`);
  try {
    await writeFile(tmp, content, 'utf8');
    await movePath(tmp, abs);
  } catch (error) {
    await rm(tmp, { force: true });
    throw error;
  }
}

/** 可取消的递归复制：文件流带 AbortSignal，取消时删除写了一半的目标 */
const NEVER_ABORT = new AbortController().signal;

const NOOP_TASK_CONTEXT: TaskContext = {
  signal: NEVER_ABORT,
  set: () => undefined,
  add: () => undefined,
};

function taskContext(context?: TaskContext): TaskContext {
  return context ?? NOOP_TASK_CONTEXT;
}

/** 列目录时解析子项路径；特殊文件名只要结构安全就保留 */
function safeChildRel(parent: string, name: string): string | null {
  try {
    return joinRelRead(parent, name);
  } catch {
    return null;
  }
}

/** 按链接本身复制：优先重建符号链接；Windows 无权限时退化为 junction / 文本文件 */
async function createEntryLink(target: string, targetAbs: string): Promise<void> {
  try {
    await symlink(target, targetAbs);
    return;
  } catch {
    // Windows 普通权限下，创建指向绝对路径目录的 junction 不需要额外权限
    if (process.platform === 'win32' && isAbsolute(target)) {
      try {
        await symlink(target, targetAbs, 'junction');
        return;
      } catch {
        // 继续降级
      }
    }
    // 最后降级为文本文件，至少保留链接目标
    await writeFile(targetAbs, target, 'utf8');
  }
}

async function copyPath(
  sourceAbs: string,
  targetAbs: string,
  context: TaskContext,
  detail: string,
  exclusive = false,
): Promise<void> {
  throwIfAborted(context.signal);
  const info = await lstat(sourceAbs);

  // 软链接按“条目本身”复制：重建同名链接，不读取目标（读取时才跟随）
  if (info.isSymbolicLink()) {
    const target = await readlink(sourceAbs).catch(() => '');
    if (!target) return;
    await createEntryLink(target, targetAbs);
    context.add({ files: 1, detail });
    return;
  }

  if (info.isDirectory()) {
    await mkdir(targetAbs, { recursive: true });
    const dirents = await readdir(sourceAbs, { withFileTypes: true });
    for (const dirent of dirents) {
      throwIfAborted(context.signal);
      await copyPath(
        join(sourceAbs, dirent.name),
        join(targetAbs, dirent.name),
        context,
        `${detail}/${dirent.name}`,
        exclusive,
      );
    }
    return;
  }

  if (!info.isFile()) return;

  try {
    const meter = new Transform({
      transform(chunk: Buffer, _encoding, callback) {
        context.add({ bytes: chunk.length, detail });
        callback(null, chunk);
      },
    });

    await pipeline(
      createReadStream(sourceAbs, { highWaterMark: 1024 * 1024 }),
      meter,
      createWriteStream(targetAbs, exclusive ? { flags: 'wx' } : undefined),
      { signal: context.signal },
    );
    context.add({ files: 1, detail });
  } catch (error) {
    // 独占复制撞上并发目标时不能删除别人的文件
    if (!(exclusive && (error as NodeJS.ErrnoException).code === 'EEXIST')) {
      await rm(targetAbs, { force: true }).catch(() => undefined);
    }
    throw error;
  }
}

async function uniqueTrashName(root: string, name: string): Promise<string> {
  let candidate = name;
  let index = 1;
  while (await lstat(join(root, candidate)).catch(() => null)) {
    index += 1;
    const dot = name.lastIndexOf('.');
    candidate =
      dot > 0 ? `${name.slice(0, dot)} (${index})${name.slice(dot)}` : `${name} (${index})`;
  }
  return candidate;
}

export type ConflictMode = 'error' | 'overwrite' | 'rename';
export type UploadConflictMode = ConflictMode | 'skip';

function isRealDirectory(resolved: ResolvedPath): boolean {
  return Boolean(resolved.stat?.isDirectory() && !resolved.stat?.isSymbolicLink());
}

/** 返回给前端的失败原因不能带服务器数据目录的绝对路径 */
function redactPathError(error: unknown): string {
  const raw = error instanceof Error ? error.message : String(error);
  return raw.split(env.dataDir).join('[data]').slice(0, 1000);
}

/**
 * 覆盖写：先把旧目标在同目录内原子改名为隐藏备份，再执行写入动作。
 * - 动作失败时删除写了一半的新目标并还原备份，避免「先删后写」导致原数据丢失；
 * - 动作成功后清理备份（清理失败只会留下隐藏备份，不影响新目标）。
 */
async function withOverwrite<T>(targetAbs: string, action: () => Promise<T>): Promise<T> {
  const backupAbs = join(dirname(targetAbs), `.haven-ow-${ulid()}`);
  await rename(targetAbs, backupAbs);
  try {
    const result = await action();
    await rm(backupAbs, { recursive: true, force: true }).catch(() => undefined);
    return result;
  } catch (error) {
    await rm(targetAbs, { recursive: true, force: true }).catch(() => undefined);
    await rename(backupAbs, targetAbs).catch(() => undefined);
    throw error;
  }
}

/** 复制/移动的目标：按策略处理同名项 */
async function transferTarget(
  userId: string,
  dest: ResolvedPath,
  source: ResolvedPath,
  desiredName: string,
  conflict: ConflictMode,
): Promise<{ name: string; rel: string; abs: string; overwrite: boolean }> {
  let name = desiredName;
  let rel = joinRelRead(dest.rel, name);
  let target = await resolveNewTargetRead(userId, rel);
  const exists = await lstat(target.abs).catch(() => null);

  if (!exists) return { name, rel, abs: target.abs, overwrite: false };

  if (conflict === 'error') {
    throw AppError.conflict(`目标已存在同名项：${name}`);
  }

  if (conflict === 'rename') {
    name = await uniqueNameIn(dest.abs, name);
    rel = joinRelRead(dest.rel, name);
    target = await resolveNewTargetRead(userId, rel);
    return { name, rel, abs: target.abs, overwrite: false };
  }

  if (target.abs === source.abs) {
    throw AppError.badRequest('源和目标是同一个文件');
  }

  // 文件/软链接不能覆盖真实目录，避免整个目录树被替换（与秒传复制保持一致）
  if (exists.isDirectory() && !isRealDirectory(source)) {
    throw AppError.conflict('同名文件夹已存在，无法覆盖');
  }

  return { name, rel, abs: target.abs, overwrite: true };
}

/**
 * 逐级补建缺失目录（从回收站恢复时父目录可能已被删除）。
 * 每一级都走沙箱解析：已存在的必须是可访问目录，越界/失效的软链接不会跟随。
 */
async function ensureDirChain(userId: string, relDir: string): Promise<void> {
  const normalized = normalizeRelRead(relDir);
  const segments = normalized.split('/').filter(Boolean);
  let current = '/';
  for (const segment of segments) {
    current = joinRelRead(current, segment);
    const resolved = await resolveNewTargetRead(userId, current);
    if (resolved.stat) {
      if (!resolved.targetStat?.isDirectory()) {
        throw AppError.badRequest('路径中包含非目录');
      }
      continue;
    }
    if (resolved.external) {
      throw AppError.forbidden('符号链接指向可访问目录之外或已失效');
    }
    await mkdir(resolved.abs);
  }
}

interface PreparedCopyTarget {
  destRel: string;
  name: string;
  targetRel: string;
  targetAbs: string;
  overwrite: boolean;
  skipped?: FileEntry;
}

/** 解析秒传目标名（重命名 / 覆盖 / 跳过），同步复制和后台复制共用 */
async function prepareCopyTarget(
  userId: string,
  destRel: string,
  filename: string,
  conflict: UploadConflictMode,
  strictName = true,
): Promise<PreparedCopyTarget> {
  if (strictName) assertValidName(filename);
  else assertReadableName(filename);
  const dest = await resolveExistingDir(userId, destRel);
  assertCanCreateAt(dest.rel, filename);

  const join = strictName ? joinRel : joinRelRead;
  const resolveTarget = strictName ? resolveNewTarget : resolveNewTargetRead;
  let name = filename;
  let targetRel = join(dest.rel, name);
  let target = await resolveTarget(userId, targetRel);
  const exists = await lstat(target.abs).catch(() => null);
  let overwrite = false;

  if (exists) {
    if (conflict === 'error') {
      throw AppError.conflict(`同名文件已存在：${name}`);
    }
    if (conflict === 'skip') {
      const existing = await describeEntry(userId, targetRel);
      const entry = await toEntry(existing, name);
      if (!entry) throw AppError.conflict(`同名文件已存在：${name}`);
      return {
        destRel: dest.rel,
        name,
        targetRel,
        targetAbs: target.abs,
        overwrite: false,
        skipped: { ...entry, wasSkipped: true },
      };
    }
    if (conflict === 'rename') {
      name = await uniqueNameIn(dest.abs, name);
      targetRel = join(dest.rel, name);
      target = await resolveTarget(userId, targetRel);
    } else {
      if (exists.isDirectory()) throw AppError.conflict('同名文件夹已存在，无法覆盖');
      overwrite = true;
    }
  }

  return {
    destRel: dest.rel,
    name,
    targetRel,
    targetAbs: target.abs,
    overwrite,
  };
}

/** blob -> 用户文件目录：先写临时文件再 rename，避免列表里出现半截文件 */
async function copyBlobIntoPlace(
  userId: string,
  sourceAbs: string,
  targetAbs: string,
  exclusive: boolean,
): Promise<void> {
  const tempDir = appPath('uploads', userId);
  await mkdir(tempDir, { recursive: true });
  const temp = join(tempDir, `copy-${ulid()}.tmp`);

  try {
    await copyFile(sourceAbs, temp);
    if (exclusive) await moveFileExclusive(temp, targetAbs);
    else await movePath(temp, targetAbs);
  } finally {
    await rm(temp, { force: true }).catch(() => undefined);
  }
}

function runBlobCopy(
  userId: string,
  sourceAbs: string,
  prepared: PreparedCopyTarget,
): Promise<FileEntry> {
  return (async () => {
    if (prepared.overwrite) {
      revokeFileSharesForPaths(userId, [prepared.targetRel]);
      await withOverwrite(prepared.targetAbs, () =>
        copyBlobIntoPlace(userId, sourceAbs, prepared.targetAbs, false),
      );
    } else {
      try {
        await copyBlobIntoPlace(userId, sourceAbs, prepared.targetAbs, true);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
          throw AppError.conflict(`同名文件已存在：${prepared.name}`);
        }
        throw error;
      }
    }
    bumpFilesRevision(userId);
    const saved = await describeEntry(userId, prepared.targetRel);
    const entry = await toEntry(saved, prepared.name);
    if (!entry) throw new Error('复制秒传文件失败');
    return entry;
  })();
}

function treeEntryRank(entry: FileTreeEntry): number {
  return entry.kind === 'dir' ? 0 : 1;
}

/** 目录树排序：文件夹在前，同类按名称；游标也复用同一比较规则 */
function compareTreeEntries(a: FileTreeEntry, b: FileTreeEntry): number {
  const rank = treeEntryRank(a) - treeEntryRank(b);
  if (rank !== 0) return rank;
  return a.name.localeCompare(b.name, 'zh-CN');
}

export const filesService = {
  async list(
    userId: string,
    rel: string,
    options: Partial<FileListOptions> = {},
  ): Promise<{
    path: string;
    parent: string | null;
    entries: FileEntry[];
    total: number;
    counts: { dirs: number; files: number };
    page: number;
    pageSize: number;
    rev: string;
    nextCursor: string | null;
  }> {
    const pageSize = Math.min(200, Math.max(1, options.pageSize ?? 100));
    const requestedPage = Math.max(1, options.page ?? 1);
    const sort = options.sort ?? 'name';
    const dir = options.dir ?? 'asc';
    const q = (options.q ?? '').trim().toLowerCase();
    const showHidden = options.showHidden ?? false;

    const parent = await resolveExistingDir(userId, rel);
    const dirents = await readdir(parent.abs, { withFileTypes: true });
    const rev = String(parent.stat?.mtimeMs ?? 0);

    // 所有安全且非保留的名称（包含隐藏文件，后续按请求过滤）
    const baseVisible = dirents.filter((dirent) => visibleName(parent.rel, dirent.name, '', true));
    const visible = baseVisible.filter((dirent) => {
      if (!showHidden && dirent.name.startsWith('.')) return false;
      if (q && !dirent.name.toLowerCase().includes(q)) return false;
      return true;
    });

    const dirs = visible.filter((dirent) => dirent.isDirectory()).length;
    const counts = { dirs, files: visible.length - dirs };

    const cursorScope = `files:list:${parent.rel}:${sort}:${dir}:${q}:${showHidden ? 1 : 0}`;
    const cursorEntry = options.cursor ? readFileCursor(options.cursor, cursorScope) : null;

    let total = visible.length;
    let page = requestedPage;
    let entries: FileEntry[] = [];
    let nextCursor: string | null = null;

    if (sort === 'name') {
      const sign = dir === 'asc' ? 1 : -1;
      const ordered = [...visible].sort((a, b) => {
        const aDir = a.isDirectory() ? 0 : 1;
        const bDir = b.isDirectory() ? 0 : 1;
        if (aDir !== bDir) return (aDir - bDir) * sign;
        return a.name.localeCompare(b.name, 'zh-CN') * sign;
      });
      total = ordered.length;

      let start = 0;
      if (cursorEntry) {
        const found = ordered.findIndex(
          (dirent) => compareEntries(direntForCompare(dirent), cursorEntry, 'name', dir) > 0,
        );
        start = found < 0 ? ordered.length : found;
        page = 1;
      } else {
        page = Math.min(page, Math.max(1, Math.ceil(total / pageSize)));
        start = (page - 1) * pageSize;
      }

      const pageDirents = ordered.slice(start, start + pageSize + 1);
      // 只 stat 当前页（多取一条判断是否还有下一页），避免上万个文件全部 lstat
      entries = (
        await mapLimit(pageDirents, 16, async (dirent) => {
          const item = await describeChild(userId, parent, dirent.name).catch(() => null);
          if (!item) return null;
          return toEntry(item, dirent.name);
        })
      ).filter((entry): entry is FileEntry => entry !== null);

      entries = entries.slice(0, pageSize);
      const last = entries[entries.length - 1];
      // 游标必须用与排序相同的判定（dirent 的 isDirectory，软链接指向目录算文件），
      // 否则 toEntry 把软链接目录标成 dir，下一页比较时会被当成已越过而重复/空页
      const lastDirent = last ? ordered.find((dirent) => dirent.name === last.name) : undefined;
      nextCursor =
        last && lastDirent && start + entries.length < ordered.length
          ? encodeFileCursor(cursorScope, direntForCompare(lastDirent))
          : null;
    } else {
      // 按大小/时间排序需要完整元数据：构建目录索引并缓存
      pruneListCache();
      const key = cacheKey(userId, parent.rel, rev);
      let cached = listCache.get(key);
      if (!cached || cached.expiresAt <= Date.now()) {
        const allEntries = (
          await mapLimit(baseVisible, 16, async (dirent) => {
            const item = await describeChild(userId, parent, dirent.name).catch(() => null);
            if (!item) return null;
            return toEntry(item, dirent.name);
          })
        ).filter((entry): entry is FileEntry => entry !== null);

        cached = {
          key,
          expiresAt: Date.now() + LIST_CACHE_TTL,
          entries: allEntries,
          rev,
        };
        listCache.set(key, cached);
        pruneListCache();
      }

      const filtered = cached.entries.filter((entry) => {
        if (!showHidden && entry.name.startsWith('.')) return false;
        if (q && !entry.name.toLowerCase().includes(q)) return false;
        return true;
      });
      filtered.sort((a, b) => compareEntries(a, b, sort, dir));
      total = filtered.length;

      let start = 0;
      if (cursorEntry) {
        const found = filtered.findIndex(
          (entry) => compareEntries(entry, cursorEntry, sort, dir) > 0,
        );
        start = found < 0 ? filtered.length : found;
        page = 1;
      } else {
        page = Math.min(page, Math.max(1, Math.ceil(total / pageSize)));
        start = (page - 1) * pageSize;
      }

      const slice = filtered.slice(start, start + pageSize + 1);
      entries = slice.slice(0, pageSize);
      const last = entries[entries.length - 1];
      nextCursor =
        last && start + entries.length < filtered.length
          ? encodeFileCursor(cursorScope, last)
          : null;
    }

    return {
      path: parent.rel,
      parent: parent.rel === '/' ? null : parentRel(parent.rel),
      entries,
      total,
      counts,
      page,
      pageSize,
      rev,
      nextCursor,
    };
  },

  /** 只判断一组名称是否已存在，避免为了上传冲突检查拉取整个大目录 */
  async existingNames(userId: string, rel: string, names: string[]): Promise<string[]> {
    const parent = await resolveExistingDir(userId, rel);
    const dirents = await readdir(parent.abs, { withFileTypes: true });
    const existing = new Set(dirents.map((dirent) => dirent.name));
    return [...new Set(names)].filter((name) => existing.has(name));
  },

  /**
   * 目录树懒加载：文件管理器侧栏需要同时显示文件夹和文件。
   *
   * 默认仍然只返回直接子目录，保持公开接口 / 旧客户端行为不变；
   * 传 includeFiles 时把普通文件也带上，文件夹始终排在文件前面。
   * 传 limit 时返回游标分页结果，供大目录按节点续页。
   */
  async tree(
    userId: string,
    rel: string,
    includeFiles = false,
    options: { limit?: number; cursor?: string } = {},
  ): Promise<FileTreeEntry[] | FileTreePage> {
    const parent = await resolveExistingDir(userId, rel);
    const dirents = await readdir(parent.abs, { withFileTypes: true });

    // 普通目录直接相信 Dirent，不再 stat；普通文件不需要额外校验。
    // 符号链接 / junction 仍需完整校验，只有指向根内的项才显示。
    const candidates = dirents.filter((dirent) => {
      if (!includeFiles && !dirent.isDirectory() && !dirent.isSymbolicLink()) return false;
      if (parent.rel === '/' && isReservedName(dirent.name)) return false;
      return safeChildRel(parent.rel, dirent.name) !== null;
    });

    const children = (
      await mapLimit(candidates, 32, async (dirent) => {
        const childRel = safeChildRel(parent.rel, dirent.name);
        if (!childRel) return null;

        if (dirent.isDirectory()) {
          return { name: dirent.name, path: childRel, kind: 'dir' as const };
        }

        if (!dirent.isSymbolicLink()) {
          return includeFiles ? { name: dirent.name, path: childRel, kind: 'file' as const } : null;
        }

        const target = await describeChild(userId, parent, dirent.name).catch(() => null);
        if (!target || target.external || !target.targetStat) return null;
        if (target.targetStat.isDirectory()) {
          return { name: dirent.name, path: childRel, kind: 'dir' as const };
        }
        return includeFiles ? { name: dirent.name, path: childRel, kind: 'file' as const } : null;
      })
    )
      .filter((item): item is FileTreeEntry => item !== null)
      .sort(compareTreeEntries);

    if (options.limit === undefined) return children;

    const limit = Math.max(1, Math.min(500, Math.trunc(options.limit) || 100));
    const scope = `files:tree:${includeFiles ? 'all' : 'dirs'}`;
    let start = 0;

    if (options.cursor) {
      const values = decodeCursor(options.cursor, scope);
      if (
        !values ||
        values.length !== 2 ||
        (values[0] !== 0 && values[0] !== 1) ||
        typeof values[1] !== 'string'
      ) {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const rank = values[0];
      const name = values[1];
      start = children.findIndex(
        (entry) =>
          compareTreeEntries(entry, { name, path: '', kind: rank === 0 ? 'dir' : 'file' }) > 0,
      );
      if (start < 0) start = children.length;
    }

    const items = children.slice(start, start + limit);
    const last = items[items.length - 1];
    const hasMore = start + items.length < children.length;

    return {
      items,
      nextCursor: hasMore && last ? encodeCursor(scope, [treeEntryRank(last), last.name]) : null,
    };
  },

  /** 地址栏补全：根据 /a/b 的最后一段列出父目录下匹配项 */
  async complete(
    userId: string,
    input: string,
  ): Promise<Array<{ name: string; path: string; kind: FileKind }>> {
    const value = (input ?? '').trim() || '/';
    if (value.includes('\\') || value.includes('\0')) {
      throw AppError.badRequest('路径不合法');
    }

    const lastSlash = value.lastIndexOf('/');
    const parentRaw = lastSlash <= 0 ? '/' : value.slice(0, lastSlash);
    const prefix = (lastSlash < 0 ? value : value.slice(lastSlash + 1)).toLowerCase();

    const parent = await resolveExistingDir(userId, parentRaw || '/');
    const dirents = await readdir(parent.abs, { withFileTypes: true }).catch(() => []);

    const matched = dirents.filter((dirent) => {
      if (parent.rel === '/' && isReservedName(dirent.name)) return false;
      if (prefix && !dirent.name.toLowerCase().startsWith(prefix)) return false;
      return safeChildRel(parent.rel, dirent.name) !== null;
    });

    // 先按「目录在前 + 名称」排序，只补全前 200 个，
    // 匹配项上千个时也不会把每个文件都 stat 一遍。
    matched.sort((a, b) => {
      const aDir = a.isDirectory() || a.isSymbolicLink() ? 0 : 1;
      const bDir = b.isDirectory() || b.isSymbolicLink() ? 0 : 1;
      if (aDir !== bDir) return aDir - bDir;
      return a.name.localeCompare(b.name, 'zh-CN');
    });
    const sample = matched.slice(0, 200);

    const items = await mapLimit(sample, 32, async (dirent) => {
      const childRel = safeChildRel(parent.rel, dirent.name);
      if (!childRel) return null;
      const resolved = await describeChild(userId, parent, dirent.name).catch(() => null);
      if (!resolved?.targetStat) return null;
      // 补全只需要名称和类型，不做文本判定，避免读文件内容
      const kind: FileKind =
        !resolved.external && resolved.targetStat.isDirectory() ? 'dir' : 'file';
      return { name: dirent.name, path: childRel, kind };
    });

    return items
      .filter((item): item is { name: string; path: string; kind: FileKind } => item !== null)
      .sort((a, b) => {
        if (a.kind !== b.kind) return a.kind === 'dir' ? -1 : 1;
        return a.name.localeCompare(b.name, 'zh-CN');
      })
      .slice(0, 50);
  },

  async statEntry(userId: string, rel: string): Promise<FileEntry> {
    const resolved = await resolveExisting(userId, rel);
    const entry = await toEntry(resolved);
    if (!entry) throw AppError.badRequest('不允许访问该文件');
    return entry;
  },

  async readText(
    userId: string,
    rel: string,
  ): Promise<{ path: string; content: string; mtime: number; size: number }> {
    const { real, rel: normalized, targetStat } = await resolveExisting(userId, rel);
    if (!targetStat || !targetStat.isFile()) throw AppError.badRequest('不是文件');

    const name = baseName(normalized);
    if (Number(targetStat.size) > textMaxBytes())
      throw AppError.badRequest('文件超过可编辑大小上限，无法在线编辑');
    if (!(await isProbablyTextFile(real, Number(targetStat.size), name))) {
      throw AppError.badRequest('该文件不是文本文件，无法在线编辑');
    }

    const content = await readFile(real, 'utf8');
    return {
      path: normalized,
      content,
      mtime: Number(targetStat.mtimeMs),
      size: Number(targetStat.size),
    };
  },

  async writeText(
    userId: string,
    rel: string,
    content: string,
  ): Promise<{ mtime: number; size: number }> {
    const { real, rel: normalized, targetStat } = await resolveExisting(userId, rel);
    if (!targetStat || !targetStat.isFile()) throw AppError.badRequest('不是文件');

    const name = baseName(normalized);
    if (!(await isProbablyTextFile(real, Number(targetStat.size), name))) {
      throw AppError.badRequest('该文件不是文本文件，无法在线编辑');
    }

    const bytes = Buffer.byteLength(content, 'utf8');
    if (bytes > textMaxBytes()) throw AppError.badRequest('内容超过可编辑大小上限');

    const previous = await readFile(real, 'utf8');
    if (previous !== content) {
      fileRevisionRepo.insert({
        id: ulid(),
        userId,
        path: normalized,
        name,
        content: previous,
        size: Buffer.byteLength(previous, 'utf8'),
        now: Date.now(),
      });
    }

    await atomicWrite(real, content);
    fileDraftRepo.remove(userId, normalized);
    bumpFilesRevision(userId);
    const after = await stat(real);
    return { mtime: Number(after.mtimeMs), size: Number(after.size) };
  },

  async createDir(
    userId: string,
    parent: string,
    name: string,
    strictName = true,
  ): Promise<FileEntry> {
    if (strictName) assertValidName(name);
    else assertReadableName(name);
    assertCanCreateAt(parent, name);
    const rel = (strictName ? joinRel : joinRelRead)(parent, name);
    const target = await (strictName ? resolveNewTarget : resolveNewTargetRead)(userId, rel);
    const exists = await lstat(target.abs).catch(() => null);
    if (exists) throw AppError.conflict('同名文件已存在');

    await mkdir(target.abs);
    bumpFilesRevision(userId);
    const created = await describeEntry(userId, target.rel);
    const entry = await toEntry(created);
    if (!entry) throw new Error('创建目录失败');
    return entry;
  },

  async createFile(userId: string, parent: string, name: string, content = ''): Promise<FileEntry> {
    assertValidName(name);
    assertCanCreateAt(parent, name);
    const rel = joinRel(parent, name);
    const target = await resolveNewTarget(userId, rel);
    const exists = await lstat(target.abs).catch(() => null);
    if (exists) throw AppError.conflict('同名文件已存在');

    await writeFile(target.abs, content, 'utf8');
    bumpFilesRevision(userId);
    const created = await describeEntry(userId, target.rel);
    const entry = await toEntry(created);
    if (!entry) throw new Error('创建文件失败');
    return entry;
  },

  async rename(userId: string, rel: string, newName: string): Promise<FileEntry> {
    assertValidName(newName);
    if (rel === '/') throw AppError.forbidden('不能重命名根目录');

    const source = await describeEntry(userId, rel);
    if (source.rel === '/.h_config' || source.rel === '/.h_trash') {
      throw AppError.forbidden('系统保留目录不能重命名');
    }
    // 重命名只作用于条目本身，软链接不会跟随
    assertCanCreateAt(parentRel(source.rel), newName);
    const target = await resolveNewTarget(userId, joinRel(parentRel(source.rel), newName));

    if (target.abs === source.abs) {
      const entry = await toEntry(source, newName);
      if (!entry) throw new Error('重命名失败');
      return entry;
    }

    const exists = await lstat(target.abs).catch(() => null);
    if (exists) throw AppError.conflict('同名文件已存在');

    if (source.stat?.isFile() && !source.stat.isSymbolicLink()) {
      try {
        await moveFileExclusive(source.abs, target.abs);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
          throw AppError.conflict('同名文件已存在');
        }
        throw error;
      }
    } else {
      await movePath(source.abs, target.abs);
    }
    revokeFileSharesForPaths(userId, [source.rel]);
    bumpFilesRevision(userId);
    const renamed = await describeEntry(userId, target.rel);
    const entry = await toEntry(renamed, newName);
    if (!entry) throw new Error('重命名失败');
    return entry;
  },

  async move(
    userId: string,
    rels: string[],
    destRel: string,
    conflict: ConflictMode = 'error',
    context?: TaskContext,
  ): Promise<string[]> {
    const dest = await resolveExistingDir(userId, destRel);
    const moved: string[] = [];
    const revoked = new Set<string>();
    const ctx = taskContext(context);

    try {
      for (const rel of rels) {
        throwIfAborted(ctx.signal);
        if (rel === '/') throw AppError.forbidden('不能移动根目录');
        const source = await describeEntry(userId, rel);
        const name = baseName(source.rel);
        if (source.rel === '/.h_config' || source.rel === '/.h_trash') {
          throw AppError.forbidden('系统保留目录不能移动');
        }
        assertCanCreateAt(dest.rel, name);

        // 不能把真实目录移动到自身或后代里（同时校验逻辑路径和真实路径）
        if (source.stat?.isDirectory() && !source.stat.isSymbolicLink()) {
          if (
            dest.rel === source.rel ||
            dest.rel.startsWith(`${source.rel}/`) ||
            isWithinRoot(source.real, dest.real)
          ) {
            throw AppError.badRequest('不能把目录移动到自身内部');
          }
        }

        const target = await transferTarget(userId, dest, source, name, conflict);
        if (target.overwrite) revoked.add(target.rel);
        const runMove = (): Promise<void> =>
          // 同盘走原子 rename；跨盘自动退化为复制 + 删除，复制过程带进度、可取消
          movePath(source.abs, target.abs, {
            copy: (from, to) => copyPath(from, to, ctx, target.name),
          });
        if (target.overwrite) {
          await withOverwrite(target.abs, runMove);
        } else if (source.stat?.isFile() && !source.stat.isSymbolicLink()) {
          try {
            await moveFileExclusive(source.abs, target.abs, (from, to) =>
              copyPath(from, to, ctx, target.name, true),
            );
          } catch (error) {
            if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
              throw AppError.conflict(`目标已存在同名项：${target.name}`);
            }
            throw error;
          }
        } else {
          await runMove();
        }
        revoked.add(source.rel);
        moved.push(target.rel);
        bumpFilesRevision(userId);
        ctx.add({ items: 1, detail: `已移动 ${target.name}` });
      }
      return moved;
    } finally {
      if (revoked.size > 0) revokeFileSharesForPaths(userId, [...revoked]);
    }
  },

  async copy(
    userId: string,
    rels: string[],
    destRel: string,
    conflict: ConflictMode = 'error',
    context?: TaskContext,
  ): Promise<string[]> {
    const dest = await resolveExistingDir(userId, destRel);
    const copied: string[] = [];
    const revoked = new Set<string>();
    const ctx = taskContext(context);

    try {
      for (const rel of rels) {
        throwIfAborted(ctx.signal);
        if (rel === '/') throw AppError.forbidden('不能复制根目录');
        const source = await describeEntry(userId, rel);
        const name = baseName(source.rel);
        if (source.rel === '/.h_config' || source.rel === '/.h_trash') {
          throw AppError.forbidden('系统保留目录不能复制');
        }
        assertCanCreateAt(dest.rel, name);

        if (source.stat?.isDirectory() && !source.stat.isSymbolicLink()) {
          if (
            dest.rel === source.rel ||
            dest.rel.startsWith(`${source.rel}/`) ||
            isWithinRoot(source.real, dest.real)
          ) {
            throw AppError.badRequest('不能把目录复制到自身内部');
          }
        }

        const target = await transferTarget(userId, dest, source, name, conflict);
        if (target.overwrite) revoked.add(target.rel);
        ctx.set({ detail: `正在复制 ${target.name}` });
        const runCopy = (): Promise<void> =>
          // 用逻辑路径复制：软链接在 copyPath 里按链接本身重建
          copyPath(source.abs, target.abs, ctx, target.name);

        if (target.overwrite) {
          await withOverwrite(target.abs, runCopy);
        } else if (source.stat?.isFile() && !source.stat.isSymbolicLink()) {
          try {
            await copyPath(source.abs, target.abs, ctx, target.name, true);
          } catch (error) {
            if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
              throw AppError.conflict(`目标已存在同名项：${target.name}`);
            }
            throw error;
          }
        } else {
          try {
            await runCopy();
          } catch (error) {
            await rm(target.abs, { recursive: true, force: true }).catch(() => undefined);
            throw error;
          }
        }
        copied.push(target.rel);
        bumpFilesRevision(userId);
        ctx.add({ items: 1 });
      }
      return copied;
    } finally {
      if (revoked.size > 0) revokeFileSharesForPaths(userId, [...revoked]);
    }
  },

  async trash(userId: string, rels: string[], context?: TaskContext): Promise<string[]> {
    const root = await ensureTrashRoot(userId);
    const ids: string[] = [];
    const revoked = new Set<string>();
    const ctx = taskContext(context);
    ctx.set({ itemsTotal: rels.length, detail: '正在移入回收站' });

    try {
      for (const rel of rels) {
        throwIfAborted(ctx.signal);
        if (rel === '/') throw AppError.forbidden('不能删除根目录');
        const source = await describeEntry(userId, rel);
        if (source.rel === '/.h_config' || source.rel === '/.h_trash') {
          throw AppError.forbidden('系统保留目录不能删除');
        }
        const name = baseName(source.rel);
        const id = ulid();

        // 软链接按普通文件处理：只记录/移动链接本身
        const linkInfo = source.stat;
        const isRealDir = linkInfo?.isDirectory() && !linkInfo.isSymbolicLink();
        const kind: FileKind = isRealDir ? 'dir' : 'file';
        const size = kind === 'file' ? Number(linkInfo?.size ?? 0) : 0;
        const trashPath = await uniqueTrashName(root, name);

        // 先落一条可恢复的回收站记录，再移动文件；中途崩溃时最多留下一条指向缺失文件的记录，
        // 恢复逻辑会识别并清理它，而不是出现"文件不见了但回收站没有记录"
        trashRepo.insert({
          id,
          userId,
          originalPath: source.rel,
          trashPath,
          name,
          kind,
          size,
          deletedAt: Date.now(),
        });
        try {
          // 直接放在用户根目录的 .h_trash 下，不再套一层 id 目录
          await movePath(source.abs, join(root, trashPath));
        } catch (error) {
          trashRepo.deleteById(userId, id);
          throw error;
        }
        revoked.add(source.rel);
        ids.push(id);
        bumpFilesRevision(userId);
        ctx.add({
          items: 1,
          files: kind === 'file' ? 1 : 0,
          bytes: size,
          detail: `移入回收站 ${name}`,
        });
      }
      return ids;
    } finally {
      if (revoked.size > 0) revokeFileSharesForPaths(userId, [...revoked]);
    }
  },

  /** 直接从磁盘删除（不进回收站） */
  async remove(
    userId: string,
    rels: string[],
    context?: TaskContext,
  ): Promise<{ removed: number; files: number; bytes: number; failed: number }> {
    const ctx = taskContext(context);
    ctx.set({ itemsTotal: rels.length, detail: '正在删除' });

    // 先全部校验再动手：非法条目要在任何目录进隔离区之前就拒绝
    const sources: Array<{ abs: string; rel: string }> = [];
    for (const rel of rels) {
      throwIfAborted(ctx.signal);
      if (rel === '/') throw AppError.forbidden('不能删除根目录');
      const source = await describeEntry(userId, rel);
      if (source.rel === '/.h_config' || source.rel === '/.h_trash') {
        throw AppError.forbidden('系统保留目录不能删除');
      }
      sources.push({ abs: source.abs, rel: source.rel });
    }

    const targets: StagedEntry[] = [];
    try {
      for (const source of sources) {
        throwIfAborted(ctx.signal);
        // 真实目录先改名进隔离区：删除可能跑几分钟，不能让列表里一直挂着它；
        // 软链接和单文件没有感知问题，直接原地删更省一次 rename
        targets.push(await stageForDelete(userId, source.abs, baseName(source.rel)));

        // 一进隔离区就不可恢复，历史版本 / 草稿没有保留意义
        fileRevisionRepo.removeByPathTree(userId, source.rel);
        fileDraftRepo.removeByPathTree(userId, source.rel);
      }
      revokeFileSharesForPaths(
        userId,
        sources.map((source) => source.rel),
      );

      bumpFilesRevision(userId);
      const result = await disposeEntries(targets, ctx);
      return {
        removed: targets.length,
        files: result.files,
        bytes: result.bytes,
        failed: result.failed.length,
      };
    } finally {
      // 取消 / 中途失败时已经隔离的目录也要放开租约，交给机会式 GC
      releaseStaged(targets);
    }
  },

  countTrash(userId: string) {
    return { total: trashRepo.countByUser(userId) };
  },

  listTrash(userId: string, page = 1, pageSize = 50, rawCursor?: string) {
    const size = Math.min(200, Math.max(1, pageSize));
    const total = trashRepo.countByUser(userId);

    if (rawCursor) {
      const values = decodeCursor(rawCursor, 'files:trash');
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const rows = trashRepo.listAfter(userId, size + 1, {
        deletedAt: values[0],
        id: values[1],
      });
      const result = toCursorPage(rows, size, (row) =>
        encodeCursor('files:trash', [row.deleted_at, row.id]),
      );
      return {
        items: result.items.map((row) => ({
          id: row.id,
          name: row.name,
          originalPath: row.original_path,
          kind: row.kind,
          size: row.size,
          deletedAt: row.deleted_at,
        })),
        total,
        page: 1,
        pageSize: size,
        nextCursor: result.nextCursor,
      };
    }

    const current = Math.min(Math.max(1, page), Math.max(1, Math.ceil(total / size)));
    const rows = trashRepo.listPage(userId, size, (current - 1) * size);
    const last = rows[rows.length - 1];
    return {
      items: rows.map((row) => ({
        id: row.id,
        name: row.name,
        originalPath: row.original_path,
        kind: row.kind,
        size: row.size,
        deletedAt: row.deleted_at,
      })),
      total,
      page: current,
      pageSize: size,
      nextCursor:
        current * size < total && last
          ? encodeCursor('files:trash', [last.deleted_at, last.id])
          : null,
    };
  },

  async restore(userId: string, id: string, conflict: ConflictMode = 'error'): Promise<string> {
    const row = trashRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('回收站条目不存在');

    const sourceAbs = join(await ensureTrashRoot(userId), row.trash_path);
    const source = await lstat(sourceAbs).catch(() => null);
    if (!source) {
      trashRepo.deleteById(userId, id);
      throw AppError.notFound('回收站文件已丢失');
    }

    const parentRelPath = parentRel(row.original_path);
    // 原目录可能已在删除后不存在，逐级补建后再解析目标（原来的 mkdir 在解析失败时无法执行到）
    await ensureDirChain(userId, parentRelPath);
    let target = await resolveNewTargetRead(userId, row.original_path);
    const exists = await lstat(target.abs).catch(() => null);
    let overwrite = false;

    if (exists) {
      if (conflict === 'error') throw AppError.conflict('原位置已有同名文件');
      if (conflict === 'rename') {
        const name = await uniqueNameIn(dirname(target.abs), row.name);
        target = await resolveNewTargetRead(userId, joinRelRead(parentRelPath, name));
      } else {
        const sourceIsRealDir = source.isDirectory() && !source.isSymbolicLink();
        if (exists.isDirectory() && !sourceIsRealDir) {
          throw AppError.conflict('原位置已有同名文件夹，无法覆盖');
        }
        overwrite = true;
      }
    }

    if (overwrite) revokeFileSharesForPaths(userId, [target.rel]);
    const runMove = (): Promise<void> => movePath(sourceAbs, target.abs);
    if (overwrite) {
      await withOverwrite(target.abs, runMove);
    } else if (source.isFile() && !source.isSymbolicLink()) {
      try {
        await moveFileExclusive(sourceAbs, target.abs);
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
          throw AppError.conflict('原位置已有同名文件');
        }
        throw error;
      }
    } else {
      await runMove();
    }
    trashRepo.deleteById(userId, id);
    bumpFilesRevision(userId);
    return target.rel;
  },

  async purge(userId: string, id: string, context?: TaskContext): Promise<void> {
    const row = trashRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('回收站条目不存在');

    const abs = join(trashRoot(userId), row.trash_path);

    // 记录先删：条目进隔离区后已不可恢复，留着 DB 行只会让人误点"恢复"
    trashRepo.deleteById(userId, id);
    fileRevisionRepo.removeByPathTree(userId, row.original_path);
    fileDraftRepo.removeByPathTree(userId, row.original_path);
    bumpFilesRevision(userId);

    const staged = await stageForDelete(userId, abs, row.name);
    try {
      if (context) {
        // 由任务驱动：有进度上报，值得做一次限时预扫描换百分比
        context.set({ itemsTotal: 1, detail: `正在彻底删除 ${row.name}` });
        await disposeEntries([staged], context);
      } else {
        // 同步接口（DELETE /files/trash/:id）：没人看进度，省掉预扫描直接删
        await deleteTree(staged.abs, {
          signal: new AbortController().signal,
          ctx: taskContext(undefined),
          label: staged.label,
          countBytes: false,
        });
      }
    } finally {
      releaseStaged([staged]);
    }
  },

  /** 批量恢复（任务用）：单项失败不阻断其它项 */
  async restoreMany(
    userId: string,
    ids: string[],
    conflict: ConflictMode = 'rename',
    context?: TaskContext,
  ): Promise<{ restored: string[]; failed: Array<{ id: string; error: string }> }> {
    const ctx = taskContext(context);
    ctx.set({ itemsTotal: ids.length, detail: '正在恢复' });
    const restored: string[] = [];
    const failed: Array<{ id: string; error: string }> = [];

    for (const id of ids) {
      throwIfAborted(ctx.signal);
      try {
        const path = await this.restore(userId, id, conflict);
        restored.push(path);
        ctx.add({ items: 1, detail: `恢复 ${baseName(path)}` });
      } catch (error) {
        failed.push({ id, error: redactPathError(error) });
      }
    }

    return { restored, failed };
  },

  /** 批量彻底删除（任务用）：单项失败不阻断其它项 */
  async purgeMany(
    userId: string,
    ids: string[],
    context?: TaskContext,
  ): Promise<{ purged: string[]; failed: Array<{ id: string; error: string }> }> {
    const ctx = taskContext(context);
    ctx.set({ itemsTotal: ids.length, detail: '正在彻底删除' });
    const purged: string[] = [];
    const failed: Array<{ id: string; error: string }> = [];
    const targets: StagedEntry[] = [];

    try {
      for (const id of ids) {
        throwIfAborted(ctx.signal);
        const row = trashRepo.findOwned(userId, id);
        if (!row) {
          failed.push({ id, error: '回收站条目不存在' });
          continue;
        }

        try {
          const abs = join(trashRoot(userId), row.trash_path);
          targets.push(await stageForDelete(userId, abs, row.name));
          // 记录先删：之后即使进程重启也不会留下"点恢复却说文件已丢失"的行
          trashRepo.deleteById(userId, id);
          fileRevisionRepo.removeByPathTree(userId, row.original_path);
          fileDraftRepo.removeByPathTree(userId, row.original_path);
          purged.push(id);
        } catch (error) {
          failed.push({ id, error: redactPathError(error) });
        }
      }

      bumpFilesRevision(userId);
      if (targets.length > 0) await disposeEntries(targets, ctx);
    } finally {
      releaseStaged(targets);
    }

    return { purged, failed };
  },

  /** 手动清理某个文件的历史版本 */
  clearRevisions(userId: string, rel: string): number {
    return fileRevisionRepo.removeByPath(userId, normalizeRelRead(rel));
  },

  /** 手动清理已不存在文件的历史记录，避免删文件后历史一直占库 */
  async cleanupOrphanRevisions(userId: string): Promise<{ removed: number }> {
    const paths = fileRevisionRepo.listPaths(userId);
    let removed = 0;

    for (const path of paths) {
      try {
        await resolveExisting(userId, path);
      } catch {
        fileRevisionRepo.removeByPath(userId, path);
        fileDraftRepo.remove(userId, path);
        removed += 1;
      }
    }

    return { removed };
  },

  async emptyTrash(userId: string, context?: TaskContext): Promise<void> {
    const root = await ensureTrashRoot(userId);
    const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
    const ctx = taskContext(context);

    // 记录先清空：条目进隔离区后已不可恢复，留着 DB 行只会让人误点"恢复"
    for (const row of trashRepo.listByUser(userId)) {
      fileRevisionRepo.removeByPathTree(userId, row.original_path);
      fileDraftRepo.removeByPathTree(userId, row.original_path);
    }
    trashRepo.deleteAllByUser(userId);
    bumpFilesRevision(userId);

    const targets: StagedEntry[] = [];
    try {
      for (const entry of entries) {
        throwIfAborted(ctx.signal);
        // 隔离区里是别的删除任务正在回收的目录，不能当成回收站条目删掉
        if (entry.name === PURGE_DIR_NAME) continue;
        targets.push(await stageForDelete(userId, join(root, entry.name), entry.name));
      }

      if (targets.length > 0) await disposeEntries(targets, ctx);
    } finally {
      releaseStaged(targets);
    }

    // 清掉取消 / 崩溃留下的隔离区残留；回收站目录本身留着，下次直接复用
    await collectQuarantineGarbage(userId);
    await ensureTrashRoot(userId);
  },

  /** 递归统计目录大小；软链接按条目本身计数，不跟随、不递归 */
  async directorySize(
    userId: string,
    rel: string,
    signal?: AbortSignal,
    context?: TaskContext,
  ): Promise<{ path: string; size: number; files: number; dirs: number }> {
    const start = await describeEntry(userId, rel);
    const abort = signal ?? NEVER_ABORT;
    const ctx = taskContext(context);
    let size = 0;
    let files = 0;
    let dirs = 0;

    // 目标本身是软链接：只算链接自己的大小
    if (start.stat?.isSymbolicLink()) {
      const bytes = Number(start.stat.size);
      return { path: start.rel, size: bytes, files: 1, dirs: 0 };
    }

    const stack = [start.abs];
    const MAX_ENTRIES = 200_000;
    const TIME_BUDGET_MS = 30_000;
    const startedAt = Date.now();
    let visited = 0;

    while (stack.length > 0) {
      throwIfAborted(abort);
      const dir = stack.pop() as string;
      dirs += 1;
      const dirents = await readdir(dir, { withFileTypes: true }).catch(() => []);
      for (const dirent of dirents) {
        throwIfAborted(abort);
        visited += 1;
        if (visited > MAX_ENTRIES || Date.now() - startedAt > TIME_BUDGET_MS) {
          throw AppError.badRequest('目录层级或文件数量过多，无法在限定时间内完成统计');
        }
        const abs = join(dir, dirent.name);
        const info = await lstat(abs).catch(() => null);
        if (!info) continue;
        if (info.isSymbolicLink()) {
          // 链接当普通文件：计链接自身大小，不进入目标
          const bytes = Number(info.size);
          size += bytes;
          files += 1;
          ctx.add({ files: 1, bytes, detail: dirent.name });
        } else if (info.isDirectory()) {
          stack.push(abs);
        } else if (info.isFile()) {
          const bytes = Number(info.size);
          size += bytes;
          files += 1;
          ctx.add({ files: 1, bytes, detail: dirent.name });
        }
      }
    }

    return { path: start.rel, size, files, dirs };
  },

  /** 修改权限；符号链接本身不改（避免影响根目录外的目标） */
  async setMode(
    userId: string,
    rels: string[],
    mode: string,
    recursive: boolean,
    context?: TaskContext,
  ): Promise<{ count: number }> {
    if (!/^[0-7]{3}$/.test(mode)) throw AppError.badRequest('权限必须是三位八进制数字');
    const bits = Number.parseInt(mode, 8);
    const ctx = taskContext(context);
    const abort = ctx.signal;
    let count = 0;

    async function apply(abs: string): Promise<void> {
      throwIfAborted(abort);
      const info = await lstat(abs).catch(() => null);
      if (!info) return;
      if (!info.isSymbolicLink()) {
        await chmod(abs, bits);
        count += 1;
        ctx.add({ files: 1, detail: `正在设置权限：${basename(abs)}` });
      }
      if (recursive && info.isDirectory()) {
        const dirents = await readdir(abs, { withFileTypes: true }).catch(() => []);
        for (const dirent of dirents) {
          if (dirent.isSymbolicLink()) continue;
          await apply(join(abs, dirent.name));
        }
      }
    }

    for (const rel of rels) {
      throwIfAborted(abort);
      const resolved = await resolveExisting(userId, rel);
      await apply(resolved.abs);
    }

    if (count > 0) bumpFilesRevision(userId);
    return { count };
  },

  /** 修改所属用户/组；admin 专用，符号链接用 lchown 只改链接本身 */
  async setOwner(
    userId: string,
    rels: string[],
    uid: number,
    gid: number,
    recursive: boolean,
    context?: TaskContext,
  ): Promise<{ count: number }> {
    const ctx = taskContext(context);
    const abort = ctx.signal;
    let count = 0;

    const owned = async (abs: string): Promise<void> => {
      try {
        await lchown(abs, uid, gid);
      } catch (error) {
        const code = (error as NodeJS.ErrnoException).code;
        if (code === 'ENOSYS' || code === 'ENOTSUP' || code === 'EPERM' || code === 'EINVAL') {
          throw AppError.badRequest('当前系统或运行权限不支持修改所属用户');
        }
        throw error;
      }
      count += 1;
      ctx.add({ files: 1, detail: `正在设置所属用户：${basename(abs)}` });
    };

    async function apply(abs: string): Promise<void> {
      throwIfAborted(abort);
      const info = await lstat(abs).catch(() => null);
      if (!info) return;
      await owned(abs);
      if (recursive && info.isDirectory()) {
        const dirents = await readdir(abs, { withFileTypes: true }).catch(() => []);
        for (const dirent of dirents) {
          await apply(join(abs, dirent.name));
        }
      }
    }

    for (const rel of rels) {
      throwIfAborted(abort);
      const resolved = await resolveExisting(userId, rel);
      await apply(resolved.abs);
    }

    if (count > 0) bumpFilesRevision(userId);
    return { count };
  },

  /** 断点续传完成：把上传会话的临时文件原子移动到目标目录 */
  async finishUpload(
    userId: string,
    destRel: string,
    filename: string,
    tempAbs: string,
    conflict: UploadConflictMode = 'rename',
    context?: TaskContext,
  ): Promise<FileEntry> {
    const ctx = taskContext(context);
    throwIfAborted(ctx.signal);
    assertValidName(filename);
    const dest = await resolveExistingDir(userId, destRel);
    assertCanCreateAt(dest.rel, filename);

    let name = filename;
    let targetRel = joinRel(dest.rel, name);
    let target = await resolveNewTarget(userId, targetRel);
    const exists = await lstat(target.abs).catch(() => null);
    let overwrite = false;

    if (exists) {
      if (conflict === 'error') {
        throw AppError.conflict(`同名文件已存在：${name}`);
      }
      if (conflict === 'skip') {
        await rm(tempAbs, { force: true }).catch(() => undefined);
        const existing = await describeEntry(userId, targetRel);
        const entry = await toEntry(existing, name);
        if (!entry) throw AppError.conflict(`同名文件已存在：${name}`);
        return { ...entry, wasSkipped: true };
      }
      if (conflict === 'rename') {
        name = await uniqueNameIn(dest.abs, name);
        targetRel = joinRel(dest.rel, name);
        target = await resolveNewTarget(userId, targetRel);
      } else {
        if (exists.isDirectory()) throw AppError.conflict('同名文件夹已存在，无法覆盖');
        revokeFileSharesForPaths(userId, [targetRel]);
        overwrite = true;
      }
    }

    const moveIntoPlace = (): Promise<void> =>
      movePath(tempAbs, target.abs, {
        // 跨设备时复制过程带进度、可取消
        copy: (from, to) => copyPath(from, to, ctx, name),
      });
    if (overwrite) {
      await withOverwrite(target.abs, moveIntoPlace);
    } else {
      try {
        // 不存在目标时也必须独占落位，避免并发上传/重命名互相覆盖
        await moveFileExclusive(tempAbs, target.abs, (from, to) =>
          copyPath(from, to, ctx, name, true),
        );
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
          throw AppError.conflict(`同名文件已存在：${name}`);
        }
        throw error;
      }
    }
    bumpFilesRevision(userId);

    const saved = await describeEntry(userId, targetRel);
    const entry = await toEntry(saved, name);
    if (!entry) throw new Error('保存上传文件失败');
    return entry;
  },

  /**
   * 秒传：文件库已有相同内容时，把 blob 复制到目标目录。
   * 只复制、不移动，库里的 blob 必须保留。
   * 超过 COPY_ASYNC_BYTES 的文件改为后台复制，立即返回 pending 占位。
   */
  async copyFromBlob(
    userId: string,
    destRel: string,
    filename: string,
    sourceAbs: string,
    conflict: UploadConflictMode = 'rename',
    strictName = true,
  ): Promise<FileEntry | PendingFileCopy> {
    const prepared = await prepareCopyTarget(userId, destRel, filename, conflict, strictName);
    if (prepared.skipped) return prepared.skipped;

    const size = Number((await stat(sourceAbs)).size);
    if (size >= COPY_ASYNC_BYTES) {
      return {
        pending: true,
        path: prepared.destRel,
        name: prepared.name,
        size,
        job: runBlobCopy(userId, sourceAbs, prepared),
      };
    }

    return runBlobCopy(userId, sourceAbs, prepared);
  },

  /** 把另一个用户的分享文件/目录保存到当前用户文件库 */
  async saveSharedPath(
    destUserId: string,
    sourceUserId: string,
    sourceRel: string,
    destRel = '/',
    context?: TaskContext,
    sourceGuard?: (resolved: ResolvedPath) => void,
  ): Promise<{ kind: 'file' | 'dir'; path: string; name: string }> {
    const ctx = taskContext(context);
    const resolved = await resolveExisting(sourceUserId, sourceRel);
    sourceGuard?.(resolved);
    if (!resolved.targetStat) throw AppError.notFound('分享的路径不存在');

    if (resolved.targetStat.isFile()) {
      const name = baseName(resolved.rel);
      const result = await this.copyFromBlob(
        destUserId,
        destRel,
        name,
        resolved.real,
        'rename',
        false,
      );
      const entry = 'pending' in result ? await result.job : result;
      ctx.add({ files: 1, bytes: entry.size, detail: `保存 ${entry.name}` });
      return { kind: 'file', path: entry.path, name: entry.name };
    }

    if (!resolved.targetStat.isDirectory()) {
      throw AppError.badRequest('分享路径不是普通文件或目录');
    }

    const base = baseName(resolved.rel) || '分享文件夹';
    let targetName = base;
    for (let index = 2; index < 1000; index += 1) {
      if ((await this.existingNames(destUserId, destRel, [targetName])).length === 0) break;
      targetName = `${base} (${index})`;
    }
    const root = await this.createDir(destUserId, destRel, targetName, false);

    const copyDirectory = async (
      sourceAbs: string,
      targetParent: string,
      topLevel = false,
    ): Promise<void> => {
      throwIfAborted(ctx.signal);
      const dirents = await readdir(sourceAbs, { withFileTypes: true });
      for (const dirent of dirents) {
        throwIfAborted(ctx.signal);
        if (dirent.isSymbolicLink()) continue;
        // 顶层跳过系统目录（配置、回收站），避免历史根目录分享把数据库/配置复制给接收方
        if (topLevel && isReservedName(dirent.name)) continue;
        const childAbs = join(sourceAbs, dirent.name);
        if (dirent.isDirectory()) {
          const child = await this.createDir(destUserId, targetParent, dirent.name, false);
          await copyDirectory(childAbs, child.path);
          continue;
        }
        if (!dirent.isFile()) continue;
        const result = await this.copyFromBlob(
          destUserId,
          targetParent,
          dirent.name,
          childAbs,
          'error',
          false,
        );
        const entry = 'pending' in result ? await result.job : result;
        ctx.add({ files: 1, bytes: entry.size, detail: `保存 ${entry.name}` });
      }
    };

    await copyDirectory(resolved.real, root.path, true);
    return { kind: 'dir', path: root.path, name: root.name };
  },
};

/** 供下载路由使用：返回真实绝对路径和名称 */
export async function resolveDownload(userId: string, rel: string) {
  const resolved = await resolveExisting(userId, rel);
  if (!resolved.targetStat?.isFile()) throw AppError.badRequest('不是文件');
  return { abs: resolved.real, name: basename(resolved.rel), rel: resolved.rel };
}
