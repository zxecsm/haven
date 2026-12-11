import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { describe, expect, it } from 'vitest';

describe('配置兼容', () => {
  it('旧的 limits.music.queue 配置会被读入后移除', async () => {
    const dir = mkdtempSync(join(tmpdir(), 'haven-cfg-'));

    try {
      process.env.HAVEN_DATA_DIR = dir;
      mkdirSync(join(dir, '.h_config'), { recursive: true });
      writeFileSync(
        join(dir, '.h_config', 'config.json'),
        JSON.stringify({
          configVersion: 999,
          limits: { music: { playlistTracks: 1234, queue: 777 } },
        }),
      );

      const { getConfig } = await import('../src/config/index.js');
      const limits = getConfig().limits.music as unknown as Record<string, unknown>;
      expect(limits.playlistTracks).toBe(1234);
      expect(Object.prototype.hasOwnProperty.call(limits, 'queue')).toBe(false);

      const saved = JSON.parse(readFileSync(join(dir, '.h_config', 'config.json'), 'utf8'));
      expect(saved.limits.music.playlistTracks).toBe(1234);
      expect('queue' in saved.limits.music).toBe(false);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});
