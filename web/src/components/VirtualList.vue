<script setup lang="ts" generic="T extends Record<string, any>">
import { useElementSize, useEventListener } from '@vueuse/core';
import { NVirtualList } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import {
  useVirtualListController,
  type VirtualListAnchor,
  type VirtualListHandle,
} from '@/composables/useVirtualListController';

const props = withDefaults(
  defineProps<{
    items: T[];
    /**
     * 行高（px）。固定行高时必须等于真实行高；
     * item-resizable 时传「最小行高」而不是平均值——vueuc 按 `ceil(视口高 / itemSize) + 1`
     * 决定渲染行数，估大了滚动时底部会有一段空白。
     */
    itemSize: number;
    itemResizable?: boolean;
    keyField?: string;
    hasMore?: boolean;
    loadingMore?: boolean;
    loadError?: string;
    /** 距离底部多少行开始触发加载更多 */
    scrollThresholdRows?: number;
    /** 底部内边距（px） */
    paddingBottom?: number;
    /** 不传时由父级 flex 布局撑满 */
    height?: number | string;
    /** 变化时重建虚拟列表（用于列数/宽度变化后重新测量行高） */
    resetKey?: string | number;
  }>(),
  {
    itemResizable: false,
    keyField: 'id',
    hasMore: false,
    loadingMore: false,
    loadError: '',
    scrollThresholdRows: 3,
    paddingBottom: 0,
    height: undefined,
    resetKey: 0,
  },
);

const emit = defineEmits<{
  'load-more': [];
  scroll: [event: Event];
}>();

defineSlots<{
  default?: (props: { item: T; index: number }) => unknown;
  empty?: () => unknown;
}>();

const rootRef = ref<HTMLElement | null>(null);
const { height: measuredHeight } = useElementSize(rootRef);
const listRef = ref<VirtualListHandle | null>(null);
const renderKey = ref(0);
let lastLoadAt = 0;

/**
 * 内层列表的实际高度。
 *
 * 移动端（尤其 Edge Android）在标签页切后台、地址栏收起/展开，或页面从冻结恢复时，
 * 浏览器可能给 ResizeObserver 报一个 0，恢复后又不补一次回调。这里只接受正的测量值，
 * 一次都没测到时退回 100% 由 CSS 撑满，避免整个列表被压成 0 行。
 */
const stableHeight = ref(0);

watch(
  measuredHeight,
  (value) => {
    if (value > 0) stableHeight.value = Math.round(value * 100) / 100;
  },
  { flush: 'post' },
);

const listStyle = computed(() =>
  stableHeight.value > 0 ? { height: `${stableHeight.value}px` } : { height: '100%' },
);

function measureHeight(): void {
  const element = rootRef.value;
  if (!element) return;

  const height = element.getBoundingClientRect().height;
  if (height > 0.5 && Math.abs(height - stableHeight.value) > 0.5) {
    stableHeight.value = Math.round(height * 100) / 100;
  }
}

/** 布局 / 可见性恢复后再补量几次，覆盖浏览器漏掉的 ResizeObserver 回调 */
const MEASURE_DELAYS = [0, 120, 400, 900, 2000] as const;
const measureTimers = new Set<number>();

function scheduleMeasure(): void {
  for (const delay of MEASURE_DELAYS) {
    const timer = window.setTimeout(() => {
      measureTimers.delete(timer);
      measureHeight();
    }, delay);
    measureTimers.add(timer);
  }
}

const controller = useVirtualListController(listRef, {
  items: () => props.items as unknown as Record<string, unknown>[],
  itemSize: () => props.itemSize,
  keyField: () => props.keyField,
  itemResizable: () => props.itemResizable,
});

const rootStyle = computed(() => {
  if (props.height === undefined) return undefined;
  return {
    height: typeof props.height === 'number' ? `${props.height}px` : props.height,
    // 有显式高度时不参与 flex 增长，但允许在窗口变小时收缩；basis auto 让父级能算出正确高度
    flex: '0 1 auto',
  };
});

function maybeLoadMore(): void {
  if (!props.hasMore || props.loadingMore || props.loadError) return;
  const el = controller.element();
  if (!el) return;

  const threshold = Math.max(1, props.itemSize) * Math.max(1, props.scrollThresholdRows);
  if (el.scrollTop + el.clientHeight < el.scrollHeight - threshold) return;

  const now = Date.now();
  if (now - lastLoadAt < 200) return;
  lastLoadAt = now;
  emit('load-more');
}

