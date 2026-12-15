import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// 用可控的 rename 模拟跨设备（EXDEV），验证自动降级为「复制 + 删除」
const state = vi.hoisted(() => ({
  renameError: null as NodeJS.ErrnoException | null,
}));

vi.mock('node:fs/promises', async (importActual) => {
  const actual = await importActual<typeof import('node:fs/promises')>();
  return {
    ...actual,
    rename: async (from: string, to: string) => {
      if (state.renameError) throw state.renameError;
      return actual.rename(from, to);
    },
  };
});

import { movePath } from '../src/utils/fs.js';

function crossDeviceError(): NodeJS.ErrnoException {
  const error = new Error(
    'EXDEV: cross-device link not permitted, rename',
  ) as NodeJS.ErrnoException;
  error.code = 'EXDEV';
  return error;
}

describe('movePath', () => {
  let dir: string;

  beforeEach(async () => {
    dir = await mkdtemp(join(tmpdir(), 'haven-move-'));
    state.renameError = null;
  });

  afterEach(async () => {
    state.renameError = null;
    await rm(dir, { recursive: true, force: true });
  });

  it('同设备时走 rename，文件内容与源文件一致', async () => {
    const source = join(dir, 'a.txt');
    const target = join(dir, 'b.txt');
    await writeFile(source, 'hello');

    await movePath(source, target);

    expect(await readFile(target, 'utf8')).toBe('hello');
    await expect(readFile(source)).rejects.toThrow();
  });

  it('EXDEV 时自动复制后删除源文件', async () => {
    const source = join(dir, 'a.txt');
    const target = join(dir, 'sub', 'a.txt');
    await mkdir(join(dir, 'sub'));
    await writeFile(source, 'cross-device');
    state.renameError = crossDeviceError();

    await movePath(source, target);

    expect(await readFile(target, 'utf8')).toBe('cross-device');
    await expect(readFile(source)).rejects.toThrow();
  });

  it('EXDEV 时递归移动目录', async () => {
    const source = join(dir, 'src');
    const target = join(dir, 'dst');
    await mkdir(join(source, 'nested'), { recursive: true });
    await writeFile(join(source, 'nested', 'deep.txt'), 'deep');
    state.renameError = crossDeviceError();

    await movePath(source, target);

    expect(await readFile(join(target, 'nested', 'deep.txt'), 'utf8')).toBe('deep');
    await expect(readdir(source)).rejects.toThrow();
  });

  it('非跨设备错误原样抛出，不触发复制', async () => {
    const source = join(dir, 'a.txt');
    const target = join(dir, 'b.txt');
    await writeFile(source, 'x');
    const denied = new Error('EACCES') as NodeJS.ErrnoException;
    denied.code = 'EACCES';
    state.renameError = denied;

    await expect(movePath(source, target)).rejects.toThrow('EACCES');
    // 源文件仍在
    expect(await readFile(source, 'utf8')).toBe('x');
  });

  it('EXDEV 时使用自定义 copy（任务型进度/取消）', async () => {
    const source = join(dir, 'a.txt');
    const target = join(dir, 'b.txt');
    await writeFile(source, 'custom');
    state.renameError = crossDeviceError();

    const copy = vi.fn(async (from: string, to: string) => {
      await writeFile(to, await readFile(from, 'utf8'));
    });

    await movePath(source, target, { copy });

    expect(copy).toHaveBeenCalledTimes(1);
    expect(await readFile(target, 'utf8')).toBe('custom');
    await expect(readFile(source)).rejects.toThrow();
  });

  it('复制失败时清理半成品目标', async () => {
    const source = join(dir, 'a.txt');
    const target = join(dir, 'b.txt');
    await writeFile(source, 'x');
    state.renameError = crossDeviceError();

    const copy = vi.fn(async (_from: string, to: string) => {
      await writeFile(to, 'partial');
      throw new Error('copy failed');
    });

    await expect(movePath(source, target, { copy })).rejects.toThrow('copy failed');
    // 目标被清掉，源保留
    await expect(readFile(target)).rejects.toThrow();
    expect(await readFile(source, 'utf8')).toBe('x');
  });
});
