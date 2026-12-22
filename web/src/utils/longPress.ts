/**
 * 触摸端长按手势约定。
 *
 * 桌面用 Shift 做区间多选；触摸端没有修饰键，统一改成：
 * - 未进入多选时长按某一行：进入多选并选中该行；
 * - 已进入多选时长按另一行：以锚点为起点做区间选择（等价于 Shift + 点击）。
 *
 * 可拖拽的行由 useTouchDrag 在长按到点时派发同名事件，普通行由 v-long-press 指令派发。
 */
export const LONG_PRESS_MS = 400;
export const LONG_PRESS_EVENT = 'haven-long-press';
export const LONG_PRESS_MOVE_CANCEL_PX = 10;

/**
 * 长按触发后，抬手时浏览器仍可能补发一次 click。
 * 只拦截落在长按元素内部的 click，避免误伤随后对其他元素的点击。
 */
export function suppressClickWithin(el: Element, windowMs = 400): void {
  const suppress = (event: MouseEvent) => {
    const target = event.target;
    if (!(target instanceof Node) || !el.contains(target)) return;
    event.preventDefault();
    event.stopPropagation();
    window.removeEventListener('click', suppress, true);
  };
  window.addEventListener('click', suppress, true);
  window.setTimeout(() => window.removeEventListener('click', suppress, true), windowMs);
}
