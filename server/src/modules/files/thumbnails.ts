import { createHash } from 'node:crypto';
import { existsSync } from 'node:fs';
import { mkdir, rename, unlink } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';
import { extensionOf, resolveExisting } from './paths.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: string,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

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

  const dir = appPath('thumbnails', userId);
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${key}.webp`);

  if (!existsSync(target)) {
    const temp = join(dir, `.${key}-${Date.now()}.tmp`);
    try {
      await sharp(resolved.real, { limitInputPixels: 80_000_000 })
        .rotate()
        .resize(320, 320, { fit: 'inside', withoutEnlargement: true })
        .webp({ quality: 78 })
        .toFile(temp);
      await rename(temp, target);
    } catch {
      await unlink(temp).catch(() => undefined);
      throw AppError.badRequest('无法生成缩略图');
    }
  }

  return { path: target, mtime };
}
