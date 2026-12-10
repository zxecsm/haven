import type { Directive } from 'vue';

import { imageFailed, markImageFailed } from '@/utils/imageError';

/**
 * 透明占位图：加载失败后替换掉浏览器默认的破图图标，再把占位图案绘制在背景上。
 * 用 320×240 而不是 1×1，是为了让没有写死宽高的图片（如文件预览）也不会塌成一条线；
 * 有固定宽高的图片不受内在尺寸影响。
 */
const TRANSPARENT_IMAGE =
  'data:image/svg+xml;charset=utf-8,%3Csvg%20xmlns=%22http://www.w3.org/2000/svg%22%20width=%22320%22%20height=%22240%22/%3E';

/** 照片类图片的占位图标：与 lucide image-off 一致的线性图标 */
const PLACEHOLDER_ICON = `data:image/svg+xml,${encodeURIComponent(
  '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#94a3b8" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="2.5"/><circle cx="8.5" cy="8.5" r="1.5"/><path d="m21 15-4.35-4.35a1 1 0 0 0-1.42 0L5 21"/><path d="m2 2 20 20"/></svg>',
)}`;

const PLACEHOLDER_STYLE = {
  backgroundColor: 'var(--h-surface)',
  backgroundImage: `url("${PLACEHOLDER_ICON}")`,
  backgroundRepeat: 'no-repeat',
  backgroundPosition: 'center',
  backgroundSize: 'min(2.5rem, 30%) auto',
};

interface ImageFallbackState {
  /** v-image-fallback 传入的备选地址，按顺序重试（通常是原图） */
  fallbacks: string[];
  /** 当前监听的 src，用于判断组件是否换了一张图 */
  lastSrc: string | null;
  /** 装饰性图片失败时直接隐藏，而不是画占位图 */
  hide: boolean;
  usingPlaceholder: boolean;
}

const states = new WeakMap<HTMLImageElement, ImageFallbackState>();

function readFallbacks(value: unknown): string[] {
  const list = Array.isArray(value) ? value : [value];
  const seen = new Set<string>();
  const result: string[] = [];

  for (const item of list) {
    if (typeof item !== 'string') continue;
    const url = item.trim();
    if (!url || seen.has(url)) continue;
    seen.add(url);
    result.push(url);
  }
  return result;
}

function clearPlaceholder(el: HTMLImageElement, state: ImageFallbackState): void {
  if (!state.usingPlaceholder) return;
  state.usingPlaceholder = false;
  el.classList.remove('is-img-fallback');
  el.style.backgroundColor = '';
  el.style.backgroundImage = '';
  el.style.backgroundRepeat = '';
  el.style.backgroundPosition = '';
  el.style.backgroundSize = '';
  el.style.visibility = '';
  el.removeAttribute('aria-hidden');
}

function useTransparentPixel(el: HTMLImageElement, state: ImageFallbackState): void {
  state.usingPlaceholder = true;
  state.lastSrc = TRANSPARENT_IMAGE;
  el.removeAttribute('srcset');
  el.setAttribute('src', TRANSPARENT_IMAGE);
}

function showPlaceholder(el: HTMLImageElement, state: ImageFallbackState): void {
  useTransparentPixel(el, state);
  paintPlaceholder(el);
}

/** 在图片上绘制占位图案（保住原有尺寸和布局） */
function paintPlaceholder(el: HTMLImageElement): void {
  el.classList.add('is-img-fallback');
  Object.assign(el.style, PLACEHOLDER_STYLE);
}

/** 装饰性图片（登录页吉祥物、桌面背景）失败时不画占位图，直接隐藏 */
function hideImage(el: HTMLImageElement, state: ImageFallbackState): void {
  useTransparentPixel(el, state);
  el.style.visibility = 'hidden';
  el.setAttribute('aria-hidden', 'true');
}

function fail(el: HTMLImageElement, state: ImageFallbackState): void {
  const current = el.getAttribute('src') ?? '';
  markImageFailed(current);

  // 依次尝试备选地址（缩略图失败时回退到原图），同一张图不会重复请求
  while (state.fallbacks.length > 0) {
    const next = state.fallbacks.shift();
    if (!next || next === current || imageFailed(next)) continue;
    state.lastSrc = next;
    clearPlaceholder(el, state);
    el.setAttribute('src', next);
    return;
  }

  if (state.hide) hideImage(el, state);
  else showPlaceholder(el, state);
}

function onError(event: Event): void {
  const el = event.currentTarget as HTMLImageElement;
  const state = states.get(el);
  if (state) fail(el, state);
}

function onLoad(event: Event): void {
  const el = event.currentTarget as HTMLImageElement;
  const state = states.get(el);
  if (!state) return;

  const src = el.getAttribute('src');
  // 占位用的透明图自己也会触发 load，不能把它当成加载成功
  if (src === TRANSPARENT_IMAGE) return;

  state.lastSrc = src;
  clearPlaceholder(el, state);
}

function applyInitial(el: HTMLImageElement, state: ImageFallbackState): void {
  const src = state.lastSrc;
  if (!src) {
    if (state.hide) hideImage(el, state);
    else showPlaceholder(el, state);
    return;
  }
  if (imageFailed(src)) fail(el, state);
}

/**
 * 无法使用指令的图片（例如 v-html 渲染的笔记 Markdown）的兜底：
 * 直接画占位图，没有备选地址。
 */
export function applyImageFallback(el: HTMLImageElement): void {
  markImageFailed(el.getAttribute('src'));
  el.removeAttribute('srcset');
  el.setAttribute('src', TRANSPARENT_IMAGE);
  paintPlaceholder(el);
}

function observe(
  el: HTMLImageElement,
  binding: { value: unknown; modifiers?: Partial<Record<string, boolean>> },
): void {
  const state: ImageFallbackState = {
    fallbacks: readFallbacks(binding.value),
    lastSrc: el.getAttribute('src'),
    hide: Boolean(binding.modifiers?.hide),
    usingPlaceholder: false,
  };
  states.set(el, state);
  el.addEventListener('error', onError);
  el.addEventListener('load', onLoad);

  applyInitial(el, state);
}

/**
 * 图片加载失败兜底。
 *
 * 用法：
 * ```html
 * <img v-image-fallback :src="item.thumbUrl" />
 * <img v-image-fallback="item.url" :src="item.thumbUrl" />          <!-- 先回退到原图 -->
 * <img v-image-fallback="[item.thumbUrl, item.url]" :src="..." />
 * <img v-image-fallback.hide :src="decorative" />                   <!-- 装饰图失败直接隐藏 -->
 * ```
 * 全部失败后显示主题色底 + image-off 图标，不改变原有布局。
 */
export const vImageFallback: Directive<HTMLImageElement, string | string[] | undefined> = {
  mounted: observe,
  updated(el, binding) {
    const state = states.get(el);
    if (!state) return;

    state.fallbacks = readFallbacks(binding.value);
    state.hide = Boolean(binding.modifiers.hide);
    const src = el.getAttribute('src');
    if (src === state.lastSrc) return;

    // 组件换了一张图：重置失败状态，重新走一遍加载 / 兜底流程
    clearPlaceholder(el, state);
    state.lastSrc = src;
    applyInitial(el, state);
  },
  beforeUnmount(el) {
    el.removeEventListener('error', onError);
    el.removeEventListener('load', onLoad);
    states.delete(el);
  },
};
