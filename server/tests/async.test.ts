import { describe, expect, it } from 'vitest';

import { mapLimit } from '../src/utils/async.js';

describe('mapLimit', () => {
  it('保持输入顺序', async () => {
    const result = await mapLimit([3, 1, 2], 2, async (value) => {
      await new Promise((resolve) => setTimeout(resolve, value));
      return value * 2;
    });
    expect(result).toEqual([6, 2, 4]);
  });

  it('并发数不超过 limit，且确实并发', async () => {
    let active = 0;
    let peak = 0;
    await mapLimit(
      Array.from({ length: 20 }, (_, index) => index),
      4,
      async () => {
        active += 1;
        peak = Math.max(peak, active);
        await new Promise((resolve) => setTimeout(resolve, 5));
        active -= 1;
      },
    );
    expect(peak).toBeLessThanOrEqual(4);
    expect(peak).toBeGreaterThan(1);
  });

  it('空数组直接返回空数组', async () => {
    expect(await mapLimit([], 4, async () => 1)).toEqual([]);
  });
});
