import { lstat, mkdir, readdir, rename, rm, rmdir, unlink } from 'node:fs/promises';
import { join, relative, sep } from 'node:path';

import { userRepo } from '../../db/repos/user.repo.js';
import { mapLimit } from '../../utils/async.js';
import { ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';
import { trashRoot } from './paths.js';

/**
 * 删除流水线。
 *
 * 直接 `rm(path, { recursive: true })` 的问题：
 * - 整棵子树是一次不可中断的调用，任务里只能看到"1 项"，取消也要等它跑完；
 * - 目录不统计文件数 / 字节数，进度条无从计算。
 *
 * 这里改成"先隔离改名、再限时预扫描、最后后序遍历删除"：
 * - 隔离改名让条目立刻从原位置消失，用户不用盯着一个已经不存在的东西；
 * - 预扫描有硬预算（2 万条 / 1.2 秒），扫得完才给百分比，扫不完就退化成
 *   "边删边数"的不确定进度，绝不为进度多付一遍完整遍历；
 * - 逐文件 unlink 本来就是 `rm -r` 内部要做的事，自己走一遍几乎不增加系统调用，
 *   却能拿到实时计数、真实释放字节，并让取消真正生效。
 */

/** 隔离区目录名：位于 .h_trash 内，用户不可见（.h_trash 本身禁止直接访问） */
export const PURGE_DIR_NAME = '.purge';

/** 预扫描预算：整个任务共享，避免多选时每个条目都扫满一次 */
const SCAN_MAX_ENTRIES = 20_000;
const SCAN_BUDGET_MS = 1_200;
/** unlink 并发：libuv 默认线程池是 4，8 路足够吃满又不会一次打开太多句柄 */
const UNLINK_CONCURRENCY = 8;
/** 每删除多少个文件才刷新一次 detail，减少字符串分配 */
const DETAIL_EVERY = 64;

export interface ScanBudget {
  entries: number;
  deadline: number;
}

export interface EntrySize {
  files: number;
  bytes: number;
  /** 是否在预算内扫完；false 表示这个条目拿不到准确总数 */
  complete: boolean;
}

export interface DisposeFailure {
  path: string;
  error: string;
}

export interface DisposeStats {
  files: number;
  bytes: number;
  dirs: number;
  failed: DisposeFailure[];
}

export interface DisposeResult extends DisposeStats {
  /** 是否拿到了完整总数（决定前端能否画百分比） */
  measured: boolean;
}

export function createScanBudget(): ScanBudget {
  return { entries: 0, deadline: Date.now() + SCAN_BUDGET_MS };
}

function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

/* ------------------------------ 隔离区 ------------------------------ */

/**
 * 正在删除的隔离路径。
 *
 * 同一个用户可能同时跑多个删除任务，机会式 GC 不能把别的任务刚改名进去的
 * 目录当成残留删掉（那样会算错进度，也不会真的出问题，但没必要）。
 */
const activeQuarantine = new Set<string>();

export interface StagedEntry {
  /** 实际要删除的绝对路径（改名成功时在隔离区里） */
  abs: string;
  /** 展示名，用删除前的原名 */
  label: string;
  /** 删除结束后释放隔离标记 */
  release(): void;
}

/**
 * 把真实目录改名进隔离区。
 *
 * 只尝试 `rename`：同一文件系统内是原子的，源位置立刻消失。
 * 跨挂载点（EXDEV）时不能退回 `movePath`——那会先把整棵树复制一遍再删，
 * 对删除来说是纯粹的浪费，这里直接返回原路径、原地删除。
 */
async function quarantinePath(userId: string, abs: string): Promise<string | null> {
  const root = join(trashRoot(userId), PURGE_DIR_NAME);
  try {
    await mkdir(root, { recursive: true });
    const target = join(root, ulid());
    await rename(abs, target);
    return target;
  } catch {
    return null;
  }
}

/** 给待删除条目做隔离改名：目录才值得改名，单文件直接删更省事 */
export async function stageForDelete(
  userId: string,
  abs: string,
  label: string,
): Promise<StagedEntry> {
  const info = await lstat(abs).catch(() => null);
  const isRealDir = Boolean(info?.isDirectory() && !info.isSymbolicLink());

  if (!isRealDir) return { abs, label, release: () => undefined };

  const moved = await quarantinePath(userId, abs);
  if (!moved) return { abs, label, release: () => undefined };

  activeQuarantine.add(moved);
  return {
    abs: moved,
    label,
    release: () => activeQuarantine.delete(moved),
  };
}

/** 释放隔离租约（幂等）：取消 / 中途失败时也要放开，交给机会式 GC */
export function releaseStaged(targets: StagedEntry[]): void {
  for (const target of targets) target.release();
}

/**
 * 清理隔离区残留（取消 / 崩溃 / 改名后进程退出）。
 *
 * 只在启动时和"清空回收站"这类时机顺手做，不额外起定时器。
 */
export async function collectQuarantineGarbage(userId: string): Promise<void> {
  const root = join(trashRoot(userId), PURGE_DIR_NAME);
  const entries = await readdir(root).catch(() => []);
  const stale = entries.filter((name) => !activeQuarantine.has(join(root, name)));
  if (stale.length === 0) return;

  await mapLimit(stale, 2, async (name) => {
    await rm(join(root, name), { recursive: true, force: true }).catch(() => undefined);
  });
  logger.debug({ userId, removed: stale.length }, '已清理删除隔离区残留');
}

/** 启动时清理所有用户的隔离区残留 */ export async function collectAllQuarantineGarbage(): Promise<void> {
  let users: Array<{ id: string }> = [];
  try {
    users = userRepo.listActive();
  } catch (error) {
    logger.warn({ err: error }, '隔离区清理跳过：用户列表读取失败');
    return;
  }

  for (const user of users) {
    await collectQuarantineGarbage(user.id).catch(() => undefined);
  }
}

/* ------------------------------ 预扫描 ------------------------------ */

/**
 * 统计条目里有多少文件、多少字节。
 *
 * 只读目录项类型（readdir withFileTypes），普通文件才额外 stat 一次拿大小；
 * 软链接按条目本身计 0 字节，不跟随。超出预算立刻返回 incomplete。
 */
export async function measureEntry(
  abs: string,
  signal: AbortSignal,
  budget: ScanBudget,
): Promise<EntrySize> {
  throwIfAborted(signal);

  const info = await lstat(abs).catch(() => null);
  if (!info) return { files: 0, bytes: 0, complete: true };
  if (!info.isDirectory() || info.isSymbolicLink()) {
    return { files: 1, bytes: info.isFile() ? Number(info.size) : 0, complete: true };
  }

  let files = 0;
  let bytes = 0;
  const stack = [abs];

  while (stack.length > 0) {
    throwIfAborted(signal);
    const dir = stack.pop() as string;
    const dirents = await readdir(dir, { withFileTypes: true }).catch(() => []);

    for (const dirent of dirents) {
      budget.entries += 1;
      if (budget.entries > SCAN_MAX_ENTRIES || Date.now() > budget.deadline) {
        return { files, bytes, complete: false };
      }

      const child = join(dir, dirent.name);
      if (dirent.isDirectory()) {
        stack.push(child);
        continue;
      }

      files += 1;
      if (!dirent.isFile()) continue;

      const childInfo = await lstat(child).catch(() => null);
      if (childInfo) bytes += Number(childInfo.size);
    }
  }

  return { files, bytes, complete: true };
}

/* ------------------------------ 删除 ------------------------------ */

export interface DeleteTreeOptions {
  signal: AbortSignal;
  ctx: TaskContext;
  /** 展示名（删除前的原名），用于 detail */
  label: string;
  /** 是否统计释放字节：需要每个文件一次 stat，只在树不大时开启 */
  countBytes: boolean;
}

interface Frame {
  path: string;
  /** 已经展开并删完子项，回来只是为了 rmdir 自己 */
  expanded: boolean;
  /** 由父目录的 dirent 判定，省掉每个条目一次 lstat */
  isDir: boolean;
}

/**
 * 后序遍历删除一个条目（文件或整棵目录）。
 *
 * 用显式栈而不是递归：深目录不会爆栈。目录先删完自己的文件，再等子目录处理完，
 * 最后 rmdir 自己；软链接只删链接本身，绝不跟随。
 *
 * 是否为目录由父层的 `readdir(withFileTypes)` 给出，不再逐个 `lstat`——这正是
 * `rm -r` 内部本来就要做的事，自走一遍几乎不多花系统调用。
 */
export async function deleteTree(abs: string, options: DeleteTreeOptions): Promise<DisposeStats> {
  const { signal, ctx, label, countBytes } = options;
  const stats: DisposeStats = { files: 0, bytes: 0, dirs: 0, failed: [] };
  let pendingDetail = 0;

  /** 相对根的路径，用于 detail 里的 `目录/子目录/文件` 展示 */
  const display = (path: string): string => {
    const rel = relative(abs, path).split(sep).join('/');
    return rel ? `${label}/${rel}` : label;
  };
  // 失败信息面向用户，不能带出服务器上的绝对路径
  const safeMessage = (error: unknown): string => messageOf(error).split(abs).join(label);

  const record = (bytes: number, path: string): void => {
    stats.files += 1;
    stats.bytes += bytes;
    ctx.add({ files: 1, bytes });

    pendingDetail += 1;
    if (pendingDetail >= DETAIL_EVERY) {
      pendingDetail = 0;
      ctx.set({ detail: `删除 ${display(path)}`.slice(0, 200) });
    }
  };

  const removeFile = async (path: string): Promise<void> => {
    throwIfAborted(signal);

    let bytes = 0;
    if (countBytes) {
      const info = await lstat(path).catch(() => null);
      bytes = info?.isFile() ? Number(info.size) : 0;
    }

    try {
      await unlink(path);
    } catch (error) {
      const code = (error as NodeJS.ErrnoException).code;
      if (code === 'ENOENT') return;
      // Windows 只读属性 / 特殊挂载会拒绝 unlink：交给 rm 兜底
      if (code !== 'EPERM' && code !== 'EBUSY' && code !== 'EISDIR') {
        stats.failed.push({ path: display(path), error: safeMessage(error) });
        return;
      }
      try {
        await rm(path, { recursive: true, force: true });
      } catch (fallback) {
        stats.failed.push({ path: display(path), error: safeMessage(fallback) });
        return;
      }
    }

    record(bytes, path);
  };

  const rootInfo = await lstat(abs).catch(() => null);
  if (!rootInfo) return stats;

  const stack: Frame[] = [
    { path: abs, expanded: false, isDir: rootInfo.isDirectory() && !rootInfo.isSymbolicLink() },
  ];

  while (stack.length > 0) {
    throwIfAborted(signal);
    const frame = stack.pop() as Frame;

    if (!frame.isDir) {
      await removeFile(frame.path);
      continue;
    }

    if (frame.expanded) {
      try {
        await rmdir(frame.path);
      } catch {
        // 子项删除失败（权限 / 被占用）时整目录兜底，至少不留半棵死树
        await rm(frame.path, { recursive: true, force: true }).catch((error) => {
          stats.failed.push({ path: display(frame.path), error: safeMessage(error) });
        });
      }
      stats.dirs += 1;
      continue;
    }

    const dirents = await readdir(frame.path, { withFileTypes: true }).catch(() => []);
    const files: string[] = [];
    const dirs: Frame[] = [];

    for (const dirent of dirents) {
      const child = join(frame.path, dirent.name);
      // 指向目录的软链接按普通条目处理：只删链接本身
      if (dirent.isDirectory()) dirs.push({ path: child, expanded: false, isDir: true });
      else files.push(child);
    }

    // 同一层文件并发删，目录留给下一轮后序遍历
    await mapLimit(files, UNLINK_CONCURRENCY, removeFile);

    stack.push({ path: frame.path, expanded: true, isDir: true });
    for (const dir of dirs) stack.push(dir);
  }

  return stats;
}

/**
 * 删除一批已隔离的条目：先量后删。
 *
 * 量得完 → filesTotal / bytesTotal 给前端算百分比；
 * 量不完 → 只累加已删数量，进度条退化成不确定态。
 */
export async function disposeEntries(
  targets: StagedEntry[],
  ctx: TaskContext,
): Promise<DisposeResult> {
  const result: DisposeResult = { measured: true, files: 0, bytes: 0, dirs: 0, failed: [] };

  try {
    const budget = createScanBudget();
    const sizes: EntrySize[] = [];
    for (const target of targets) {
      throwIfAborted(ctx.signal);
      const size = await measureEntry(target.abs, ctx.signal, budget);
      sizes.push(size);
      if (!size.complete) result.measured = false;
    }

    if (result.measured && targets.length > 0) {
      ctx.set({
        filesTotal: sizes.reduce((sum, size) => sum + size.files, 0),
        bytesTotal: sizes.reduce((sum, size) => sum + size.bytes, 0),
      });
    }

    for (const target of targets) {
      throwIfAborted(ctx.signal);
      ctx.set({ detail: `正在删除 ${target.label}` });

      const stats = await deleteTree(target.abs, {
        signal: ctx.signal,
        ctx,
        label: target.label,
        // 树太大时不再为每个文件多付一次 stat：文件数照常实时上报
        countBytes: result.measured,
      });

      result.files += stats.files;
      result.bytes += stats.bytes;
      result.dirs += stats.dirs;
      result.failed.push(...stats.failed);
      ctx.add({ items: 1, detail: `已删除 ${target.label}` });
    }
  } finally {
    for (const target of targets) target.release();
  }

  return result;
}
