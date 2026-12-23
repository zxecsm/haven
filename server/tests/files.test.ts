import {
  existsSync,
  linkSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readlinkSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import type { Express } from 'express';
import request from 'supertest';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

const sharp = createRequire(import.meta.url)('sharp') as (input: {
  create: { width: number; height: number; channels: 3; background: string };
}) => { png: () => { toBuffer: () => Promise<Buffer> } };

const PASSWORD = 'files-pass-123';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
);
let app: Express;
let dataDir: string;
let agent: ReturnType<typeof request.agent>;

beforeAll(async () => {
  dataDir = mkdtempSync(join(tmpdir(), 'haven-files-'));

  process.env.NODE_ENV = 'test';
  process.env.HAVEN_DATA_DIR = dataDir;
  process.env.HAVEN_ADMIN_PASSWORD = PASSWORD;
  process.env.LOG_LEVEL = 'silent';

  const { createApp } = await import('../src/app.js');
  app = await createApp();

  agent = request.agent(app);
  await agent.post('/api/auth/login').send({ username: 'admin', password: PASSWORD });
  await agent.put('/api/admin/config').send({ allowRegister: true }).expect(200);
});

afterAll(async () => {
  const { closeDatabase } = await import('../src/db/client.js');
  closeDatabase();
  rmSync(dataDir, { recursive: true, force: true });
});

function api() {
  return agent;
}

async function waitOperation(id: string): Promise<{
  status: string;
  error?: string;
  filesDone?: number;
  filesTotal?: number | null;
  bytesDone?: number;
  bytesTotal?: number | null;
  result?: {
    copied?: string[];
    moved?: string[];
    path?: string;
    snapshotId?: string;
    total?: number;
    truncated?: boolean;
    files?: number;
    bytes?: number;
    failed?: number;
  };
}> {
  for (let attempt = 0; attempt < 200; attempt += 1) {
    const res = await api().get(`/api/tasks/${id}`);
    expect(res.status).toBe(200);
    if (res.body.status !== 'queued' && res.body.status !== 'running') return res.body;
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error('操作超时');
}

/** 移入回收站现在是任务，测试里统一等待完成 */
async function trashPaths(paths: string[]): Promise<void> {
  const res = await api().post('/api/files/trash').send({ paths });
  expect(res.status).toBe(202);
  const done = await waitOperation(res.body.task.id);
  expect(done.status).toBe('done');
}

interface SearchPageBody {
  items: Array<{ name: string; path: string; kind: string; isSymlink: boolean }>;
  total: number;
  hasMore: boolean;
}

/** 走新的 scan + page 流程，返回一页搜索结果 */
async function searchFiles(
  path: string,
  q: string,
  options: { deep?: boolean; showHidden?: boolean; limit?: number; offset?: number } = {},
): Promise<SearchPageBody> {
  const scan = await api()
    .post('/api/files/search/scan')
    .send({ path, deep: options.deep !== false });
  expect([200, 202]).toContain(scan.status);

  let snapshotId: string;
  if (scan.body.snapshot) {
    snapshotId = scan.body.snapshot.id;
  } else {
    const done = await waitOperation(scan.body.task.id);
    expect(done.status).toBe('done');
    snapshotId = done.result?.snapshotId ?? '';
  }
  expect(snapshotId).not.toBe('');

  const page = await api()
    .get('/api/files/search/page')
    .query({
      snapshotId,
      q,
      offset: options.offset ?? 0,
      limit: options.limit ?? 500,
      showHidden: options.showHidden ? 1 : 0,
    });
  expect(page.status).toBe(200);
  return page.body as SearchPageBody;
}

/** 目录链接：Windows 用 junction（无需额外权限），其它平台用普通目录软链接 */
function makeDirLink(target: string, linkPath: string): boolean {
  try {
    symlinkSync(target, linkPath, process.platform === 'win32' ? 'junction' : 'dir');
    return true;
  } catch {
    return false;
  }
}

describe('文件安全', () => {
  it('拒绝路径穿越', async () => {
    for (const path of ['/../', '/a/../../b', '..', '/%2e%2e/']) {
      const res = await api().get('/api/files/list').query({ path });
      expect([400, 404]).toContain(res.status);
    }
  });

  it('拒绝非法文件名和 Windows 保留名', async () => {
    for (const name of ['../evil', 'a/b', 'CON', 'a:b', 'trail.']) {
      const res = await api().post('/api/files/file').send({ path: '/', name });
      expect([400, 409]).toContain(res.status);
    }
  });

  it('管理员可以列出 .h_config，配置文件库目录也可以浏览', async () => {
    await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: true } })
      .expect(200);

    const res = await api().get('/api/files/list').query({ path: '/.h_config' });
    expect(res.status).toBe(200);
    const names = (res.body.entries as Array<{ name: string }>).map((entry) => entry.name);
    expect(names).toContain('db');

    const tree = await api().get('/api/files/tree').query({ path: '/.h_config' });
    expect(tree.status).toBe(200);

    await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: false } })
      .expect(200);
  });

  it('用户之间互相隔离', async () => {
    await api().post('/api/files/file').send({ path: '/', name: 'private.txt', content: 'secret' });

    const { filesService } = await import('../src/modules/files/service.js');
    const otherUser = '01ZZZZZZZZZZZZZZZZZZZZZZZZ';
    const otherList = await filesService.list(otherUser, '/');
    expect(otherList.entries).toHaveLength(0);

    await expect(filesService.readText(otherUser, '/private.txt')).rejects.toMatchObject({
      status: 404,
    });
  });

  it('拒绝根目录下的系统保留名称，子目录允许', async () => {
    await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: true } })
      .expect(200);

    const list = await api().get('/api/files/list').query({ path: '/' });
    expect(list.status).toBe(200);
    expect(list.body.entries.some((entry: { name: string }) => entry.name === '.h_config')).toBe(
      false,
    );

    const read = await api().get('/api/files/text').query({ path: '/.h_config/config.json' });
    expect(read.status).toBe(200);

    // 配置目录内部可以正常操作
    const configFile = await api()
      .post('/api/files/file')
      .send({ path: '/.h_config', name: 'test-created.txt', content: 'x' });
    expect(configFile.status).toBe(201);
    await trashPaths(['/.h_config/test-created.txt']);
    const trashed = await api().get('/api/files/trash');
    const created = trashed.body.items.find(
      (item: { name: string }) => item.name === 'test-created.txt',
    );
    await api().delete(`/api/files/trash/${created.id}`).expect(204);

    for (const name of ['.h_config', '.h_trash']) {
      const rootCreate = await api().post('/api/files/file').send({ path: '/', name });
      expect(rootCreate.status).toBe(400);
    }

    // 子目录里允许同名（只是普通隐藏文件/目录）
    await api().post('/api/files/dir').send({ path: '/', name: 'sub' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/sub', name: '.h_trash' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/sub', name: '.h_config', content: 'x' })
      .expect(201);

    await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: false } })
      .expect(200);
  });

  it('列表显示符号链接和硬链接', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'link-test' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/link-test', name: 'target.txt', content: 'linked content' })
      .expect(201);

    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = await ensureUserRoot(admin!.id);

    linkSync(join(root, 'link-test', 'target.txt'), join(root, 'link-test', 'hard.txt'));

    let hasSymlink = true;
    try {
      symlinkSync('target.txt', join(root, 'link-test', 'soft.txt'), 'file');
    } catch {
      // Windows 没有权限创建符号链接时只验证硬链接
      hasSymlink = false;
    }

    const list = await api().get('/api/files/list').query({ path: '/link-test' });
    expect(list.status).toBe(200);
    const hard = list.body.entries.find((item: { name: string }) => item.name === 'hard.txt');
    expect(hard.hardLink).toBe(true);
    expect(hard.nlink).toBeGreaterThanOrEqual(2);

    if (hasSymlink) {
      const soft = list.body.entries.find((item: { name: string }) => item.name === 'soft.txt');
      expect(soft.isSymlink).toBe(true);
      expect(soft.linkExternal).toBe(false);
      expect(soft.linkTargetType).toBe('file');

      const text = await api().get('/api/files/text').query({ path: '/link-test/soft.txt' });
      expect(text.status).toBe(200);
      expect(text.body.content).toBe('linked content');
    }
  });

  it('拒绝通过符号链接访问根目录外内容', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = await ensureUserRoot(admin!.id);

    try {
      symlinkSync(join(dataDir, '.h_config', 'db', 'haven.db'), join(root, 'link.db'), 'file');
    } catch {
      // Windows 没有权限创建符号链接时跳过
      return;
    }

    const res = await api().get('/api/files/text').query({ path: '/link.db' });
    expect(res.status).toBe(403);

    const list = await api().get('/api/files/list').query({ path: '/' });
    const link = list.body.entries.find((item: { name: string }) => item.name === 'link.db');
    expect(link.linkExternal).toBe(true);
  });

  it('软链接按普通条目参与复制、计大小和搜索，只有读取才跟随', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = await ensureUserRoot(admin!.id);

    await api().post('/api/files/dir').send({ path: '/', name: 'soft' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/soft', name: 'target.txt', content: 'hello' })
      .expect(201);

    mkdirSync(join(root, 'targets', 'deep'), { recursive: true });
    writeFileSync(join(root, 'targets', 'deep', 'inside.txt'), 'inside');

    if (!makeDirLink(join(root, 'targets', 'deep'), join(root, 'soft', 'deep-link'))) return;

    // 目录大小：链接只计自身，不递归目标目录
    const size = await api().get('/api/files/size').query({ path: '/soft' });
    expect(size.status).toBe(200);
    const linkSize = lstatSync(join(root, 'soft', 'deep-link')).size;
    expect(size.body.size).toBe(Buffer.byteLength('hello') + linkSize);
    expect(size.body.files).toBe(2);

    // 搜索：只按名字匹配，不进入链接
    const search = await searchFiles('/soft', 'inside');
    expect(search.items).toHaveLength(0);

    // 复制：目标位置仍然是链接，而不是目标内容
    const copy = await api()
      .post('/api/files/copy')
      .send({ paths: ['/soft/deep-link'], to: '/', conflict: 'error' })
      .expect(202);
    const copied = await waitOperation(copy.body.task.id);
    expect(copied.status).toBe('done');

    const sourceLink = join(root, 'soft', 'deep-link');
    const copiedLink = join(root, 'deep-link');
    expect(lstatSync(copiedLink).isSymbolicLink()).toBe(true);
    expect(readlinkSync(copiedLink)).toBe(readlinkSync(sourceLink));

    // 读取才跟随：链接后面的文件能正常读到
    const read = await api().get('/api/files/text').query({ path: '/deep-link/inside.txt' });
    expect(read.status).toBe(200);
    expect(read.body.content).toBe('inside');

    // 压缩：打包链接条目，不会读取目标内容
    const zip = await api()
      .post('/api/files/zip')
      .send({ paths: ['/soft/deep-link'], dest: '/', name: 'softlinks' })
      .expect(202);
    const zipped = await waitOperation(zip.body.task.id);
    expect(zipped.status).toBe('done');

    const unzip = await api().post('/api/files/unzip').send({ path: '/softlinks.zip' }).expect(202);
    const unzipped = await waitOperation(unzip.body.task.id);
    expect(unzipped.status).toBe('done');

    const entries = await api().get('/api/files/list').query({ path: '/softlinks' });
    const entry = entries.body.entries.find((item: { name: string }) => item.name === 'deep-link');
    expect(entry).toBeTruthy();
    if (entry.isSymlink) {
      expect(readlinkSync(join(root, 'softlinks', 'deep-link'))).toBe(readlinkSync(sourceLink));
    } else {
      const text = await api().get('/api/files/text').query({ path: '/softlinks/deep-link' });
      expect(text.status).toBe(200);
      // 压缩包内部可能把分隔符统一成 /，比较时归一化
      expect(text.body.content.replace(/\\/g, '/')).toBe(
        readlinkSync(sourceLink).replace(/\\/g, '/'),
      );
    }
  });

  it('外部链接可以重命名和删除，且不会访问目标', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = await ensureUserRoot(admin!.id);

    const outside = mkdtempSync(join(tmpdir(), 'haven-outside-'));
    writeFileSync(join(outside, 'secret.txt'), 'secret');

    try {
      if (!makeDirLink(outside, join(root, 'outside-link'))) return;

      const list = await api().get('/api/files/list').query({ path: '/' });
      const entry = list.body.entries.find(
        (item: { name: string }) => item.name === 'outside-link',
      );
      expect(entry.linkExternal).toBe(true);

      // 读取仍然拒绝
      await api().get('/api/files/text').query({ path: '/outside-link/secret.txt' }).expect(403);

      // 重命名只改链接本身
      await api()
        .patch('/api/files/rename')
        .send({ path: '/outside-link', name: 'outside-2' })
        .expect(200);
      expect(lstatSync(join(root, 'outside-2')).isSymbolicLink()).toBe(true);

      // 删除只删链接，不删目标
      const removed = await api()
        .delete('/api/files')
        .send({ paths: ['/outside-2'] })
        .expect(202);
      const done = await waitOperation(removed.body.task.id);
      expect(done.status).toBe('done');
      expect(existsSync(join(root, 'outside-2'))).toBe(false);
      expect(existsSync(join(outside, 'secret.txt'))).toBe(true);
    } finally {
      rmSync(outside, { recursive: true, force: true });
    }
  });

  it('配置目录默认关闭，超级管理员开启后才能访问', async () => {
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const admin = userRepo.findByUsername('admin')!;
    const root = await ensureUserRoot(admin.id);

    // 默认关闭：列表和读取都被拒绝
    await api().get('/api/files/list').query({ path: '/.h_config' }).expect(403);
    await api().get('/api/files/raw').query({ path: '/.h_config/config.json' }).expect(403);

    // 超级管理员开启后可以访问
    const enabled = await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: true } })
      .expect(200);
    expect(enabled.body.files.allowConfigDir).toBe(true);
    const opened = await api().get('/api/files/list').query({ path: '/.h_config' }).expect(200);
    expect(Array.isArray(opened.body.entries)).toBe(true);

    // 关闭后立即恢复拦截
    await api()
      .put('/api/admin/config')
      .send({ files: { allowConfigDir: false } })
      .expect(200);
    await api().get('/api/files/list').query({ path: '/.h_config' }).expect(403);

    // 公开目录功能已移除，根目录不会再自动创建 public
    await api().get('/api/files/list').query({ path: '/' }).expect(200);
    expect(existsSync(join(root, 'public'))).toBe(false);
  });

  it('危险类型的预览强制下载', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'evil.html', content: '<script>alert(1)</script>' })
      .expect(201);

    const raw = await api().get('/api/files/raw').query({ path: '/evil.html' });
    expect(raw.status).toBe(200);
    expect(String(raw.headers['content-disposition'])).toMatch(/^attachment/);
  });
});

