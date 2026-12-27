import { ref, watch, type Ref } from 'vue';

export interface ScrollContainerSource {
  getScrollContainer?: () => HTMLElement | null | undefined;
  /** Naive UI 的 VirtualListInst 不暴露 getScrollContainer，滚动元素在 listElRef */
  listElRef?: HTMLElement | null;
}

/**
 * 把 NVirtualList 实例的滚动容器解析成响应式元素引用，供滚动提示、回到顶部等浮层复用。
 * 列表通过 v-if / key 重建时实例 ref 会变化，这里会跟着重新解析。
 */
export function useVirtualScrollContainer(
  instance: Ref<ScrollContainerSource | null | undefined>,
): Ref<HTMLElement | null> {
  const container = ref<HTMLElement | null>(null);

  watch(
    instance,
    (value) => {
      container.value = value?.getScrollContainer?.() ?? value?.listElRef ?? null;
    },
    { immediate: true, flush: 'post' },
  );

  return container;
}
