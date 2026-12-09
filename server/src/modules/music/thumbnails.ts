import { existsSync } from 'node:fs';
import { mkdir, rename, unlink } from 'node:fs/promises';
import { join } from 'node:path';
import { createRequire } from 'node:module';

import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';
import { blobPath } from '../library/service.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: string,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

/** 音乐封面缓存：统一 320px WebP，播放器和封面预览使用原图 */
export async function musicCoverThumbnail(hash: string): Promise<string> {
  const dir = appPath('thumbnails', 'music');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${hash}-320.webp`);
  if (existsSync(target)) return target;

  const temp = join(dir, `.${hash}-320-${Date.now()}.tmp`);
  try {
    await sharp(blobPath(hash), { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(320, 320, { fit: 'cover' })
      .webp({ quality: 82 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成封面缩略图');
  }

  return target;
}