describe('文件 CRUD', () => {
  it('建目录、建文件、列表', async () => {
    const dir = await api().post('/api/files/dir').send({ path: '/', name: 'docs' });
    expect(dir.status).toBe(201);

    const file = await api()
      .post('/api/files/file')
      .send({ path: '/docs', name: 'readme.md', content: '# haven' });
    expect(file.status).toBe(201);

    const list = await api().get('/api/files/list').query({ path: '/docs' });
    expect(list.status).toBe(200);
    expect(list.body.entries[0].name).toBe('readme.md');
    expect(list.body.entries[0].isText).toBe(true);
    expect(list.body.entries[0].mode).toMatch(/^[0-7]{3}$/);
  });

  it('列表返回文件夹 / 文件计数，回收站提供计数接口', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'counts' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/counts', name: 'sub' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/counts', name: 'a.txt', content: 'a' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/counts', name: '.hidden', content: 'h' })
      .expect(201);

    const visible = await api().get('/api/files/list').query({ path: '/counts' }).expect(200);
    expect(visible.body.total).toBe(2);
    expect(visible.body.counts).toEqual({ dirs: 1, files: 1 });

    const withHidden = await api()
      .get('/api/files/list')
      .query({ path: '/counts', showHidden: 1 })
      .expect(200);
    expect(withHidden.body.total).toBe(3);
    expect(withHidden.body.counts).toEqual({ dirs: 1, files: 2 });

    const before = await api().get('/api/files/trash/count').expect(200);
    await trashPaths(['/counts/a.txt']);
    const after = await api().get('/api/files/trash/count').expect(200);
    expect(after.body.total).toBe(before.body.total + 1);
    const trashList = await api().get('/api/files/trash').query({ pageSize: 50 }).expect(200);
    expect(after.body.total).toBe(trashList.body.total);
    const item = trashList.body.items.find(
      (entry: { originalPath: string }) => entry.originalPath === '/counts/a.txt',
    );
    expect(item).toBeTruthy();
    await api().delete(`/api/files/trash/${item.id}`).expect(204);
  });

  it('计算文件夹大小', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'size-dir' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/size-dir', name: 'sub' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/size-dir', name: 'a.txt', content: '12345' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/size-dir/sub', name: 'b.txt', content: '1234567' })
      .expect(201);

    const res = await api().get('/api/files/size').query({ path: '/size-dir' });
    expect(res.status).toBe(200);
    expect(res.body.size).toBe(12);
    expect(res.body.files).toBe(2);
    expect(res.body.dirs).toBe(2);
  });

  it('读取和保存文本', async () => {
    const text = await api().get('/api/files/text').query({ path: '/docs/readme.md' });
    expect(text.body.content).toBe('# haven');

    const saved = await api()
      .put('/api/files/text')
      .send({ path: '/docs/readme.md', content: '# updated\n\n世界' });
    expect(saved.status).toBe(200);

    const again = await api().get('/api/files/text').query({ path: '/docs/readme.md' });
    expect(again.body.content).toContain('世界');
  });

  it('改名、复制、移动', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'archive' });

    const renamed = await api()
      .patch('/api/files/rename')
      .send({ path: '/docs/readme.md', name: 'note.md' });
    expect(renamed.status).toBe(200);

    const copied = await api()
      .post('/api/files/copy')
      .send({ paths: ['/docs/note.md'], to: '/archive' });
    expect(copied.status).toBe(202);
    const copyOp = await waitOperation(copied.body.task.id);
    expect(copyOp.status).toBe('done');
    expect(copyOp.result?.copied).toEqual(['/archive/note.md']);

    const moved = await api()
      .post('/api/files/move')
      .send({ paths: ['/archive/note.md'], to: '/docs' });
    expect(moved.status).toBe(202); // 目标已有同名，异步任务里报错
    const moveOp = await waitOperation(moved.body.task.id);
    expect(moveOp.status).toBe('error');
    expect(moveOp.error).toContain('同名');
  });

  it('复制和移动遇到同名项可覆盖或重命名', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'conflict-src' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/', name: 'conflict-dest' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/', name: 'conflict-move' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/conflict-src', name: 'same.txt', content: 'new' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/conflict-dest', name: 'same.txt', content: 'old' })
      .expect(201);

    const renamed = await api()
      .post('/api/files/copy')
      .send({ paths: ['/conflict-src/same.txt'], to: '/conflict-dest', conflict: 'rename' });
    const renamedOp = await waitOperation(renamed.body.task.id);
    expect(renamedOp.status).toBe('done');
    expect(renamedOp.result?.copied?.[0]).toContain('same (2).txt');

    await api()
      .put('/api/files/text')
      .send({ path: '/conflict-src/same.txt', content: 'newer' })
      .expect(200);

    const overwritten = await api()
      .post('/api/files/copy')
      .send({ paths: ['/conflict-src/same.txt'], to: '/conflict-dest', conflict: 'overwrite' });
    const overwrittenOp = await waitOperation(overwritten.body.task.id);
    expect(overwrittenOp.status).toBe('done');
    expect(overwrittenOp.result?.copied).toEqual(['/conflict-dest/same.txt']);

    const afterCopy = await api().get('/api/files/text').query({ path: '/conflict-dest/same.txt' });
    expect(afterCopy.body.content).toBe('newer');

    // 移动：重命名
    await api()
      .post('/api/files/file')
      .send({ path: '/conflict-move', name: 'same.txt', content: 'moved' })
      .expect(201);
    const movedRename = await api()
      .post('/api/files/move')
      .send({ paths: ['/conflict-move/same.txt'], to: '/conflict-dest', conflict: 'rename' });
    const movedRenameOp = await waitOperation(movedRename.body.task.id);
    expect(movedRenameOp.status).toBe('done');
    expect(movedRenameOp.result?.moved?.[0]).toMatch(/same \(\d+\)\.txt$/);

    // 移动：覆盖
    await api()
      .post('/api/files/file')
      .send({ path: '/conflict-move', name: 'same.txt', content: 'moved-over' })
      .expect(201);
    const movedOverwrite = await api()
      .post('/api/files/move')
      .send({ paths: ['/conflict-move/same.txt'], to: '/conflict-dest', conflict: 'overwrite' });
    const movedOverwriteOp = await waitOperation(movedOverwrite.body.task.id);
    expect(movedOverwriteOp.status).toBe('done');

    const afterMove = await api().get('/api/files/text').query({ path: '/conflict-dest/same.txt' });
    expect(afterMove.body.content).toBe('moved-over');
  });

  it('覆盖模式拒绝用文件覆盖同名目录，成功后不残留隐藏备份', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'ow-src' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/', name: 'ow-dest' }).expect(201);
    await api().post('/api/files/dir').send({ path: '/ow-dest', name: 'same' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/ow-dest/same', name: 'keep.txt', content: 'keep' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/ow-src', name: 'same', content: 'file-content' })
      .expect(201);

    // 文件覆盖同名目录：应报错且目录内容完好
    const copyRes = await api()
      .post('/api/files/copy')
      .send({ paths: ['/ow-src/same'], to: '/ow-dest', conflict: 'overwrite' });
    const copyOp = await waitOperation(copyRes.body.task.id);
    expect(copyOp.status).toBe('error');
    expect(copyOp.error).toContain('文件夹');
    const movedRes = await api()
      .post('/api/files/move')
      .send({ paths: ['/ow-src/same'], to: '/ow-dest', conflict: 'overwrite' });
    const moveOp = await waitOperation(movedRes.body.task.id);
    expect(moveOp.status).toBe('error');
    expect(moveOp.error).toContain('文件夹');

    const keep = await api().get('/api/files/text').query({ path: '/ow-dest/same/keep.txt' });
    expect(keep.status).toBe(200);
    expect(keep.body.content).toBe('keep');
    const src = await api().get('/api/files/text').query({ path: '/ow-src/same' });
    expect(src.status).toBe(200);

    // 文件覆盖同名文件：正常完成，且目标目录不残留备份文件
    await api()
      .post('/api/files/file')
      .send({ path: '/ow-dest', name: 'same.txt', content: 'old' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/ow-src', name: 'same.txt', content: 'new' })
      .expect(201);
    const overRes = await api()
      .post('/api/files/copy')
      .send({ paths: ['/ow-src/same.txt'], to: '/ow-dest', conflict: 'overwrite' });
    const overOp = await waitOperation(overRes.body.task.id);
    expect(overOp.status).toBe('done');
    const dirAbs = join(dataDir, 'ow-dest');
    expect(readdirSync(dirAbs).filter((name) => name.startsWith('.haven-ow-'))).toEqual([]);
    const after = await api().get('/api/files/text').query({ path: '/ow-dest/same.txt' });
    expect(after.body.content).toBe('new');
  });

  it('断点续传上传文件', async () => {
    const content = 'uploaded content';
    const init = await api()
      .post('/api/uploads')
      .send({ purpose: 'file', path: '/', name: 'upload.txt', size: content.length });

    expect(init.status).toBe(201);
    expect(init.body.offset).toBe(0);
    const id = init.body.id as string;

    const status = await api().get(`/api/uploads/${id}`);
    expect(status.body.offset).toBe(0);
    expect(status.body.size).toBe(content.length);

    const first = await api()
      .patch(`/api/uploads/${id}`)
      .query({ offset: 0 })
      .set('Content-Type', 'application/octet-stream')
      .send(Buffer.from(content.slice(0, 6)));

    expect(first.status).toBe(200);
    expect(first.body.offset).toBe(6);

    // 偏移不对：409 + 服务器当前偏移，前端据此续传
    const wrong = await api()
      .patch(`/api/uploads/${id}`)
      .query({ offset: 0 })
      .set('Content-Type', 'application/octet-stream')
      .send(Buffer.from('x'));

    expect(wrong.status).toBe(409);
    expect(wrong.headers['x-upload-offset']).toBe('6');

    const rest = await api()
      .patch(`/api/uploads/${id}`)
      .query({ offset: 6 })
      .set('Content-Type', 'application/octet-stream')
      .send(Buffer.from(content.slice(6)));

    expect(rest.body.offset).toBe(content.length);

    const done = await api().post(`/api/uploads/${id}/complete`);
    expect(done.status).toBe(200);
    expect(done.body.name).toBe('upload.txt');
    // 管理员根目录就是挂载目录，文件直接落在这里
    expect(existsSync(join(dataDir, 'upload.txt'))).toBe(true);

    // 会话完成后不可再查
    expect((await api().get(`/api/uploads/${id}`)).status).toBe(404);
  });

  it('上传同名文件支持重命名或覆盖', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'reuse.txt', content: 'old' })
      .expect(201);

    const upload = async (content: string, conflict: 'rename' | 'overwrite' | 'skip') => {
      const init = await api()
        .post('/api/uploads')
        .send({ purpose: 'file', path: '/', name: 'reuse.txt', size: content.length, conflict });
      expect(init.status).toBe(201);
      const id = init.body.id as string;
      await api()
        .patch(`/api/uploads/${id}`)
        .query({ offset: 0 })
        .set('Content-Type', 'application/octet-stream')
        .send(Buffer.from(content))
        .expect(200);
      return api().post(`/api/uploads/${id}/complete`);
    };

    const renamed = await upload('first', 'rename');
    expect(renamed.status).toBe(200);
    expect(renamed.body.name).toBe('reuse (2).txt');
    const first = await api().get('/api/files/text').query({ path: '/reuse (2).txt' });
    expect(first.body.content).toBe('first');

    const replaced = await upload('second', 'overwrite');
    expect(replaced.status).toBe(200);
    expect(replaced.body.name).toBe('reuse.txt');
    const second = await api().get('/api/files/text').query({ path: '/reuse.txt' });
    expect(second.body.content).toBe('second');

    const skipped = await upload('third', 'skip');
    expect(skipped.status).toBe(200);
    expect(skipped.body.name).toBe('reuse.txt');
    expect(skipped.body.wasSkipped).toBe(true);
    const third = await api().get('/api/files/text').query({ path: '/reuse.txt' });
    expect(third.body.content).toBe('second');
  });

  it('下载文件', async () => {
    const res = await api().get('/api/files/download').query({ path: '/upload.txt' });
    expect(res.status).toBe(200);
    expect(res.text).toBe('uploaded content');

    // 断点下载：Range 必须返回 206
    const range = await api()
      .get('/api/files/download')
      .query({ path: '/upload.txt' })
      .set('Range', 'bytes=0-3');

    expect(range.status).toBe(206);
    expect(range.text).toBe('uplo');
    expect(range.headers['content-range']).toBe('bytes 0-3/16');
  });

  it('草稿和历史版本', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'draft.txt', content: 'v1' })
      .expect(201);
    await api()
      .put('/api/files/text')
      .send({ path: '/draft.txt', content: 'v2 saved' })
      .expect(200);

    const revisions = await api().get('/api/files/revisions').query({ path: '/draft.txt' });
    expect(revisions.body.items.length).toBeGreaterThanOrEqual(1);
    const revision = await api().get(`/api/files/revisions/${revisions.body.items[0].id}`);
    expect(revision.body.content).toBe('v1');

    await api()
      .put('/api/files/draft')
      .send({ path: '/draft.txt', content: 'unsaved draft' })
      .expect(200);
    const draft = await api().get('/api/files/draft').query({ path: '/draft.txt' });
    expect(draft.body.content).toBe('unsaved draft');
    await api().delete('/api/files/draft').query({ path: '/draft.txt' }).expect(204);
    expect((await api().get('/api/files/draft').query({ path: '/draft.txt' })).body).toBeNull();
  });

  it('生成图片缩略图', async () => {
    const init = await api().post('/api/uploads').send({
      purpose: 'file',
      path: '/',
      name: 'thumb.png',
      size: PNG.length,
    });
    const id = init.body.id as string;

    await api()
      .patch(`/api/uploads/${id}`)
      .query({ offset: 0 })
      .set('Content-Type', 'application/octet-stream')
      .send(PNG)
      .expect(200);
    await api().post(`/api/uploads/${id}/complete`).expect(200);

    const thumb = await api().get('/api/files/thumb').query({ path: '/thumb.png' });
    expect(thumb.status).toBe(200);
    expect(thumb.headers['content-type']).toContain('image/webp');
  });

  it('拒绝长宽比过大图片的缩略图请求', async () => {
    const tall = await sharp({
      create: { width: 1, height: 2000, channels: 3, background: '#ffffff' },
    })
      .png()
      .toBuffer();

    const init = await api().post('/api/uploads').send({
      purpose: 'file',
      path: '/',
      name: 'tall.png',
      size: tall.length,
    });
    const id = init.body.id as string;

    await api()
      .patch(`/api/uploads/${id}`)
      .query({ offset: 0 })
      .set('Content-Type', 'application/octet-stream')
      .send(tall)
      .expect(200);
    await api().post(`/api/uploads/${id}/complete`).expect(200);

    await api().get('/api/files/thumb').query({ path: '/tall.png' }).expect(400);
  });

  it('可以手动清理文件历史', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'history-clean.txt', content: 'v1' })
      .expect(201);
    await api()
      .put('/api/files/text')
      .send({ path: '/history-clean.txt', content: 'v2' })
      .expect(200);

    const before = await api().get('/api/files/revisions').query({ path: '/history-clean.txt' });
    expect(before.body.items.length).toBeGreaterThan(0);

    const cleared = await api()
      .delete('/api/files/revisions')
      .query({ path: '/history-clean.txt' });
    expect(cleared.status).toBe(200);
    expect(cleared.body.removed).toBeGreaterThan(0);

    const after = await api().get('/api/files/revisions').query({ path: '/history-clean.txt' });
    expect(after.body.items).toHaveLength(0);

    // 直接删掉文件（模拟历史成为孤儿），手动清理失效历史
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'history-orphan.txt', content: 'v1' })
      .expect(201);
    await api()
      .put('/api/files/text')
      .send({ path: '/history-orphan.txt', content: 'v2' })
      .expect(200);
    rmSync(join(dataDir, 'history-orphan.txt'));

    const cleanup = await api().post('/api/files/revisions/cleanup');
    expect(cleanup.status).toBe(200);
    expect(cleanup.body.removed).toBeGreaterThan(0);
  });

  it('无后缀文本按内容识别为可编辑', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'README', content: '没有后缀也能编辑' })
      .expect(201);

    const list = await api().get('/api/files/list').query({ path: '/' });
    const entry = list.body.entries.find((item: { name: string }) => item.name === 'README');
    expect(entry.isText).toBe(true);

    const text = await api().get('/api/files/text').query({ path: '/README' });
    expect(text.body.content).toBe('没有后缀也能编辑');
    await api().put('/api/files/text').send({ path: '/README', content: '修改成功' }).expect(200);
  });

  it('二进制文件即使有文本后缀也不能编辑', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'fake.txt', content: 'a\u0000b\u0000c' })
      .expect(201);

    const list = await api().get('/api/files/list').query({ path: '/' });
    const entry = list.body.entries.find((item: { name: string }) => item.name === 'fake.txt');
    expect(entry.isText).toBe(false);

    const read = await api().get('/api/files/text').query({ path: '/fake.txt' });
    expect(read.status).toBe(400);
  });

  it('目录树默认只含文件夹，可显式包含文件，地址栏补全可用', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'tree-dir' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'tree-file.txt', content: 'x' })
      .expect(201);

    await api()
      .post('/api/files/file')
      .send({ path: '/tree-dir', name: 'inside.txt', content: 'x' })
      .expect(201);
    await api().post('/api/files/dir').send({ path: '/', name: 'tree-empty' }).expect(201);

    const tree = await api().get('/api/files/tree').query({ path: '/' });
    const treeDir = tree.body.find(
      (item: { name: string; kind: string }) => item.name === 'tree-dir' && item.kind === 'dir',
    );
    expect(treeDir?.hasChildren).toBe(true);
    const treeEmpty = tree.body.find(
      (item: { name: string; kind: string }) => item.name === 'tree-empty' && item.kind === 'dir',
    );
    expect(treeEmpty?.hasChildren).toBe(false);
    expect(tree.body.some((item: { name: string }) => item.name === 'tree-file.txt')).toBe(false);

    const withFiles = await api().get('/api/files/tree').query({ path: '/', includeFiles: 1 });
    const names = withFiles.body.map((item: { name: string; kind: string }) => item);
    expect(
      names.some(
        (item: { name: string; kind: string }) =>
          item.name === 'tree-file.txt' && item.kind === 'file',
      ),
    ).toBe(true);
    expect(names.findIndex((item: { name: string }) => item.name === 'tree-dir')).toBeLessThan(
      names.findIndex((item: { name: string }) => item.name === 'tree-file.txt'),
    );

    const complete = await api().get('/api/files/complete').query({ path: '/tree-' });
    expect(complete.body.items.length).toBeGreaterThanOrEqual(2);
    expect(
      complete.body.items.every((item: { name: string }) => item.name.startsWith('tree-')),
    ).toBe(true);
  });

  it('搜索支持深度与仅当前目录', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'search-dir' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'needle-top.txt', content: 'x' })
      .expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/search-dir', name: 'needle-deep.txt', content: 'x' })
      .expect(201);

    const deep = await searchFiles('/', 'needle');
    const deepNames = deep.items.map((item) => item.name);
    expect(deepNames).toContain('needle-top.txt');
    expect(deepNames).toContain('needle-deep.txt');

    const shallow = await searchFiles('/', 'needle', { deep: false });
    const shallowNames = shallow.items.map((item) => item.name);
    expect(shallowNames).toContain('needle-top.txt');
    expect(shallowNames).not.toContain('needle-deep.txt');
  });

  it('搜索不跳过 .git、node_modules 和隐藏目录', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = join(await ensureUserRoot(admin!.id), 'search-no-skip');

    mkdirSync(join(root, '.git'), { recursive: true });
    writeFileSync(join(root, '.git', 'hit-git.txt'), 'x');
    mkdirSync(join(root, 'node_modules', 'pkg'), { recursive: true });
    writeFileSync(join(root, 'node_modules', 'pkg', 'hit-module.txt'), 'x');
    mkdirSync(join(root, '.hidden-dir'), { recursive: true });
    writeFileSync(join(root, '.hidden-dir', 'hit-hidden.txt'), 'x');
    writeFileSync(join(root, 'hit-visible.txt'), 'x');

    const result = await searchFiles('/search-no-skip', 'hit');
    const names = result.items.map((item) => item.name);
    expect(names).toContain('hit-git.txt');
    expect(names).toContain('hit-module.txt');
    expect(names).toContain('hit-hidden.txt');
    expect(names).toContain('hit-visible.txt');
  });

  it('深度搜索不受 12 层限制', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = join(await ensureUserRoot(admin!.id), 'search-deep-limit');

    const deepDir = join(root, ...Array.from({ length: 15 }, (_, index) => `level-${index}`));
    mkdirSync(deepDir, { recursive: true });
    writeFileSync(join(deepDir, 'hit-deep.txt'), 'x');

    const result = await searchFiles('/search-deep-limit', 'hit');
    expect(result.items.map((item) => item.name)).toContain('hit-deep.txt');

    const shallow = await searchFiles('/search-deep-limit', 'hit', { deep: false });
    expect(shallow.items.map((item) => item.name)).not.toContain('hit-deep.txt');
  });

  it('搜索快照支持分页，不再限制 200 条', async () => {
    const { ensureUserRoot } = await import('../src/modules/files/paths.js');
    const { userRepo } = await import('../src/db/repos/user.repo.js');
    const admin = userRepo.findByUsername('admin');
    const root = join(await ensureUserRoot(admin!.id), 'search-paging');

    await api().post('/api/files/dir').send({ path: '/', name: 'search-paging' }).expect(201);
    for (let index = 0; index < 250; index += 1) {
      writeFileSync(join(root, `hit-${String(index).padStart(3, '0')}.txt`), 'x');
    }

    const first = await searchFiles('/search-paging', 'hit', { limit: 100 });
    expect(first.total).toBe(250);
    expect(first.items).toHaveLength(100);
    expect(first.hasMore).toBe(true);

    const second = await searchFiles('/search-paging', 'hit', { limit: 100, offset: 100 });
    expect(second.items).toHaveLength(100);
    expect(second.hasMore).toBe(true);

    const third = await searchFiles('/search-paging', 'hit', { limit: 100, offset: 200 });
    expect(third.items).toHaveLength(50);
    expect(third.hasMore).toBe(false);

    const seen = new Set(
      [...first.items, ...second.items, ...third.items].map((item) => item.path),
    );
    expect(seen.size).toBe(250);
  });

  it('文件变化后搜索快照会重建', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'search-revision' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/search-revision', name: 'before.txt', content: 'x' })
      .expect(201);

    const before = await searchFiles('/search-revision', 'before');
    expect(before.total).toBe(1);

    await api()
      .post('/api/files/file')
      .send({ path: '/search-revision', name: 'after.txt', content: 'x' })
      .expect(201);

    const after = await searchFiles('/search-revision', 'after');
    expect(after.items.map((item) => item.name)).toContain('after.txt');
  });

  it('搜索结果里的目录保持 dir 类型', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'search-kind' }).expect(201);
    await api()
      .post('/api/files/dir')
      .send({ path: '/search-kind', name: 'hit-folder' })
      .expect(201);

    const result = await searchFiles('/search-kind', 'hit');
    const folder = result.items.find((item) => item.name === 'hit-folder');
    expect(folder?.kind).toBe('dir');
  });
});

