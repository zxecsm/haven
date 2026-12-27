<script setup lang="ts">
import { useDebounceFn, useEventListener, useResizeObserver } from '@vueuse/core';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import { prefersReducedMotion } from '@/utils/scrollAnimation';

const props = defineProps<{
  lines: Array<{ time: number; text: string; translation: string }>;
  currentTime: number;
  align?: 'left' | 'center' | 'right';
  showTranslation?: boolean;
  fontScale?: number;
  emptyText?: string;
  emptyHint?: string;
}>();

const emit = defineEmits<{
  seek: [value: number];
}>();

const root = ref<HTMLElement>();
const track = ref<HTMLElement>();
const active = computed(() => props.lines.findLastIndex((line) => line.time <= props.currentTime));
const viewStyle = computed<Record<string, string>>(() => ({
  '--lyrics-scale': String(props.fontScale ?? 1),
}));

/**
 * 歌词推进不再逐帧改 scrollTop（那样每帧都要主线程重排/重绘，长歌词会掉帧）。
 * 改为用 Web Animations 只做一层 transform 位移，交给合成器播放；结束后再一次性落到目标 scrollTop。
 */
let scrollAnimation: Animation | null = null;
let scrollFrom = 0;
let scrollTo = 0;

function clearTrackTransform(): void {
  if (!track.value) return;
  track.value.style.willChange = '';
}

/** 动画进行中容器 scrollTop 停在起点，实际看到的进度由 track 的 translateY 决定 */
function visualTop(container: HTMLElement): number {
  if (!scrollAnimation || !track.value) return container.scrollTop;
  const transform = getComputedStyle(track.value).transform;
  if (!transform || transform === 'none') return scrollFrom;
  const translateY = new DOMMatrixReadOnly(transform).m42;
  return scrollFrom - translateY;
}

/** 取消当前动画；commit 时把画面停在当前视觉位置，避免下一段动画跳回起点 */
function stopScroll(commit: boolean): void {
  const container = root.value;
  const animation = scrollAnimation;
  if (!container || !animation) return;

  const current = commit ? visualTop(container) : scrollFrom;
  animation.onfinish = null;
  animation.cancel();
  scrollAnimation = null;
  clearTrackTransform();
  if (commit) container.scrollTop = current;
}

/** 动画正常播完：在同一帧内落位 scrollTop 并清掉位移，画面无缝衔接 */
function finishScroll(): void {
  const container = root.value;
  const animation = scrollAnimation;
  if (!container || !animation) return;

  const target = scrollTo;
  animation.onfinish = null;
  animation.cancel();
  scrollAnimation = null;
  clearTrackTransform();
  container.scrollTop = target;
}

/** 当前行居中；切歌/尺寸变化直接定位，播放推进时做合成器滚动动画 */
function scrollToActive(animate: boolean): void {
  const container = root.value;
  const line = container?.querySelector<HTMLElement>('.lyric.active');
  const trackEl = track.value;
  if (!container || !line) {
    stopScroll(false);
    return;
  }

  // 新目标到来时先收掉上一段动画：继续滚动类则停在当前视觉位置，不跳回起点
  stopScroll(animate);
  const containerRect = container.getBoundingClientRect();
  const lineRect = line.getBoundingClientRect();
  const lineCenter = lineRect.top - containerRect.top + container.scrollTop + lineRect.height / 2;
  const max = Math.max(0, container.scrollHeight - container.clientHeight);
  const target = Math.min(max, Math.max(0, lineCenter - container.clientHeight / 2));
  const from = container.scrollTop;
  const distance = Math.abs(target - from);

  if (
    !animate ||
    distance < 1 ||
    prefersReducedMotion() ||
    !trackEl ||
    typeof trackEl.animate !== 'function'
  ) {
    container.scrollTop = target;
    return;
  }

  const duration = Math.round(Math.min(680, Math.max(360, 290 + Math.sqrt(distance) * 11)));
  trackEl.style.willChange = 'transform';
  const animation = trackEl.animate(
    [
      { transform: 'translate3d(0, 0, 0)' },
      { transform: `translate3d(0, ${-(target - from)}px, 0)` },
    ],
    {
      duration,
      // 先缓起再缓停，避免缓出曲线开头一下窜出去、看起来像跳帧
      easing: 'cubic-bezier(0.4, 0, 0.2, 1)',
      fill: 'forwards',
    },
  );
  scrollAnimation = animation;
  scrollFrom = from;
  scrollTo = target;
  animation.onfinish = () => finishScroll();
}

function interruptScroll(): void {
  stopScroll(true);
}

