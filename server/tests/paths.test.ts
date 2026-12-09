import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

let dataDir: string;
let paths: typeof import('../src/modules/files/paths.js');

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-paths-'));
  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.LOG_LEVEL = 'silent';
  paths = await import('../src/modules/files/paths.js');
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

describe('读取路径校验', () => {
  it('POSIX 允许其它应用创建的常见特殊字符', () => {
    for (const name of [
      'a:b.mp3',
      'a?b.jpg',
      'a*b',
      'a|b',
      'a"b',
      'a<b>',
      'a\\b',
      'a#b&c',
      'a.',
      'a ',
      '中文 文件名',
    ]) {
      expect(() => paths.assertReadableName(name, 'linux')).not.toThrow();
    }
  });

  it('POSIX 仍然拒绝结构上危险的名称', () => {
    for (const name of ['', '.', '..', 'a/b', 'a\0b']) {
      expect(() => paths.assertReadableName(name, 'linux')).toThrow();
    }
  });

  it('Windows 继续拒绝 Windows 非法名称', () => {
    for (const name of ['a:b', 'a?b', 'a*b', 'a|b', 'a"b', 'a<b', 'a>b', 'con', 'a.']) {
      expect(() => paths.assertReadableName(name, 'win32')).toThrow();
    }
  });

  it('读取路径归一化保留特殊字符，同时拒绝 ..', () => {
    expect(paths.normalizeRelRead('/a:b/c?d.mp3', 'linux')).toBe('/a:b/c?d.mp3');
    expect(paths.normalizeRelRead('/a\\b/c.txt', 'linux')).toBe('/a\\b/c.txt');
    expect(paths.normalizeRelRead('/a./b ', 'linux')).toBe('/a./b ');
    expect(() => paths.normalizeRelRead('/a\\b/c.txt', 'win32')).toThrow();
    expect(() => paths.normalizeRelRead('/a/../b', 'linux')).toThrow();
    expect(() => paths.normalizeRelRead('/.h_trash/a', 'linux')).toThrow();
  });
});
