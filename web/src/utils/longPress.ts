/**
 * 触摸端长按手势约定。
 *
 * 桌面用 Shift 做区间多选；触摸端没有修饰键：
 * - 未进入多选时，长按完全交给系统（选文本、系统菜单、拖拽等），不触发多选；
 * - 已进入多选且当前有选中项（批量操作栏已出现）时长按另一行：以锚点为起点做区间选择（等价于 Shift + 点击）。
 *
 * 列表容器在进入多选且存在选中项时挂上 LONG_PRESS_SELECT_ATTR；
 * v-long-press 和 useTouchDrag 通过这个标记判断长按是否作为多选手势处理。
 */
export const LONG_PRESS_MS = 400;
export const LONG_PRESS_EVENT = 'haven-long-press';
export const LONG_PRESS_MOVE_CANCEL_PX = 10;

/** 列表容器进入多选且存在选中项时挂载的标记属性 */
export const LONG_PRESS_SELECT_ATTR = 'data-long-press-select';

/** 当前元素是否处于“已进入多选且存在选中项”的列表内 */
export function isLongPressSelectActive(target: Element | null | undefined): boolean {
  return Boolean(target?.closest(`[${LONG_PRESS_SELECT_ATTR}]`));
}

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
