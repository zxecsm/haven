import { createPinia } from 'pinia';
import { createApp } from 'vue';

import 'virtual:uno.css';
import './styles/tokens.css';
import './styles/overlays.css';
import './styles/interactions.css';
import './styles/sidebar.css';

import App from './App.vue';
import { initPwaInstall } from './composables/usePwaInstall';
import { installShiftSelectionGuard } from './composables/useShiftSelectionGuard';
import { applyImageFallback, vImageFallback } from './directives/imageFallback';
import { vLongPress } from './directives/longPress';
import { router } from './router';
import { useSettingsStore } from './stores/settings';
import { injectCustomCode } from './utils/customCode';
import { initPageIcon, registerServiceWorker } from './utils/pageIcon';
import { installRequestActivityTracking } from './utils/requestActivity';

const app = createApp(App);
const pinia = createPinia();

app.use(pinia);
app.directive('image-fallback', vImageFallback);
app.directive('long-press', vLongPress);

const HAVEN_BANNER = [
  ' _   _   _     ______   _',
  '| | | | / \\   /  ___ \\ | |',
  '| |_| |/ _ \\ /    _|  \\| |',
  '|  _    ___ V /| |__ |\\  |',
  '|_| |__/   \\_/ |_____| \\_|',
].join('\n');

console.info(
  `%c${HAVEN_BANNER}\n\n%cHaven v${__APP_VERSION__}%c\n` +
    '你的数字猫窝已经亮灯，书签、笔记、音乐和文件都在原位。\n' +
    '%cGitHub: https://github.com/zxecsm/haven',
  'color:#22d3ee;font-weight:700;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12px;line-height:1.1',
  'color:#22d3ee;font-weight:700;font-size:14px',
  'color:#9ca3af;font-size:inherit;font-weight:normal',
  'color:#22d3ee;text-decoration:underline',
);

initPageIcon();
registerServiceWorker();
initPwaInstall();
installShiftSelectionGuard();
installRequestActivityTracking();

// 在首屏渲染前应用主题 / 缩放，避免闪烁
useSettingsStore();

app.use(router);
app.mount('#app');
void injectCustomCode();

/**
 * 笔记正文由 v-html 渲染，图片没法挂指令，这里在捕获阶段统一补一个失败占位。
 * 其余图片由 v-image-fallback 指令或各自的备用元素处理。
 */
document.addEventListener(
  'error',
  (event) => {
    const target = event.target;
    if (!(target instanceof HTMLImageElement)) return;
    if (!target.closest('.md-block-body, .note-preview')) return;
    applyImageFallback(target);
  },
  true,
);

/**
 * vueuc 的 FocusTrap 会在弹窗两端插入 0×0、带 tabindex 的哨兵，并给它们
 * aria-hidden。哨兵获得焦点时 Chrome 会报「aria-hidden on a focused element」。
 * 这些哨兵只是焦点边界、没有可读内容，直接去掉 aria-hidden 即可。
 */
function stripFocusTrapAriaHidden(): void {
  document.querySelectorAll<HTMLElement>('div[aria-hidden="true"][tabindex]').forEach((element) => {
    const { position, width, height } = element.style;
    const zero = (value: string): boolean => value === '0' || value === '0px';
    if (position === 'absolute' && zero(width) && zero(height)) {
      element.removeAttribute('aria-hidden');
    }
  });
}

const focusTrapObserver = new MutationObserver(stripFocusTrapAriaHidden);
focusTrapObserver.observe(document.body, { childList: true, subtree: true });
stripFocusTrapAriaHidden();

document.addEventListener(
  'focusin',
  (event) => {
    const target = event.target as HTMLElement | null;
    if (target?.matches?.('div[aria-hidden="true"][tabindex]')) {
      target.removeAttribute('aria-hidden');
    }
  },
  true,
);
