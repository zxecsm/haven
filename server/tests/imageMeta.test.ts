import { createRequire } from 'node:module';

import { describe, expect, it, vi } from 'vitest';

vi.mock('image-size', () => ({
  imageSize: () => {
    throw new Error('Invalid jpg, input is truncated');
  },
}));

import { readImageMeta } from '../src/utils/imageMeta.js';

const sharp = createRequire(import.meta.url)('sharp') as (input: {
  create: { width: number; height: number; channels: 3; background: string };
}) => { jpeg: () => { toBuffer: () => Promise<Buffer> } };

describe('图片元数据解析', () => {
  it('image-size 误报截断时使用 sharp 兜底', async () => {
    const buffer = await sharp({
      create: { width: 3, height: 2, channels: 3, background: '#ffffff' },
    })
      .jpeg()
      .toBuffer();

    await expect(readImageMeta(buffer)).resolves.toEqual({
      width: 3,
      height: 2,
      type: 'jpg',
    });
  });
});
