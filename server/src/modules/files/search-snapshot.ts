import { lstat, readdir } from 'node:fs/promises';
import { join } from 'node:path';

import { getConfig } from '../../config/index.js';
import { mapLimit } from '../../utils/async.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import {
  getTask,
  startTask,
  throwIfAborted,
  type TaskContext,
  type TaskView,
} from '../tasks/service.js';
import { describeEntry, isReservedName, joinRelRead, resolveExistingDir } from './paths.js';
import { getFilesRevision } from './revision.js';
import { toEntry, type FileEntry, type FileSortDir, type FileSortKey } from './service.js';

/** 快照里只保存搜索和排序需要的轻量字段，页面返回时再水合成 FileEntry */
interface SearchSnapshotRow {
  name: string;
  path: string;
  kind: 'file' | 'dir';
  size: number;
  mtime: number;
  ctime: number;
  isSymlink: boolean;
}

interface SearchSnapshot {
  id: string;
  userId: string;
  root: string;
  deep: boolean;
  revision: number;
  builtAt: number;
  expiresAt: number;
  rows: SearchSnapshotRow[];
  truncated: boolean;
}

export interface SearchSnapshotInfo {
  id: string;
  builtAt: number;
  total: number;
  truncated: boolean;
  /** 构建后用户文件又发生了变化 */
  stale: boolean;
}

export interface SearchPageResult {
  items: FileEntry[];
  total: number;
  offset: number;
  limit: number;
  hasMore: boolean;
  snapshot: SearchSnapshotInfo;
}

export interface SearchScanResult {
  snapshot?: SearchSnapshotInfo;
  task?: TaskView;
}

const snapshots = new Map<string, SearchSnapshot>();
const snapshotIdsByKey = new Map<string, string>();
const inflight = new Map<string, string>();

const MAX_PAGE_SIZE = 500;
const DIR_BATCH = 8;
const ENTRY_CONCURRENCY = 32;
/** 所有用户快照的总行数预算，避免多个大目录扫描同时占满内存 */
const MAX_GLOBAL_SNAPSHOT_ROWS = 1_000_000;

function snapshotTtlMs(): number {
  return getConfig().limits.files.searchSnapshotTtlSec * 1000;
}

function snapshotKey(userId: string, root: string, deep: boolean, revision: number): string {
  return `${userId}\u0000${root}\u0000${deep ? 1 : 0}\u0000${revision}`;
}

function snapshotInfo(snapshot: SearchSnapshot): SearchSnapshotInfo {
  return {
    id: snapshot.id,
    builtAt: snapshot.builtAt,
    total: snapshot.rows.length,
    truncated: snapshot.truncated,
    stale: snapshot.revision !== getFilesRevision(snapshot.userId),
  };
}

function removeSnapshot(snapshot: SearchSnapshot): void {
  snapshots.delete(snapshot.id);
  const key = snapshotKey(snapshot.userId, snapshot.root, snapshot.deep, snapshot.revision);
  if (snapshotIdsByKey.get(key) === snapshot.id) snapshotIdsByKey.delete(key);
}

function pruneSnapshots(incomingRows = 0): void {
  const now = Date.now();
  for (const snapshot of [...snapshots.values()]) {
    if (snapshot.expiresAt <= now) removeSnapshot(snapshot);
  }

  const limit = getConfig().limits.files.searchSnapshotsPerUser;
  const byUser = new Map<string, SearchSnapshot[]>();
  for (const snapshot of snapshots.values()) {
    const list = byUser.get(snapshot.userId) ?? [];
    list.push(snapshot);
    byUser.set(snapshot.userId, list);
  }
  for (const list of byUser.values()) {
    list.sort((a, b) => a.builtAt - b.builtAt);
    while (list.length > limit) {
      const oldest = list.shift();
      if (!oldest) break;
      removeSnapshot(oldest);
    }
  }

  // 再按全局行数预算淘汰最旧快照；单次特别大的快照本身仍会保留
  let totalRows = 0;
  for (const snapshot of snapshots.values()) totalRows += snapshot.rows.length;
  if (totalRows + incomingRows <= MAX_GLOBAL_SNAPSHOT_ROWS) return;
  const oldestFirst = [...snapshots.values()].sort((a, b) => a.builtAt - b.builtAt);
  for (const snapshot of oldestFirst) {
    if (totalRows + incomingRows <= MAX_GLOBAL_SNAPSHOT_ROWS) break;
    removeSnapshot(snapshot);
    totalRows -= snapshot.rows.length;
  }
}