describe('压缩、分享、收藏与历史', () => {
  it('压缩和解压 zip', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'zipdir' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/zipdir', name: 'inner.txt', content: 'zipped content' })
      .expect(201);

    const zip = await api()
      .post('/api/files/zip')
      .send({ paths: ['/zipdir'], dest: '/', name: 'pack.zip' });
    expect(zip.status).toBe(202);
    const zipOp = await waitOperation(zip.body.task.id);
    expect(zipOp.status).toBe('done');
    expect(zipOp.result?.path).toBe('/pack.zip');

    const unzip = await api().post('/api/files/unzip').send({ path: '/pack.zip' });
    expect(unzip.status).toBe(202);
    const unzipOp = await waitOperation(unzip.body.task.id);
    expect(unzipOp.status).toBe('done');

    const inner = await api().get('/api/files/text').query({ path: '/pack/zipdir/inner.txt' });
    expect(inner.status).toBe(200);
    expect(inner.body.content).toBe('zipped content');
  });

  it('收藏和最近访问', async () => {
    await api().post('/api/files/favorites').send({ path: '/zipdir' }).expect(200);
    const favorites = await api().get('/api/files/favorites');
    expect(favorites.body.items.some((item: { path: string }) => item.path === '/zipdir')).toBe(
      true,
    );

    await api().post('/api/files/favorites').send({ path: '/zipdir' }).expect(200);
    expect((await api().get('/api/files/favorites')).body.items).toHaveLength(0);

    await api().post('/api/files/history').send({ path: '/zipdir' }).expect(200);
    await api().post('/api/files/history').send({ path: '/zipdir' }).expect(200);
    const history = await api().get('/api/files/history');
    expect(
      history.body.items.filter((item: { path: string }) => item.path === '/zipdir'),
    ).toHaveLength(1);
    await api().delete('/api/files/history').expect(204);
    expect((await api().get('/api/files/history')).body.items).toHaveLength(0);
  });

  it('批量删除和清空收藏与最近访问（含已失效收藏）', async () => {
    for (const name of ['fav-a', 'fav-b', 'fav-c']) {
      await api().post('/api/files/dir').send({ path: '/', name }).expect(201);
      await api()
        .post('/api/files/favorites')
        .send({ path: `/${name}` })
        .expect(200);
      await api()
        .post('/api/files/history')
        .send({ path: `/${name}` })
        .expect(200);
    }

    const favorites = (await api().get('/api/files/favorites')).body.items as Array<{
      id: string;
      path: string;
    }>;
    const favIds = ['/fav-a', '/fav-b'].map(
      (path) => favorites.find((item) => item.path === path)!.id,
    );
    const removedFav = await api()
      .post('/api/files/favorites/batch/delete')
      .send({ ids: favIds })
      .expect(200);
    expect(removedFav.body.removed).toBe(2);
    const afterBatch = (await api().get('/api/files/favorites')).body.items as Array<{
      id: string;
      path: string;
    }>;
    expect(afterBatch.some((item) => item.path === '/fav-a')).toBe(false);
    expect(afterBatch.some((item) => item.path === '/fav-c')).toBe(true);

    // 目录已不存在时收藏仍可通过 id 删除
    rmSync(join(dataDir, 'fav-c'), { recursive: true, force: true });
    const stale = afterBatch.find((item) => item.path === '/fav-c')!;
    const removedStale = await api()
      .post('/api/files/favorites/batch/delete')
      .send({ ids: [stale.id] })
      .expect(200);
    expect(removedStale.body.removed).toBe(1);

    await api().delete('/api/files/favorites').expect(200);
    expect((await api().get('/api/files/favorites')).body.items).toHaveLength(0);

    const history = (await api().get('/api/files/history')).body.items as Array<{
      id: string;
      path: string;
    }>;
    const historyIds = ['/fav-a', '/fav-b'].map(
      (path) => history.find((item) => item.path === path)!.id,
    );
    const removedHistory = await api()
      .post('/api/files/history/batch/delete')
      .send({ ids: historyIds })
      .expect(200);
    expect(removedHistory.body.removed).toBe(2);
    const remainingHistory = (await api().get('/api/files/history')).body.items as Array<{
      path: string;
    }>;
    expect(remainingHistory.some((item) => item.path === '/fav-c')).toBe(true);
    await api().post('/api/files/history/batch/delete').send({ ids: [] }).expect(400);
    await api().delete('/api/files/history').expect(204);
    expect((await api().get('/api/files/history')).body.items).toHaveLength(0);
  });

  it('扫描目录导入音乐和壁纸', async () => {
    const dir = join(dataDir, 'scan');
    mkdirSync(join(dir, 'sub'), { recursive: true });
    writeFileSync(join(dir, 'song.mp3'), Buffer.from('not a real mp3'));
    writeFileSync(join(dir, 'sub', 'pic.png'), PNG);
    writeFileSync(join(dir, 'skip.txt'), 'ignore me');

    const music = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan', kind: 'music' })
      .expect(202);
    const musicDone = await waitOperation(music.body.task.id);
    expect(musicDone.status).toBe('done');
    const musicResult = musicDone.result as unknown as {
      imported: number;
      duplicates: number;
      failed: number;
    };
    expect(musicResult.imported).toBe(1);
    expect(musicResult.failed).toBe(0);

    const tracks = await api().get('/api/music/tracks').query({ scope: 'mine' }).expect(200);
    expect(tracks.body.items.some((track: { title: string }) => track.title === 'song')).toBe(true);

    const wall = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan', kind: 'wallpaper' })
      .expect(202);
    const wallDone = await waitOperation(wall.body.task.id);
    expect(wallDone.status).toBe('done');
    const wallResult = wallDone.result as unknown as {
      imported: number;
      duplicates: number;
      failed: number;
    };
    expect(wallResult.imported).toBe(1);
    expect(wallResult.failed).toBe(0);

    const wallpapers = await api().get('/api/wallpapers').query({ scope: 'mine' }).expect(200);
    expect(wallpapers.body.items.some((item: { title: string }) => item.title === 'pic')).toBe(
      true,
    );

    // 再扫描一次按哈希跳过
    const again = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan', kind: 'wallpaper' })
      .expect(202);
    const againDone = await waitOperation(again.body.task.id);
    expect((againDone.result as unknown as { duplicates: number }).duplicates).toBe(1);

    await api()
      .post('/api/files/import-media')
      .send({ path: '/.h_config', kind: 'wallpaper' })
      .expect(403);
  });

  it('扫描导入不保留原文件时移动源文件', async () => {
    const dir = join(dataDir, 'scan-move');
    mkdirSync(join(dir, 'sub'), { recursive: true });
    writeFileSync(join(dir, 'kept.mp3'), Buffer.from('scan keep mp3 content'));
    writeFileSync(join(dir, 'moved.mp3'), Buffer.from('scan move mp3 content'));
    writeFileSync(join(dir, 'sub', 'moved-pic.png'), PNG);
    const keptAudio = join(dir, 'kept.mp3');
    const audio = join(dir, 'moved.mp3');
    const image = join(dir, 'sub', 'moved-pic.png');

    // 默认保留原文件：复制导入
    const keep = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move', kind: 'music' })
      .expect(202);
    const keepDone = await waitOperation(keep.body.task.id);
    expect(keepDone.status).toBe('done');
    expect(keepDone.result).toMatchObject({ imported: 2 });
    expect(existsSync(keptAudio)).toBe(true);
    expect(existsSync(audio)).toBe(true);

    // 不保留原文件：导入成功后移除源文件；已导入过的重复文件同样移动源文件
    const music = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move', kind: 'music', keepOriginal: false })
      .expect(202);
    const musicDone = await waitOperation(music.body.task.id);
    expect(musicDone.status).toBe('done');
    expect(musicDone.result).toMatchObject({ duplicates: 2, moved: 2 });
    expect(existsSync(keptAudio)).toBe(false);
    expect(existsSync(audio)).toBe(false);

    const wall = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move', kind: 'wallpaper' })
      .expect(202);
    const wallKeepDone = await waitOperation(wall.body.task.id);
    expect(wallKeepDone.status).toBe('done');
    expect(existsSync(image)).toBe(true);

    const wallMove = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move', kind: 'wallpaper', keepOriginal: false })
      .expect(202);
    const wallDone = await waitOperation(wallMove.body.task.id);
    expect(wallDone.status).toBe('done');
    expect(wallDone.result).toMatchObject({ duplicates: 1, moved: 1 });
    expect(existsSync(image)).toBe(false);
  });

  it('扫描导入不保留原文件时新音乐和壁纸直接移动入库', async () => {
    const dir = join(dataDir, 'scan-move-new');
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, 'fresh.mp3'), Buffer.from('fresh moved mp3 content'));
    const freshPng = await sharp({
      create: { width: 2, height: 1, channels: 3, background: '#ff0000' },
    })
      .png()
      .toBuffer();
    writeFileSync(join(dir, 'fresh.png'), freshPng);

    const music = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move-new', kind: 'music', keepOriginal: false })
      .expect(202);
    const musicDone = await waitOperation(music.body.task.id);
    expect(musicDone.status).toBe('done');
    expect(musicDone.result).toMatchObject({ imported: 1, moved: 1 });
    expect(existsSync(join(dir, 'fresh.mp3'))).toBe(false);

    const wall = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-move-new', kind: 'wallpaper', keepOriginal: false })
      .expect(202);
    const wallDone = await waitOperation(wall.body.task.id);
    expect(wallDone.status).toBe('done');
    expect(wallDone.result).toMatchObject({ imported: 1, moved: 1 });
    expect(existsSync(join(dir, 'fresh.png'))).toBe(false);
  });

  it('扫描音乐到歌单时新歌按扫描顺序置顶', async () => {
    const tracks = await api().get('/api/music/tracks').query({ scope: 'mine' }).expect(200);
    const oldTrack = tracks.body.items.find(
      (track: { title: string }) => track.title === 'song',
    ) as { id: string } | undefined;
    expect(oldTrack).toBeTruthy();

    const playlist = await api()
      .post('/api/music/playlists')
      .send({ name: '扫描置顶歌单' })
      .expect(201);
    const playlistId = playlist.body.id as string;
    await api()
      .post(`/api/music/playlists/${playlistId}/tracks`)
      .send({ trackId: oldTrack!.id })
      .expect(200);

    const dir = join(dataDir, 'scan-playlist');
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, 'b.mp3'), Buffer.from('scan playlist b'));
    writeFileSync(join(dir, 'a.mp3'), Buffer.from('scan playlist a'));

    const scanned = await api()
      .post('/api/files/import-media')
      .send({ path: '/scan-playlist', kind: 'music', playlistId })
      .expect(202);
    const done = await waitOperation(scanned.body.task.id);
    expect(done.status).toBe('done');

    const detail = await api().get(`/api/music/playlists/${playlistId}`).expect(200);
    expect(detail.body.tracks.map((track: { title: string }) => track.title)).toEqual([
      'a',
      'b',
      'song',
    ]);
  });

  it('分享文件、文件夹并公开下载', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'share.txt', content: 'share secret' })
      .expect(201);

    const share = await api()
      .post('/api/shares')
      .send({ kind: 'file', target: '/share.txt', expiresHours: 24 });
    expect(share.status).toBe(201);
    expect(share.body.token).toMatch(/^[A-Za-z0-9_-]+$/);
    expect(share.body.url).toContain('/s/');

    const info = await request(app).get(`/api/public/shares/${share.body.token}`);
    expect(info.status).toBe(200);
    expect(info.body.share.kind).toBe('file');

    const download = await request(app).get(`/api/public/shares/${share.body.token}/download`);
    expect(download.status).toBe(200);
    expect(download.text).toBe('share secret');

    // 文件夹分享可以列目录和下载子文件
    await api().post('/api/files/dir').send({ path: '/', name: 'shared-dir' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/shared-dir', name: 'inside.txt', content: 'inside' })
      .expect(201);
    const dirShare = await api()
      .post('/api/shares')
      .send({ kind: 'file', target: '/shared-dir', expiresHours: 1 });
    const dirInfo = await request(app).get(`/api/public/shares/${dirShare.body.token}`);
    expect(dirInfo.body.entries.map((item: { name: string }) => item.name)).toContain('inside.txt');
    const inside = await request(app).get(
      `/api/public/shares/${dirShare.body.token}/download?path=inside.txt`,
    );
    expect(inside.text).toBe('inside');

    await api().delete(`/api/shares/${share.body.id}`).expect(204);
    expect((await request(app).get(`/api/public/shares/${share.body.token}`)).status).toBe(404);
  });

  it('离线下载拒绝内网地址', async () => {
    const offline = await api().post('/api/files/offline').send({
      url: 'http://127.0.0.1:9/file.bin',
      path: '/',
    });
    expect(offline.status).toBe(202);
    const op = await waitOperation(offline.body.task.id);
    expect(op.status).toBe('error');
  });
});

