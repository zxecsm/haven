<script setup lang="ts">
import IconChevronLeft from '~icons/lucide/chevron-left';
import IconChevronRight from '~icons/lucide/chevron-right';
import IconDownload from '~icons/lucide/download';
import IconRotateCw from '~icons/lucide/rotate-cw';
import IconX from '~icons/lucide/x';
import IconZoomIn from '~icons/lucide/zoom-in';
import IconZoomOut from '~icons/lucide/zoom-out';
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';

import HavenLogo from '@/components/HavenLogo.vue';

export interface ViewerImage {
  src: string;
  name: string;
  downloadUrl?: string;
}

const props = defineProps<{
  images: ViewerImage[];
  start?: number;
}>();

const emit = defineEmits<{ close: []; change: [index: number] }>();

const index = ref(Math.min(Math.max(props.start ?? 0, 0), Math.max(props.images.length - 1, 0)));

const scale = ref(1);
const rotate = ref(0);
const offsetX = ref(0);
const offsetY = ref(0);
const dragging = ref(false);

const current = computed<ViewerImage>(() => props.images[index.value] ?? { src: '', name: '' });
const hasMultiple = computed(() => props.images.length > 1);
const src = computed(() => current.value.src);
const downloadUrl = computed(() => current.value.downloadUrl || current.value.src || '#');
const imageLoaded = ref(false);
const imageError = ref(false);

watch(
  src,
  () => {
    imageLoaded.value = false;
    imageError.value = false;
  },
  { immediate: true },
);

function onImageLoad(): void {
  imageLoaded.value = true;
  imageError.value = false;
}

function onImageError(): void {
  imageLoaded.value = false;
  imageError.value = true;
}

const imageStyle = computed(() => ({
  transform: `translate3d(${offsetX.value}px, ${offsetY.value}px, 0) scale(${scale.value}) rotate(${rotate.value}deg)`,
}));

const MIN_SCALE = 0.2;
const MAX_SCALE = 8;

function clampScale(value: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, value));
}

function zoom(delta: number): void {
  scale.value = Math.round(clampScale(scale.value + delta) * 100) / 100;
}

function resetTransform(): void {
  scale.value = 1;
  rotate.value = 0;
  offsetX.value = 0;
  offsetY.value = 0;
}

function go(delta: number): void {
  if (!hasMultiple.value) return;
  index.value = (index.value + delta + props.images.length) % props.images.length;
  resetTransform();
  emit('change', index.value);
}

function onWheel(event: WheelEvent): void {
  const stage = event.currentTarget as HTMLElement | null;
  const rect = stage?.getBoundingClientRect();
  const next = Math.round(clampScale(scale.value + (event.deltaY > 0 ? -0.2 : 0.2)) * 100) / 100;

  if (!rect) {
    scale.value = next;
    return;
  }

  // 以鼠标位置为锚点缩放：光标下的像素保持不动
  const cx = event.clientX - (rect.left + rect.width / 2);
  const cy = event.clientY - (rect.top + rect.height / 2);
  const ratio = next / scale.value;
  offsetX.value = cx - (cx - offsetX.value) * ratio;
  offsetY.value = cy - (cy - offsetY.value) * ratio;
  scale.value = next;
}

function onDoubleClick(): void {
  if (scale.value > 1.05) resetTransform();
  else scale.value = 2;
}

/* ------------------------------ 拖拽 / 双指 ------------------------------ */

const pointers = new Map<number, { x: number; y: number }>();
const panStart = reactive({ x: 0, y: 0, ox: 0, oy: 0 });
const pinchStart = reactive({
  dist: 0,
  scale: 1,
  midX: 0,
  midY: 0,
  ox: 0,
  oy: 0,
  centerX: 0,
  centerY: 0,
});

function distance(a: { x: number; y: number }, b: { x: number; y: number }): number {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

function onPointerDown(event: PointerEvent): void {
  if (event.button !== undefined && event.button > 0 && event.pointerType === 'mouse') return;
  try {
    (event.currentTarget as HTMLElement).setPointerCapture(event.pointerId);
  } catch {
    // 指针可能已经释放，忽略即可
  }
  pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });

  if (pointers.size === 1) {
    dragging.value = true;
    panStart.x = event.clientX;
    panStart.y = event.clientY;
    panStart.ox = offsetX.value;
    panStart.oy = offsetY.value;
  } else if (pointers.size === 2) {
    const [a, b] = [...pointers.values()];
    const stage = event.currentTarget as HTMLElement | null;
    const rect = stage?.getBoundingClientRect();
    pinchStart.dist = distance(a!, b!);
    pinchStart.scale = scale.value;
    pinchStart.midX = (a!.x + b!.x) / 2;
    pinchStart.midY = (a!.y + b!.y) / 2;
    pinchStart.centerX = rect ? rect.left + rect.width / 2 : 0;
    pinchStart.centerY = rect ? rect.top + rect.height / 2 : 0;
    pinchStart.ox = offsetX.value;
    pinchStart.oy = offsetY.value;
  }
}

