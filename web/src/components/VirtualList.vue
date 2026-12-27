<script setup lang="ts" generic="T extends Record<string, any>">
import { useElementSize } from '@vueuse/core';
import { NVirtualList } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import {
  useVirtualListController,
  type VirtualListAnchor,
  type VirtualListHandle,
} from '@/composables/useVirtualListController';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { getRootFontSize } from '@/utils/rem';
import BackToTop from './BackToTop.vue';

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
    /** 顶部内边距；放在滚动内容内部，滚动条仍贴容器顶部 */
    paddingTop?: number | string;
    /** 底部内边距；放在滚动内容内部，滚动条仍贴容器底部 */
    paddingBottom?: number | string;
    /** 内容左右内边距；滚动容器仍铺满外层，滚动条贴外层最右侧 */
    paddingX?: number | string;
    paddingLeft?: number | string;
    paddingRight?: number | string;
    /** 不传时由父级 flex 布局撑满；自适应高度模式下作为初始高度 */
    height?: number | string;
    /** 自适应高度模式的最小高度（px）；需同时传入 maxHeight */
    minHeight?: number;
    /** 自适应高度模式的最大高度（px）；设置后列表高度跟随内容并夹在 [minHeight, maxHeight] 之间 */
    maxHeight?: number;
    /** 变化时重建虚拟列表（用于列数/宽度变化后重新测量行高） */
    resetKey?: string | number;
    /** 向下滚动一段距离后显示「回到顶部」悬浮按钮 */
    backToTop?: boolean;
  }>(),
  {
    itemResizable: false,
    keyField: 'id',
    hasMore: false,
    loadingMore: false,
    loadError: '',
    scrollThresholdRows: 3,
    paddingTop: 0,
    paddingBottom: 0,
    paddingX: undefined,
    paddingLeft: undefined,
    paddingRight: undefined,
    height: undefined,
    minHeight: undefined,
    maxHeight: undefined,
    resetKey: 0,
    backToTop: true,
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
const { height: rootHeight } = useElementSize(rootRef);
const listRef = ref<VirtualListHandle | null>(null);
const scrollContainer = useVirtualScrollContainer(listRef);
const backToTopClearance = useBackToTopClearance();
const renderKey = ref(0);

/**
 * 自适应高度模式：测量 .v-vl-items 的真实内容高度（含 padding 与 item-resizable
 * 测量后的最小高度），让视口跟着内容长，只有超过 maxHeight 才出现滚动条。
 */
const autoHeight = computed(() => props.maxHeight !== undefined);
const measuredContentHeight = ref(0);
let contentObserver: ResizeObserver | null = null;

function stopContentObserver(): void {
  contentObserver?.disconnect();
  contentObserver = null;
}

function observeContent(): void {
  stopContentObserver();
  if (!autoHeight.value) {
    measuredContentHeight.value = 0;
    return;
  }

  const el = rootRef.value?.querySelector<HTMLElement>('.v-vl-items') ?? null;
  if (!el) {
    measuredContentHeight.value = 0;
    return;
  }

  // getBoundingClientRect / borderBoxSize 都包含上下内边距（contentRect 只有内容盒）
  measuredContentHeight.value = el.getBoundingClientRect().height;
  if (typeof ResizeObserver !== 'function') return;

  contentObserver = new ResizeObserver((entries) => {
    const entry = entries[entries.length - 1];
    const height = entry?.borderBoxSize?.[0]?.blockSize ?? el.getBoundingClientRect().height;
    measuredContentHeight.value = height;
  });
  contentObserver.observe(el);
}

const resolvedHeight = computed(() => {
  if (!autoHeight.value) return props.height;

  const min = Math.max(0, props.minHeight ?? 0);
  const max = Math.max(min, props.maxHeight ?? min);
  const fallback = typeof props.height === 'number' ? props.height : min;
  const content = measuredContentHeight.value > 0 ? measuredContentHeight.value : fallback;
  return Math.ceil(Math.min(Math.max(content, min), max));
});
let lastLoadAt = 0;

/**
 * 「贴底」状态：不定高列表刚渲染时只按估算行高算出总高，
 * 可见行被测量、图片加载后真实高度才补上，内容会继续变高。
 * 贴底期间监听内容高度变化并继续滚到底部，直到用户主动滚动或列表被清空/替换。
 */
let pinId = 0;
let pinCleanup: (() => void) | null = null;

function cancelBottomPin(): void {
  pinId += 1;
  if (pinCleanup) {
    pinCleanup();
    pinCleanup = null;
  }
}

const controller = useVirtualListController(listRef, {
  items: () => props.items as unknown as Record<string, unknown>[],
  itemSize: () => props.itemSize,
  keyField: () => props.keyField,
  itemResizable: () => props.itemResizable,
});

const rootStyle = computed(() => {
  const height = resolvedHeight.value;
  if (height === undefined) return undefined;
  return {
    height: typeof height === 'number' ? `${height}px` : height,
    // 有显式高度时不参与 flex 增长，但允许在窗口变小时收缩；basis auto 让父级能算出正确高度
    flex: '0 1 auto',
  };
});

function toCssLength(value: number | string): string {
  return typeof value === 'number' ? `${value}px` : value;
}

/** vueuc 的 paddingTop / paddingBottom 只接受数值或 px 字符串，这里统一换算成 px */
function toScrollInsetPx(value: number | string): number {
  if (typeof value === 'number') return Number.isFinite(value) ? value : 0;
  const match = /^(-?\d*\.?\d+)\s*(px|rem|em)?$/i.exec(value.trim());
  if (!match) return 0;
  const amount = Number(match[1]);
  if (!Number.isFinite(amount)) return 0;
  const unit = match[2]?.toLowerCase();
  if (unit === 'rem' || unit === 'em') return Math.round(amount * getRootFontSize());
  return amount;
}

const hasInsetX = computed(
  () =>
    props.paddingX !== undefined ||
    props.paddingLeft !== undefined ||
    props.paddingRight !== undefined,
);

const listStyle = computed(() => {
  const style: Record<string, string> = { height: `${Math.max(0, rootHeight.value)}px` };
  if (props.paddingX !== undefined) style['--h-vl-padding-x'] = toCssLength(props.paddingX);
  if (props.paddingLeft !== undefined) {
    style['--h-vl-padding-left'] = toCssLength(props.paddingLeft);
  }
  if (props.paddingRight !== undefined) {
    style['--h-vl-padding-right'] = toCssLength(props.paddingRight);
  }
  return style;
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
    const el = controller.element();
    if (el) el.scrollTop = Math.min(top, Math.max(0, el.scrollHeight - el.clientHeight));
  },
);

watch([autoHeight, renderKey, () => props.items.length === 0], async () => {
  await nextTick();
  observeContent();
});

onMounted(async () => {
  await nextTick();
  maybeLoadMore();
  observeContent();
});

watch(
  () => props.items.length,
  (length) => {
    if (length === 0) cancelBottomPin();
  },
);

onBeforeUnmount(() => {
  cancelBottomPin();
  stopContentObserver();
});

defineExpose({
  getScrollContainer: () => controller.element(),
  capturePosition: () => controller.capture(),
  restorePosition: (anchor: VirtualListAnchor) => controller.restore(anchor),
  scrollToTop: () => {
    cancelBottomPin();
    controller.scrollToTop();
  },
  scrollToKey: (key: string) => {
    cancelBottomPin();
    return controller.scrollToKey(key);
  },
  scrollToIndex: (index: number) => {
    cancelBottomPin();
    listRef.value?.scrollTo({ index, debounce: false });
  },
  scrollToBottom: async (smooth = false) => {
    await nextTick();
    const el = controller.element();
    if (!el) return;

    cancelBottomPin();
    const id = pinId;

    const jump = (behavior: ScrollBehavior): void => {
      if (el.isConnected) el.scrollTo({ top: el.scrollHeight, behavior });
    };
    jump(smooth ? 'smooth' : 'auto');

    const content = el.querySelector<HTMLElement>('.v-vl-items');
    let lastContentHeight = content?.getBoundingClientRect().height ?? 0;
    let lastViewportHeight = el.clientHeight;

    let observer: ResizeObserver | null = null;
    if (typeof ResizeObserver === 'function') {
      observer = new ResizeObserver(() => {
        if (id !== pinId) return;
        if (!el.isConnected) {
          cancelBottomPin();
          return;
        }
        const nextContentHeight = content?.getBoundingClientRect().height ?? 0;
        const nextViewportHeight = el.clientHeight;
        // 首次 observe 也会回调，尺寸没变时不要打断 smooth 滚动
        if (nextContentHeight === lastContentHeight && nextViewportHeight === lastViewportHeight) {
          return;
        }
        lastContentHeight = nextContentHeight;
        lastViewportHeight = nextViewportHeight;
        jump('auto');
      });
      observer.observe(el);
      if (content) observer.observe(content);
    }

    const cancel = (): void => cancelBottomPin();
    const cancelOnKey = (event: KeyboardEvent): void => {
      if (
        event.key === 'ArrowUp' ||
        event.key === 'ArrowDown' ||
        event.key === 'PageUp' ||
        event.key === 'PageDown' ||
        event.key === 'Home' ||
        event.key === 'End' ||
        event.key === ' '
      ) {
        cancel();
      }
    };
    el.addEventListener('wheel', cancel, { passive: true });
    el.addEventListener('touchstart', cancel, { passive: true });
    el.addEventListener('pointerdown', cancel, { passive: true });
    window.addEventListener('keydown', cancelOnKey, true);

    pinCleanup = () => {
      observer?.disconnect();
      el.removeEventListener('wheel', cancel);
      el.removeEventListener('touchstart', cancel);
      el.removeEventListener('pointerdown', cancel);
      window.removeEventListener('keydown', cancelOnKey, true);
    };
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
      :class="{ 'h-vl-inset-x': hasInsetX }"
      :style="listStyle"
      :items="items"
      :item-size="itemSize"
      :item-resizable="itemResizable"
      :key-field="keyField"
      :ignore-item-resize="!itemResizable"
      :padding-top="toScrollInsetPx(paddingTop)"
      :padding-bottom="toScrollInsetPx(paddingBottom) + (backToTop ? backToTopClearance : 0)"
      @scroll="onScroll"
    >
      <template #default="{ item, index }">
        <div v-if="itemResizable" class="h-virtual-list__row" :data-vl-key="String(item[keyField])">
          <slot :item="item" :index="index" />
        </div>
        <slot v-else :item="item" :index="index" />
      </template>
    </NVirtualList>

    <BackToTop v-if="backToTop" :container="scrollContainer" />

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
  flex: none;
  min-height: 0;
}

.h-virtual-list__empty {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  min-height: 6rem;
}

/*
 * flow-root 让行包裹层建立 BFC，把子元素的外边距包含进自身高度。
 * 否则子元素的 margin 会塌陷到包裹层之外，ResizeObserver 量到的行高就少了这段间距，
 * item-resizable 的累计高度会系统性偏小，滚动时内容不断错位（抖动）。
 */
.h-virtual-list__row {
  display: flow-root;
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
