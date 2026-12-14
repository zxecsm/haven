import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';
import { blobPath } from '../library/service.js';

/** 音乐封面缓存：统一 320px WebP，播放器和封面预览使用原图 */
export async function musicCoverThumbnail(hash: string): Promise<string> {
  const target = join(appPath('thumbnails', 'music'), `${hash}-320.webp`);
  await ensureThumbnail({
    source: blobPath(hash),
    target,
    size: 320,
    fit: 'cover',
    quality: 82,
    failMessage: '无法生成封面缩略图',
    oversizeMessage: '封面尺寸过大，无法生成缩略图',
  });
  return target;
}
