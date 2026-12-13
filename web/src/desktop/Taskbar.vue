<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { NDropdown, type DropdownOption } from 'naive-ui';
import { useElementSize, useResizeObserver, useWindowSize } from '@vueuse/core';

import IconBell from '~icons/lucide/bell';
import IconClipboard from '~icons/lucide/clipboard';
import IconEllipsis from '~icons/lucide/ellipsis';

import AppearanceControl from '@/components/AppearanceControl.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import { useAuthStore } from '@/stores/auth';
import { useClipboardStore } from '@/stores/clipboard';
import { useLauncherStore } from '@/stores/launcher';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import { useWindowStore, type WindowItem } from '@/stores/window';
import { appRegistry, type AppKey } from './registry';
import { avatarThumb } from '@/utils/avatar';
import { dangerOption, dividerOption } from '@/utils/dropdown';
import { imageFailed, markImageFailed } from '@/utils/imageError';

const store = useWindowStore();
const realtime = useRealtimeStore();
const auth = useAuthStore();

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}
const clipboard = useClipboardStore();
const launcher = useLauncherStore();
const notifications = useNotificationStore();
const uiSettings = useSettingsStore();

const pinnedApps = computed(() =>
  uiSettings.pinnedApps
    .filter((key): key is AppKey => Boolean(appRegistry[key]?.desktop))
    .map((key) => ({ key, ...appRegistry[key] })),
);

const topApp = computed(() => {
  const id = store.topId;
  if (!id) return null;
  return store.windows.find((win) => win.id === id)?.app ?? null;
});

function hasWindow(app: AppKey): boolean {
  return store.windows.some((win) => win.app === app);
}

function openPinned(app: AppKey): void {
  launcher.close();
  store.open(app, { singleton: true });
}

/** 任意一个可见窗口最大化时，任务栏不再保持透明 */
const hasMaximizedWindow = computed(() =>
  store.windows.some((win) => win.maximized && !win.minimized),
);

/**
 * 窄屏下窗口本身通过 CSS 铺满任务栏以下区域，并不会设置 maximized，
 * 所以移动端只要有打开的窗口，任务栏也要变成实色，避免全屏时透出壁纸。
 */
const { width: viewportWidth } = useWindowSize();
const isMobileViewport = computed(() => viewportWidth.value > 0 && viewportWidth.value < 768);
const hasOpenWindow = computed(() => store.windows.some((win) => !win.minimized));
const solidTaskbar = computed(
  () => hasMaximizedWindow.value || (isMobileViewport.value && hasOpenWindow.value),
);

const windowsRef = ref<HTMLElement>();
const measureRef = ref<HTMLElement>();
const { width: windowsWidth } = useElementSize(windowsRef);
const measuredWidths = ref<number[]>([]);
const measuredGap = ref(0);

async function measureTasks(): Promise<void> {
  await nextTick();
  const element = measureRef.value;
  if (!element) return;

  const items = Array.from(element.querySelectorAll<HTMLElement>('[data-measure-task]'));
  measuredWidths.value = items.map((item) => item.getBoundingClientRect().width);
  measuredGap.value = Number.parseFloat(getComputedStyle(element).columnGap) || 0;
}

watch(
  () => store.windows.map((win) => `${win.id}:${win.title}`).join('|'),
  () => {
    void measureTasks();
  },
  { immediate: true },
);

useResizeObserver(measureRef, () => {
  void measureTasks();
});

onMounted(() => {
  void measureTasks();
});

