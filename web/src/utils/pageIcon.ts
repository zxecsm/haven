import iconHidden from '@/assets/images/icon-hidden.svg';
import iconNotify from '@/assets/images/icon-notify.svg';
import iconVisible from '@/assets/images/icon-visible.svg';

export type PageIconType = 'visible' | 'hidden' | 'notify';

const ICONS: Record<PageIconType, string> = {
  visible: iconVisible,
  hidden: iconHidden,
  notify: iconNotify,
};

function pageIconLink(): HTMLLinkElement | null {
  return document.querySelector<HTMLLinkElement>("link[rel*='icon']");
}

export function switchPageIcon(type: PageIconType): void {
  const link = pageIconLink();
  if (link) link.href = ICONS[type];
}

export function notifyPageIcon(): void {
  if (document.visibilityState === 'hidden') switchPageIcon('notify');
}

export function initPageIcon(): void {
  switchPageIcon(document.visibilityState === 'visible' ? 'visible' : 'hidden');

  document.addEventListener('visibilitychange', () => {
    switchPageIcon(document.visibilityState === 'visible' ? 'visible' : 'hidden');
  });
}

export function registerServiceWorker(): void {
  if (!import.meta.env.PROD || !('serviceWorker' in navigator)) {
    // 开发模式：清掉以前注册过的 Service Worker，避免它继续缓存旧模块
    if ('serviceWorker' in navigator) {
      void navigator.serviceWorker.getRegistrations().then((registrations) => {
        for (const registration of registrations) void registration.unregister();
      });
    }
    return;
  }
  // 尽早注册以提前开始预缓存；sw.js 不走 HTTP 缓存，发版后可及时拿到新版本
  void navigator.serviceWorker
    .register('/sw.js', { updateViaCache: 'none' })
    .catch(() => undefined);
}
