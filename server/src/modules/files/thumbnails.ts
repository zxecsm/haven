import { createHash } from 'node:crypto';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';
import { extensionOf, resolveExisting } from './paths.js';

const IMAGE_EXT = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg']);

/**
 * 图片缩略图：320px 内、WebP，按「路径 + mtime + 大小」缓存。
 * 原图变化后 key 变化，旧图自然失效。
 */
export async function imageThumbnail(
  userId: string,
  rel: string,
): Promise<{ path: string; mtime: number }> {
  const resolved = await resolveExisting(userId, rel);
  if (!resolved.targetStat?.isFile()) throw AppError.badRequest('不是文件');

  const ext = extensionOf(resolved.real);
  if (!IMAGE_EXT.has(ext)) throw AppError.badRequest('不是图片文件');

  const mtime = Number(resolved.targetStat.mtimeMs);
  const size = Number(resolved.targetStat.size);
  const key = createHash('sha256')
    .update(`${resolved.rel}:${mtime}:${size}:thumb-v1`)
    .digest('hex')
    .slice(0, 32);

  const target = join(appPath('thumbnails', userId), `${key}.webp`);
  await ensureThumbnail({
    source: resolved.real,
    target,
    size: 320,
    fit: 'inside',
    quality: 78,
    failMessage: '无法生成缩略图',
    oversizeMessage: '图片尺寸过大，无法生成缩略图',
  });

  return { path: target, mtime };
}