describe('回收站', () => {
  it('一次最多删除单次上限个文件', async () => {
    const paths = Array.from({ length: 5001 }, (_, index) => `/bulk-${index}.txt`);
    const res = await api().post('/api/files/trash').send({ paths });
    expect(res.status).toBe(400);
  });

  it('删除、查看、恢复、彻底删除', async () => {
    await trashPaths(['/upload.txt']);

    // 回收站就是用户根目录下的 .h_trash，文件直接放在里面
    expect(existsSync(join(dataDir, '.h_trash', 'upload.txt'))).toBe(true);

    const list = await api().get('/api/files/trash');
    expect(list.body.items).toHaveLength(1);
    expect(list.body.items[0].name).toBe('upload.txt');

    const id = list.body.items[0].id;
    const restored = await api().post('/api/files/trash/restore').send({ id });
    expect(restored.body.path).toBe('/upload.txt');

    await trashPaths(['/upload.txt']);
    const second = await api().get('/api/files/trash');
    await api().delete(`/api/files/trash/${second.body.items[0].id}`).expect(204);
    expect((await api().get('/api/files/trash')).body.items).toHaveLength(0);
  });

  it('同名文件进回收站不覆盖', async () => {
    for (const dir of ['r1', 'r2']) {
      await api().post('/api/files/dir').send({ path: '/', name: dir }).expect(201);
      await api()
        .post('/api/files/file')
        .send({ path: `/${dir}`, name: 'same.txt', content: dir })
        .expect(201);
    }

    await trashPaths(['/r1/same.txt', '/r2/same.txt']);

    expect(existsSync(join(dataDir, '.h_trash', 'same.txt'))).toBe(true);
    expect(existsSync(join(dataDir, '.h_trash', 'same (2).txt'))).toBe(true);

    const empty = await api().delete('/api/files/trash');
    expect(empty.status).toBe(202);
    await waitOperation(empty.body.task.id);
  });

  it('恢复同名文件支持重命名或覆盖', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'restore-same.txt', content: 'old' })
      .expect(201);
    await trashPaths(['/restore-same.txt']);
    const trashed = (await api().get('/api/files/trash')).body.items.find(
      (item: { name: string }) => item.name === 'restore-same.txt',
    );
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'restore-same.txt', content: 'new' })
      .expect(201);

    await api().post('/api/files/trash/restore').send({ id: trashed.id }).expect(409);

    const renamed = await api()
      .post('/api/files/trash/restore')
      .send({ id: trashed.id, conflict: 'rename' });
    expect(renamed.status).toBe(200);
    expect(renamed.body.path).toBe('/restore-same (2).txt');

    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'restore-over.txt', content: 'old' })
      .expect(201);
    await trashPaths(['/restore-over.txt']);
    const overwriteItem = (await api().get('/api/files/trash')).body.items.find(
      (item: { name: string }) => item.name === 'restore-over.txt',
    );
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'restore-over.txt', content: 'new' })
      .expect(201);

    const overwritten = await api()
      .post('/api/files/trash/restore')
      .send({ id: overwriteItem.id, conflict: 'overwrite' });
    expect(overwritten.status).toBe(200);
    const text = await api().get('/api/files/text').query({ path: '/restore-over.txt' });
    expect(text.body.content).toBe('old');
  });

  it('原父目录已删除时恢复文件会自动重建目录', async () => {
    await api().post('/api/files/dir').send({ path: '/', name: 'restore-parent' }).expect(201);
    await api()
      .post('/api/files/file')
      .send({ path: '/restore-parent', name: 'nested.txt', content: 'nested' })
      .expect(201);
    await trashPaths(['/restore-parent/nested.txt']);
    await trashPaths(['/restore-parent']);

    const item = (await api().get('/api/files/trash')).body.items.find(
      (entry: { name: string }) => entry.name === 'nested.txt',
    );
    expect(item).toBeTruthy();

    const restored = await api().post('/api/files/trash/restore').send({ id: item.id });
    expect(restored.status).toBe(200);
    expect(restored.body.path).toBe('/restore-parent/nested.txt');

    const text = await api().get('/api/files/text').query({ path: '/restore-parent/nested.txt' });
    expect(text.status).toBe(200);
    expect(text.body.content).toBe('nested');
  });

  it('清空回收站', async () => {
    await api().post('/api/files/file').send({ path: '/', name: 'temp.txt', content: 'x' });
    await trashPaths(['/temp.txt']);
    const empty = await api().delete('/api/files/trash');
    expect(empty.status).toBe(202);
    const emptyOp = await waitOperation(empty.body.task.id);
    expect(emptyOp.status).toBe('done');
    expect((await api().get('/api/files/trash')).body.items).toHaveLength(0);
  });

  it('批量恢复和批量彻底删除也走任务', async () => {
    for (const name of ['batch-a.txt', 'batch-b.txt']) {
      await api().post('/api/files/file').send({ path: '/', name, content: name }).expect(201);
    }
    await trashPaths(['/batch-a.txt', '/batch-b.txt']);

    const items = (await api().get('/api/files/trash')).body.items as Array<{
      id: string;
      name: string;
    }>;
    const batchIds = items.filter((item) => item.name.startsWith('batch-')).map((item) => item.id);

    const restore = await api()
      .post('/api/files/trash/restore-batch')
      .send({ ids: batchIds, conflict: 'rename' });
    expect(restore.status).toBe(202);
    const restoreOp = await waitOperation(restore.body.task.id);
    expect(restoreOp.status).toBe('done');
    expect(existsSync(join(dataDir, 'batch-a.txt'))).toBe(true);
    expect(existsSync(join(dataDir, 'batch-b.txt'))).toBe(true);

    await trashPaths(['/batch-a.txt', '/batch-b.txt']);
    const again = (await api().get('/api/files/trash')).body.items as Array<{
      id: string;
      name: string;
    }>;
    const purgeIds = again.filter((item) => item.name.startsWith('batch-')).map((item) => item.id);

    const purge = await api().post('/api/files/trash/purge').send({ ids: purgeIds });
    expect(purge.status).toBe(202);
    const purgeOp = await waitOperation(purge.body.task.id);
    expect(purgeOp.status).toBe('done');
    expect((await api().get('/api/files/trash')).body.items).toHaveLength(0);
  });

  it('可以直接删除，不经过回收站', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'direct-delete.txt', content: 'x' })
      .expect(201);

    const res = await api()
      .delete('/api/files')
      .send({ paths: ['/direct-delete.txt'] });
    expect(res.status).toBe(202);
    const done = await waitOperation(res.body.task.id);
    expect(done.status).toBe('done');

    expect(existsSync(join(dataDir, 'direct-delete.txt'))).toBe(false);
    expect(
      (await api().get('/api/files/trash')).body.items.some(
        (item: { name: string }) => item.name === 'direct-delete.txt',
      ),
    ).toBe(false);
  });

  it('删除目录会逐个文件上报进度、字节和失败数', async () => {
    const root = join(dataDir, 'deep-delete');
    rmSync(root, { recursive: true, force: true });
    mkdirSync(join(root, 'sub', 'deeper'), { recursive: true });
    writeFileSync(join(root, 'a.txt'), 'aaaa');
    writeFileSync(join(root, 'sub', 'b.txt'), 'bbbbbb');
    writeFileSync(join(root, 'sub', 'deeper', 'c.txt'), 'cc');

    const res = await api()
      .delete('/api/files')
      .send({ paths: ['/deep-delete'] });
    expect(res.status).toBe(202);
    const done = await waitOperation(res.body.task.id);

    expect(done.status).toBe('done');
    // 预扫描能量完：总数是确定的，前端可以画百分比
    expect(done.filesTotal).toBe(3);
    expect(done.bytesTotal).toBe(12);
    expect(done.filesDone).toBe(3);
    expect(done.bytesDone).toBe(12);
    expect(done.result?.files).toBe(3);
    expect(done.result?.bytes).toBe(12);
    expect(done.result?.failed).toBe(0);

    expect(existsSync(root)).toBe(false);
    // 隔离区里的目录已经清空，不留残留
    expect(readdirSync(join(dataDir, '.h_trash', '.purge'))).toEqual([]);
  });

  it('保留目录仍然拒绝删除，且不会把前面的条目拖进隔离区', async () => {
    const root = join(dataDir, 'keep-before-forbidden');
    rmSync(root, { recursive: true, force: true });
    mkdirSync(root, { recursive: true });
    writeFileSync(join(root, 'a.txt'), 'a');

    // 先校验再动手：第一个条目合法、第二个是保留目录，两个都必须原样留在原地
    const res = await api()
      .delete('/api/files')
      .send({ paths: ['/keep-before-forbidden', '/.h_config'] });
    expect(res.status).toBe(202);
    const done = await waitOperation(res.body.task.id);

    expect(done.status).toBe('error');
    // 具体拦住它的是哪一个守卫取决于配置目录开关，这里只要求明确拒绝
    expect(done.error).toBeTruthy();
    expect(existsSync(join(root, 'a.txt'))).toBe(true);
    expect(existsSync(join(dataDir, '.h_config'))).toBe(true);

    // 回收站目录本身也依旧不能直接删
    const trash = await api()
      .delete('/api/files')
      .send({ paths: ['/.h_trash'] });
    const trashDone = await waitOperation(trash.body.task.id);
    expect(trashDone.status).toBe('error');
    expect(existsSync(join(dataDir, '.h_trash'))).toBe(true);
  });
});

