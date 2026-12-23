<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { useMarqueeEnvironment } from '@/composables/useMarqueeEnvironment';

const props = withDefaults(
  defineProps<{
    /** 纯文本内容；需要保留搜索高亮等富文本时改用默认插槽 */
    text?: string;
    /** always：溢出就常驻滚动；hover：鼠标悬停或键盘聚焦时才滚动 */
    mode?: 'always' | 'hover';
    /** 滚动速度（像素/秒） */
    speed?: number;
    /** 两份文本之间的间距（像素） */
    gap?: number;
    /** 溢出多少像素才开始滚动，避免临界宽度来回抖动 */
    tolerance?: number;
    /** 渲染成什么标签，默认 span */
    as?: string;
    /** 由父级（例如整行 hover）控制是否开始滚动 */
    active?: boolean;
  }>(),
  {
    text: '',
    mode: 'hover',
    speed: 32,
    gap: 40,
    tolerance: 2,
    as: 'span',
    active: false,
  },
);

const root = ref<HTMLElement | null>(null);
const textEl = ref<HTMLElement | null>(null);

const overflowing = ref(false);
const textWidth = ref(0);
const hovered = ref(false);
const visible = ref(true);
const { pageVisible, reduceMotion } = useMarqueeEnvironment();

/** 只有真正需要时才挂第二份文本并播放动画 */
const running = computed(
  () =>
    overflowing.value &&
    visible.value &&
    pageVisible.value &&
    !reduceMotion.value &&
    (props.mode === 'always' || hovered.value || props.active),
);

const distance = computed(() => textWidth.value + props.gap);

const trackStyle = computed<Record<string, string>>(() => ({
  '--marquee-gap': `${props.gap}px`,
  '--marquee-shift': `-${distance.value}px`,
  '--marquee-duration': `${Math.max(3, distance.value / Math.max(props.speed, 1)).toFixed(2)}s`,
}));

function recalc(): void {
  const rootEl = root.value;
  const contentEl = textEl.value;
  if (!rootEl || !contentEl) return;
  const width = contentEl.getBoundingClientRect().width;
  textWidth.value = width;
  overflowing.value = width > rootEl.clientWidth + props.tolerance;
}

let resizeObserver: ResizeObserver | null = null;
let intersectionObserver: IntersectionObserver | null = null;

onMounted(() => {
  resizeObserver = new ResizeObserver(recalc);
  if (root.value) resizeObserver.observe(root.value);
  if (textEl.value) resizeObserver.observe(textEl.value);

  intersectionObserver = new IntersectionObserver((entries) => {
    visible.value = entries[0]?.isIntersecting ?? true;
  });
  if (root.value) intersectionObserver.observe(root.value);

  void nextTick(recalc);
  document.fonts?.ready.then(recalc).catch(() => {});
});

onBeforeUnmount(() => {
  resizeObserver?.disconnect();
  intersectionObserver?.disconnect();
});

watch(
  () => props.text,
  () => {
    void nextTick(recalc);
  },
);

function onEnter(): void {
  hovered.value = true;
}

function onLeave(): void {
  hovered.value = false;
}
</script>

<template>
  <component
    :is="as"
    ref="root"
    class="marquee"
    :class="{ 'is-overflow': overflowing, 'is-running': running, 'is-always': mode === 'always' }"
    @pointerenter="onEnter"
    @pointerleave="onLeave"
    @focusin="onEnter"
    @focusout="onLeave"
  >
    <span class="marquee__track" :style="trackStyle">
      <span class="marquee__item">
        <span ref="textEl" class="marquee__text">
          <slot v-if="$slots.default" />
          <template v-else>{{ text }}</template>
        </span>
      </span>
      <span v-if="running" class="marquee__item marquee__item--clone" aria-hidden="true">
        <span class="marquee__text">
          <slot v-if="$slots.default" />
          <template v-else>{{ text }}</template>
        </span>
      </span>
    </span>
  </component>
</template>

<style scoped>
.marquee {
  display: block;
  max-width: 100%;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}

.marquee__track {
  position: relative;
  display: inline-flex;
  max-width: none;
  vertical-align: top;
  text-decoration: inherit;
}

.marquee__item {
  flex: none;
  white-space: nowrap;
}

/* 滚动副本脱离文档流：不吃布局宽度，避免把居中文本挤偏或让自动宽度容器多出间距 */
.marquee__item--clone {
  position: absolute;
  top: 0;
  left: calc(100% + var(--marquee-gap, 2.5rem));
}

.marquee__text {
  white-space: nowrap;
}

/* 溢出但还没开始滚动时，用右侧渐隐代替省略号，提示还有内容 */
.marquee.is-overflow {
  -webkit-mask-image: linear-gradient(to right, #000 calc(100% - 1.5rem), transparent);
  mask-image: linear-gradient(to right, #000 calc(100% - 1.5rem), transparent);
}

.marquee.is-running {
  -webkit-mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 0.5rem,
    #000 calc(100% - 0.5rem),
    transparent 100%
  );
  mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 0.5rem,
    #000 calc(100% - 0.5rem),
    transparent 100%
  );
}

.marquee.is-running .marquee__track {
  will-change: transform;
  animation: marquee-scroll var(--marquee-duration, 8s) linear infinite;
}

/* 常驻滚动的场景，鼠标悬停或键盘聚焦时暂停，方便阅读 */
.marquee.is-always.is-running:hover .marquee__track,
.marquee.is-always.is-running:focus-within .marquee__track {
  animation-play-state: paused;
}

@keyframes marquee-scroll {
  from {
    transform: translateX(0);
  }

  to {
    transform: translateX(var(--marquee-shift, -50%));
  }
}

@media (prefers-reduced-motion: reduce) {
  .marquee.is-running .marquee__track {
    animation: none;
  }
}
</style>
