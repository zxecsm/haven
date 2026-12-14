import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';

/**
 * 图床缩略图：320px WebP，按图片内容 key 缓存。
 */
export async function imageHostThumbnail(source: string, key: string): Promise<string> {
  const target = join(appPath('thumbnails', 'image-host'), `${key}-320.webp`);
  await ensureThumbnail({
    source,
    target,
    size: 320,
    fit: 'inside',
    quality: 78,
    failMessage: '无法生成缩略图',
    oversizeMessage: '图片尺寸过大，无法生成缩略图',
  });
  return target;
}