describe('文件权限与所属', () => {
  it('管理员可以修改权限，列表返回权限位和所属', async () => {
    await api()
      .post('/api/files/file')
      .send({ path: '/', name: 'perm.txt', content: 'p' })
      .expect(201);

    const res = await api()
      .post('/api/files/mode')
      .send({ paths: ['/perm.txt'], mode: '444' });
    expect(res.status).toBe(202);
    const op = await waitOperation(res.body.task.id);
    expect(op.status).toBe('done');

    const stat = await api().get('/api/files/stat').query({ path: '/perm.txt' });
    expect(stat.body.mode).toBe('444');
    expect(stat.body.modeText).toBe('r--r--r--');
    expect(typeof stat.body.uid).toBe('number');
    expect(typeof stat.body.gid).toBe('number');

    const restore = await api()
      .post('/api/files/mode')
      .send({ paths: ['/perm.txt'], mode: '644' });
    expect(restore.status).toBe(202);
    await waitOperation(restore.body.task.id);
  });

  it('普通成员不能修改权限和所属', async () => {
    const member = request.agent(app);
    const registered = await member
      .post('/api/auth/register')
      .send({ username: 'file_member', password: 'member-pass-123' });
    expect(registered.status).toBe(201);

    await member
      .post('/api/files/mode')
      .send({ paths: ['/'], mode: '777' })
      .expect(403);
    await member
      .post('/api/files/chown')
      .send({ paths: ['/'], uid: 0, gid: 0 })
      .expect(403);
  });
});

