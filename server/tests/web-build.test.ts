import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import express from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

let publicDir: string;
let dataDir: string;
let indexPath: string;

function writeIndex(html: string): void {
  writeFileSync(indexPath, html, 'utf8');
}

beforeAll(() => {
  publicDir = mkdtempSync(join(tmpdir(), 'haven-web-build-'));
  dataDir = mkdtempSync(join(tmpdir(), 'haven-web-build-data-'));
  indexPath = join(publicDir, 'index.html');
  writeIndex('<html><head><title>v1</title></head><body>v1</body></html>');

  // env 模块在加载时读取这些变量，必须在动态 import 之前设置
  process.env.NODE_ENV = 'test';
  process.env.HAVEN_PUBLIC_DIR = publicDir;
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.LOG_LEVEL = 'silent';
});

afterAll(() => {
  rmSync(publicDir, { recursive: true, force: true });
  rmSync(dataDir, { recursive: true, force: true });
});

describe('前端构建版本', () => {
  it('文件不变时构建 ID 保持稳定', async () => {
    const { currentWebBuild } = await import('../src/web/build.js');

    const first = currentWebBuild();
    expect(first?.id).toMatch(/^[a-f0-9]{16}$/);
    expect(currentWebBuild()?.id).toBe(first?.id);
  });

  it('首页注入 haven-build meta，热替换 index.html 后返回新版本', async () => {
    const { mountWeb } = await import('../src/web/static.js');

    const app = express();
    mountWeb(app);

    const first = await request(app).get('/');
    expect(first.status).toBe(200);
    const firstId = /<meta name="haven-build" content="([a-f0-9]{16})">/.exec(first.text)?.[1];
    expect(firstId).toBeTruthy();

    writeIndex(
      '<html><head><title>v2</title></head><body>v2-a-longer-body-to-bust-the-cache</body></html>',
    );

    const second = await request(app).get('/');
    const secondId = /<meta name="haven-build" content="([a-f0-9]{16})">/.exec(second.text)?.[1];
    expect(second.status).toBe(200);
    expect(secondId).toBeTruthy();
    expect(secondId).not.toBe(firstId);
    expect(second.text).toContain('v2-a-longer-body-to-bust-the-cache');
  });

  it('带内容哈希的构建产物长缓存，固定文件名资源强制校验', async () => {
    const { mountWeb } = await import('../src/web/static.js');

    mkdirSync(join(publicDir, 'assets'), { recursive: true });
    mkdirSync(join(publicDir, 'icons'), { recursive: true });
    writeFileSync(join(publicDir, 'assets', 'index-DiwrgTda.js'), 'console.log(1)');
    writeFileSync(join(publicDir, 'icons', 'icon-192.png'), 'png');
    writeFileSync(join(publicDir, 'favicon.ico'), 'ico');
    writeFileSync(join(publicDir, 'manifest.json'), '{}');
    writeFileSync(join(publicDir, 'sw.js'), '// sw');

    const app = express();
    mountWeb(app);

    const hashed = await request(app).get('/assets/index-DiwrgTda.js');
    expect(hashed.status).toBe(200);
    expect(hashed.headers['cache-control']).toContain('immutable');
    expect(hashed.headers['cache-control']).toContain('max-age=31536000');

    for (const url of ['/icons/icon-192.png', '/favicon.ico', '/manifest.json', '/sw.js']) {
      const res = await request(app).get(url);
      expect(res.status, url).toBe(200);
      expect(res.headers['cache-control'], url).toBe('no-cache');
    }
  });

  it('watchWebBuild 在文件变化时触发回调', async () => {
    const { watchWebBuild } = await import('../src/web/build.js');

    let stop: (() => void) | null = null;
    const changed = new Promise<string>((resolve) => {
      stop = watchWebBuild((build) => {
        stop?.();
        resolve(build.id);
      }, 15);
    });

    writeIndex('<html><head><title>v3</title></head><body>v3</body></html>');

    await expect(changed).resolves.toMatch(/^[a-f0-9]{16}$/);
  });
});
