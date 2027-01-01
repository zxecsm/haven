<script setup lang="ts">
import { useWindowSize } from '@vueuse/core';
import { computed, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue';

import IconCopy from '~icons/lucide/copy';
import IconMinus from '~icons/lucide/minus';
import IconPin from '~icons/lucide/pin';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconSquare from '~icons/lucide/square';
import IconX from '~icons/lucide/x';

import CatWalkLoader from '@/components/CatWalkLoader.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import TopProgress from '@/components/TopProgress.vue';
import { useSettingsStore } from '@/stores/settings';
import {
  TASKBAR_HEIGHT_REM,
  effectiveZ,
  useWindowStore,
  type WindowItem,
  type WindowRect,
} from '@/stores/window';
import { BASE_FONT_SIZE, pxToRem, viewportRem } from '@/utils/rem';
import { windowRequestActive } from '@/utils/requestActivity';
import { windowCloseGuardKey, type WindowCloseGuard } from '@/composables/windowCloseGuard';
import { appRegistry } from './registry';

const props = defineProps<{ win: WindowItem }>();

const store = useWindowStore();
const settings = useSettingsStore();
const definition = computed(() => appRegistry[props.win.app]);
const active = computed(() => store.topId === props.win.id);
const isMac = computed(() => settings.windowStyle === 'macos');
/** 当前窗口是否有用户触发的请求（进度条只显示在这个窗口内） */
const requesting = computed(() => windowRequestActive(props.win.id));

/** 窗口内容可注册关闭/刷新前的确认逻辑（例如终端有活跃会话） */
let closeGuard: WindowCloseGuard | null = null;
provide(windowCloseGuardKey, (guard: WindowCloseGuard | null) => {
  closeGuard = guard;
});

async function allowClose(): Promise<boolean> {
  if (!closeGuard) return true;
  try {
    return await closeGuard();
  } catch {
    return true;
  }
}

/** 重载窗口内容，保留窗口本身的位置、尺寸和 props */
const reloadKey = ref(0);
let checkingAction = false;
async function reloadWindow(): Promise<void> {
  if (checkingAction) return;
  checkingAction = true;
  try {
    if (!(await allowClose())) return;
    reloadKey.value += 1;
  } finally {
    checkingAction = false;
  }
}

const { width: viewportWidth, height: viewportHeight } = useWindowSize();
/** 窄屏下窗口固定全屏，置顶和最大化没有意义，只保留最小化和关闭 */
const desktopViewport = computed(() => viewportWidth.value >= 768);

/** 最大化目标：仍然用数值 rem，left/top/width/height 才能平滑过渡 */
const maxRect = computed<WindowRect>(() => {
  const rem = BASE_FONT_SIZE * settings.scale;
  return {
    x: 0,
    y: TASKBAR_HEIGHT_REM,
    w: viewportWidth.value / rem,
    h: viewportHeight.value / rem - TASKBAR_HEIGHT_REM,
  };
});

/** 窗口位置/尺寸全部 rem，缩放根字号时会一起变化 */
const frameStyle = computed(() => {
  const rect = props.win.maximized ? maxRect.value : props.win.rect;
  return {
    left: `${rect.x}rem`,
    top: `${rect.y}rem`,
    width: `${rect.w}rem`,
    height: `${rect.h}rem`,
    zIndex: desktopViewport.value ? effectiveZ(props.win) : props.win.z,
  };
});

const frameEl = ref<HTMLElement>();

function updateMinimizeTarget(): void {
  const element = frameEl.value;
  if (!element) return;

  const rem = BASE_FONT_SIZE * settings.scale;
  const rect = props.win.maximized ? maxRect.value : props.win.rect;
  const frameLeft = rect.x * rem;
  const frameTop = rect.y * rem;
  const frameWidth = rect.w * rem;
  const frameHeight = rect.h * rem;

  const task = document.querySelector<HTMLElement>(`.task[data-win-id="${props.win.id}"]`);
  const taskRect = task?.getBoundingClientRect();
  const targetX = taskRect ? taskRect.left + taskRect.width / 2 : window.innerWidth / 2;
  const targetY = taskRect ? taskRect.top + taskRect.height / 2 : (TASKBAR_HEIGHT_REM * rem) / 2;

  const dx = targetX - (frameLeft + frameWidth / 2);
  const dy = targetY - (frameTop + frameHeight / 2);
  const scale = taskRect ? Math.min(0.35, Math.max(0.08, taskRect.width / frameWidth)) : 0.15;

  element.style.setProperty('--min-dx', `${dx}px`);
  element.style.setProperty('--min-dy', `${dy}px`);
  element.style.setProperty('--min-scale', String(scale));
}

/* ------------------------------ 开关动画 ------------------------------ */

const opening = ref(true);
const closing = ref(false);
const minimizing = ref(false);
const restoring = ref(false);
const hidden = ref(false);
const switching = ref(false);
let animationTimer: ReturnType<typeof setTimeout> | null = null;
let switchTimer: ReturnType<typeof setTimeout> | null = null;

function clearAnimationTimer(): void {
  if (animationTimer) clearTimeout(animationTimer);
  animationTimer = null;
}

function clearSwitchTimer(): void {
  if (switchTimer) clearTimeout(switchTimer);
  switchTimer = null;
  switching.value = false;
}

/** 窄屏切换窗口时给新激活窗口一个轻量上下滑入动画，明确当前切到了哪个应用 */
watch(active, (isActive) => {
  if (!isActive || desktopViewport.value) return;
  if (switchTimer) clearTimeout(switchTimer);
  switching.value = false;
  requestAnimationFrame(() => {
    switching.value = true;
    switchTimer = setTimeout(() => {
      switching.value = false;
      switchTimer = null;
    }, 240);
  });
});

onMounted(() => {
  animationTimer = setTimeout(() => {
    opening.value = false;
  }, 260);
});

watch(
  () => props.win.minimized,
  (value, oldValue) => {
    if (!oldValue && value) {
      clearAnimationTimer();
      updateMinimizeTarget();
      hidden.value = false;
      restoring.value = false;
      minimizing.value = true;
      animationTimer = setTimeout(() => {
        minimizing.value = false;
        hidden.value = true;
      }, 240);
    } else if (oldValue && !value) {
      clearAnimationTimer();
      updateMinimizeTarget();
      hidden.value = false;
      minimizing.value = false;
      restoring.value = true;
      animationTimer = setTimeout(() => {
        restoring.value = false;
      }, 260);
    }
  },
);

async function requestClose(): Promise<void> {
  if (closing.value || checkingAction) return;
  checkingAction = true;
  try {
    if (!(await allowClose())) return;
    if (closing.value) return;
    clearAnimationTimer();
    closing.value = true;
    animationTimer = setTimeout(() => store.close(props.win.id), 190);
  } finally {
    checkingAction = false;
  }
}

onBeforeUnmount(() => {
  clearAnimationTimer();
  clearSwitchTimer();
});

/* ==========================================================================
   拖拽 / 缩放
   --------------------------------------------------------------------------
   不用交互库：自己处理 Pointer Events，行为更可控：
   - 8 个方向都能缩放，对角同时改 x/y 和宽高
   - 拖动用 rAF 合并写库，避免每个 pointermove 都触发一次渲染
   - 靠近视口边缘/任务栏时自动吸附
   - 最大化状态拖动标题栏会先还原，再继续拖
   ========================================================================== */

type ResizeDir = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';
type DragMode = 'move' | ResizeDir;

interface DragState {
  mode: DragMode;
  startX: number;
  startY: number;
  rect: WindowRect;
  pointerId: number;
  /** 从最大化状态开始拖动：第一次真正移动时才还原，避免单击/双击标题栏时提前还原 */
  pendingRestore: boolean;
}

const MIN_WIDTH_REM = 23.75;
const MIN_HEIGHT_REM = 16.25;
const SNAP_REM = 0.75;

const resizeDirs: ResizeDir[] = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw'];

let drag: DragState | null = null;
let frame = 0;
let pending: WindowRect | null = null;

/** 可摆放区域（rem）：扣掉顶部任务栏 */
function availableRem(): { width: number; height: number } {
  const view = viewportRem();
  return { width: view.width, height: view.height - TASKBAR_HEIGHT_REM };
}

/** 拖到边缘时吸附，阈值 0.75rem，手感比硬贴边更自然 */
function snapToEdges(rect: WindowRect): WindowRect {
  const { width } = availableRem();
  const view = viewportRem();
  const next = { ...rect };

  if (Math.abs(next.x) <= SNAP_REM) next.x = 0;
  else if (Math.abs(width - (next.x + next.w)) <= SNAP_REM) next.x = width - next.w;

  // 顶部吸附到任务栏下沿，底部吸附到屏幕底边
  if (Math.abs(next.y - TASKBAR_HEIGHT_REM) <= SNAP_REM) next.y = TASKBAR_HEIGHT_REM;
  else if (Math.abs(view.height - (next.y + next.h)) <= SNAP_REM) next.y = view.height - next.h;

  return next;
}

function flush(): void {
  if (!pending) return;
  store.setRect(props.win.id, pending);
  pending = null;
}

function onMove(event: PointerEvent): void {
  if (!drag || event.pointerId !== drag.pointerId) return;
  event.preventDefault();

  const rawDx = event.clientX - drag.startX;
  const rawDy = event.clientY - drag.startY;
  if (drag.pendingRestore) {
    // 留一点抖动阈值，避免双击时的轻微位移提前触发还原
    if (Math.abs(rawDx) < 3 && Math.abs(rawDy) < 3) return;
    drag.pendingRestore = false;

    const rem = BASE_FONT_SIZE * settings.scale;
    const max = maxRect.value;
    const pointerX = event.clientX;
    const pointerY = event.clientY;
    // 还原后让光标仍停在标题栏上原本的相对位置，而不是直接把窗口跳回记忆位置
    const ratioX = Math.min(1, Math.max(0, (drag.startX - max.x * rem) / (max.w * rem)));
    const grabY = drag.startY - max.y * rem;

    store.toggleMaximize(props.win.id);
    const restored = { ...props.win.rect };
    drag.rect = {
      ...restored,
      x: (pointerX - ratioX * restored.w * rem) / rem,
      y: (pointerY - grabY) / rem,
    };
    drag.startX = pointerX;
    drag.startY = pointerY;
  }

  const dx = pxToRem(rawDx);
  const dy = pxToRem(rawDy);
  const base = drag.rect;
  let next: WindowRect;

  if (drag.mode === 'move') {
    next = snapToEdges({ ...base, x: base.x + dx, y: base.y + dy });
  } else {
    next = { ...base };

    // 东/南：直接改宽高；西/北：同时移动左上角
    if (drag.mode.includes('e')) next.w = base.w + dx;
    if (drag.mode.includes('s')) next.h = base.h + dy;

    if (drag.mode.includes('w')) {
      const width = base.w - dx;
      if (width >= MIN_WIDTH_REM) {
        next.w = width;
        next.x = base.x + dx;
      }
    }

    if (drag.mode.includes('n')) {
      const height = base.h - dy;
      if (height >= MIN_HEIGHT_REM) {
        next.h = height;
        next.y = base.y + dy;
      }
    }

    const { width, height } = availableRem();
    next.w = Math.min(next.w, width);
    next.h = Math.min(next.h, height);
  }

  pending = next;

  // 一帧只写一次 store，拖动更顺滑
  if (!frame) {
    frame = requestAnimationFrame(() => {
      frame = 0;
      flush();
    });
  }
}

function end(): void {
  if (!drag) return;

  drag = null;
  if (frame) {
    cancelAnimationFrame(frame);
    frame = 0;
  }
  flush();

  document.body.classList.remove('is-window-acting');
  window.removeEventListener('pointermove', onMove);
  window.removeEventListener('pointerup', end);
  window.removeEventListener('pointercancel', end);

  store.persistRect(props.win.id);
}

function begin(event: PointerEvent, mode: DragMode): void {
  if (event.pointerType === 'mouse' && event.button !== 0) return;

  // 最大化时只允许拖动标题栏；真正开始拖动后再还原，避免影响双击还原
  if (props.win.maximized && mode !== 'move') return;

  event.preventDefault();
  store.focus(props.win.id);

  drag = {
    mode,
    startX: event.clientX,
    startY: event.clientY,
    rect: { ...props.win.rect },
    pointerId: event.pointerId,
    pendingRestore: props.win.maximized,
  };

  document.body.classList.add('is-window-acting');
  window.addEventListener('pointermove', onMove, { passive: false });
  window.addEventListener('pointerup', end, { once: true });
  window.addEventListener('pointercancel', end, { once: true });
}

function startMove(event: PointerEvent): void {
  begin(event, 'move');
}

function startResize(event: PointerEvent, dir: ResizeDir): void {
  begin(event, dir);
}
</script>

<template>
  <section
    ref="frameEl"
    class="window-frame"
    :data-win-id="win.id"
    :class="{
      'is-active': active,
      'is-maximized': win.maximized,
      'is-minimized': win.minimized,
      'is-opening': opening,
      'is-closing': closing,
      'is-minimizing': minimizing,
      'is-restoring': restoring,
      'is-switching': switching,
      'is-hidden': hidden,
    }"
    :style="frameStyle"
    @pointerdown="store.focus(win.id)"
  >
    <div class="frame-body">
      <header
        class="titlebar"
        :class="{ macos: isMac }"
        @pointerdown="startMove"
        @dblclick="desktopViewport && store.toggleMaximize(win.id)"
      >
        <div v-if="isMac" class="traffic" data-no-drag>
          <button
            class="traffic-dot close"
            title="关闭"
            @pointerdown.stop
            @click.stop="requestClose"
          >
            <IconX />
          </button>
          <button
            class="traffic-dot min"
            title="最小化"
            @pointerdown.stop
            @click.stop="store.minimize(win.id)"
          >
            <IconMinus />
          </button>
          <button
            v-if="desktopViewport"
            class="traffic-dot max"
            title="最大化"
            @pointerdown.stop
            @click.stop="store.toggleMaximize(win.id)"
          >
            <IconCopy v-if="win.maximized" />
            <IconSquare v-else />
          </button>
        </div>

        <component :is="definition.icon" class="title-icon" />
        <MarqueeText class="title" mode="hover" :speed="40" :text="win.title" />
        <div class="actions" data-no-drag>
          <button
            class="win-action"
            title="刷新窗口"
            aria-label="刷新窗口"
            @pointerdown.stop
            @click.stop="reloadWindow"
          >
            <IconRefreshCw />
          </button>
          <button
            v-if="desktopViewport"
            class="win-action"
            :class="{ pinned: win.alwaysOnTop }"
            :title="win.alwaysOnTop ? '取消置顶' : '置顶窗口'"
            @pointerdown.stop
            @click.stop="store.toggleAlwaysOnTop(win.id)"
          >
            <IconPin />
          </button>
          <template v-if="!isMac">
            <button
              class="win-action"
              title="最小化"
              @pointerdown.stop
              @click.stop="store.minimize(win.id)"
            >
              <IconMinus />
            </button>
            <button
              v-if="desktopViewport"
              class="win-action"
              title="最大化"
              @pointerdown.stop
              @click.stop="store.toggleMaximize(win.id)"
            >
              <IconCopy v-if="win.maximized" />
              <IconSquare v-else />
            </button>
            <button
              class="win-action danger"
              title="关闭"
              @pointerdown.stop
              @click.stop="requestClose"
            >
              <IconX />
            </button>
          </template>
        </div>
      </header>

      <!-- 这个窗口里发起的请求进度：只占当前窗口顶部，不污染整个桌面 -->
      <div class="window-progress">
        <TopProgress :active="requesting" label="正在加载数据" />
      </div>

      <div class="content" :aria-busy="requesting">
        <Suspense :key="reloadKey">
          <component :is="definition.component" v-bind="win.props" />
          <template #fallback>
            <CatWalkLoader label="正在打开窗口…" />
          </template>
        </Suspense>
      </div>
    </div>

    <!-- 8 个缩放热区，对角比只用边更灵活 -->
    <span
      v-for="dir in resizeDirs"
      :key="dir"
      class="handle"
      :class="`handle-${dir}`"
      @pointerdown.stop.prevent="startResize($event, dir)"
    />
  </section>
