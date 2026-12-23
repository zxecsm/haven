import { StorageSerializers, useStorage } from '@vueuse/core';
import { acceptHMRUpdate, defineStore } from 'pinia';

import type { MusicTrack } from '@/types/api';

/** 歌词体积较大且历史列表用不到，快照里不保存 */
export type MusicHistoryTrack = Omit<MusicTrack, 'lyrics'>;

export interface MusicHistoryEntry {
  track: MusicHistoryTrack;
  playedAt: number;
}

const HISTORY_LIMIT = 200;

function snapshotTrack(track: MusicTrack): MusicHistoryTrack {
  const { lyrics: _lyrics, ...snapshot } = track;
  return snapshot;
}

function snapshotPatch(patch: Partial<MusicTrack>): Partial<MusicHistoryTrack> {
  const { lyrics: _lyrics, ...rest } = patch;
  return rest;
}

function entryKey(entry: MusicHistoryEntry): string {
  return `${entry.track.id}:${entry.playedAt}`;
}

/**
 * 本地播放历史：仅存当前浏览器 localStorage，按用户隔离，最多保留 200 条。
 * 同一首歌重复播放时移到最前，不产生重复条目。
 */
export const useMusicHistoryStore = defineStore('musicHistory', () => {
  const history = useStorage<Record<string, MusicHistoryEntry[]>>(
    'haven:music:history:v1',
    {},
    undefined,
    { serializer: StorageSerializers.object },
  );

  function recent(userId: string): MusicHistoryEntry[] {
    if (!userId) return [];
    return history.value[userId] ?? [];
  }

  function record(userId: string, track: MusicTrack): void {
    if (!userId || !track.id) return;
    const list = recent(userId);
    if (list[0]?.track.id === track.id) return;
    const next = [
      { track: snapshotTrack(track), playedAt: Date.now() },
      ...list.filter((entry) => entry.track.id !== track.id),
    ].slice(0, HISTORY_LIMIT);
    history.value = { ...history.value, [userId]: next };
  }

  function removeHistoryMany(userId: string, entries: MusicHistoryEntry[]): void {
    if (!userId || entries.length === 0) return;
    const removed = new Set(entries.map(entryKey));
    const list = recent(userId).filter((entry) => !removed.has(entryKey(entry)));
    history.value = { ...history.value, [userId]: list };
  }

  function removeByTrackIds(userId: string, trackIds: Iterable<string>): void {
    if (!userId) return;
    const ids = new Set(trackIds);
    if (ids.size === 0) return;
    const list = recent(userId).filter((entry) => !ids.has(entry.track.id));
    history.value = { ...history.value, [userId]: list };
  }

  function clearHistory(userId: string): void {
    if (!userId) return;
    const next = { ...history.value };
    delete next[userId];
    history.value = next;
  }

  /** 歌曲信息、收藏状态、可见性等变化后同步历史快照 */
  function updateHistoryTrack(userId: string, trackId: string, patch: Partial<MusicTrack>): void {
    if (!userId || !trackId) return;
    const list = recent(userId);
    if (!list.some((entry) => entry.track.id === trackId)) return;
    const safePatch = snapshotPatch(patch);
    const next = list.map((entry) =>
      entry.track.id === trackId ? { ...entry, track: { ...entry.track, ...safePatch } } : entry,
    );
    history.value = { ...history.value, [userId]: next };
  }

  return {
    recent,
    record,
    removeHistoryMany,
    removeByTrackIds,
    clearHistory,
    updateHistoryTrack,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useMusicHistoryStore, import.meta.hot));
}