function storeSnapshot(snapshot: SearchSnapshot): void {
  const key = snapshotKey(snapshot.userId, snapshot.root, snapshot.deep, snapshot.revision);
  const oldId = snapshotIdsByKey.get(key);
  if (oldId && oldId !== snapshot.id) {
    const old = snapshots.get(oldId);
    if (old) removeSnapshot(old);
  }
  pruneSnapshots(snapshot.rows.length);
  snapshots.set(snapshot.id, snapshot);
  snapshotIdsByKey.set(key, snapshot.id);
  pruneSnapshots();
}

function findSnapshot(
  userId: string,
  root: string,
  deep: boolean,
  revision: number,
): SearchSnapshot | null {
  const key = snapshotKey(userId, root, deep, revision);
  const id = snapshotIdsByKey.get(key);
  if (!id) return null;
  const snapshot = snapshots.get(id);
  if (!snapshot) {
    snapshotIdsByKey.delete(key);
    return null;
  }
  if (snapshot.expiresAt <= Date.now()) {
    removeSnapshot(snapshot);
    return null;
  }
  return snapshot;
}

function getSnapshot(userId: string, id: string): SearchSnapshot {
  const snapshot = snapshots.get(id);
  if (!snapshot || snapshot.userId !== userId) {
    throw new AppError('SEARCH_SNAPSHOT_NOT_FOUND', '搜索快照不存在', 404);
  }
  if (snapshot.expiresAt <= Date.now()) {
    removeSnapshot(snapshot);
    throw new AppError('SEARCH_SNAPSHOT_EXPIRED', '搜索结果已过期', 410, '请重新搜索');
  }
  // 翻页期间持续续期，避免翻到一半快照被回收
  snapshot.expiresAt = Date.now() + snapshotTtlMs();
  return snapshot;
}

function compareRowsForBuild(a: SearchSnapshotRow, b: SearchSnapshotRow): number {
  if (a.kind !== b.kind) return a.kind === 'dir' ? -1 : 1;
  return a.name.localeCompare(b.name, 'zh-CN');
}

function compareRowsForSort(
  a: SearchSnapshotRow,
  b: SearchSnapshotRow,
  sort: FileSortKey,
  dir: FileSortDir,
): number {
  const sign = dir === 'desc' ? -1 : 1;
  if (a.kind !== b.kind) return (a.kind === 'dir' ? -1 : 1) * sign;

  let result = 0;
  if (sort === 'name') result = a.name.localeCompare(b.name, 'zh-CN');
  else if (sort === 'size') result = a.size - b.size;
  else if (sort === 'ctime') result = a.ctime - b.ctime;
  else result = a.mtime - b.mtime;

  if (result === 0) result = a.name.localeCompare(b.name, 'zh-CN');
  return result * sign;
}

/**
 * 扫描用户选定的目录，生成与关键词无关的目录树快照。
 * 不按名字跳过任何目录，只保留「不进入符号链接」和根目录保留名这两个安全约束。
 */
export async function buildSearchSnapshot(
  userId: string,
  root: string,
  deep: boolean,
  revision: number,
  signal: AbortSignal,
  context?: TaskContext,
): Promise<SearchSnapshot> {
  const start = await resolveExistingDir(userId, root);
  const limits = getConfig().limits.files;
  const maxEntries = limits.searchEntries > 0 ? limits.searchEntries : Number.POSITIVE_INFINITY;
  const maxDepth = limits.searchDepth > 0 ? limits.searchDepth : Number.POSITIVE_INFINITY;
  const rows: SearchSnapshotRow[] = [];
  let truncated = false;
  const frontier: Array<{ abs: string; rel: string; depth: number }> = [
    { abs: start.abs, rel: start.rel, depth: 0 },
  ];

  while (frontier.length > 0 && !truncated) {
    throwIfAborted(signal);
    const batch = frontier.splice(0, DIR_BATCH);

    const dirResults = await mapLimit(batch, DIR_BATCH, async (dir) => {
      const dirents = await readdir(dir.abs, { withFileTypes: true }).catch(() => []);
      const entries = await mapLimit(dirents, ENTRY_CONCURRENCY, async (dirent) => {
        if (signal.aborted) return null;
        if (dir.rel === '/' && isReservedName(dirent.name)) return null;

        let childRel: string;
        try {
          childRel = joinRelRead(dir.rel, dirent.name);
        } catch {
          return null;
        }

        const abs = join(dir.abs, dirent.name);
        const info = await lstat(abs).catch(() => null);
        if (!info) return null;

        const isSymlink = info.isSymbolicLink();
        const isDir = info.isDirectory() && !isSymlink;
        const row: SearchSnapshotRow = {
          name: dirent.name,
          path: childRel,
          kind: isDir ? 'dir' : 'file',
          size: isDir ? 0 : Number(info.size),
          mtime: Number(info.mtimeMs),
          ctime: Number(info.ctimeMs),
          isSymlink,
        };

        return {
          row,
          recurse: isDir && deep && dir.depth < maxDepth,
          abs,
          rel: childRel,
          depth: dir.depth + 1,
        };
      });

      return entries.filter((entry): entry is NonNullable<typeof entry> => entry !== null);
    });

    for (const entries of dirResults) {
      throwIfAborted(signal);
      for (const entry of entries) {
        if (rows.length >= maxEntries) {
          truncated = true;
          break;
        }
        rows.push(entry.row);
        if (entry.recurse) {
          frontier.push({ abs: entry.abs, rel: entry.rel, depth: entry.depth });
        }
      }
      context?.add({
        files: entries.length,
        detail: `正在扫描 ${root === '/' ? '根目录' : root}`,
      });
      if (truncated) break;
    }
  }

  rows.sort(compareRowsForBuild);
  const now = Date.now();
  return {
    id: ulid(),
    userId,
    root: start.rel,
    deep,
    revision,
    builtAt: now,
    expiresAt: now + snapshotTtlMs(),
    rows,
    truncated,
  };
}

