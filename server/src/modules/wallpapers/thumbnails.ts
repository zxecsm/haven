import { existsSync } from 'node:fs';
import { mkdir, rename, unlink } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';
import { blobPath } from '../library/service.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: string,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

/**
 * 壁纸缩略图。
 *
 * 壁纸本体是内容寻址（BLAKE3），同一张图不会变化，直接用 hash 做缓存文件名；
 * 首次访问生成 480px WebP，之后直接读缓存。完整预览和桌面背景都使用原图。
 */
export async function wallpaperThumbnail(hash: string): Promise<string> {
  const dir = appPath('thumbnails', 'wallpapers');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${hash}-v3.webp`);

  if (existsSync(target)) return target;

  const temp = join(dir, `.${hash}-v3-${Date.now()}.tmp`);
  try {
    await sharp(blobPath(hash), { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(480, 480, { fit: 'inside', withoutEnlargement: true })
      .webp({ quality: 82 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成缩略图');
  }

  return target;
}
