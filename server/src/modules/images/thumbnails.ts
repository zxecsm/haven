import { existsSync } from 'node:fs';
import { mkdir, rename, unlink } from 'node:fs/promises';
import { createRequire } from 'node:module';
import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { AppError } from '../../utils/errors.js';

const sharp = createRequire(import.meta.url)('sharp') as unknown as (
  input: string,
  options?: { limitInputPixels?: number },
) => import('sharp').Sharp;

/**
 * 图床缩略图：320px WebP，按图片内容 key 缓存。
 */
export async function imageHostThumbnail(source: string, key: string): Promise<string> {
  const dir = appPath('thumbnails', 'image-host');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${key}-320.webp`);

  if (existsSync(target)) return target;

  const temp = join(dir, `.${key}-320-${Date.now()}.tmp`);
  try {
    await sharp(source, { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(320, 320, { fit: 'inside', withoutEnlargement: true })
      .webp({ quality: 78 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成缩略图');
  }

  return target;
}
