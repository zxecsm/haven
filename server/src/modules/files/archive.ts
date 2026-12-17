import { randomUUID } from 'node:crypto';
import { createWriteStream } from 'node:fs';
import { lstat, mkdir, readdir, readlink, rm, stat } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { basename, dirname, join } from 'node:path';
import { Transform } from 'node:stream';
import { finished, pipeline } from 'node:stream/promises';

import { ZipArchive, type ProgressData } from 'archiver';
import { AppError } from '../../utils/errors.js';
import { movePath } from '../../utils/fs.js';
import {
  assertCanCreateAt,
  assertReadableName,
  assertValidName,
  baseName,
  describeEntry,
  isReservedName,
  joinRel,
  parentRel,
  resolveExisting,
  resolveExistingDir,
  resolveNewTarget,
} from './paths.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';
import { bumpFilesRevision } from './revision.js';

const { Open } = createRequire(import.meta.url)('unzipper') as typeof import('unzipper');

/** 解压保护：限制条目数与总解压字节数，避免 zip 炸弹占满磁盘 */
const MAX_UNZIP_FILES = 20_000;
const MAX_UNZIP_BYTES = 20 * 1024 * 1024 * 1024;

function safeEntrySegments(entryPath: string): string[] {
  const raw = entryPath.replace(/\\/g, '/');
  if (raw.includes('\0')) throw AppError.badRequest('压缩包内包含非法路径');
  const segments = raw.split('/').filter((segment) => segment.length > 0 && segment !== '.');
  if (segments.some((segment) => segment === '..')) {
    throw AppError.badRequest('压缩包包含路径穿越');
  }
  // Windows 盘符段（如 C:）或带盘符前缀的条目会造出非法文件名，直接拒绝
  if (segments.some((segment) => /^[A-Za-z]:/.test(segment))) {
    throw AppError.badRequest('压缩包包含非法路径');
  }
  if (segments[0] && isReservedName(segments[0])) {
    throw AppError.badRequest('压缩包包含系统保留目录');
  }
  for (const segment of segments) {
    try {
      assertReadableName(segment);
    } catch {
      throw AppError.badRequest('压缩包内包含非法文件名');
    }
  }
  return segments;
}

/**
 * 递归加入压缩包：软链接按“条目本身”打包成链接条目，不读取目标内容，
 * 因此不会把根目录外的内容打进 zip，也不会因为链接目录产生循环。
 */
async function addTree(
  archive: ZipArchive,
  abs: string,
  entryName: string,
  signal: AbortSignal,
): Promise<void> {
  throwIfAborted(signal);
  const info = await lstat(abs).catch(() => null);
  if (!info) return;

  if (info.isSymbolicLink()) {
    const target = await readlink(abs).catch(() => '');
    if (!target) return;
    archive.symlink(entryName, target);
    return;
  }

  if (info.isFile()) {
    archive.file(abs, { name: entryName });
    return;
  }

  if (info.isDirectory()) {
    const dirents = await readdir(abs, { withFileTypes: true }).catch(() => []);
    if (dirents.length === 0) {
      // 空目录也要保留
      archive.append('', { name: `${entryName}/` });
      return;
    }
    for (const dirent of dirents) {
      await addTree(archive, join(abs, dirent.name), `${entryName}/${dirent.name}`, signal);
    }
  }
}