const taskWindow = computed(() => {
  const all = store.windows;
  if (all.length === 0) return { visible: all, hidden: [] as typeof all };

  const available = windowsWidth.value > 0 ? windowsWidth.value : 420;
  const widths = measuredWidths.value;
  const gap = measuredGap.value;

  // 首次渲染还没量到宽度时先全部显示，避免明明有空间却提前出现“更多”
  if (widths.length !== all.length) {
    return { visible: all, hidden: [] as typeof all };
  }

  const total = widths.reduce((sum, width, index) => sum + width + (index > 0 ? gap : 0), 0);
  if (total <= available) return { visible: all, hidden: [] as typeof all };

  // 从当前窗口向左右扩展，按真实宽度尽量填满可用空间
  const activeIndex = all.findIndex((win) => win.id === store.topId);
  const index = activeIndex < 0 ? all.length - 1 : activeIndex;
  let left = index;
  let right = index;
  let used = widths[index] ?? 0;

  while (true) {
    const leftCost = left > 0 ? (widths[left - 1] ?? 0) + gap : Number.POSITIVE_INFINITY;
    const rightCost =
      right < all.length - 1 ? (widths[right + 1] ?? 0) + gap : Number.POSITIVE_INFINITY;

    if (leftCost <= rightCost && used + leftCost <= available) {
      left -= 1;
      used += leftCost;
      continue;
    }
    if (rightCost !== Number.POSITIVE_INFINITY && used + rightCost <= available) {
      right += 1;
      used += rightCost;
      continue;
    }
    break;
  }

  const visible = all.slice(left, right + 1);
  const visibleIds = new Set(visible.map((win) => win.id));
  return { visible, hidden: all.filter((win) => !visibleIds.has(win.id)) };
});

const visibleTasks = computed(() => taskWindow.value.visible);
const hiddenTasks = computed(() => taskWindow.value.hidden);
const hiddenTaskOptions = computed<DropdownOption[]>(() => {
  const options: DropdownOption[] = hiddenTasks.value.map((win) => ({
    key: win.id,
    label: win.title,
  }));

  const anchor = anchorId();
  const index = anchor ? store.windows.findIndex((win) => win.id === anchor) : -1;
  const hasLeft = index > 0;
  const hasRight = index >= 0 && index < store.windows.length - 1;
  const hasAny = store.windows.length > 0;
  const hasOthers = store.windows.length > 1;
  const hasUnminimized = store.windows.some((win) => !win.minimized);
  const hasOtherUnminimized = store.windows.some((win) => win.id !== anchor && !win.minimized);

  if (options.length > 0) options.push(dividerOption('divider-close'));
  options.push(
    { key: '__minimize_all', label: '最小化所有窗口', disabled: !hasUnminimized },
    { key: '__minimize_others', label: '最小化其他窗口', disabled: !hasOtherUnminimized },
    dividerOption('divider-minimize'),
    { key: '__close_others', label: '关闭其他窗口', disabled: !hasOthers },
    { key: '__close_left', label: '关闭左侧所有窗口', disabled: !hasLeft },
    { key: '__close_right', label: '关闭右侧所有窗口', disabled: !hasRight },
    { ...dangerOption('关闭所有窗口', '__close_all'), disabled: !hasAny },
  );
  return options;
});

function anchorId(): string | null {
  if (store.topId) return store.topId;
  return store.windows[store.windows.length - 1]?.id ?? null;
}

function closeLeft(): void {
  const id = anchorId();
  if (!id) return;
  const index = store.windows.findIndex((win) => win.id === id);
  for (const win of store.windows.slice(0, Math.max(0, index))) store.close(win.id);
}

function closeRight(): void {
  const id = anchorId();
  if (!id) return;
  const index = store.windows.findIndex((win) => win.id === id);
  for (const win of store.windows.slice(index + 1)) store.close(win.id);
}

function closeOthers(): void {
  const id = anchorId();
  if (!id) return;
  for (const win of [...store.windows]) {
    if (win.id !== id) store.close(win.id);
  }
}

function minimizeOthers(): void {
  const id = anchorId();
  if (!id) return;
  for (const win of store.windows) {
    if (win.id !== id) store.minimize(win.id);
  }
}

function closeAll(): void {
  store.closeAll();
}

function onTaskOverflowSelect(key: string | number): void {
  const value = String(key);
  if (value === '__minimize_all') {
    store.minimizeAll();
    return;
  }
  if (value === '__minimize_others') {
    minimizeOthers();
    return;
  }
  if (value === '__close_others') {
    closeOthers();
    return;
  }
  if (value === '__close_left') {
    closeLeft();
    return;
  }
  if (value === '__close_right') {
    closeRight();
    return;
  }
  if (value === '__close_all') {
    closeAll();
    return;
  }
  toggle(value);
}

