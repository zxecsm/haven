import { nextTick, type Ref } from 'vue';

/** 只依赖我们实际用到的 NVirtualList 实例方法 */
export interface VirtualListHandle {
  getScrollContainer: () => HTMLElement | null | undefined;
  scrollTo: (options: { index: number; debounce?: boolean }) => void;
}

/**
 * 虚拟列表滚动锚点。
 *
 * - 固定行高：用 `scrollTop / itemSize` 算出第一条可见项，记录它在视口内的偏移；
 * - 不定行高：从已渲染行里找第一条与视口相交的行，同样记录 key + 偏移。
 *
 * 刷新/重排后优先按 key 还原到同一条内容，找不到时才退回原始 scrollTop。
 */

export interface VirtualListAnchor {
  top: number;
  key: string | null;
  /** 行的顶部相对视口顶部的偏移（负数表示行顶部在视口上方） */
  offset: number;
  seq: number;
}

export interface VirtualListControllerOptions {
  items: () => readonly Record<string, unknown>[];
  itemSize: () => number;
  keyField?: () => string;
  itemResizable?: () => boolean;
}

export interface VirtualListController {
  element: () => HTMLElement | null;
  notifyScroll: () => void;
  capture: () => VirtualListAnchor;
  restore: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
  scrollToKey: (key: string) => boolean;
}

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    if (typeof requestAnimationFrame !== 'function') {
      setTimeout(resolve, 0);
      return;
    }
    requestAnimationFrame(() => resolve());
  });
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

export function useVirtualListController(
  instance: Ref<VirtualListHandle | null>,
  options: VirtualListControllerOptions,
): VirtualListController {
  let scrollSeq = 0;

  function element(): HTMLElement | null {
    return instance.value?.getScrollContainer() ?? null;
  }

  function keyField(): string {
    return options.keyField?.() ?? 'id';
  }

  function keyOf(item: Record<string, unknown> | undefined): string | null {
    if (!item) return null;
    const value = item[keyField()];
    return typeof value === 'string' || typeof value === 'number' ? String(value) : null;
  }

  function notifyScroll(): void {
    scrollSeq += 1;
  }

  function findVariableAnchor(el: HTMLElement): { key: string; offset: number } | null {
    const containerTop = el.getBoundingClientRect().top;
    const rows = el.querySelectorAll<HTMLElement>('[data-vl-key]');
    for (const row of rows) {
      const rect = row.getBoundingClientRect();
      if (rect.bottom <= containerTop + 1) continue;
      return { key: row.dataset.vlKey ?? '', offset: rect.top - containerTop };
    }
    return null;
  }

  function capture(): VirtualListAnchor {
    const el = element();
    const top = el?.scrollTop ?? 0;
    const anchor: VirtualListAnchor = { top, key: null, offset: 0, seq: scrollSeq };
    if (!el) return anchor;

    const items = options.items();
    if (items.length === 0) return anchor;

    if (options.itemResizable?.()) {
      const found = findVariableAnchor(el);
      if (found) {
        anchor.key = found.key;
        anchor.offset = found.offset;
      }
      return anchor;
    }

    const size = Math.max(1, options.itemSize());
    const index = clamp(Math.floor(top / size), 0, items.length - 1);
    anchor.key = keyOf(items[index]);
    anchor.offset = index * size - top;
    return anchor;
  }

  function scrollRowIntoOffset(key: string, desired: number): void {
    const el = element();
    if (!el) return;
    const rows = el.querySelectorAll<HTMLElement>('[data-vl-key]');
    for (const row of rows) {
      if (row.dataset.vlKey !== key) continue;
      const current = row.getBoundingClientRect().top - el.getBoundingClientRect().top;
      const delta = current - desired;
      if (Math.abs(delta) > 0.5) {
        el.scrollTop = Math.max(0, el.scrollTop + delta);
      }
      return;
    }
  }

  async function restore(anchor: VirtualListAnchor): Promise<boolean> {
    await nextTick();
    // 请求期间用户自己滚过，就把控制权留给用户
    if (scrollSeq !== anchor.seq) return false;

    const el = element();
    if (!el) return false;

    const max = Math.max(0, el.scrollHeight - el.clientHeight);
    const targetTop = clamp(anchor.top, 0, max);
    if (!anchor.key) {
      el.scrollTop = targetTop;
      return true;
    }

    const items = options.items();
    const index = items.findIndex((item) => keyOf(item) === anchor.key);
    if (index < 0) {
      el.scrollTop = targetTop;
      return true;
    }

    if (!options.itemResizable?.()) {
      const size = Math.max(1, options.itemSize());
      el.scrollTop = clamp(index * size - anchor.offset, 0, max);
      return true;
    }

    instance.value?.scrollTo({ index, debounce: false });
    // item-resizable 需要等浏览器测量完再微调，跑两帧让高度稳定下来
    for (let pass = 0; pass < 2; pass += 1) {
      await nextFrame();
      scrollRowIntoOffset(anchor.key, anchor.offset);
    }
    return true;
  }

  function scrollToTop(): void {
    const el = element();
    if (el) el.scrollTop = 0;
  }

  function scrollToKey(key: string): boolean {
    const index = options.items().findIndex((item) => keyOf(item) === key);
    if (index < 0) return false;
    instance.value?.scrollTo({ index, debounce: false });
    return true;
  }

  return { element, notifyScroll, capture, restore, scrollToTop, scrollToKey };
}
