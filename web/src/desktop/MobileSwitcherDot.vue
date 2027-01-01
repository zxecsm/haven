<script setup lang="ts">
import { useEventListener, useWindowSize } from '@vueuse/core';
import { computed, onMounted, ref } from 'vue';

import { useWindowStore } from '@/stores/window';

interface DotPosition {
  side: 'left' | 'right';
  top: number;
}

const POSITION_KEY = 'haven:mobile:switcher-dot';
const DOT_SIZE_PX = 48;
const EDGE_GAP_PX = 8;
const TOP_GAP_PX = 12;
const BOTTOM_GAP_PX = 16;

const store = useWindowStore();
const { width, height } = useWindowSize();
const isMobile = computed(() => width.value > 0 && width.value < 768);
const visible = computed(() => isMobile.value && store.windows.length > 0 && !store.switcherOpen);

const position = ref<DotPosition>({ side: 'right', top: 0 });
const dragging = ref(false);
const dragLeft = ref(0);
const dragTop = ref(0);

function loadPosition(): void {
  try {
    const raw = localStorage.getItem(POSITION_KEY);
    if (!raw) return;
    const parsed = JSON.parse(raw) as Partial<DotPosition>;
    if (parsed.side === 'left' || parsed.side === 'right') position.value.side = parsed.side;
    if (typeof parsed.top === 'number' && Number.isFinite(parsed.top)) {
      position.value.top = parsed.top;
    }
  } catch {
    // 隐私模式或损坏数据时使用默认位置
  }
}

function savePosition(): void {
  try {
    localStorage.setItem(POSITION_KEY, JSON.stringify(position.value));
  } catch {
    // 无法写入时本次会话仍可拖动
  }
}

function taskbarHeight(): number {
  const element = document.querySelector<HTMLElement>('.taskbar');
  return element?.getBoundingClientRect().height ?? DOT_SIZE_PX;
}

function clampTop(top: number): number {
  const min = taskbarHeight() + TOP_GAP_PX;
  const max = Math.max(min, window.innerHeight - DOT_SIZE_PX - BOTTOM_GAP_PX);
  return Math.min(max, Math.max(min, top));
}

function normalizePosition(): void {
  if (!position.value.top) {
    position.value.top = window.innerHeight * 0.62;
  }
  position.value.top = clampTop(position.value.top);
}

onMounted(() => {
  loadPosition();
  normalizePosition();
});

useEventListener(window, 'resize', () => {
  normalizePosition();
});

const dotStyle = computed<Record<string, string>>(() => {
  if (dragging.value) {
    return { left: `${dragLeft.value}px`, top: `${dragTop.value}px` };
  }
  const left =
    position.value.side === 'left'
      ? EDGE_GAP_PX
      : Math.max(EDGE_GAP_PX, width.value - DOT_SIZE_PX - EDGE_GAP_PX);
  return { left: `${left}px`, top: `${position.value.top}px` };
});

const LONG_PRESS_MS = 520;
let pointerId: number | null = null;
let startX = 0;
let startY = 0;
let originLeft = 0;
let originTop = 0;
let moved = false;
let suppressClick = false;
let longPressTimer: ReturnType<typeof setTimeout> | null = null;

function clearLongPress(): void {
  if (longPressTimer) clearTimeout(longPressTimer);
  longPressTimer = null;
}

function openSwitcher(): void {
  if (suppressClick) {
    suppressClick = false;
    return;
  }
  store.openSwitcher();
}

/** 长按圆点回到桌面：最小化所有窗口，保留圆点以便再从最近任务里恢复 */
function returnToDesktop(): void {
  longPressTimer = null;
  suppressClick = true;
  dragging.value = false;
  pointerId = null;
  window.removeEventListener('pointermove', onPointerMove);
  navigator.vibrate?.(15);
  store.closeSwitcher();
  store.minimizeAll();
}