describe('公开目录已移除', () => {
  it('/p 路由不再存在，根目录也不会自动创建 public', async () => {
    const me = await api().get('/api/users/me');
    const userId = me.body.id as string;
    await request(app).get(`/p/${userId}/hello.txt`).expect(404);

    const listing = await api().get('/api/files/list').query({ path: '/' });
    expect(listing.status).toBe(200);
    expect(listing.body.entries.some((entry: { name: string }) => entry.name === 'public')).toBe(
      false,
    );
  });
});

describe('大目录分页', () => {
  it('服务端分页只返回当前页，并支持按名称和大小排序', async () => {
    const dir = join(dataDir, 'paging');
    mkdirSync(dir, { recursive: true });
    for (let i = 0; i < 120; i += 1) {
      writeFileSync(join(dir, `file-${String(i).padStart(3, '0')}.txt`), 'x'.repeat(i + 1));
    }

    const first = await api()
      .get('/api/files/list')
      .query({ path: '/paging', page: 1, pageSize: 100, sort: 'name', dir: 'asc' });
    expect(first.status).toBe(200);
    expect(first.body.total).toBe(120);
    expect(first.body.entries).toHaveLength(100);
    expect(first.body.entries[0].name).toBe('file-000.txt');
    expect(first.body.entries[99].name).toBe('file-099.txt');

    const second = await api()
      .get('/api/files/list')
      .query({ path: '/paging', page: 2, pageSize: 100, sort: 'name', dir: 'asc' });
    expect(second.body.total).toBe(120);
    expect(second.body.entries).toHaveLength(20);
    expect(second.body.entries[0].name).toBe('file-100.txt');

    const bySize = await api()
      .get('/api/files/list')
      .query({ path: '/paging', page: 1, pageSize: 5, sort: 'size', dir: 'desc' });
    expect(bySize.body.entries.map((entry: { name: string }) => entry.name)).toEqual([
      'file-119.txt',
      'file-118.txt',
      'file-117.txt',
      'file-116.txt',
      'file-115.txt',
    ]);

    rmSync(dir, { recursive: true, force: true });
  });

  it('按名称游标分页遇到指向目录的软链接不会重复或空页', async () => {
    const dir = join(dataDir, 'paging-link');
    mkdirSync(join(dir, 'target'), { recursive: true });
    writeFileSync(join(dir, 'a.txt'), 'a');
    writeFileSync(join(dir, 'z.txt'), 'z');
    try {
      if (!makeDirLink(join(dir, 'target'), join(dir, 'linkdir'))) return;
    } catch {
      return;
    }

    const first = await api()
      .get('/api/files/list')
      .query({ path: '/paging-link', pageSize: 3, sort: 'name', dir: 'asc' });
    expect(first.status).toBe(200);
    expect(first.body.entries.map((entry: { name: string }) => entry.name)).toEqual([
      'target',
      'a.txt',
      'linkdir',
    ]);
    expect(first.body.nextCursor).toBeTruthy();

    const second = await api().get('/api/files/list').query({
      path: '/paging-link',
      pageSize: 3,
      sort: 'name',
      dir: 'asc',
      cursor: first.body.nextCursor,
    });
    expect(second.status).toBe(200);
    expect(second.body.entries.map((entry: { name: string }) => entry.name)).toEqual(['z.txt']);
    expect(second.body.nextCursor).toBeNull();

    rmSync(dir, { recursive: true, force: true });
  });
});
