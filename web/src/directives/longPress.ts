import type { Directive } from 'vue';

import {
  isLongPressEnabled,
  LONG_PRESS_EVENT,
  LONG_PRESS_MOVE_CANCEL_PX,
  LONG_PRESS_MS,
  suppressClickWithin,
} from '@/utils/longPress';

type LongPressHandler = (event: Event) => void;

/** 这些子控件上的长按交给它们自己的逻辑（勾选、展开、菜单等） */
const INTERACTIVE_SELECTOR =
  'input, textarea, select, button, a, label, [contenteditable], [role="checkbox"], [role="button"], [role="switch"], [data-no-long-press]';

interface PressState {
  pointerId: number;
  startX: number;
  startY: number;
  timer: number;
  fired: boolean;
  event: Event;
}

interface LongPressState {
  handler: LongPressHandler;
  press: PressState | null;
  lastFireAt: number;
  cleanup: () => void;
}

const states = new WeakMap<HTMLElement, LongPressState>();

function vibrate(): void {
  try {
    navigator.vibrate?.(10);
  } catch {
    // 部分浏览器在无用户手势或权限受限时会抛错，忽略即可
  }
}

export const vLongPress: Directive<HTMLElement, LongPressHandler> = {
  mounted(el, binding) {
    const state: LongPressState = {
      handler: binding.value,
      press: null,
      lastFireAt: 0,
      cleanup: () => undefined,
    };

    function removePressListeners(): void {
      window.removeEventListener('pointermove', onPointerMove, true);
      window.removeEventListener('pointerup', onPointerUp, true);
      window.removeEventListener('pointercancel', onPointerCancel, true);
    }

    function clearPress(): void {
      if (!state.press) return;
      window.clearTimeout(state.press.timer);
      state.press = null;
      removePressListeners();
    }

    function fire(): void {
      const press = state.press;
      if (!press) return;
      press.fired = true;
      state.lastFireAt = performance.now();
      vibrate();
      state.handler(press.event);
    }

    function onPointerMove(event: PointerEvent): void {
      const press = state.press;
      if (!press || event.pointerId !== press.pointerId || press.fired) return;
      const dx = event.clientX - press.startX;
      const dy = event.clientY - press.startY;
      if (Math.hypot(dx, dy) > LONG_PRESS_MOVE_CANCEL_PX) clearPress();
    }

    function onPointerUp(event: PointerEvent): void {
      if (!state.press || event.pointerId !== state.press.pointerId) return;
      // 长按可能持续很久，抬手时才拦截浏览器补发的 click
      if (state.press.fired) suppressClickWithin(el);
      clearPress();
    }

    function onPointerCancel(event: PointerEvent): void {
      if (!state.press || event.pointerId !== state.press.pointerId) return;
      clearPress();
    }

    function onPointerDown(event: PointerEvent): void {
      if (!event.isPrimary || event.pointerType === 'mouse') return;
      if (state.press) clearPress();

      // 未进入多选（批量操作栏未出现）时不接管长按，交还给系统选文本 / 菜单 / 拖拽；
      // 标记了 data-long-press-always 的列表例外
      if (!isLongPressEnabled(el)) return;

      const target = event.target instanceof Element ? event.target : null;
      if (!target) return;

      const interactive = target.closest(INTERACTIVE_SELECTOR);
      if (interactive && interactive !== el && el.contains(interactive)) return;

      // 可拖拽的行由 useTouchDrag 统一计时并派发长按事件，避免两个定时器重复触发
      if (target.closest('[draggable="true"]')) return;

      state.press = {
        pointerId: event.pointerId,
        startX: event.clientX,
        startY: event.clientY,
        event,
        fired: false,
        timer: window.setTimeout(fire, LONG_PRESS_MS),
      };
      window.addEventListener('pointermove', onPointerMove, true);
      window.addEventListener('pointerup', onPointerUp, true);
      window.addEventListener('pointercancel', onPointerCancel, true);
    }

    function onExternalLongPress(event: Event): void {
      if (state.press) clearPress();
      state.lastFireAt = performance.now();
      state.handler(event);
    }

    function onContextMenu(event: Event): void {
      if (state.press || performance.now() - state.lastFireAt < 800) event.preventDefault();
    }

    function onSelectStart(event: Event): void {
      if (state.press || performance.now() - state.lastFireAt < 800) event.preventDefault();
    }

    el.addEventListener('pointerdown', onPointerDown);
    el.addEventListener(LONG_PRESS_EVENT, onExternalLongPress);
    el.addEventListener('contextmenu', onContextMenu);
    el.addEventListener('selectstart', onSelectStart);
    el.setAttribute('data-haven-long-press', '');

    state.cleanup = () => {
      clearPress();
      el.removeEventListener('pointerdown', onPointerDown);
      el.removeEventListener(LONG_PRESS_EVENT, onExternalLongPress);
      el.removeEventListener('contextmenu', onContextMenu);
      el.removeEventListener('selectstart', onSelectStart);
      el.removeAttribute('data-haven-long-press');
      states.delete(el);
    };
    states.set(el, state);
  },

  updated(el, binding) {
    const state = states.get(el);
    if (state) state.handler = binding.value;
  },

  unmounted(el) {
    states.get(el)?.cleanup();
  },
};
