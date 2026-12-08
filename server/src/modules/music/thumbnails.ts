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

/** 只缓存这几档，避免任意 size 生成无限文件 */
const COVER_SIZES = [64, 128, 256, 512] as const;

export function normalizeCoverSize(size: number): number {
  return COVER_SIZES.reduce((best, current) =>
    Math.abs(current - size) < Math.abs(best - size) ? current : best,
  );
}

/** 音乐封面缓存：尺寸固定 + WebP，列表里避免下载原始大图 */
export async function musicCoverThumbnail(hash: string, size: number): Promise<string> {
  const normalized = normalizeCoverSize(Number(size) || 128);
  const dir = appPath('thumbnails', 'music');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${hash}-${normalized}.webp`);
  if (existsSync(target)) return target;

  const temp = join(dir, `.${hash}-${normalized}-${Date.now()}.tmp`);
  try {
    await sharp(blobPath(hash), { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(normalized, normalized, { fit: 'cover' })
      .webp({ quality: 82 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成封面缩略图');
  }

  return target;
}