function onPointerMove(event: PointerEvent): void {
  if (!pointers.has(event.pointerId)) return;
  pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });

  if (pointers.size >= 2) {
    const [a, b] = [...pointers.values()];
    if (!a || !b) return;
    const midX = (a.x + b.x) / 2;
    const midY = (a.y + b.y) / 2;
    if (pinchStart.dist > 0) {
      const nextScale =
        Math.round(clampScale(pinchStart.scale * (distance(a, b) / pinchStart.dist)) * 100) / 100;
      const ratio = nextScale / pinchStart.scale;
      // 双指中点也要换算到舞台中心坐标系，和滚轮缩放保持一致
      const startX = pinchStart.midX - pinchStart.centerX;
      const startY = pinchStart.midY - pinchStart.centerY;
      const currentX = midX - pinchStart.centerX;
      const currentY = midY - pinchStart.centerY;
      offsetX.value = currentX - (startX - pinchStart.ox) * ratio;
      offsetY.value = currentY - (startY - pinchStart.oy) * ratio;
      scale.value = nextScale;
    } else {
      offsetX.value = pinchStart.ox + (midX - pinchStart.midX);
      offsetY.value = pinchStart.oy + (midY - pinchStart.midY);
    }
    return;
  }

  offsetX.value = panStart.ox + (event.clientX - panStart.x);
  offsetY.value = panStart.oy + (event.clientY - panStart.y);
}

function onPointerUp(event: PointerEvent): void {
  pointers.delete(event.pointerId);
  if (pointers.size === 0) {
    dragging.value = false;
    return;
  }
  if (pointers.size === 1) {
    const [only] = [...pointers.values()];
    if (!only) return;
    panStart.x = only.x;
    panStart.y = only.y;
    panStart.ox = offsetX.value;
    panStart.oy = offsetY.value;
  }
  pinchStart.dist = 0;
}

/* -------------------------------- 键盘 -------------------------------- */

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') emit('close');
  else if (event.key === 'ArrowLeft') go(-1);
  else if (event.key === 'ArrowRight') go(1);
  else if (event.key === '+' || event.key === '=') zoom(0.2);
  else if (event.key === '-') zoom(-0.2);
  else if (event.key === '0') resetTransform();
}

onMounted(() => window.addEventListener('keydown', onKeydown));
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown));
</script>

<template>
  <div class="viewer" @click.self="emit('close')">
    <header class="viewer-head">
      <button v-if="hasMultiple" class="tool" title="上一张（←）" @click="go(-1)">
        <IconChevronLeft />
      </button>
      <span class="title" :title="current.name">{{ current.name }}</span>
      <span v-if="hasMultiple" class="counter">{{ index + 1 }} / {{ images.length }}</span>
      <span class="scale">{{ Math.round(scale * 100) }}%</span>
      <button class="tool" title="缩小（-）" @click="zoom(-0.2)"><IconZoomOut /></button>
      <button class="tool" title="放大（+）" @click="zoom(0.2)"><IconZoomIn /></button>
      <button class="tool" title="旋转" @click="rotate += 90"><IconRotateCw /></button>
      <button class="tool" title="重置（0）" @click="resetTransform">
        <span class="reset">1:1</span>
      </button>
      <a class="tool" :href="downloadUrl" title="下载"><IconDownload /></a>
      <button class="tool close" title="关闭（Esc）" @click="emit('close')"><IconX /></button>
    </header>

    <div
      class="viewer-stage"
      :class="{ dragging }"
      @wheel.prevent="onWheel"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerUp"
      @pointercancel="onPointerUp"
      @dblclick="onDoubleClick"
    >
      <div v-if="!imageLoaded && !imageError" class="viewer-loading">
        <span class="viewer-spinner" />
        <span>图片加载中…</span>
      </div>
      <div v-else-if="imageError" class="viewer-loading viewer-error">
        <HavenLogo class="viewer-loading-face" />
        <span>图片加载失败</span>
      </div>

      <img
        :src="src"
        :alt="current.name"
        :style="imageStyle"
        :class="{ 'is-loaded': imageLoaded && !imageError }"
        draggable="false"
        @load="onImageLoad"
        @error="onImageError"
        @click.stop
        @dragstart.prevent
      />

      <button
        v-if="hasMultiple"
        class="nav prev"
        title="上一张（←）"
        @pointerdown.stop
        @click.stop="go(-1)"
      >
        <IconChevronLeft />
      </button>
      <button
        v-if="hasMultiple"
        class="nav next"
        title="下一张（→）"
        @pointerdown.stop
        @click.stop="go(1)"
      >
        <IconChevronRight />
      </button>

      <div class="viewer-tip">
        拖动平移 · 滚轮/双指缩放 · 双击缩放{{ hasMultiple ? ' · ← → 切换' : '' }}
      </div>
    </div>
  </div>
