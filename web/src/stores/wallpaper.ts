import { StorageSerializers, useStorage } from '@vueuse/core';
import { defineStore } from 'pinia';
import { ref } from 'vue';

import { wallpapersApi, type WallpaperSlots as ApiWallpaperSlots } from '@/api/wallpapers';
import type { Wallpaper } from '@/types/api';

export type WallpaperSlotType = 'desktop' | 'mobile';
export type WallpaperSlots = Record<WallpaperSlotType, Wallpaper | null>;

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
  /** 老版本壁纸只存在本地，首次连上服务端时迁移一次 */
  const migrated = useStorage<Record<string, boolean>>(
    'haven:wallpaper:migrated:v1',
    {},
    undefined,
    { serializer: StorageSerializers.object },
  );
  const loaded = ref<Record<string, boolean>>({});
  const loading = new Map<string, Promise<void>>();
  const switching = ref(false);
  const switchingType = ref<WallpaperSlotType | null>(null);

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

  async function load(userId: string): Promise<void> {
    if (!userId) return;
    const pending = loading.get(userId);
    if (pending) return pending;

    const request = (async () => {
      try {
        const local = slots(userId);
        let next = await wallpapersApi.slots();

        // 升级后首次加载：把本地已有的壁纸选择迁移到服务端
        if (!migrated.value[userId]) {
          if (!next.desktop && local.desktop) {
            try {
              next = await wallpapersApi.setSlot('desktop', local.desktop.id);
            } catch {
              // 壁纸可能已被删除，保留服务端结果
            }
          }
          if (!next.mobile && local.mobile) {
            try {
              next = await wallpapersApi.setSlot('mobile', local.mobile.id);
            } catch {
              // 壁纸可能已被删除，保留服务端结果
            }
          }
          migrated.value = { ...migrated.value, [userId]: true };
        }

        applySlots(userId, next);
      } catch {
        // 网络失败时继续使用本地缓存，避免桌面空白
        loaded.value = { ...loaded.value, [userId]: true };
      }
    })();
    loading.set(userId, request);
    try {
      await request;
    } finally {
      loading.delete(userId);
    }
  }

  async function apply(userId: string, wallpaper: Wallpaper): Promise<void> {
    applySlots(userId, await wallpapersApi.setSlot(wallpaper.type, wallpaper.id));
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
    switching,
    switchingType,
    switchRandom,
  };
});
