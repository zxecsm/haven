import { useStorage } from '@vueuse/core';
import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, ref } from 'vue';
import type { Component } from 'vue';

import { appRegistry, type AppKey } from '@/desktop/registry';
import { viewportRem } from '@/utils/rem';
import { setCurrentWindowId } from '@/utils/requestActivity';

/**
 * 任务栏高度（rem）。CSS 变量 --h-taskbar 与这里必须保持一致。
 */
export const TASKBAR_HEIGHT_REM = 3;

const MIN_WIDTH_REM = 23.75; // 380px @1x
const MIN_HEIGHT_REM = 16.25; // 260px @1x
const KEEP_VISIBLE_REM = 7.5;

/** 窗口几何全部用 rem：缩放界面时窗口会等比变化，而不是跑出屏幕 */
export interface WindowRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface WindowItem {
  id: string;
  app: AppKey;
  /** 几何记忆的键，默认用 app 名，同一应用多实例时可传 key 区分 */
  geoKey: string;
  title: string;
  icon: Component;
  props: Record<string, unknown>;
  rect: WindowRect;
  restoreRect: WindowRect | null;
  z: number;
  maximized: boolean;
  minimized: boolean;
  /** 置顶窗口始终排在普通窗口之上 */
  alwaysOnTop: boolean;
}

export interface OpenOptions {
  title?: string;
  props?: Record<string, unknown>;
  key?: string;
  rect?: Partial<WindowRect>;
  singleton?: boolean;
}

let zCounter = 10;
let seq = 0;

/** 置顶窗口的基础层级；与普通窗口的 z 相加，保证置顶始终在上面 */
export const PIN_Z_BASE = 100_000;

export function effectiveZ(win: Pick<WindowItem, 'z' | 'alwaysOnTop'>): number {
  return (win.alwaysOnTop ? PIN_Z_BASE : 0) + win.z;
}

function clampRect(rect: WindowRect): WindowRect {
  const { width: vw, height: vhFull } = viewportRem();
  const vh = vhFull - TASKBAR_HEIGHT_REM;

  const w = Math.min(Math.max(rect.w, MIN_WIDTH_REM), Math.max(MIN_WIDTH_REM, vw));
  const h = Math.min(Math.max(rect.h, MIN_HEIGHT_REM), Math.max(MIN_HEIGHT_REM, vh));

  // 允许窗口部分移出边界，但至少保留一块标题栏区域方便拖回来
  const x = Math.min(Math.max(rect.x, KEEP_VISIBLE_REM - w), Math.max(0, vw - KEEP_VISIBLE_REM));
  const y = Math.min(
    Math.max(rect.y, TASKBAR_HEIGHT_REM),
    Math.max(TASKBAR_HEIGHT_REM, vhFull - 4),
  );

  return { x, y, w, h };
}