/** 用户拖动滚动条等外部滚动发生时让出控制权，保留浏览器已经滚到的位置 */
function onExternalScroll(): void {
  const container = root.value;
  if (!scrollAnimation || !container) return;
  // 动画期间 scrollTop 应停在起点；程序化收尾落位产生的延迟 scroll 事件不算外部滚动
  if (Math.abs(container.scrollTop - scrollFrom) < 0.5) return;
  const animation = scrollAnimation;
  animation.onfinish = null;
  animation.cancel();
  scrollAnimation = null;
  clearTrackTransform();
}

const reposition = useDebounceFn(() => {
  void nextTick(() => scrollToActive(false));
}, 60);

useResizeObserver(root, () => reposition());
useEventListener(window, 'resize', () => reposition());
// 用户手动滚动时让出控制权，下一次歌词推进再重新居中
useEventListener(root, 'wheel', interruptScroll, { passive: true });
useEventListener(root, 'touchstart', interruptScroll, { passive: true });
useEventListener(root, 'pointerdown', interruptScroll, { passive: true });
useEventListener(root, 'scroll', onExternalScroll, { passive: true });

watch(
  () => active.value,
  () => {
    void nextTick(() => scrollToActive(true));
  },
);

watch(
  () => props.lines,
  () => {
    void nextTick(() => scrollToActive(false));
  },
);

watch(
  () => props.showTranslation,
  () => reposition(),
);

watch(
  () => props.fontScale,
  () => reposition(),
);

onMounted(() => {
  void nextTick(() => scrollToActive(false));
});

onBeforeUnmount(() => stopScroll(false));
</script>

<template>
  <div ref="root" class="lyrics-view" :class="`align-${align ?? 'center'}`" :style="viewStyle">
    <CatEmpty
      v-if="lines.length === 0"
      size="xs"
      :text="emptyText ?? '这首歌还没有歌词'"
      :hint="emptyHint ?? ''"
    />
    <div v-else ref="track" class="lyrics-track">
      <p
        v-for="(line, index) in lines"
        :key="`${line.time}-${index}`"
        class="lyric"
        :class="{
          active: index === active,
          near: index !== active && active >= 0 && Math.abs(index - active) <= 2,
        }"
        @click="emit('seek', line.time)"
      >
        <span class="lyric-text">{{ line.text }}</span>
        <span v-if="showTranslation && line.translation" class="lyric-translation">
          {{ line.translation }}
        </span>
      </p>
    </div>
  </div>
</template>

<style scoped>
.lyrics-view {
  position: relative;
  height: 100%;
  min-height: 0;
  padding: 2rem 1.25rem;
  overflow-y: auto;
  font-size: calc(0.875rem * var(--lyrics-scale, 1));
  line-height: 2;
  color: var(--h-text-dim);
  text-align: center;
  mask-image: linear-gradient(to bottom, transparent, #000 12%, #000 88%, transparent);
}

.lyrics-view.align-left {
  text-align: left;
}

.lyrics-view.align-right {
  text-align: right;
}

.lyrics-track {
  position: relative;
}

.lyric {
  display: flex;
  flex-direction: column;
  gap: 0.0625rem;
  padding: 0.0625rem 0.25rem;
  margin: 0.25rem 0;
  cursor: pointer;
  opacity: 0.68;
  transition: color 0.2s ease;
}

.lyric.near {
  opacity: 0.9;
}

.lyric:hover,
.lyric.active {
  opacity: 1;
}

.lyric:hover {
  color: var(--h-text);
}

.lyric-text {
  display: block;
  transform-origin: center center;
  transition:
    transform 0.38s cubic-bezier(0.22, 1, 0.36, 1),
    color 0.24s ease;
}

.align-left .lyric-text {
  transform-origin: left center;
}

.align-right .lyric-text {
  transform-origin: right center;
}

.lyric-translation {
  font-size: calc(0.75rem * var(--lyrics-scale, 1));
  line-height: 1.6;
  color: var(--h-text-dim);
  opacity: 0.82;
}

/* 只放大高亮原文，翻译保持辅助文字样式；用 transform 避免行高跳动与大面积重绘 */
.lyric.active .lyric-text {
  font-weight: 600;
  color: var(--h-primary);
  transform: translateY(-0.0625rem) scale(1.12);
}

.lyrics-empty {
  padding: 3rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

@media (max-width: 767px) {
  .lyrics-view {
    padding: 1.25rem 0.75rem;
    font-size: calc(0.8125rem * var(--lyrics-scale, 1));
  }

  .lyric.active .lyric-text {
    transform: translateY(-0.0625rem) scale(1.14);
  }
}

@media (prefers-reduced-motion: reduce) {
  .lyric,
  .lyric-text {
    transition: none;
  }

  .lyric.active .lyric-text {
    transform: none;
  }
}
</style>