</template>

<style scoped>
.window-frame {
  position: fixed;
  display: flex;
  flex-direction: column;
  min-width: 23.75rem;
  min-height: 16.25rem;
  opacity: 0.96;
  transform-origin: center center;
  transition:
    left 0.28s cubic-bezier(0.2, 0.8, 0.2, 1),
    top 0.28s cubic-bezier(0.2, 0.8, 0.2, 1),
    width 0.28s cubic-bezier(0.2, 0.8, 0.2, 1),
    height 0.28s cubic-bezier(0.2, 0.8, 0.2, 1),
    opacity 0.15s ease,
    box-shadow 0.15s ease;
  will-change: left, top, width, height, transform, opacity;
}

/* 拖动 / 缩放时不要参与几何过渡，避免跟手延迟 */
:global(body.is-window-acting) .window-frame {
  transition: none;
}

/* 视觉和裁剪放在内层，外层不裁剪，四角的缩放热区才能伸出边框 */
.frame-body {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius);
  box-shadow: var(--h-shadow);
  transition:
    border-radius 0.28s ease,
    box-shadow 0.15s ease;
}

.window-frame.is-active {
  opacity: 1;
}

.window-frame.is-active .frame-body {
  box-shadow: var(--h-shadow-strong);
}

.window-frame.is-maximized .frame-body {
  border-radius: 0;
}

