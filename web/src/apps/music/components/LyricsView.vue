<script setup lang="ts">
import { useDebounceFn, useEventListener, useResizeObserver } from '@vueuse/core';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import { animateScrollTop, easeOutCubic, prefersReducedMotion } from '@/utils/scrollAnimation';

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
const active = computed(() => props.lines.findLastIndex((line) => line.time <= props.currentTime));
const viewStyle = computed<Record<string, string>>(() => ({
  '--lyrics-scale': String(props.fontScale ?? 1),
}));

let cancelScroll: (() => void) | null = null;

function stopScroll(): void {
  cancelScroll?.();
  cancelScroll = null;
}

/** 当前行居中；切歌/尺寸变化直接定位，播放推进时用缓动滚动 */
function scrollToActive(animate: boolean): void {
  const container = root.value;
  const line = container?.querySelector<HTMLElement>('.lyric.active');
  if (!container || !line) return;

  stopScroll();
  const max = Math.max(0, container.scrollHeight - container.clientHeight);
  const target = Math.min(
    max,
    Math.max(0, line.offsetTop - container.clientHeight / 2 + line.clientHeight / 2),
  );
  const distance = Math.abs(target - container.scrollTop);
  if (!animate || distance < 1 || prefersReducedMotion()) {
    container.scrollTop = target;
    return;
  }

  const duration = Math.round(Math.min(700, Math.max(320, 280 + Math.sqrt(distance) * 14)));
  cancelScroll = animateScrollTop(container, target, { duration, easing: easeOutCubic });
}

const reposition = useDebounceFn(() => {
  void nextTick(() => scrollToActive(false));
}, 60);

useResizeObserver(root, () => reposition());
useEventListener(window, 'resize', () => reposition());
// 用户手动滚动时让出控制权，下一次歌词推进再重新居中
useEventListener(root, 'wheel', stopScroll, { passive: true });
useEventListener(root, 'touchstart', stopScroll, { passive: true });
useEventListener(root, 'pointerdown', stopScroll, { passive: true });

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

onBeforeUnmount(stopScroll);
</script>

<template>
  <div ref="root" class="lyrics-view" :class="`align-${align ?? 'center'}`" :style="viewStyle">
    <CatEmpty
      v-if="lines.length === 0"
      size="xs"
      :text="emptyText ?? '这首歌还没有歌词'"
      :hint="emptyHint ?? ''"
    />
    <template v-else>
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
    </template>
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

.lyric {
  display: flex;
  flex-direction: column;
  gap: 0.0625rem;
  padding: 0.0625rem 0.25rem;
  margin: 0.25rem 0;
  cursor: pointer;
  opacity: 0.68;
  transition:
    color 0.25s ease,
    opacity 0.38s ease;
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
    transform 0.46s cubic-bezier(0.22, 1, 0.36, 1),
    color 0.32s ease,
    text-shadow 0.46s ease;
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
  transition: opacity 0.32s ease;
}

/* 只放大高亮原文，翻译保持辅助文字样式；用 transform 避免行高跳动 */
.lyric.active .lyric-text {
  font-weight: 600;
  color: var(--h-primary);
  text-shadow: 0 0 0.75em color-mix(in oklab, var(--h-primary) 30%, transparent);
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
  .lyric-text,
  .lyric-translation {
    transition: none;
  }

  .lyric.active .lyric-text {
    transform: none;
  }
}
</style>