/** 压缩选中的文件/文件夹到当前目录 */
export async function zipPaths(
  userId: string,
  rels: string[],
  destRel: string,
  name: string,
  context: TaskContext,
): Promise<{ path: string }> {
  assertValidName(name);
  if (!name.toLowerCase().endsWith('.zip')) name = `${name}.zip`;

  const dest = await resolveExistingDir(userId, destRel);
  assertCanCreateAt(dest.rel, name);
  const target = await resolveNewTarget(userId, joinRel(dest.rel, name));
  const exists = await stat(target.abs).catch(() => null);
  if (exists) throw AppError.conflict(`同名文件已存在：${name}`);

  const temp = join(dest.abs, `.zip-${randomUUID()}`);
  const output = createWriteStream(temp);
  const archive = new ZipArchive({ zlib: { level: 6 } });

  const onAbort = () => {
    archive.abort();
    output.destroy();
  };
  context.signal.addEventListener('abort', onAbort, { once: true });
  archive.on('warning', () => undefined);

  try {
    archive.pipe(output);
    archive.on('progress', (data: ProgressData) => {
      context.set({
        filesDone: data.entries.processed,
        filesTotal: data.entries.total,
        bytesDone: data.fs.processedBytes,
        bytesTotal: data.fs.totalBytes || null,
        detail: `正在压缩 ${name}`,
      });
    });

    for (const rel of rels) {
      throwIfAborted(context.signal);
      // 条目类操作不跟随链接：外链也允许按链接本身打包
      const source = await describeEntry(userId, rel);
      if (source.rel === '/') throw AppError.badRequest('不能压缩根目录');
      const entryName = baseName(source.rel);
      await addTree(archive, source.abs, entryName, context.signal);
    }

    await archive.finalize();
    await finished(output);
    throwIfAborted(context.signal);
    await movePath(temp, target.abs);
    bumpFilesRevision(userId);
    context.set({ filesDone: 1, filesTotal: 1, detail: '压缩完成' });
    return { path: target.rel };
  } catch (error) {
    await rm(temp, { force: true }).catch(() => undefined);
    throw error;
  } finally {
    context.signal.removeEventListener('abort', onAbort);
  }
}

/** 解压 zip 到同级目录（默认用压缩包名作为文件夹名） */
export async function unzipFile(
  userId: string,
  rel: string,
  destRel: string | undefined,
  context: TaskContext,
): Promise<{ path: string }> {
  const source = await resolveExisting(userId, rel);
  if (!source.targetStat?.isFile()) throw AppError.badRequest('只能解压文件');
  if (!rel.toLowerCase().endsWith('.zip')) throw AppError.badRequest('只支持 zip 压缩包');

  let targetRel = destRel;
  if (!targetRel) {
    const folder = basename(source.rel).replace(/\.zip$/i, '') || '解压文件';
    const parent = parentRel(source.rel);
    let candidate = folder;
    let index = 1;
    while (
      await stat((await resolveNewTarget(userId, joinRel(parent, candidate))).abs).catch(() => null)
    ) {
      index += 1;
      candidate = `${folder} (${index})`;
    }
    targetRel = joinRel(parent, candidate);
  }

  const target = await resolveNewTarget(userId, targetRel);
  const existing = await stat(target.abs).catch(() => null);
  if (existing) throw AppError.conflict('目标文件夹已存在');

  await mkdir(target.abs, { recursive: true });

  try {
    const directory = await Open.file(source.real);
    const files = directory.files;
    if (files.length > MAX_UNZIP_FILES) {
      throw AppError.badRequest(`压缩包内文件数量超过上限（${MAX_UNZIP_FILES}）`);
    }
    const declaredBytes = files.reduce(
      (sum, item) =>
        sum + Math.max(0, Number((item as { uncompressedSize?: number }).uncompressedSize ?? 0)),
      0,
    );
    if (declaredBytes > MAX_UNZIP_BYTES) {
      throw AppError.badRequest('压缩包解压后体积超过上限');
    }

    let processed = 0;
    let totalBytes = 0;

    for (const entry of files) {
      throwIfAborted(context.signal);
      const segments = safeEntrySegments(entry.path);
      if (segments.length === 0) continue;
      const destination = join(target.abs, ...segments);

      if (entry.type === 'Directory') {
        await mkdir(destination, { recursive: true });
      } else {
        await mkdir(dirname(destination), { recursive: true });
        const guard = new Transform({
          transform(chunk: Buffer, _encoding, callback) {
            totalBytes += chunk.length;
            if (totalBytes > MAX_UNZIP_BYTES) {
              callback(AppError.badRequest('压缩包解压后体积超过上限'));
              return;
            }
            callback(null, chunk);
          },
        });
        await pipeline(entry.stream(), guard, createWriteStream(destination), {
          signal: context.signal,
        });
      }

      processed += 1;
      context.set({
        filesDone: processed,
        filesTotal: files.length,
        detail: `正在解压 ${entry.path}`,
      });
    }

    context.set({ filesDone: files.length, filesTotal: files.length, detail: '解压完成' });
    bumpFilesRevision(userId);
    return { path: target.rel };
  } catch (error) {
    // 取消或失败时删除本次创建的目标目录，避免留下半个文件夹
    await rm(target.abs, { recursive: true, force: true }).catch(() => undefined);
    throw error;
  }
}