.window-frame.is-hidden {
  display: none;
}

/* ------------------------------ 窗口动画 ------------------------------ */

.window-frame.is-opening {
  animation: window-open 0.24s cubic-bezier(0.2, 0.9, 0.2, 1);
}

.window-frame.is-closing {
  pointer-events: none;
  animation: window-close 0.18s ease-in forwards;
}

.window-frame.is-minimizing {
  pointer-events: none;
  transform-origin: center center;
  animation: window-minimize 0.24s cubic-bezier(0.4, 0, 0.8, 0.4) forwards;
}

.window-frame.is-restoring {
  transform-origin: center center;
  animation: window-restore 0.26s cubic-bezier(0.1, 0.8, 0.2, 1);
}

@keyframes window-open {
  from {
    opacity: 0;
    transform: scale(0.92) translateY(0.5rem);
  }

  to {
    opacity: 1;
    transform: none;
  }
}

@keyframes window-close {
  to {
    opacity: 0;
    transform: scale(0.94) translateY(0.25rem);
  }
}

@keyframes window-minimize {
  to {
    opacity: 0;
    transform: translate(var(--min-dx, 0px), var(--min-dy, -3rem)) scale(var(--min-scale, 0.18));
  }
}

@keyframes window-restore {
  from {
    opacity: 0;
    transform: translate(var(--min-dx, 0px), var(--min-dy, -3rem)) scale(var(--min-scale, 0.18));
  }

  to {
    opacity: 1;
    transform: none;
  }
}