function onPointerDown(event: PointerEvent): void {
  if (event.pointerType === 'mouse' && event.button !== 0) return;
  event.stopPropagation();
  suppressClick = false;
  const target = event.currentTarget as HTMLElement;
  const rect = target.getBoundingClientRect();
  pointerId = event.pointerId;
  startX = event.clientX;
  startY = event.clientY;
  originLeft = rect.left;
  originTop = rect.top;
  dragLeft.value = originLeft;
  dragTop.value = originTop;
  moved = false;
  dragging.value = true;
  clearLongPress();
  longPressTimer = setTimeout(returnToDesktop, LONG_PRESS_MS);
  try {
    target.setPointerCapture(event.pointerId);
  } catch {
    // 不支持指针捕获时仍能通过 window 监听收到抬起事件
  }
  window.addEventListener('pointermove', onPointerMove, { passive: false });
  window.addEventListener('pointerup', onPointerUp, { once: true });
  window.addEventListener('pointercancel', onPointerUp, { once: true });
}

function onPointerMove(event: PointerEvent): void {
  if (event.pointerId !== pointerId) return;
  const dx = event.clientX - startX;
  const dy = event.clientY - startY;
  if (!moved && Math.hypot(dx, dy) < 5) return;
  moved = true;
  clearLongPress();
  event.preventDefault();
  dragLeft.value = Math.min(
    window.innerWidth - DOT_SIZE_PX - EDGE_GAP_PX,
    Math.max(EDGE_GAP_PX, originLeft + dx),
  );
  dragTop.value = clampTop(originTop + dy);
}

function onPointerUp(event?: PointerEvent): void {
  if (pointerId === null) return;
  if (event && event.pointerId !== pointerId) return;
  clearLongPress();
  window.removeEventListener('pointermove', onPointerMove);
  const wasMoved = moved;
  pointerId = null;
  dragging.value = false;

  if (wasMoved) {
    suppressClick = true;
    position.value = {
      side: dragLeft.value + DOT_SIZE_PX / 2 < window.innerWidth / 2 ? 'left' : 'right',
      top: clampTop(dragTop.value),
    };
    savePosition();
  }
}
</script>

<template>
  <button
    v-if="visible"
    type="button"
    class="switcher-dot"
    :class="{ dragging }"
    :style="dotStyle"
    title="最近任务"
    aria-label="打开最近任务"
    data-no-desktop-gesture
    @pointerdown="onPointerDown"
    @click="openSwitcher"
    @contextmenu.prevent
  >
    <span class="dot-grid" aria-hidden="true">
      <i />
      <i />
      <i />
      <i />
    </span>
  </button>
</template>

<style scoped>
.switcher-dot {
  position: fixed;
  z-index: 8950;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  padding: 0;
  color: var(--h-primary);
  cursor: grab;
  opacity: 0.7;
  touch-action: none;
  user-select: none;
  -webkit-touch-callout: none;
  -webkit-user-select: none;
  background: color-mix(in oklab, var(--h-surface) 82%, transparent);
  border: 1px solid color-mix(in oklab, var(--h-border) 75%, transparent);
  border-radius: 50%;
  box-shadow:
    0 0.25rem 0.875rem rgb(0 0 0 / 26%),
    inset 0 1px 0 rgb(255 255 255 / 18%);
  backdrop-filter: blur(12px);
  transition:
    left 0.22s cubic-bezier(0.2, 0.8, 0.2, 1),
    top 0.22s cubic-bezier(0.2, 0.8, 0.2, 1),
    transform 0.15s ease,
    opacity 0.15s ease;
}

.switcher-dot.dragging {
  cursor: grabbing;
  opacity: 1;
  transform: scale(1.06);
  transition:
    transform 0.15s ease,
    opacity 0.15s ease;
}

.switcher-dot:active {
  opacity: 1;
  transform: scale(0.94);
}

.dot-grid {
  display: grid;
  grid-template-columns: repeat(2, 0.375rem);
  gap: 0.25rem;
}

.dot-grid i {
  display: block;
  width: 0.375rem;
  height: 0.375rem;
  background: currentColor;
  border-radius: 50%;
  box-shadow: 0 0 0.375rem color-mix(in oklab, var(--h-primary) 45%, transparent);
}
</style>
