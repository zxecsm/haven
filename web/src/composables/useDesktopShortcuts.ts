import { useEventListener } from '@vueuse/core';

import { useGentlemanLock } from '@/composables/useGentlemanLock';
import { appRegistry, type AppKey } from '@/desktop/registry';
import { useLauncherStore } from '@/stores/launcher';
import { useWindowStore } from '@/stores/window';
import { sendMusicCommand, type MusicCommand } from '@/utils/musicCommands';

/** 注册表里的单字母快捷方式：n → notes、f → files… */
const appShortcuts = new Map<string, AppKey>(
  (Object.keys(appRegistry) as AppKey[])
    .filter((key) => Boolean(appRegistry[key].shortcut))
    .map((key) => [appRegistry[key].shortcut as string, key]),
);

function isEditable(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  if (!element) return false;
  const tag = element.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || element.isContentEditable;
}

/** 有弹窗/抽屉时不让单键快捷方式穿透到桌面 */
function hasBlockingOverlay(): boolean {
  return Boolean(document.querySelector('.n-modal, .n-dialog, .n-drawer'));
}

/**
 * 音乐键：Ctrl/Cmd+Alt+方向键/空格，同时兼容键盘上的媒体键。
 * 媒体键不判断输入框，因为系统级按键不会用来打字。
 */
function musicCommandFor(event: KeyboardEvent): MusicCommand | null {
  const withModifier = (event.ctrlKey || event.metaKey) && event.altKey;
  if (withModifier && !event.shiftKey) {
    switch (event.key) {
      case 'ArrowLeft':
        return 'previous';
      case 'ArrowRight':
        return 'next';
      case ' ':
      case 'Spacebar':
        return 'toggle';
      case 'ArrowUp':
        return 'volume-up';
      case 'ArrowDown':
        return 'volume-down';
      default:
        break;
    }
  }

  switch (event.key) {
    case 'MediaTrackPrevious':
      return 'previous';
    case 'MediaTrackNext':
      return 'next';
    case 'MediaPlayPause':
      return 'toggle';
    case 'AudioVolumeUp':
      return 'volume-up';
    case 'AudioVolumeDown':
      return 'volume-down';
    default:
      return null;
  }
}

/**
 * 桌面全局快捷键：单字母打开应用，Ctrl/Cmd+Alt 组合键控制音乐播放器。
 * 输入框、弹窗和君子锁激活时不响应，避免和正常输入冲突。
 */
export function useDesktopShortcuts(): void {
  const windows = useWindowStore();
  const launcher = useLauncherStore();
  const lock = useGentlemanLock();

  useEventListener(window, 'keydown', (event: KeyboardEvent) => {
    if (event.defaultPrevented || lock.locked.value) return;

    const musicCommand = musicCommandFor(event);
    if (musicCommand) {
      event.preventDefault();
      const musicOpen = windows.windows.some((win) => win.app === 'music');
      if (!musicOpen) windows.open('music', { singleton: true });
      sendMusicCommand(musicCommand);
      return;
    }

    if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
    if (event.repeat) return;
    if (isEditable(event.target) || hasBlockingOverlay()) return;

    const key = event.key.toLowerCase();

    if (key === 'a') {
      event.preventDefault();
      launcher.toggle();
      return;
    }

    if (key === 'x') {
      event.preventDefault();
      windows.closeAll();
      return;
    }

    if (key === 'q') {
      event.preventDefault();
      windows.minimizeAll();
      return;
    }

    const app = appShortcuts.get(key);
    if (!app) return;

    event.preventDefault();
    launcher.close();
    windows.open(app, { singleton: true });
  });
}
