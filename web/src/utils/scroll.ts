/**
 * 列表翻页或切换内容后把滚动位置拉回顶部。
 * 从传入元素开始向上找第一个可滚动的容器，兼容桌面窗口和弹窗内部列表。
 */
export function scrollListToTop(element?: HTMLElement | null): void {
  let node: HTMLElement | null = element ?? null;
  while (node) {
    const style = getComputedStyle(node);
    const scrollable = /(auto|scroll)/.test(`${style.overflowY}${style.overflowX}`);
    if (scrollable && node.scrollHeight > node.clientHeight) {
      node.scrollTop = 0;
      return;
    }
    node = node.parentElement;
  }
  window.scrollTo({ top: 0 });
}
