<script setup lang="ts">
import IconArrowUp from '~icons/lucide/arrow-up';
import { onBeforeUnmount, ref, watch } from 'vue';

import {
  BACK_TO_TOP_DEFAULT_OFFSET_BOTTOM_REM,
  BACK_TO_TOP_DEFAULT_THRESHOLD,
} from '@/composables/useBackToTopClearance';
import { animateScrollTop, easeOutCubic } from '@/utils/scrollAnimation';

const props = withDefaults(
  defineProps<{
    /** 需要监听的滚动容器；必须是已定位（position: relative 等）元素的子元素 */
    container?: HTMLElement | null;
    /** 滚动超过多少像素后显示按钮 */
    threshold?: number;
    label?: string;
    offsetRight?: string;
    offsetBottom?: string;
  }>(),
  {
    container: null,
    threshold: BACK_TO_TOP_DEFAULT_THRESHOLD,
    label: '回到顶部',
    offsetRight: '0.75rem',
    offsetBottom: `${BACK_TO_TOP_DEFAULT_OFFSET_BOTTOM_REM}rem`,
  },
);

const visible = ref(false);
let bound: HTMLElement | null = null;
let cancelAnimation: (() => void) | null = null;
let cleanupAnimation: (() => void) | null = null;

function stopAnimation(): void {
  cancelAnimation?.();
  cancelAnimation = null;
  cleanupAnimation?.();
  cleanupAnimation = null;
}

function updateVisibility(): void {
  const el = props.container;
  if (!el) {
    visible.value = false;
    return;
  }
  const scrollable = el.scrollHeight - el.clientHeight > props.threshold;
  visible.value = scrollable && el.scrollTop > props.threshold;
}

function bindContainer(el: HTMLElement | null): void {
  stopAnimation();
  if (bound) bound.removeEventListener('scroll', updateVisibility);
  bound = el;
  if (bound) bound.addEventListener('scroll', updateVisibility, { passive: true });
  updateVisibility();
}

function scrollToTop(): void {
  const el = props.container;
  if (!el) return;

  stopAnimation();
  cancelAnimation = animateScrollTop(el, 0, {
    duration: 320,
    easing: easeOutCubic,
  });

  const cancelOnInput = (): void => stopAnimation();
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
      stopAnimation();
    }
  };
  el.addEventListener('wheel', cancelOnInput, { passive: true });
  el.addEventListener('touchstart', cancelOnInput, { passive: true });
  window.addEventListener('keydown', cancelOnKey, true);
  const timer = window.setTimeout(() => {
    cancelAnimation = null;
    cleanupAnimation?.();
    cleanupAnimation = null;
  }, 380);
  cleanupAnimation = () => {
    window.clearTimeout(timer);
    el.removeEventListener('wheel', cancelOnInput);
    el.removeEventListener('touchstart', cancelOnInput);
    window.removeEventListener('keydown', cancelOnKey, true);
  };
}

watch(
  () => props.container,
  (el) => bindContainer(el),
  { immediate: true },
);

watch(
  () => props.threshold,
  () => updateVisibility(),
);

onBeforeUnmount(() => {
  stopAnimation();
  if (bound) bound.removeEventListener('scroll', updateVisibility);
  bound = null;
});
</script>

<template>
  <Transition name="h-back-to-top">
    <button
      v-if="visible"
      type="button"
      class="h-back-to-top"
      :style="{ right: offsetRight, bottom: offsetBottom }"
      :title="label"
      :aria-label="label"
      @click="scrollToTop"
    >
      <IconArrowUp />
    </button>
  </Transition>
</template>

<style scoped>
.h-back-to-top {
  position: absolute;
  z-index: 6;
  display: flex;
  align-items: center;
  justify-content: center;
  /* 与 useBackToTopClearance.ts 中的 BACK_TO_TOP_SIZE_REM 保持一致 */
  width: 2rem;
  height: 2rem;
  padding: 0;
  color: var(--h-text);
  cursor: pointer;
  background: color-mix(in oklab, var(--h-surface) 86%, transparent);
  border: 1px solid var(--h-border-strong);
  border-radius: 50%;
  box-shadow: 0 0.375rem 1rem rgba(0, 0, 0, 0.18);
  backdrop-filter: blur(0.5rem);
  transition:
    color 0.16s ease,
    background-color 0.16s ease,
    border-color 0.16s ease,
    box-shadow 0.16s ease;
}

.h-back-to-top:hover {
  color: var(--h-primary);
  background: var(--h-surface);
  border-color: var(--h-primary-border);
  box-shadow: 0 0.5rem 1.25rem rgba(0, 0, 0, 0.24);
}

.h-back-to-top:focus-visible {
  outline: 2px solid var(--h-primary);
  outline-offset: 2px;
}

.h-back-to-top svg {
  width: 1rem;
  height: 1rem;
}

.h-back-to-top-enter-active,
.h-back-to-top-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.h-back-to-top-enter-from,
.h-back-to-top-leave-to {
  opacity: 0;
  transform: translateY(0.375rem) scale(0.92);
}

@media (prefers-reduced-motion: reduce) {
  .h-back-to-top,
  .h-back-to-top-enter-active,
  .h-back-to-top-leave-active {
    transition: opacity 0.01s linear;
  }

  .h-back-to-top-enter-from,
  .h-back-to-top-leave-to {
    transform: none;
  }
}
</style>
