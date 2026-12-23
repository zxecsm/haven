import { randomUUID } from 'node:crypto';
import { createWriteStream } from 'node:fs';
import { rm, stat } from 'node:fs/promises';
import { join } from 'node:path';
import { Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';

import { getConfig } from '../../config/index.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { AppError } from '../../utils/errors.js';
import { moveFileExclusive } from '../../utils/fs.js';
import { safeRequest } from '../../utils/net/ssrf.js';
import {
  assertCanCreateAt,
  assertValidName,
  joinRel,
  resolveExistingDir,
  resolveNewTarget,
} from './paths.js';
import { throwIfAborted, type TaskContext } from '../tasks/service.js';
import { isSuperadmin } from '../user/roles.js';
import { bumpFilesRevision } from './revision.js';

function maxOfflineBytes(): number {
  return getConfig().limits.files.offlineDownloadGb * 1024 * 1024 * 1024;
}

function filenameFromHeaders(
  headers: Record<string, string | string[] | undefined>,
  url: URL,
): string {
  const disposition = String(headers['content-disposition'] ?? '');
  const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i);
  if (encoded?.[1]) {
    try {
      return decodeURIComponent(encoded[1]);
    } catch {
      // 忽略非法编码，继续用普通 filename
    }
  }

  const plain = disposition.match(/filename="?([^";]+)"?/i);
  if (plain?.[1]) return plain[1];

  const pathname = decodeURIComponent(url.pathname);
  const name = pathname.split('/').filter(Boolean).pop();
  return name || `download-${Date.now()}`;
}

/** 服务端离线下载：走 SSRF 安全请求，流式写入用户目录（超级管理员允许内网地址） */
export async function offlineDownload(
  userId: string,
  rawUrl: string,
  destRel: string,
  preferredName: string | undefined,
  context: TaskContext,
): Promise<{ path: string; size: number }> {
  const dest = await resolveExistingDir(userId, destRel);
  const response = await safeRequest(rawUrl, {
    timeoutMs: 20_000,
    accept: '*/*',
    allowPrivate: isSuperadmin(userRepo.findById(userId)),
  });

  let temp = '';
  try {
    throwIfAborted(context.signal);

    const name =
      (preferredName ?? '').trim() || filenameFromHeaders(response.headers, response.finalUrl);
    assertValidName(name);
    assertCanCreateAt(dest.rel, name);

    const target = await resolveNewTarget(userId, joinRel(dest.rel, name));
    const exists = await stat(target.abs).catch(() => null);
    if (exists) throw AppError.conflict(`同名文件已存在：${name}`);

    const length = Number(response.headers['content-length'] ?? 0);
    const total = Number.isFinite(length) && length > 0 ? Math.min(length, maxOfflineBytes()) : 0;
    temp = join(dest.abs, `.offline-${randomUUID()}`);
    let received = 0;

    const guard = new Transform({
      transform(chunk: Buffer, _encoding, callback) {
        received += chunk.length;
        if (received > maxOfflineBytes()) {
          callback(AppError.badRequest('离线文件超过大小上限'));
          return;
        }
        context.set({
          bytesDone: received,
          bytesTotal: total || null,
          filesTotal: 1,
          detail: `正在下载 ${name}`,
        });
        callback(null, chunk);
      },
    });

    await pipeline(response.stream, guard, createWriteStream(temp), {
      signal: context.signal,
    });
    throwIfAborted(context.signal);
    try {
      await moveFileExclusive(temp, target.abs);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'EEXIST') {
        throw AppError.conflict(`同名文件已存在：${name}`);
      }
      throw error;
    }
    bumpFilesRevision(userId);
    context.set({ filesDone: 1, filesTotal: 1, bytesDone: received, detail: '下载完成' });
    return { path: target.rel, size: received };
  } catch (error) {
    // 进入 pipeline 前的任意校验失败也必须关闭远端响应流，避免 socket 悬挂
    if (!response.stream.destroyed) response.stream.destroy();
    if (temp) await rm(temp, { force: true }).catch(() => undefined);
    throw error;
  }
}