/** 连接正常时不占位置；断开/重连时才显示，点击可手动重连 */
const showStatus = ref(false);
let statusTimer: ReturnType<typeof setTimeout> | null = null;
let everOpened = false;

const statusText = computed(() => {
  switch (realtime.status) {
    case 'connecting':
      return '连接中…';
    case 'closed':
      return '已断开';
    default:
      return '未连接';
  }
});

watch(
  () => realtime.status,
  (status) => {
    if (statusTimer) {
      clearTimeout(statusTimer);
      statusTimer = null;
    }

    if (status === 'open') {
      everOpened = true;
      showStatus.value = false;
      return;
    }

    // 首屏连接中先等一会，避免每次打开页面都闪一下
    if (!everOpened) {
      statusTimer = setTimeout(() => {
        showStatus.value = realtime.status !== 'open';
      }, 1500);
      return;
    }

    showStatus.value = true;
  },
  { immediate: true },
);

onBeforeUnmount(() => {
  if (statusTimer) clearTimeout(statusTimer);
});

function reconnect(): void {
  if (realtime.status === 'open') return;
  realtime.connect();
}

function toggle(id: string): void {
  launcher.close();
  const win = store.windows.find((item) => item.id === id);
  if (!win) return;

  if (win.minimized) {
    store.focus(id);
    return;
  }
  if (store.topId === id) {
    store.minimize(id);
    return;
  }
  store.focus(id);
}

/* ---------------------------- 任务栏拖拽排序 ---------------------------- */

const dragId = ref<string | null>(null);
const dropTarget = ref<{ id: string; after: boolean } | null>(null);
/** 拖拽刚结束时浏览器可能补发一次 click，按时间窗口吞掉 */
let dragEndedAt = 0;

function onTaskDragStart(event: DragEvent, id: string): void {
  dragId.value = id;
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', id);
  }
}

function onTaskDragOver(event: DragEvent, id: string): void {
  if (!dragId.value) return;
  if (dragId.value === id) {
    dropTarget.value = null;
    return;
  }
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';

  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  const after = event.clientX > rect.left + rect.width / 2;
  if (!dropTarget.value || dropTarget.value.id !== id || dropTarget.value.after !== after) {
    dropTarget.value = { id, after };
  }
}

function onTaskDrop(event: DragEvent, id: string): void {
  event.preventDefault();
  const source = dragId.value;
  if (source && source !== id) {
    store.reorder(source, id, dropTarget.value?.after ?? false);
  }
  clearDrag();
}

function clearDrag(): void {
  dragId.value = null;
  dropTarget.value = null;
  dragEndedAt = Date.now();
}

function onTaskClick(id: string): void {
  if (Date.now() - dragEndedAt < 200) return;
  toggle(id);
}
</script>