function onScroll(event: Event): void {
  controller.notifyScroll();
  maybeLoadMore();
  emit('scroll', event);
}

function retry(): void {
  void maybeLoadMore();
  emit('load-more');
}

watch(
  () => [props.items.length, props.loadingMore, props.hasMore, props.loadError] as const,
  async () => {
    await nextTick();
    measureHeight();
    maybeLoadMore();
  },
);

// 列数/宽度变化时重建列表，丢掉 item-resizable 的旧测量值，并尽量保持像素位置
watch(
  () => props.resetKey,
  async () => {
    const top = controller.element()?.scrollTop ?? 0;
    renderKey.value += 1;
    await nextTick();
    measureHeight();
    const el = controller.element();
    if (el) el.scrollTop = Math.min(top, Math.max(0, el.scrollHeight - el.clientHeight));
  },
);

onMounted(async () => {
  await nextTick();
  measureHeight();
  scheduleMeasure();
  maybeLoadMore();
});

onBeforeUnmount(() => {
  for (const timer of measureTimers) window.clearTimeout(timer);
  measureTimers.clear();
});

useEventListener(window, 'resize', measureHeight, { passive: true });
useEventListener(window, 'orientationchange', measureHeight, { passive: true });
useEventListener(window, 'pageshow', measureHeight);
useEventListener(document, 'visibilitychange', () => {
  if (document.visibilityState !== 'visible') return;
  measureHeight();
  // 回到前台后布局可能还要一两帧才稳定
  requestAnimationFrame(() => requestAnimationFrame(measureHeight));
});

defineExpose({
  getScrollContainer: () => controller.element(),
  capturePosition: () => controller.capture(),
  restorePosition: (anchor: VirtualListAnchor) => controller.restore(anchor),
  scrollToTop: () => controller.scrollToTop(),
  scrollToKey: (key: string) => controller.scrollToKey(key),
  scrollToIndex: (index: number) => listRef.value?.scrollTo({ index, debounce: false }),
  scrollToBottom: async (smooth = false) => {
    await nextTick();
    const el = controller.element();
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: smooth ? 'smooth' : 'auto' });
  },
});
</script>

<template>
  <div ref="rootRef" class="h-virtual-list" :style="rootStyle">
    <div v-if="items.length === 0" class="h-virtual-list__empty">
      <slot name="empty" />
    </div>

    <NVirtualList
      v-else
      :key="renderKey"
      ref="listRef"
      class="h-virtual-list__list"
      :style="listStyle"
      :items="items"
      :item-size="itemSize"
      :item-resizable="itemResizable"
      :key-field="keyField"
      :ignore-item-resize="!itemResizable"
      :padding-bottom="paddingBottom"
      @scroll="onScroll"
    >
      <template #default="{ item, index }">
        <div v-if="itemResizable" class="h-virtual-list__row" :data-vl-key="String(item[keyField])">
          <slot :item="item" :index="index" />
        </div>
        <slot v-else :item="item" :index="index" />
      </template>
    </NVirtualList>

    <div
      v-if="loadingMore || loadError"
      class="h-virtual-list__status"
      :class="{ error: Boolean(loadError) }"
    >
      <button v-if="loadError" type="button" @click="retry">加载失败，点击重试</button>
      <span v-else>加载中…</span>
    </div>
  </div>
</template>

<style scoped>
.h-virtual-list {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
}

.h-virtual-list__list {
  flex: 1;
  min-height: 0;
}

.h-virtual-list__empty {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  min-height: 6rem;
}

.h-virtual-list__row {
  width: 100%;
}

.h-virtual-list__status {
  position: absolute;
  right: 0;
  bottom: 0;
  left: 0;
  flex: none;
  padding: 0.375rem 0 0.125rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: center;
  pointer-events: none;
  background: linear-gradient(to bottom, transparent, var(--h-surface) 55%);
}

.h-virtual-list__status.error {
  padding-bottom: 0.375rem;
  pointer-events: auto;
}

.h-virtual-list__status button {
  padding: 0.125rem 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 0.3125rem;
}

.h-virtual-list__status button:hover {
  background: var(--h-primary-soft);
}
</style>
