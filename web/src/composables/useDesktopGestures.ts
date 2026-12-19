import { useEventListener } from '@vueuse/core';
import type { Ref } from 'vue';

import { useLauncherStore } from '@/stores/launcher';
import { useWindowStore } from '@/stores/window';
import { suppressClickEffects } from '@/utils/clickGuard';

/** 最小滑动距离，避免普通点击或轻微拖动误触发 */
const SWIPE_THRESHOLD_PX = 56;

/** 桌面上的可交互元素不从手势起手，保持原有点击行为 */
const INTERACTIVE_SELECTOR = [
  'button',
  'a',
  'input',
  'textarea',
  'select',
  'option',
  'label',
  '[contenteditable="true"]',
  '[role="button"]',
  '[role="link"]',
  '[data-no-desktop-gesture]',
].join(', ');

/**
 * 桌面壁纸层四向手势：
 * - 上滑打开音乐、下滑打开壁纸、右滑打开应用启动器、左滑打开搜索
 * - 只有起点落在壁纸层（桌面）上才触发，窗口 / 任务栏 / 面板内的拖动不会进入手势
 * - 比较起止点的横向、纵向位移，主轴更长的一侧决定方向
 * - 同时支持触屏、触控笔和鼠标左键拖动
 */
export function useDesktopGestures(target: Ref<HTMLElement | null>) {
  const windows = useWindowStore();
  const launcher = useLauncherStore();

  const downPointers = new Set<number>();
  let activePointerId: number | null = null;
  let captureTarget: Element | null = null;
  let startX = 0;
  let startY = 0;

  function reset(): void {
    if (activePointerId !== null && captureTarget) {
      try {
        if (captureTarget.hasPointerCapture?.(activePointerId)) {
          captureTarget.releasePointerCapture(activePointerId);
        }
      } catch {
        // 指针已失效时忽略释放失败
      }
    }
    activePointerId = null;
    captureTarget = null;
  }

  function onPointerDown(event: PointerEvent): void {
    downPointers.add(event.pointerId);

    // 多指先后按下时取消本次手势，直到所有指针抬起前不再开始新手势
    if (downPointers.size > 1) {
      reset();
      return;
    }

    if (!event.isPrimary || event.button !== 0) return;

    const root = target.value;
    if (!root) return;
    if (!(event.target instanceof Node) || !root.contains(event.target)) return;
    if (event.target instanceof Element && event.target.closest(INTERACTIVE_SELECTOR)) return;

    activePointerId = event.pointerId;
    startX = event.clientX;
    startY = event.clientY;
    captureTarget = root;

    try {
      root.setPointerCapture(event.pointerId);
    } catch {
      // 不支持指针捕获时仍可通过 window 监听收到抬起事件
    }
  }

  function onPointerUp(event: PointerEvent): void {
    downPointers.delete(event.pointerId);
    if (event.pointerId !== activePointerId) return;

    const dx = event.clientX - startX;
    const dy = event.clientY - startY;
    reset();

    if (Math.max(Math.abs(dx), Math.abs(dy)) < SWIPE_THRESHOLD_PX) return;

    // 鼠标拖动结束后浏览器会补发 click，避免在桌面冒出点击爱心
    suppressClickEffects();

    if (Math.abs(dy) >= Math.abs(dx)) {
      if (dy < 0) {
        launcher.close();
        windows.open('music', { singleton: true });
      } else {
        launcher.close();
        windows.open('wallpapers', { singleton: true });
      }
      return;
    }

    if (dx > 0) {
      launcher.show();
      return;
    }

    launcher.close();
    windows.open('search', { singleton: true });
  }

  function onPointerCancel(event: PointerEvent): void {
    downPointers.delete(event.pointerId);
    if (event.pointerId === activePointerId) reset();
  }

  function onWindowBlur(): void {
    downPointers.clear();
    reset();
  }

  useEventListener(window, 'pointerdown', onPointerDown, { capture: true });
  useEventListener(window, 'pointerup', onPointerUp);
  useEventListener(window, 'pointercancel', onPointerCancel);
  useEventListener(window, 'blur', onWindowBlur);
}