<template>
  <footer
    class="taskbar"
    :class="{
      'is-active': launcher.open || notifications.open || clipboard.open,
      'has-maximized': solidTaskbar,
    }"
  >
    <div class="left">
      <button
        class="user-button"
        :class="{ active: launcher.open, 'h-avatar-transparent': showAvatar(auth.user?.avatar) }"
        title="打开应用菜单"
        :aria-expanded="launcher.open"
        @click="launcher.toggle()"
      >
        <img
          v-if="showAvatar(auth.user?.avatar)"
          :src="avatarThumb(auth.user?.avatar)"
          alt=""
          loading="lazy"
          decoding="async"
          @error="markImageFailed(auth.user?.avatar)"
        />
        <span v-else>{{ (auth.user?.username?.[0] ?? '?').toUpperCase() }}</span>
      </button>

      <div v-if="pinnedApps.length" class="pinned">
        <button
          v-for="app in pinnedApps"
          :key="app.key"
          class="pinned-app"
          :class="{ active: topApp === app.key }"
          :title="app.shortcut ? `${app.title} (${app.shortcut.toUpperCase()})` : app.title"
          @click="openPinned(app.key)"
        >
          <component :is="app.icon" />
          <i v-if="hasWindow(app.key)" class="pinned-dot" />
        </button>
      </div>
      <span v-if="pinnedApps.length && store.windows.length" class="pinned-divider" />

      <div ref="windowsRef" class="windows">
        <button
          v-for="win in visibleTasks"
          :key="win.id"
          class="task"
          :data-win-id="win.id"
          :title="win.title"
          draggable="true"
          :class="{
            active: store.topId === win.id && !win.minimized,
            minimized: win.minimized,
            dragging: dragId === win.id,
            'drop-before': dropTarget?.id === win.id && !dropTarget.after,
            'drop-after': dropTarget?.id === win.id && dropTarget.after,
          }"
          @click="onTaskClick(win.id)"
          @dragstart="onTaskDragStart($event, win.id)"
          @dragover="onTaskDragOver($event, win.id)"
          @drop="onTaskDrop($event, win.id)"
          @dragend="clearDrag"
        >
          <component :is="win.icon" />
          <MarqueeText class="label" mode="hover" :speed="40" :text="win.title" />
        </button>
      </div>
    </div>

    <div class="right">
      <NDropdown
        trigger="click"
        size="small"
        :options="hiddenTaskOptions"
        @select="onTaskOverflowSelect"
      >
        <button
          class="icon-button task-overflow"
          :title="hiddenTasks.length > 0 ? `更多窗口（${hiddenTasks.length}）` : '窗口操作'"
        >
          <IconEllipsis />
        </button>
      </NDropdown>

      <Transition name="status">
        <button
          v-if="showStatus"
          class="status"
          :data-status="realtime.status"
          title="点击重新连接"
          @click="reconnect"
        >
          <i class="dot" />
          <span class="status-text">{{ statusText }}</span>
        </button>
      </Transition>

      <button
        class="icon-button"
        :class="{ active: clipboard.open }"
        title="剪贴板"
        @click="clipboard.toggle()"
      >
        <IconClipboard />
      </button>

      <button class="icon-button notif-button" title="通知" @click="notifications.toggle()">
        <IconBell />
        <span v-if="notifications.unread > 0" class="notif-badge">
          {{ notifications.unread > 99 ? '99+' : notifications.unread }}
        </span>
      </button>

      <!-- 全局外观控制（缩放 / 主题 / 强调色） -->
      <AppearanceControl />
    </div>

    <div ref="measureRef" class="task-mirror" aria-hidden="true">
      <button
        v-for="win in store.windows"
        :key="`measure-${win.id}`"
        class="task"
        data-measure-task
        tabindex="-1"
      >
        <component :is="win.icon" />
        <span class="label">{{ win.title }}</span>
      </button>
    </div>
  </footer>
</template>

<style scoped>
.taskbar {
  position: fixed;
  top: 0;
  right: 0;
  left: 0;
  z-index: 9000;
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: var(--h-taskbar);
  padding: 0 0.75rem;
  border-bottom: 1px solid color-mix(in oklab, var(--h-border) 70%, transparent);
  background-color: var(--h-taskbar-bg);
  transition:
    background-color 0.22s ease,
    border-color 0.22s ease;
}

.taskbar:hover,
.taskbar:focus-within,
.taskbar.is-active,
.taskbar.has-maximized {
  background-color: color-mix(in oklab, var(--h-surface) 94%, transparent);
  border-bottom-color: var(--h-border);
}

.taskbar.has-maximized {
  background-color: var(--h-surface);
}

.left,
.right {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  min-width: 0;
}

.left {
  flex: 1;
  overflow: hidden;
}

.right {
  flex: none;
  margin-left: 0.5rem;
}

.pinned {
  display: flex;
  flex: none;
  gap: 0.25rem;
  align-items: center;
}

.pinned-app {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.5625rem;
  transition: all 0.15s ease;
}

.pinned-app:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.pinned-app.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.pinned-app svg {
  width: 1rem;
  height: 1rem;
}

.pinned-dot {
  position: absolute;
  bottom: 0.1875rem;
  left: 50%;
  width: 0.25rem;
  height: 0.25rem;
  background: var(--h-primary);
  border-radius: 50%;
  transform: translateX(-50%);
}

