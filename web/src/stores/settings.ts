import { usePreferredDark, useStorage } from '@vueuse/core';
import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, watchEffect } from 'vue';
import type { Component } from 'vue';

import IconMonitor from '~icons/lucide/monitor';
import IconMoon from '~icons/lucide/moon';
import IconSun from '~icons/lucide/sun';

import { appRegistry, type AppKey } from '@/desktop/registry';
import { BASE_FONT_SIZE, setRootFontSize } from '@/utils/rem';

export type ThemeMode = 'dark' | 'light' | 'auto';
export type AccentName = 'cyan' | 'indigo' | 'emerald' | 'amber' | 'rose';
export type WindowStyle = 'windows' | 'macos';

export const WINDOW_STYLE_OPTIONS: Array<{ value: WindowStyle; label: string }> = [
  { value: 'windows', label: 'Windows' },
  { value: 'macos', label: 'macOS' },
];

export const THEME_OPTIONS: Array<{ value: ThemeMode; label: string; icon: Component }> = [
  { value: 'dark', label: '深色', icon: IconMoon },
  { value: 'light', label: '浅色', icon: IconSun },
  { value: 'auto', label: '跟随', icon: IconMonitor },
];

/** 强调色只改 CSS 变量，主题细节由 tokens.css 里的 color-mix 推导 */
export const ACCENT_OPTIONS: Array<{ value: AccentName; label: string; color: string }> = [
  { value: 'cyan', label: '青', color: '#22d3ee' },
  { value: 'indigo', label: '靛蓝', color: '#6366f1' },
  { value: 'emerald', label: '翠绿', color: '#34d399' },
  { value: 'amber', label: '琥珀', color: '#fbbf24' },
  { value: 'rose', label: '玫红', color: '#fb7185' },
];

export const MIN_SCALE = 0.8;
export const MAX_SCALE = 1.4;
export const SCALE_STEP = 0.1;
export const MAX_PINNED_APPS = 5;

/** 只保留桌面应用、去重并限制数量，避免旧缓存里的非法 app key 进入任务栏 */
function normalizePinnedApps(value: unknown): AppKey[] {
  if (!Array.isArray(value)) return [];
  const out: AppKey[] = [];
  for (const item of value) {
    if (typeof item !== 'string') continue;
    const key = item as AppKey;
    if (!appRegistry[key]?.desktop || out.includes(key)) continue;
    out.push(key);
    if (out.length >= MAX_PINNED_APPS) break;
  }
  return out;
}

/** 缩放值取一位小数，避免浮点累积成 1.2000000000000002 */
function normalizeScale(value: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, Math.round(value * 10) / 10));
}

export const useSettingsStore = defineStore('settings', () => {
  const theme = useStorage<ThemeMode>('haven:theme', 'dark');
  const accent = useStorage<AccentName>('haven:accent', 'cyan');
  const scale = useStorage<number>('haven:scale', 1);
  const windowStyle = useStorage<WindowStyle>('haven:window-style', 'windows');
  const wallpaperBlur = useStorage<number>('haven:wallpaper-blur', 0);
  const wallpaperGrayscale = useStorage<number>('haven:wallpaper-grayscale', 0);
  const clickHearts = useStorage<boolean>('haven:click-hearts', true);
  const pinnedApps = useStorage<AppKey[]>('haven:taskbar-pinned', ['search']);
  /** 保持屏幕常亮 / 保持连接：按浏览器保存，默认关闭 */
  const keepAwake = useStorage<boolean>('haven:keep-awake', false);

  const normalizedPins = normalizePinnedApps(pinnedApps.value);
  if (!Array.isArray(pinnedApps.value) || normalizedPins.length !== pinnedApps.value.length) {
    pinnedApps.value = normalizedPins;
  }

  const prefersDark = usePreferredDark();

  const isDark = computed(() =>
    theme.value === 'auto' ? prefersDark.value : theme.value === 'dark',
  );
  const percent = computed(() => `${Math.round(scale.value * 100)}%`);
  const canZoomIn = computed(() => scale.value < MAX_SCALE - 0.001);
  const canZoomOut = computed(() => scale.value > MIN_SCALE + 0.001);

  function zoomIn(): void {
    scale.value = normalizeScale(scale.value + SCALE_STEP);
  }

  function zoomOut(): void {
    scale.value = normalizeScale(scale.value - SCALE_STEP);
  }

  function resetZoom(): void {
    scale.value = 1;
  }

  function isPinned(app: AppKey): boolean {
    return pinnedApps.value.includes(app);
  }

  function pinApp(app: AppKey): boolean {
    if (!appRegistry[app]?.desktop) return false;
    if (isPinned(app)) return true;
    if (pinnedApps.value.length >= MAX_PINNED_APPS) return false;
    pinnedApps.value = [...pinnedApps.value, app];
    return true;
  }

  function unpinApp(app: AppKey): void {
    pinnedApps.value = pinnedApps.value.filter((key) => key !== app);
  }

  function togglePinnedApp(app: AppKey): boolean {
    if (isPinned(app)) {
      unpinApp(app);
      return true;
    }
    return pinApp(app);
  }

  /** 壁纸模糊度 / 黑白度：限制范围，旧版本存进来的值也不会越界 */
  function setWallpaperBlur(value: number): void {
    wallpaperBlur.value = Math.min(24, Math.max(0, Math.round(Number(value) || 0)));
  }

  function setWallpaperGrayscale(value: number): void {
    wallpaperGrayscale.value = Math.min(100, Math.max(0, Math.round(Number(value) || 0)));
  }

  function setKeepAwake(value: boolean): void {
    keepAwake.value = value;
  }

  /**
   * 把设置同步到 DOM：
   * - data-theme / data-accent 驱动 CSS 变量
   * - data-window-style 驱动弹窗关闭按钮的 macOS 主题（overlays.css）
   * - font-size 驱动所有 rem 尺寸
   */
  watchEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = isDark.value ? 'dark' : 'light';
    root.dataset.accent = accent.value;
    root.dataset.windowStyle = windowStyle.value;

    const fontSize = BASE_FONT_SIZE * scale.value;
    root.style.fontSize = `${fontSize}px`;
    setRootFontSize(fontSize);

    // 移动端浏览器地址栏配色跟随主题
    document
      .getElementById('theme-color-meta')
      ?.setAttribute('content', isDark.value ? '#0b1220' : '#eef2f8');
  });

  return {
    theme,
    accent,
    scale,
    windowStyle,
    wallpaperBlur,
    wallpaperGrayscale,
    clickHearts,
    pinnedApps,
    keepAwake,
    setKeepAwake,
    isDark,
    percent,
    canZoomIn,
    canZoomOut,
    zoomIn,
    zoomOut,
    resetZoom,
    isPinned,
    pinApp,
    unpinApp,
    togglePinnedApp,
    setWallpaperBlur,
    setWallpaperGrayscale,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useSettingsStore, import.meta.hot));
}
