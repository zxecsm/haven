/**
 * 触摸端长按手势约定。
 *
 * 桌面用 Shift 做区间多选；触摸端没有修饰键：
 * - 未进入多选时，长按完全交给系统（选文本、系统菜单、拖拽等），不触发多选；
 * - 已进入多选且当前有选中项（批量操作栏已出现）时长按另一行：以锚点为起点做区间选择（等价于 Shift + 点击）。
 *
 * 列表容器在进入多选且存在选中项时挂上 LONG_PRESS_SELECT_ATTR；
 * v-long-press 和 useTouchDrag 通过这个标记判断长按是否作为多选手势处理。
 * 少数列表（如聊天侧栏会话）需要通过长按进入多选，容器可额外挂上
 * LONG_PRESS_ALWAYS_ATTR，未进入多选时也接管长按。
 */
export const LONG_PRESS_MS = 400;
export const LONG_PRESS_EVENT = 'haven-long-press';
export const LONG_PRESS_MOVE_CANCEL_PX = 10;

/** 列表容器进入多选且存在选中项时挂载的标记属性 */
export const LONG_PRESS_SELECT_ATTR = 'data-long-press-select';

/** 允许在未进入多选时长按进入多选的列表容器标记属性 */
export const LONG_PRESS_ALWAYS_ATTR = 'data-long-press-always';

/** 当前元素是否处于“已进入多选且存在选中项”的列表内 */
export function isLongPressSelectActive(target: Element | null | undefined): boolean {
  return Boolean(target?.closest(`[${LONG_PRESS_SELECT_ATTR}]`));
}

/** 当前元素是否处于允许长按进入多选的列表内 */
export function isLongPressAlwaysActive(target: Element | null | undefined): boolean {
  return Boolean(target?.closest(`[${LONG_PRESS_ALWAYS_ATTR}]`));
}

/** 当前元素是否应接管长按手势 */
export function isLongPressEnabled(target: Element | null | undefined): boolean {
  return isLongPressSelectActive(target) || isLongPressAlwaysActive(target);
}

export type LongPressSelectAction = 'enter' | 'reanchor' | 'range';

/**
 * 触摸端长按选区决策：
 * - 还没有选中项或锚点：选中当前项并进入多选（等价于首次点击）；
 * - 当前项已选中：重设锚点；
 * - 其他情况：从锚点到当前项做区间选择（等价于 Shift + 点击）。
 */
export function resolveLongPressSelectAction(options: {
  hasSelection: boolean;
  hasAnchor: boolean;
  selected: boolean;
}): LongPressSelectAction {
  if (!options.hasSelection || !options.hasAnchor) return 'enter';
  return options.selected ? 'reanchor' : 'range';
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
