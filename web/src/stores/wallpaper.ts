import { StorageSerializers, useStorage } from '@vueuse/core';
import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

import { wallpapersApi, type WallpaperSlots as ApiWallpaperSlots } from '@/api/wallpapers';
import type { Wallpaper } from '@/types/api';

export type WallpaperSlotType = 'desktop' | 'mobile';
export type WallpaperSlots = Record<WallpaperSlotType, Wallpaper | null>;
export interface WallpaperHistoryEntry {
  wallpaper: Wallpaper;
  appliedAt: number;
}

const EMPTY_SLOTS: WallpaperSlots = { desktop: null, mobile: null };

/**
 * 服务端保存当前用户应用的桌面/手机壁纸，localStorage 仅作为首屏缓存。
 * 桌面上根据当前窗口大小选择使用哪一套。
 */
export const useWallpaperStore = defineStore('wallpaper', () => {
  const users = useStorage<Record<string, WallpaperSlots>>(
    'haven:wallpaper:slots:v1',
    {},
    undefined,
    { serializer: StorageSerializers.object },
  );
  const loaded = ref<Record<string, boolean>>({});
  const loading = new Map<string, Promise<void>>();
  const switching = ref(false);
  const switchingType = ref<WallpaperSlotType | null>(null);
  const HISTORY_LIMIT = 100;
  const history = useStorage<Record<string, WallpaperHistoryEntry[]>>(
    'haven:wallpaper:history:v2',
    {},
    undefined,
    { serializer: StorageSerializers.object },
  );
  function recent(userId: string): WallpaperHistoryEntry[] {
    return history.value[userId] ?? [];
  }

  function remember(userId: string, wallpaper: Wallpaper): void {
    const list = recent(userId).filter((entry) => entry.wallpaper.id !== wallpaper.id);
    list.unshift({ wallpaper, appliedAt: Date.now() });
    history.value = { ...history.value, [userId]: list.slice(0, HISTORY_LIMIT) };
  }

  function clearHistory(userId: string): void {
    const next = { ...history.value };
    delete next[userId];
    history.value = next;
  }

  function removeHistory(userId: string, entry: WallpaperHistoryEntry): void {
    removeHistoryMany(userId, [entry]);
  }

  function removeHistoryMany(userId: string, entries: WallpaperHistoryEntry[]): void {
    const removed = new Set(entries.map((entry) => `${entry.wallpaper.id}:${entry.appliedAt}`));
    const list = recent(userId).filter(
      (item) => !removed.has(`${item.wallpaper.id}:${item.appliedAt}`),
    );
    history.value = { ...history.value, [userId]: list };
  }

  /** 批量同步历史条目里壁纸的收藏状态 */
  function setHistoryFavorite(
    userId: string,
    wallpaperIds: Iterable<string>,
    favorite: boolean,
  ): void {
    const ids = new Set(wallpaperIds);
    const list = recent(userId).map((entry) =>
      ids.has(entry.wallpaper.id)
        ? { ...entry, wallpaper: { ...entry.wallpaper, favorite } }
        : entry,
    );
    history.value = { ...history.value, [userId]: list };
  }

  /** 历史条目里的壁纸快照同步（收藏状态变化时更新同 id 的所有条目） */
  function updateHistoryWallpaper(userId: string, wallpaperId: string, wallpaper: Wallpaper): void {
    const list = recent(userId).map((entry) =>
      entry.wallpaper.id === wallpaperId ? { ...entry, wallpaper } : entry,
    );
    history.value = { ...history.value, [userId]: list };
  }

  function slots(userId: string): WallpaperSlots {
    return users.value[userId] ?? EMPTY_SLOTS;
  }

  function get(userId: string, type: WallpaperSlotType): Wallpaper | null {
    return slots(userId)[type];
  }

  function isLoaded(userId: string): boolean {
    return loaded.value[userId] === true;
  }

  function applySlots(userId: string, next: ApiWallpaperSlots): void {
    users.value = {
      ...users.value,
      [userId]: {
        desktop: next.desktop,
        mobile: next.mobile,
      },
    };
    loaded.value = { ...loaded.value, [userId]: true };
  }

  async function load(userId: string, force = false): Promise<void> {
    if (!userId) return;
    const pending = loading.get(userId);
    if (pending) {
      if (!force) return pending;
      // 强制刷新时等旧请求结束再发新请求，避免返回重连前已经过期的结果
      try {
        await pending;
      } catch {
        // 忽略旧请求失败
      }
    }

    const request = (async () => {
      try {
        applySlots(userId, await wallpapersApi.slots());
      } catch {
        // 网络失败时继续使用本地缓存，避免桌面空白；不标记已加载，等重连后重试
      }
    })();
    loading.set(userId, request);
    try {
      await request;
    } finally {
      if (loading.get(userId) === request) loading.delete(userId);
    }
  }

  async function apply(userId: string, wallpaper: Wallpaper): Promise<void> {
    applySlots(userId, await wallpapersApi.setSlot(wallpaper.type, wallpaper.id));
    remember(userId, wallpaper);
  }

  async function clear(userId: string, type: WallpaperSlotType): Promise<void> {
    applySlots(userId, await wallpapersApi.setSlot(type, null));
  }

  /** 壁纸被删除后先更新本地显示，服务端槽位由数据库外键和实时事件清理 */
  function clearItem(userId: string, id: string): void {
    const current = slots(userId);
    const next: WallpaperSlots = { ...current };
    let changed = false;
    if (next.desktop?.id === id) {
      next.desktop = null;
      changed = true;
    }
    if (next.mobile?.id === id) {
      next.mobile = null;
      changed = true;
    }
    if (changed) {
      users.value = { ...users.value, [userId]: next };
    }
  }

  function displayUrl(item: Wallpaper): string {
    return item.url;
  }

  function preload(url: string): Promise<void> {
    return new Promise((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve();
      image.onerror = () => reject(new Error('壁纸加载失败'));
      image.src = url;
    });
  }

  async function switchRandom(userId: string, type: WallpaperSlotType): Promise<Wallpaper | null> {
    if (switching.value) return null;
    switching.value = true;
    switchingType.value = type;
    try {
      const item = await wallpapersApi.random(type);
      if (!item) return null;

      try {
        await preload(displayUrl(item));
      } catch {
        await preload(item.url);
      }

      await apply(userId, item);
      // 给桌面壁纸淡入淡出留出时间，风车保持加速状态
      await new Promise((resolve) => window.setTimeout(resolve, 750));
      return item;
    } finally {
      switching.value = false;
      switchingType.value = null;
    }
  }

  return {
    get,
    slots,
    isLoaded,
    load,
    applySlots,
    apply,
    clear,
    clearItem,
    recent,
    clearHistory,
    removeHistory,
    removeHistoryMany,
    updateHistoryWallpaper,
    setHistoryFavorite,
    switching,
    switchingType,
    switchRandom,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useWallpaperStore, import.meta.hot));
}