/** 命中缓存直接返回，否则启动一个可取消的后台扫描任务 */
export async function startSearchScan(
  userId: string,
  path: string,
  deep: boolean,
  force = false,
): Promise<SearchScanResult> {
  const start = await resolveExistingDir(userId, path);
  const root = start.rel;
  const revision = getFilesRevision(userId);

  if (!force) {
    const cached = findSnapshot(userId, root, deep, revision);
    if (cached) return { snapshot: snapshotInfo(cached) };
  }

  const key = snapshotKey(userId, root, deep, revision);
  const existingId = inflight.get(key);
  if (existingId) {
    const current = getTask(userId, existingId);
    if (current && (current.status === 'queued' || current.status === 'running')) {
      return { task: current };
    }
    inflight.delete(key);
  }

  let taskId = '';
  const task = startTask(
    userId,
    {
      app: 'files',
      type: 'search-scan',
      title: `搜索 ${root === '/' ? '根目录' : root}`,
      ephemeral: true,
    },
    async (context) => {
      try {
        const snapshot = await buildSearchSnapshot(
          userId,
          root,
          deep,
          revision,
          context.signal,
          context,
        );
        storeSnapshot(snapshot);
        return {
          snapshotId: snapshot.id,
          total: snapshot.rows.length,
          truncated: snapshot.truncated,
          builtAt: snapshot.builtAt,
        };
      } finally {
        if (inflight.get(key) === taskId) inflight.delete(key);
      }
    },
  );

  taskId = task.id;
  inflight.set(key, taskId);
  return { task };
}

/** 在快照上过滤、排序、分页；items 只对当前页做完整元数据水合 */
export async function querySearchSnapshot(
  userId: string,
  snapshotId: string,
  options: {
    q: string;
    offset: number;
    limit: number;
    sort: FileSortKey;
    dir: FileSortDir;
    showHidden: boolean;
  },
): Promise<SearchPageResult> {
  const snapshot = getSnapshot(userId, snapshotId);
  const needle = options.q.trim().toLowerCase();
  if (!needle) {
    throw AppError.badRequest('搜索关键词不能为空');
  }

  const filtered = snapshot.rows.filter((row) => {
    if (!options.showHidden && row.name.startsWith('.')) return false;
    return row.name.toLowerCase().includes(needle);
  });

  const sorted =
    options.sort === 'name' && options.dir === 'asc'
      ? filtered
      : [...filtered].sort((a, b) => compareRowsForSort(a, b, options.sort, options.dir));

  const offset = Math.max(0, Math.trunc(options.offset));
  const limit = Math.min(MAX_PAGE_SIZE, Math.max(1, Math.trunc(options.limit)));
  const pageRows = sorted.slice(offset, offset + limit);

  const items = (
    await mapLimit(pageRows, 16, async (row) => {
      const resolved = await describeEntry(userId, row.path).catch(() => null);
      if (!resolved) return null;
      // 自定义链接仍按条目本身展示；真实目录用 follow=true 才能得到 kind='dir'
      return toEntry(resolved, row.name, !row.isSymlink);
    })
  ).filter((entry): entry is FileEntry => entry !== null);

  return {
    items,
    total: sorted.length,
    offset,
    limit,
    hasMore: offset + pageRows.length < sorted.length,
    snapshot: snapshotInfo(snapshot),
  };
}
