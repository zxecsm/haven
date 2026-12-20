<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue';

const props = withDefaults(
  defineProps<{
    value: number;
    max: number;
    step?: number;
    disabled?: boolean;
    ariaLabel?: string;
  }>(),
  {
    step: 0.01,
    disabled: false,
    ariaLabel: '滑块',
  },
);

const emit = defineEmits<{
  'update:value': [value: number];
  'seek-start': [];
  'seek-end': [];
}>();

const track = ref<HTMLElement>();
const dragging = ref(false);

const safeMax = computed(() => (props.max > 0 ? props.max : 0));
const percent = computed(() => {
  if (safeMax.value <= 0) return 0;
  return Math.min(100, Math.max(0, (props.value / safeMax.value) * 100));
});

function clamp(value: number): number {
  if (safeMax.value <= 0) return 0;
  return Math.min(safeMax.value, Math.max(0, value));
}

function snap(value: number): number {
  const step = props.step > 0 ? props.step : 0.01;
  return clamp(Number((Math.round(value / step) * step).toFixed(4)));
}

function valueFromEvent(event: PointerEvent): number {
  const element = track.value;
  if (!element || safeMax.value <= 0) return 0;
  const rect = element.getBoundingClientRect();
  if (rect.width <= 0) return 0;
  const ratio = Math.min(1, Math.max(0, (event.clientX - rect.left) / rect.width));
  return snap(ratio * safeMax.value);
}

function update(event: PointerEvent): void {
  emit('update:value', valueFromEvent(event));
}

function onPointerDown(event: PointerEvent): void {
  if (props.disabled || event.button !== 0) return;
  event.preventDefault();
  dragging.value = true;
  track.value?.setPointerCapture(event.pointerId);
  emit('seek-start');
  update(event);
}

function onPointerMove(event: PointerEvent): void {
  if (!dragging.value) return;
  event.preventDefault();
  update(event);
}

function endDrag(event: PointerEvent): void {
  if (!dragging.value) return;
  dragging.value = false;
  if (track.value?.hasPointerCapture(event.pointerId)) {
    track.value.releasePointerCapture(event.pointerId);
  }
  emit('seek-end');
}

function onKeydown(event: KeyboardEvent): void {
  if (props.disabled || safeMax.value <= 0) return;

  const step = props.step > 0 ? props.step : 0.01;
  let next: number | null = null;
  if (event.key === 'ArrowLeft' || event.key === 'ArrowDown') next = props.value - step;
  else if (event.key === 'ArrowRight' || event.key === 'ArrowUp') next = props.value + step;
  else if (event.key === 'Home') next = 0;
  else if (event.key === 'End') next = safeMax.value;

  if (next === null) return;
  event.preventDefault();
  emit('update:value', snap(next));
}

// 组件在拖动中卸载时也要结束拖动，避免父组件的远程 seek 锁一直保持
onBeforeUnmount(() => {
  if (dragging.value) {
    dragging.value = false;
    emit('seek-end');
  }
});
</script>

<template>
  <div
    ref="track"
    class="slider"
    :class="{ dragging, disabled }"
    role="slider"
    :tabindex="disabled ? -1 : 0"
    :aria-label="ariaLabel"
    :aria-valuemin="0"
    :aria-valuemax="safeMax"
    :aria-valuenow="value"
    :aria-disabled="disabled || undefined"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="endDrag"
    @pointercancel="endDrag"
    @lostpointercapture="endDrag"
    @keydown="onKeydown"
  >
    <span class="slider-track">
      <span class="slider-fill" :style="{ width: `${percent}%` }" />
    </span>
    <span class="slider-thumb" :style="{ left: `${percent}%` }" />
  </div>
</template>

<style scoped>
.slider {
  position: relative;
  display: flex;
  align-items: center;
  width: 100%;
  height: 1.75rem;
  cursor: pointer;
  touch-action: none;
  user-select: none;
  outline: none;
}

.slider-track {
  display: block;
  width: 100%;
  height: 0.25rem;
  overflow: hidden;
  background: var(--h-border);
  border-radius: 999rem;
}

.slider-fill {
  display: block;
  height: 100%;
  background: var(--h-primary);
  border-radius: inherit;
}

.slider-thumb {
  position: absolute;
  top: 50%;
  width: 0.875rem;
  height: 0.875rem;
  margin-left: -0.4375rem;
  pointer-events: none;
  background: var(--h-primary);
  border-radius: 50%;
  box-shadow: 0 0 0 0.1875rem color-mix(in oklab, var(--h-primary) 18%, transparent);
  transform: translateY(-50%);
  transition:
    transform 0.12s ease,
    box-shadow 0.12s ease;
}

.slider.dragging .slider-thumb {
  box-shadow: 0 0 0 0.3125rem color-mix(in oklab, var(--h-primary) 24%, transparent);
  transform: translateY(-50%) scale(1.1);
}

.slider:focus-visible .slider-track {
  box-shadow: 0 0 0 2px color-mix(in oklab, var(--h-primary) 45%, transparent);
}

.slider.disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

@media (pointer: coarse) {
  .slider {
    height: 2rem;
  }

  .slider-thumb {
    width: 1rem;
    height: 1rem;
    margin-left: -0.5rem;
  }
}
</style>
