import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';
import { blobPath } from '../library/service.js';

/**
 * 壁纸缩略图。
 *
 * 壁纸本体是内容寻址（BLAKE3），同一张图不会变化，直接用 hash 做缓存文件名；
 * 首次访问生成 480px WebP，之后直接读缓存。完整预览和桌面背景都使用原图。
 */
export async function wallpaperThumbnail(hash: string): Promise<string> {
  const target = join(appPath('thumbnails', 'wallpapers'), `${hash}-v3.webp`);
  await ensureThumbnail({
    source: blobPath(hash),
    target,
    size: 480,
    fit: 'inside',
    quality: 82,
    failMessage: '无法生成缩略图',
    oversizeMessage: '图片尺寸过大，无法生成缩略图',
  });
  return target;
}