</template>

<style scoped>
.viewer {
  position: absolute;
  inset: 0;
  z-index: 100;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: rgba(3, 7, 14, 0.92);
  backdrop-filter: blur(0.75rem);
}

.viewer-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.75rem;
  padding: 0 0.75rem;
  color: #e2e8f0;
  background: rgba(8, 13, 24, 0.8);
  border-bottom: 1px solid rgba(148, 163, 184, 0.2);
}

.title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  font-size: 0.75rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.counter,
.scale {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: #94a3b8;
  font-variant-numeric: tabular-nums;
}

.tool {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.8125rem;
  color: #cbd5e1;
  text-decoration: none;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tool:hover {
  color: #fff;
  background: rgba(148, 163, 184, 0.18);
}

.tool.close:hover {
  color: #f87171;
}

.reset {
  font-size: 0.5625rem;
  font-weight: 600;
}

.viewer-stage {
  position: relative;
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  min-height: 0;
  padding: 1rem;
  overflow: hidden;
  cursor: grab;
  touch-action: none;
  user-select: none;
}

.viewer-stage.dragging {
  cursor: grabbing;
}

.viewer-stage > img {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  opacity: 0;
  transform-origin: center;
  transition:
    transform 0.12s ease,
    opacity 0.18s ease;
  user-select: none;
  will-change: transform;
}

.viewer-stage > img.is-loaded {
  opacity: 1;
}

.dragging .viewer-stage > img {
  transition: none;
}

.viewer-loading {
  position: absolute;
  inset: 0;
  z-index: 1;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  font-size: 0.75rem;
  color: #cbd5e1;
  pointer-events: none;
}

.viewer-spinner {
  width: 1.75rem;
  height: 1.75rem;
  border: 2px solid rgba(148, 163, 184, 0.28);
  border-top-color: #e2e8f0;
  border-radius: 50%;
  animation: viewer-spin 0.8s linear infinite;
}

.viewer-loading-face {
  width: 3rem;
  height: auto;
  margin-bottom: 0.125rem;
  opacity: 0.9;
  user-select: none;
  -webkit-user-drag: none;
}

@keyframes viewer-spin {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .viewer-spinner {
    animation: none;
  }
}

.nav {
  position: absolute;
  top: 50%;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.5rem;
  height: 2.5rem;
  padding: 0;
  font-size: 1.25rem;
  color: #e2e8f0;
  cursor: pointer;
  background: rgba(15, 23, 42, 0.55);
  border: 1px solid rgba(148, 163, 184, 0.28);
  border-radius: 50%;
  transform: translateY(-50%);
}

.nav:hover {
  background: rgba(15, 23, 42, 0.82);
}

.nav.prev {
  left: 0.75rem;
}

.nav.next {
  right: 0.75rem;
}

.viewer-tip {
  position: absolute;
  bottom: 0.5rem;
  left: 50%;
  padding: 0.2rem 0.55rem;
  font-size: 0.5625rem;
  color: #94a3b8;
  white-space: nowrap;
  pointer-events: none;
  background: rgba(8, 13, 24, 0.6);
  border-radius: 999px;
  transform: translateX(-50%);
}

@media (max-width: 42rem) {
  .viewer-head {
    gap: 0.25rem;
    padding: 0 0.5rem;
  }

  .counter {
    display: none;
  }

  .nav {
    width: 2.125rem;
    height: 2.125rem;
  }

  .viewer-tip {
    display: none;
  }
}
</style>