@keyframes window-mobile-switch {
  from {
    opacity: 0.55;
    transform: translateY(1.5rem);
  }

  to {
    opacity: 1;
    transform: none;
  }
}

.titlebar {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.5rem 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
  background: color-mix(in oklab, var(--h-surface) 96%, var(--h-text) 4%);
  user-select: none;
  touch-action: none;
  cursor: grab;
}

.titlebar:active {
  cursor: grabbing;
}

.traffic {
  display: flex;
  flex: none;
  gap: 0.125rem;
  align-items: center;
  padding-right: 0.25rem;
  margin-left: -0.25rem;
}

.traffic-dot {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  color: rgb(0 0 0 / 55%);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.traffic-dot::before {
  position: absolute;
  width: 0.8125rem;
  height: 0.8125rem;
  content: '';
  background: var(--traffic-color);
  border-radius: 50%;
  transition:
    background 0.15s ease,
    opacity 0.15s ease;
}

.traffic-dot:hover {
  background: color-mix(in oklab, var(--h-text) 8%, transparent);
}

.traffic-dot svg {
  position: relative;
  z-index: 1;
  width: 0.5rem;
  height: 0.5rem;
  opacity: 0;
  transition: opacity 0.12s ease;
}

.traffic:hover .traffic-dot svg,
.traffic-dot:hover svg {
  opacity: 1;
}

/* 触屏 / 窄屏没有悬停状态：红绿灯里的 × / - 浅浅常显，点按或悬停时再全亮 */
@media (max-width: 767px), (hover: none) {
  .traffic-dot svg {
    opacity: 0.45;
  }
}

.traffic-dot.close {
  --traffic-color: #ff5f57;
}

.traffic-dot.min {
  --traffic-color: #febc2e;
}

.traffic-dot.max {
  --traffic-color: #28c840;
}

.traffic-dot:active::before {
  filter: brightness(0.85);
}

/* 未激活窗口：标题栏整体降低对比度，按钮变灰，和 macOS 一致 */
.window-frame:not(.is-active) .title-icon {
  opacity: 0.45;
}

.window-frame:not(.is-active) .title {
  color: var(--h-text-dim);
  opacity: 0.7;
}

.window-frame:not(.is-active) .traffic-dot::before {
  background: #8e8e93;
  opacity: 0.5;
}

.window-frame:not(.is-active) .win-action {
  opacity: 0.4;
}

.window-frame:not(.is-active) .win-action:hover {
  opacity: 0.8;
}

.title-icon {
  color: var(--h-primary);
}

.title {
  flex: 1;
  overflow: hidden;
  font-size: 0.8125rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.actions {
  display: flex;
  gap: 0.125rem;
}

.win-action {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  transition:
    opacity 0.15s ease,
    color 0.15s ease,
    background 0.15s ease;
}

.win-action:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.win-action.danger:hover {
  color: #fff;
  background: var(--h-danger);
}

.win-action.pinned {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.window-progress {
  position: relative;
  z-index: 100;
  flex: none;
  height: 0;
}

.content {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow: auto;
}

/* ---------------------------- 缩放手柄 ---------------------------- */
.handle {
  position: absolute;
  z-index: 4;
  touch-action: none;
}

/*
 * 热区全部放在窗口外侧：右侧/底部的原生滚动条贴着内容内缘，
 * 热区一旦向内侧重叠就会抢走滚动条的鼠标操作。上/左没有原生滚动条，
 * 角部仍保留上侧/左侧的内伸部分，方便从窗口内抓住角落。
 */
.handle-n,
.handle-s {
  right: 0;
  left: 0;
  height: 0.5rem;
  cursor: ns-resize;
}

.handle-n {
  top: -0.5rem;
}

.handle-s {
  bottom: -0.5rem;
}

.handle-e,
.handle-w {
  top: 0;
  bottom: 0;
  width: 0.5rem;
  cursor: ew-resize;
}

.handle-e {
  right: -0.5rem;
}

.handle-w {
  left: -0.5rem;
}

/* 角热区层级高于边热区，贴角时优先生效 */
.handle-ne,
.handle-nw,
.handle-se,
.handle-sw {
  z-index: 5;
}

.handle-ne {
  top: -0.5rem;
  right: -1rem;
  width: 1rem;
  height: 1.25rem;
  cursor: nesw-resize;
}

.handle-nw {
  top: -0.5rem;
  left: -0.5rem;
  width: 1.25rem;
  height: 1.25rem;
  cursor: nwse-resize;
}

/* 右下角完全在外，避开竖向/横向滚动条及其交汇角 */
.handle-se {
  right: -1rem;
  bottom: -1rem;
  width: 1rem;
  height: 1rem;
  cursor: nwse-resize;
}

.handle-sw {
  bottom: -1rem;
  left: -0.5rem;
  width: 1.25rem;
  height: 1rem;
  cursor: nesw-resize;
}

/* 窄屏：窗口直接全屏，隐藏缩放手柄 */
@media (max-width: 767px) {
  .window-frame {
    inset: var(--h-taskbar) 0 0 0 !important;
    width: auto !important;
    height: auto !important;
    min-width: 0;
    min-height: 0;
  }

  .frame-body {
    border-radius: 0;
  }

  .handle {
    display: none;
  }

  .titlebar {
    height: 2.75rem;
    cursor: default;
  }

  .window-frame.is-switching {
    animation: window-mobile-switch 0.24s cubic-bezier(0.2, 0.8, 0.2, 1);
  }
}
/* 抖一抖 */
.window-frame.is-nudged {
  animation: haven-nudge 0.55s cubic-bezier(0.36, 0.07, 0.19, 0.97);
}

@keyframes haven-nudge {
  0%,
  100% {
    transform: translateX(0);
  }
  15% {
    transform: translateX(-0.375rem);
  }
  30% {
    transform: translateX(0.375rem);
  }
  45% {
    transform: translateX(-0.3125rem);
  }
  60% {
    transform: translateX(0.3125rem);
  }
  75% {
    transform: translateX(-0.1875rem);
  }
}
</style>
