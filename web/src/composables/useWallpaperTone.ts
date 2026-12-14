import { onBeforeUnmount, ref, watch, type Ref } from 'vue';

import { useSettingsStore } from '@/stores/settings';

/** 壁纸明暗，决定底部装饰剪影用浅色墨还是深色墨 */
export type WallpaperTone = 'dark' | 'light';

/** 采样画布尺寸：求平均亮度够用，越小越省 */
const SAMPLE_WIDTH = 32;
const SAMPLE_HEIGHT = 8;
/** 只取可见区域底部这一带（草坪 / 蒲公英所在处）的亮度 */
const BOTTOM_BAND = 0.22;
/** 平均相对亮度低于此值视为「深色壁纸」 */
const DARK_THRESHOLD = 0.52;
/** 壁纸层自身的透明度（见 Desktop.vue 的 .wallpaper-image） */
const WALLPAPER_OPACITY = 0.89;
/** 视口变化后重新采样的防抖时间 */
const RESIZE_DEBOUNCE = 200;

function relativeLuminance(r: number, g: number, b: number): number {
  return (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
}

/** 复刻 background-size: cover / background-position: center 的裁剪，返回可见源图矩形 */
function visibleSourceRect(
  image: HTMLImageElement,
  viewWidth: number,
  viewHeight: number,
): { x: number; y: number; width: number; height: number } {
  const iw = image.naturalWidth;
  const ih = image.naturalHeight;
  const imageAspect = iw / ih;
  const viewAspect = viewWidth / viewHeight;

  if (imageAspect > viewAspect) {
    const width = ih * viewAspect;
    return { x: (iw - width) / 2, y: 0, width, height: ih };
  }
  const height = iw / viewAspect;
  return { x: 0, y: (ih - height) / 2, width: iw, height };
}

/** 采样壁纸可见区域底部的平均亮度，判断明暗；无法采样时返回兜底值 */
function sampleTone(
  image: HTMLImageElement,
  fallback: WallpaperTone,
  backgroundLuminance: number,
): WallpaperTone {
  const viewWidth = window.innerWidth;
  const viewHeight = window.innerHeight;
  if (!image.naturalWidth || !image.naturalHeight || viewWidth <= 0 || viewHeight <= 0) {
    return fallback;
  }

  const rect = visibleSourceRect(image, viewWidth, viewHeight);
  const bandHeight = rect.height * BOTTOM_BAND;
  const canvas = document.createElement('canvas');
  canvas.width = SAMPLE_WIDTH;
  canvas.height = SAMPLE_HEIGHT;
  const context = canvas.getContext('2d');
  if (!context) return fallback;

  context.drawImage(
    image,
    rect.x,
    rect.y + rect.height - bandHeight,
    rect.width,
    bandHeight,
    0,
    0,
    SAMPLE_WIDTH,
    SAMPLE_HEIGHT,
  );

  let data: ImageData;
  try {
    data = context.getImageData(0, 0, SAMPLE_WIDTH, SAMPLE_HEIGHT);
  } catch {
    // 跨域图片会污染 canvas，取不到像素时回退到主题
    return fallback;
  }

  const pixels = data.data;
  let total = 0;
  for (let i = 0; i < pixels.length; i += 4) {
    total += relativeLuminance(pixels[i] ?? 0, pixels[i + 1] ?? 0, pixels[i + 2] ?? 0);
  }

  // 壁纸层不是全不透明，主题底色会透出来一点
  const average = total / (pixels.length / 4);
  const effective = average * WALLPAPER_OPACITY + backgroundLuminance * (1 - WALLPAPER_OPACITY);
  return effective < DARK_THRESHOLD ? 'dark' : 'light';
}

/**
 * 观察当前实际显示的壁纸地址，采样其底部亮度并同步到
 * <html data-wallpaper-tone="dark|light">，供底部装饰按壁纸明暗换墨色。
 * 没有壁纸或采样失败时回退到主题明暗。
 */
export function useWallpaperTone(url: Ref<string>): Ref<WallpaperTone> {
  const settings = useSettingsStore();
  const root = document.documentElement;
  const tone = ref<WallpaperTone>(settings.isDark ? 'dark' : 'light');
  let image: HTMLImageElement | null = null;
  let sequence = 0;
  let resizeTimer: ReturnType<typeof setTimeout> | null = null;

  const themeFallback = (): WallpaperTone => (settings.isDark ? 'dark' : 'light');
  const backgroundLuminance = (): number => (settings.isDark ? 0.02 : 0.9);

  function commit(next: WallpaperTone): void {
    tone.value = next;
    root.dataset.wallpaperTone = next;
  }

  function evaluate(): void {
    if (!image) {
      commit(themeFallback());
      return;
    }
    commit(sampleTone(image, themeFallback(), backgroundLuminance()));
  }

  function load(value: string): void {
    const current = ++sequence;
    if (!value) {
      image = null;
      commit(themeFallback());
      return;
    }

    const next = new Image();
    next.onload = () => {
      if (current !== sequence) return;
      image = next;
      evaluate();
    };
    next.onerror = () => {
      if (current !== sequence) return;
      image = null;
      commit(themeFallback());
    };
    next.src = value;
  }

  function onResize(): void {
    if (resizeTimer) clearTimeout(resizeTimer);
    resizeTimer = setTimeout(evaluate, RESIZE_DEBOUNCE);
  }

  watch(url, load, { immediate: true });
  // 没有壁纸时，主题切换要立刻反映到底部装饰
  watch(
    () => settings.isDark,
    () => {
      if (!url.value) commit(themeFallback());
    },
  );

  commit(tone.value);
  window.addEventListener('resize', onResize);

  onBeforeUnmount(() => {
    window.removeEventListener('resize', onResize);
    if (resizeTimer) clearTimeout(resizeTimer);
    root.removeAttribute('data-wallpaper-tone');
  });

  return tone;
}