export const useWindowStore = defineStore('windows', () => {
  const windows = ref<WindowItem[]>([]);
  /** 移动端最近任务卡片是否打开 */
  const switcherOpen = ref(false);
  // v1：单位从 px 改成 rem，换 key 避免读到旧数据
  const geometry = useStorage<Record<string, WindowRect>>('haven:window-geometry:v1', {});

  // 激活窗口只按 z 判断；置顶只影响渲染层级，不抢焦点高亮
  const topId = computed(() => {
    const visible = windows.value.filter((win) => !win.minimized);
    if (visible.length === 0) return null;
    return visible.reduce((top, win) => (win.z > top.z ? win : top)).id;
  });

  function find(id: string): WindowItem | undefined {
    return windows.value.find((win) => win.id === id);
  }

  function focus(id: string): void {
    const win = find(id);
    if (!win) return;
    win.minimized = false;
    win.z = ++zCounter;
    setCurrentWindowId(id);
  }

  function open(app: AppKey, options: OpenOptions = {}): string {
    const definition = appRegistry[app];
    const geoKey = options.key ? `${app}:${options.key}` : app;

    if (options.singleton) {
      const existing = windows.value.find((win) => win.app === app && win.geoKey === geoKey);
      if (existing) {
        focus(existing.id);
        return existing.id;
      }
    }

    const saved = geometry.value[geoKey];
    const offset = (windows.value.length % 6) * 1.75;
    const merged: WindowRect = {
      x: 6 + offset,
      y: TASKBAR_HEIGHT_REM + 1.5 + offset,
      w: 52.5,
      h: 35,
      ...saved,
      ...options.rect,
    };

    // 首次打开时让窗口落在可用区域内；已有记忆尺寸则尊重用户选择
    if (!saved && options.rect?.h === undefined && options.rect?.y === undefined) {
      const { height: vhFull } = viewportRem();
      merged.h = Math.min(merged.h, Math.max(MIN_HEIGHT_REM, vhFull - merged.y - 0.75));
    }

    const rect = clampRect(merged);

    seq += 1;
    const win: WindowItem = {
      id: `${app}-${seq}`,
      app,
      geoKey,
      title: options.title ?? definition.title,
      icon: definition.icon,
      props: options.props ?? {},
      rect,
      restoreRect: null,
      z: ++zCounter,
      maximized: false,
      minimized: false,
      alwaysOnTop: false,
    };

    windows.value.push(win);
    setCurrentWindowId(win.id);
    return win.id;
  }

  function close(id: string): void {
    windows.value = windows.value.filter((win) => win.id !== id);
    setCurrentWindowId(topId.value);
  }

  function toggleAlwaysOnTop(id: string): void {
    const win = find(id);
    if (!win) return;
    win.alwaysOnTop = !win.alwaysOnTop;
    focus(id);
  }

  function minimize(id: string): void {
    const win = find(id);
    if (!win) return;
    win.minimized = true;
    setCurrentWindowId(topId.value);
  }

  function toggleMaximize(id: string): void {
    const win = find(id);
    if (!win) return;

    if (win.maximized) {
      if (win.restoreRect) win.rect = win.restoreRect;
      win.restoreRect = null;
      win.maximized = false;
    } else {
      win.restoreRect = { ...win.rect };
      win.maximized = true;
    }
    focus(id);
  }

  function setRect(id: string, rect: WindowRect, persist = false): void {
    const win = find(id);
    if (!win || win.maximized) return;
    win.rect = clampRect(rect);
    if (persist) geometry.value[win.geoKey] = { ...win.rect };
  }

  function persistRect(id: string): void {
    const win = find(id);
    if (!win || win.maximized) return;
    geometry.value[win.geoKey] = { ...win.rect };
  }

  /** 缩放比例变化后，把已有窗口重新约束到新的视口范围 */
  function refit(): void {
    for (const win of windows.value) {
      if (win.maximized) continue;
      win.rect = clampRect(win.rect);
      geometry.value[win.geoKey] = { ...win.rect };
    }
  }

  /** 任务栏拖拽排序：把 id 放到 targetId 前面或后面 */
  function reorder(id: string, targetId: string, after = false): void {
    if (id === targetId) return;
    const list = [...windows.value];
    const from = list.findIndex((win) => win.id === id);
    if (from < 0) return;

    const [item] = list.splice(from, 1);
    const targetIndex = list.findIndex((win) => win.id === targetId);
    if (!item || targetIndex < 0) return;

    list.splice(targetIndex + (after ? 1 : 0), 0, item);
    windows.value = list;
  }

  /** 关闭所有窗口 */
  function closeAll(): void {
    windows.value = [];
    setCurrentWindowId(null);
  }

  /** 最小化所有窗口，任务栏标签保留，可逐个恢复 */
  function minimizeAll(): void {
    for (const win of windows.value) win.minimized = true;
    setCurrentWindowId(null);
  }

  function openSwitcher(): void {
    switcherOpen.value = true;
  }

  function closeSwitcher(): void {
    switcherOpen.value = false;
  }

  function toggleSwitcher(): void {
    switcherOpen.value = !switcherOpen.value;
  }

  return {
    windows,
    switcherOpen,
    topId,
    open,
    close,
    closeAll,
    minimize,
    minimizeAll,
    focus,
    toggleMaximize,
    toggleAlwaysOnTop,
    setRect,
    persistRect,
    refit,
    reorder,
    openSwitcher,
    closeSwitcher,
    toggleSwitcher,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useWindowStore, import.meta.hot));
}
