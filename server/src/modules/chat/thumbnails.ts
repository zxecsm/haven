import { join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { ensureThumbnail } from '../../utils/thumbnail.js';
import { blobPath } from '../library/service.js';

/**
 * 聊天图片缩略图。
 *
 * 附件本身是内容寻址（BLAKE3），同一张图不会变，所以直接用 hash 做缓存文件名；
 * 首次访问生成 320px WebP，之后直接读缓存。
 */
export async function chatThumbnail(hash: string): Promise<string> {
  const target = join(appPath('thumbnails', 'chat'), `${hash}-320.webp`);
  await ensureThumbnail({
    source: blobPath(hash),
    target,
    size: 320,
    fit: 'inside',
    quality: 78,
    failMessage: '无法生成缩略图',
    oversizeMessage: '图片尺寸过大，无法生成缩略图',
  });
  return target;
}
