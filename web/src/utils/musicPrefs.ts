import { useStorage } from '@vueuse/core';
import type { Ref } from 'vue';

import type { MusicRepeat } from '@/types/api';

export type PlayerPlayMode = 'all' | 'one' | 'shuffle';

export const DEFAULT_VOLUME = 0.8;
export const DEFAULT_PLAY_MODE: PlayerPlayMode = 'all';

const VOLUME_KEY = 'haven:music:volume';
const PLAY_MODE_KEY = 'haven:music:play-mode';

/** 音量 0 也是有效偏好（静音），只把非法值拉回默认 */
export function normalizeVolume(value: unknown): number {
  const num = Number(value);
  if (!Number.isFinite(num)) return DEFAULT_VOLUME;
  return Math.min(1, Math.max(0, num));
}

export function normalizePlayMode(value: unknown): PlayerPlayMode {
  return value === 'one' || value === 'shuffle' ? value : DEFAULT_PLAY_MODE;
}

/** 运行态的 repeat / shuffle 折叠成 UI 三态，和远端协议里的 repeat='off' 互不影响 */
export function toPlayMode(repeat: MusicRepeat, shuffle: boolean): PlayerPlayMode {
  if (shuffle) return 'shuffle';
  return repeat === 'one' ? 'one' : 'all';
}

/**
 * 音量和播放模式是跨窗口复用的偏好，存 localStorage；
 * 但只在启动时读一次、之后写回，不监听 storage 事件：
 * 音乐模块一个窗口就是一台可被远程控制的设备，跨窗口实时同步会互相改状态。
 */
export function useVolumePref(): Ref<number> {
  const volume = useStorage<number>(VOLUME_KEY, DEFAULT_VOLUME, localStorage, {
    listenToStorageChanges: false,
  });
  const normalized = normalizeVolume(volume.value);
  if (normalized !== volume.value) volume.value = normalized;
  return volume;
}

export function usePlayModePref(): Ref<PlayerPlayMode> {
  const mode = useStorage<PlayerPlayMode>(PLAY_MODE_KEY, DEFAULT_PLAY_MODE, localStorage, {
    listenToStorageChanges: false,
  });
  const normalized = normalizePlayMode(mode.value);
  if (normalized !== mode.value) mode.value = normalized;
  return mode;
}
