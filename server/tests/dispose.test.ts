import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import type { TaskCancelled, TaskContext } from '../src/modules/tasks/service.js';

type DisposeModule = typeof import('../src/modules/files/dispose.js');

let dataDir: string;
let dispose: DisposeModule;
let TaskCancelledError: new () => TaskCancelled;

/** 只做计数、不做断言的假任务上下文；abortAfter 用来模拟中途取消 */
function fakeContext(controller: AbortController, abortAfter = -1): TaskContext {
  let files = 0;
  return {
    signal: controller.signal,
    set: () => undefined,
    add(update) {
      files += update.files ?? 0;
      if (abortAfter >= 0 && files >= abortAfter) controller.abort();
    },
  };
}

/** 建一棵 a/ (a.txt + b/ (b.txt + c.txt)) 的小树 */
function buildTree(root: string): void {
  mkdirSync(join(root, 'a', 'b'), { recursive: true });
  writeFileSync(join(root, 'a', 'a.txt'), 'aaaa');
  writeFileSync(join(root, 'a', 'b', 'b.txt'), 'bbbbbb');
  writeFileSync(join(root, 'a', 'b', 'c.txt'), 'cc');
}

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-dispose-'));
  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.LOG_LEVEL = 'silent';

  dispose = await import('../src/modules/files/dispose.js');
  const tasks = await import('../src/modules/tasks/service.js');
  TaskCancelledError = tasks.TaskCancelled;
  // 隔离区路径要查用户表（判断是否超级管理员），先把库建起来
  const { initDatabase } = await import('../src/db/index.js');
  await initDatabase();
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('删除流水线', () => {
  it('预扫描得出文件数和字节数', async () => {
    const root = join(dataDir, 'measure');
    rmSync(root, { recursive: true, force: true });
    buildTree(root);

    const size = await dispose.measureEntry(
      root,
      new AbortController().signal,
      dispose.createScanBudget(),
    );
    expect(size).toEqual({ files: 3, bytes: 12, complete: true });

    // 预算用尽时要如实返回 incomplete，让调用方退化成不确定进度
    const tight = { entries: 0, deadline: 0 };
    const partial = await dispose.measureEntry(root, new AbortController().signal, tight);
    expect(partial.complete).toBe(false);
  });

  it('后序遍历删除整棵树并累计字节，软链接只删链接本身', async () => {
    const root = join(dataDir, 'delete-tree');
    const outside = join(dataDir, 'delete-outside');
    rmSync(root, { recursive: true, force: true });
    rmSync(outside, { recursive: true, force: true });
    mkdirSync(outside, { recursive: true });
    writeFileSync(join(outside, 'keep.txt'), 'keep');
    buildTree(root);

    // Windows 没有创建符号链接的权限时只验证普通文件
    let hasSymlink = false;
    try {
      symlinkSync(join(outside, 'keep.txt'), join(root, 'a', 'link.txt'), 'file');
      hasSymlink = true;
    } catch {
      hasSymlink = false;
    }

    const ctx = fakeContext(new AbortController());
    const stats = await dispose.deleteTree(root, {
      signal: ctx.signal,
      ctx,
      label: 'a',
      countBytes: true,
    });

    expect(stats.files).toBe(hasSymlink ? 4 : 3);
    expect(stats.bytes).toBe(12);
    expect(stats.dirs).toBe(3);
    expect(stats.failed).toHaveLength(0);
    expect(existsSync(root)).toBe(false);
    if (hasSymlink) {
      // 软链接只删链接本身，不跟随
      expect(existsSync(join(outside, 'keep.txt'))).toBe(true);
    }
  });

  it('取消会中断遍历，不把整棵树删完', async () => {
    const root = join(dataDir, 'delete-cancel');
    rmSync(root, { recursive: true, force: true });

    for (let index = 0; index < 60; index += 1) {
      const dir = join(root, `d${index % 6}`);
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, `f${index}.txt`), 'x');
    }

    const controller = new AbortController();
    const ctx = fakeContext(controller, 5);

    await expect(
      dispose.deleteTree(root, { signal: ctx.signal, ctx, label: 'root', countBytes: false }),
    ).rejects.toBeInstanceOf(TaskCancelledError);

    // 已经删掉一部分，但原来的根目录还在（取消发生在遍历中）
    const remaining = existsSync(root) ? readdirSync(root).length : 0;
    expect(remaining).toBeGreaterThan(0);
  });

  it('隔离改名后原位置立即消失，残留由机会式 GC 清理', async () => {
    const userId = '01JDISPOSE0000000000000000';
    const root = join(dataDir, 'quarantine-src');
    rmSync(root, { recursive: true, force: true });
    buildTree(root);

    const stage = await dispose.stageForDelete(userId, root, 'quarantine-src');
    // 改名成功：原位置立刻没了，删除还没开始
    expect(existsSync(root)).toBe(false);
    expect(stage.abs).not.toBe(root);

    // 释放租约后它就成了残留，GC 应该把它清掉
    stage.release();
    await dispose.collectQuarantineGarbage(userId);
    expect(existsSync(stage.abs)).toBe(false);
  });

  it('正在删除（持有租约）的隔离目录不会被 GC 误删', async () => {
    const userId = '01JDISPOSE1111111111111111';
    const root = join(dataDir, 'quarantine-live');
    rmSync(root, { recursive: true, force: true });
    buildTree(root);

    const stage = await dispose.stageForDelete(userId, root, 'quarantine-live');
    try {
      await dispose.collectQuarantineGarbage(userId);
      // 别的任务还在删这棵树，GC 必须跳过
      expect(existsSync(stage.abs)).toBe(true);
    } finally {
      stage.release();
    }
  });
});