.pinned-divider {
  flex: none;
  width: 1px;
  height: 1.25rem;
  margin: 0 0.125rem;
  background: var(--h-border);
}

.windows {
  display: flex;
  flex: 1;
  gap: 0.375rem;
  min-width: 0;
  overflow: hidden;
}

.task-mirror {
  position: absolute;
  top: 0;
  left: 0;
  display: flex;
  gap: 0.375rem;
  visibility: hidden;
  pointer-events: none;
}

.task-mirror .task {
  flex: none;
}

.task {
  position: relative;
  display: flex;
  flex: 0 1 auto;
  flex-shrink: 1;
  gap: 0.375rem;
  align-items: center;
  min-width: 3rem;
  max-width: 11.25rem;
  height: 2.125rem;
  padding: 0 0.625rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: grab;
  background: var(--h-surface-2);
  border: 1px solid transparent;
  border-radius: 0.5625rem;
  transition: all 0.15s ease;
}

.task:active {
  cursor: grabbing;
}

.task.dragging {
  opacity: 0.45;
}

/* 拖拽插入指示线画在盒子外侧，不会被 overflow: hidden 裁掉 */
.task.drop-before {
  box-shadow: -0.1875rem 0 0 var(--h-primary);
}

.task.drop-after {
  box-shadow: 0.1875rem 0 0 var(--h-primary);
}

.task:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.task.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.task.minimized {
  opacity: 0.6;
}

.label {
  overflow: hidden;
  text-overflow: ellipsis;
}

.status {
  display: flex;
  flex: none;
  gap: 0.375rem;
  align-items: center;
  height: 2rem;
  padding: 0 0.375rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
  transition:
    color 0.15s ease,
    background 0.15s ease;
}

.status-text {
  white-space: nowrap;
}

.status:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.status-enter-active,
.status-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.status-enter-from,
.status-leave-to {
  opacity: 0;
  transform: translateX(0.5rem);
}

.dot {
  flex: none;
  width: 0.4375rem;
  height: 0.4375rem;
  background: var(--h-text-dim);
  border-radius: 50%;
}

.status[data-status='open'] .dot {
  background: var(--h-success);
  box-shadow: 0 0 0.5rem color-mix(in oklab, var(--h-success) 80%, transparent);
}

.status[data-status='connecting'] .dot {
  background: var(--h-warning);
}

.status[data-status='closed'] .dot {
  background: var(--h-danger);
}

.icon-button {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5625rem;
  transition: all 0.15s ease;
}

.icon-button:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.icon-button.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.notif-button {
  position: relative;
}

.notif-badge {
  position: absolute;
  top: -0.25rem;
  right: -0.25rem;
  min-width: 0.9375rem;
  padding: 0 0.1875rem;
  font-size: 0.5rem;
  font-weight: 600;
  line-height: 0.9375rem;
  color: #fff;
  text-align: center;
  background: #f04438;
  border: 2px solid var(--h-taskbar-bg);
  border-radius: 999rem;
}

.user-button {
  position: relative;
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  padding: 0;
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: #fff;
  cursor: pointer;
  background: linear-gradient(140deg, var(--h-primary), #6366f1);
  border: 0;
  border-radius: 0.5625rem;
}

.user-button.active::after {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 2px var(--h-primary-soft);
}

/* 头像会盖住普通边框，这里把边框画在最上层，和旁边图标按钮保持一致 */
.user-button::after {
  position: absolute;
  inset: 0;
  z-index: 1;
  pointer-events: none;
  content: '';
  border: 1px solid var(--h-border);
  border-radius: inherit;
}

.user-button img {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
}

@media (max-width: 767px) {
  .taskbar {
    padding: 0 0.5rem;
  }

  .pinned {
    gap: 0.125rem;
  }

  .pinned-app {
    width: 1.875rem;
    height: 1.875rem;
  }

  .task .label {
    display: none;
  }

  .task {
    justify-content: center;
    padding: 0 0.5rem;
  }
}
</style>
