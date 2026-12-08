import { computed, ref } from 'vue';

interface BeforeInstallPromptEvent extends Event {
  readonly platforms: string[];
  readonly userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform: string }>;
  prompt(): Promise<void>;
}

const DISMISS_KEY = 'haven:pwa-install-dismissed-at';
/** 用户取消安装后，一周内不再自动弹窗 */
const DISMISS_DURATION = 7 * 24 * 60 * 60 * 1000;

const deferredPrompt = ref<BeforeInstallPromptEvent | null>(null);
const installed = ref(false);
let initialized = false;

export const canInstall = computed(() => Boolean(deferredPrompt.value) && !installed.value);
export const isInstalled = computed(() => installed.value);

function detectIos(): boolean {
  if (typeof navigator === 'undefined') return false;
  const ua = navigator.userAgent;
  return (
    /iphone|ipad|ipod/i.test(ua) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  );
}

export const isIosDevice = detectIos();

function isStandalone(): boolean {
  if (typeof window === 'undefined') return false;
  const standalone = window.matchMedia?.('(display-mode: standalone)').matches === true;
  const iosStandalone = (navigator as Navigator & { standalone?: boolean }).standalone === true;
  return standalone || iosStandalone;
}

export function initPwaInstall(): void {
  if (initialized) return;
  initialized = true;

  installed.value = isStandalone();

  window.addEventListener('beforeinstallprompt', (event) => {
    // 阻止浏览器默认的迷你提示，改用应用内的安装引导
    event.preventDefault();
    deferredPrompt.value = event as BeforeInstallPromptEvent;
  });

  window.addEventListener('appinstalled', () => {
    installed.value = true;
    deferredPrompt.value = null;
    try {
      localStorage.removeItem(DISMISS_KEY);
    } catch {
      // 隐私模式下忽略
    }
  });

  const media = window.matchMedia?.('(display-mode: standalone)');
  media?.addEventListener?.('change', () => {
    installed.value = isStandalone();
  });
}

function dismissedRecently(): boolean {
  try {
    const at = Number(localStorage.getItem(DISMISS_KEY));
    return Number.isFinite(at) && at > 0 && Date.now() - at < DISMISS_DURATION;
  } catch {
    return false;
  }
}

/** 是否应该自动弹出安装引导 */
export function shouldAutoShowInstallPrompt(): boolean {
  return canInstall.value && !dismissedRecently();
}

/** 用户取消 / 关闭安装引导，记录时间，一周后再提醒 */
export function dismissInstallPrompt(): void {
  try {
    localStorage.setItem(DISMISS_KEY, String(Date.now()));
  } catch {
    // 隐私模式下忽略
  }
}

export async function promptInstall(): Promise<'accepted' | 'dismissed' | 'unavailable'> {
  const event = deferredPrompt.value;
  if (!event) return 'unavailable';

  deferredPrompt.value = null;
  try {
    await event.prompt();
    const choice = await event.userChoice;
    if (choice.outcome === 'accepted') {
      installed.value = true;
      return 'accepted';
    }
  } catch {
    // 浏览器拒绝或事件已失效
  }
  dismissInstallPrompt();
  return 'dismissed';
}

export function installGuide(): { title: string; content: string } {
  if (isIosDevice) {
    return {
      title: '在 iPhone / iPad 上安装',
      content: '用 Safari 打开 Haven，点击底部的「分享」按钮，再选择「添加到主屏幕」。',
    };
  }
  return {
    title: '安装到桌面',
    content:
      '当前浏览器没有提供自动安装入口。请使用 Chrome 或 Edge 打开 Haven，点击地址栏右侧的安装图标；也可以打开浏览器菜单，选择「安装 Haven」。',
  };
}
