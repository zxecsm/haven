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

const LANDSCAPE_PRESETS: ReadonlyArray<readonly [number, number]> = [
  [1280, 720],
  [1920, 1080],
  [2560, 1440],
  [3840, 2160],
];

const PORTRAIT_PRESETS: ReadonlyArray<readonly [number, number]> = [
  [720, 1280],
  [1080, 1920],
  [1440, 2560],
  [2160, 3840],
];

/** 把任意视口尺寸收敛到少量固定档位，避免缓存文件无限增长 */
export function normalizeDisplaySize(width: number, height: number): [number, number] {
  const presets = width >= height ? LANDSCAPE_PRESETS : PORTRAIT_PRESETS;
  let best = presets[0] as readonly [number, number];
  let bestScore = Number.POSITIVE_INFINITY;
  for (const preset of presets) {
    const score =
      Math.abs(preset[0] - width) / preset[0] + Math.abs(preset[1] - height) / preset[1];
    if (score < bestScore) {
      bestScore = score;
      best = preset;
    }
  }
  return [best[0], best[1]];
}

/**
 * 壁纸缩略图。
 *
 * 壁纸本体是内容寻址（BLAKE3），同一张图不会变化，直接用 hash 做缓存文件名；
 * 首次访问生成 480px WebP，之后直接读缓存。
 */
export async function wallpaperThumbnail(hash: string): Promise<string> {
  const dir = appPath('thumbnails', 'wallpapers');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${hash}-v2.webp`);

  if (existsSync(target)) return target;

  const temp = join(dir, `.${hash}-v2-${Date.now()}.tmp`);
  try {
    await sharp(blobPath(hash), { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(960, 960, { fit: 'inside', withoutEnlargement: true })
      .webp({ quality: 82 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成缩略图');
  }

  return target;
}

/**
 * 桌面壁纸显示图：按视口尺寸用 Lanczos 缩放并轻度锐化。
 * 避免浏览器直接拿超大原图做缩放，减少发虚和 GPU 纹理缩放带来的模糊。
 */
export async function wallpaperDisplay(
  hash: string,
  width: number,
  height: number,
): Promise<string> {
  const dir = appPath('thumbnails', 'wallpapers');
  await mkdir(dir, { recursive: true });
  const target = join(dir, `${hash}-display-${width}x${height}.webp`);

  if (existsSync(target)) return target;

  const temp = join(dir, `.${hash}-${width}x${height}-${Date.now()}.tmp`);
  try {
    await sharp(blobPath(hash), { limitInputPixels: 80_000_000 })
      .rotate()
      .resize(width, height, {
        fit: 'cover',
        position: 'centre',
        kernel: 'lanczos3',
        withoutEnlargement: false,
      })
      .sharpen({ sigma: 0.55 })
      .webp({ quality: 90, effort: 4 })
      .toFile(temp);
    await rename(temp, target);
  } catch {
    await unlink(temp).catch(() => undefined);
    throw AppError.badRequest('无法生成壁纸显示图');
  }

  return target;
}
