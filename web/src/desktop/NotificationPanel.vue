<script setup lang="ts">
import IconActivity from '~icons/lucide/activity';
import IconBell from '~icons/lucide/bell';
import IconCalendarClock from '~icons/lucide/calendar-clock';
import IconCheckCheck from '~icons/lucide/check-check';
import IconClipboard from '~icons/lucide/clipboard';
import IconInbox from '~icons/lucide/inbox';
import IconLogIn from '~icons/lucide/log-in';
import IconMessageCircle from '~icons/lucide/message-circle';
import IconMusic from '~icons/lucide/music';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUserPlus from '~icons/lucide/user-plus';
import IconX from '~icons/lucide/x';
import { useEventListener } from '@vueuse/core';
import { NIcon } from 'naive-ui';
import CatEmpty from '@/components/CatEmpty.vue';
import VirtualList from '@/components/VirtualList.vue';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, ref, watch } from 'vue';

import { playNotificationSound, unlockNotificationSound } from '@/composables/useNotificationSound';
import { useChatIntentStore } from '@/stores/chatIntent';
import { useChatViewingStore } from '@/stores/chatViewing';
import { useClipboardStore } from '@/stores/clipboard';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { useRemindersIntentStore } from '@/stores/remindersIntent';
import { useSettingsStore } from '@/stores/settings';
import { useWindowStore } from '@/stores/window';
import type { AppNotification } from '@/types/api';
import { notifyPageIcon } from '@/utils/pageIcon';
import { BASE_FONT_SIZE } from '@/utils/rem';
import { appRegistry, type AppKey } from './registry';

const notifications = useNotificationStore();
const realtime = useRealtimeStore();
const windows = useWindowStore();
const chatIntent = useChatIntentStore();
const chatViewing = useChatViewingStore();
const remindersIntent = useRemindersIntentStore();
const clipboard = useClipboardStore();
const settings = useSettingsStore();
const dialog = useSafeDialog();

interface LoginNoticeEvent {
  kind?: unknown;
  method?: unknown;
  device?: { label?: unknown } | null;
  ip?: unknown;
}

const LOGIN_METHOD_LABELS: Record<string, string> = {
  password: '密码登录',
  passwordless: '免密登录',
  register: '注册登录',
};

function loginNoticeText(data: LoginNoticeEvent): { title: string; body: string } {
  const method =
    typeof data.method === 'string' ? (LOGIN_METHOD_LABELS[data.method] ?? '登录') : '登录';
  const device =
    typeof data.device?.label === 'string' && data.device.label.trim()
      ? data.device.label.trim()
      : '未知设备';
  const ip = typeof data.ip === 'string' && data.ip.trim() ? data.ip.trim() : '未知 IP';
  return { title: '新设备登录', body: `${device} · IP ${ip} · ${method}` };
}

/** 名义行高，只用于计算列表容器高度 */
const notifRowSize = computed(() => Math.round(3.5 * BASE_FONT_SIZE * settings.scale));
/**
 * 不定高列表的 item-size 必须是「最小行高」，实际高度由 item-resizable 测量。
 * 通知项最矮约 3.125rem（图标 2rem + 上下 padding），取 3rem 留余量，
 * 否则滚动时底部会少渲染一段空白。
 */
const notifItemSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
/** 列表上下留白移入滚动内容内部，滚动条贴面板上下边缘 */
const notifListInsetY = computed(() => Math.round(0.375 * BASE_FONT_SIZE * settings.scale));
const notifListMaxHeight = computed(() => Math.round(29 * BASE_FONT_SIZE * settings.scale));
/** 至少容纳一条通知（含列表上下内边距），避免单条时列表过矮 */
const notifListMinHeight = computed(() => notifRowSize.value + notifListInsetY.value * 2 + 6);
const notifListHeight = computed(() => {
  // 空列表给一个能放下空状态提示的高度：固定成单行高度会把提示挤到页脚上
  if (notifications.items.length === 0) {
    return Math.round(7 * BASE_FONT_SIZE * settings.scale);
  }

  // 只作为测量完成前的初始高度；实际高度由 VirtualList 按内容测量后在
  // [notifListMinHeight, notifListMaxHeight] 内夹取，短列表不再出现滚动条
  return Math.min(
    notifications.items.length * notifRowSize.value + notifListInsetY.value * 2 + 6,
    notifListMaxHeight.value,
  );
});

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'notify') return;
    const notification = (event.data as { notification?: AppNotification } | null)?.notification;
    if (notification) notifications.receive(notification);
  },
);

// 通知中心和剪贴板面板互斥，避免叠在一起
watch(
  () => notifications.open,
  (open) => {
    if (open) clipboard.closePanel();
  },
);

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'auth') return;
    const data = event.data as LoginNoticeEvent | null | undefined;
    if (!data || data.kind !== 'login') return;

    const { title, body } = loginNoticeText(data);
    const id = `local:login:${event.seq}`;
    notifications.showLocalToast({ id, kind: 'login', title, body });

    if (pageIsHidden()) {
      notifyPageIcon();
      void showLoginBrowserNotification(id, title, body);
      playNotificationSound();
    }
  },
);

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (event.key === 'Escape' && notifications.open) notifications.closePanel();
});

function iconFor(kind: string) {
  if (kind === 'chat') return IconMessageCircle;
  if (kind === 'friend') return IconUserPlus;
  if (kind === 'presence') return IconActivity;
  if (kind === 'music') return IconMusic;
  if (kind === 'clipboard') return IconClipboard;
  if (kind === 'reminder') return IconCalendarClock;
  if (kind === 'external') return IconInbox;
  if (kind === 'login') return IconLogIn;
  return IconBell;
}

const expandedNotifications = ref<Set<string>>(new Set());

function needsExpand(body: string): boolean {
  return body.length > 80 || body.split('\n').length > 2;
}

function toggleExpand(id: string): void {
  const next = new Set(expandedNotifications.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  expandedNotifications.value = next;
}

function formatTime(ms: number): string {
  const date = new Date(ms);
  const now = new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();

  return sameDay
    ? date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    : date.toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' });
}

async function activate(notification: AppNotification): Promise<void> {
  if (notification.payload?.local === true) {
    notifications.dismissToast(notification.id);
    return;
  }

  await notifications.markRead(notification.id);
  notifications.closePanel();

  if (notification.kind === 'clipboard') {
    clipboard.openPanel();
    return;
  }

  if (notification.kind === 'external') {
    notifications.openPanel();
    return;
  }

  const payload = notification.payload as {
    conversationId?: unknown;
    tab?: unknown;
    reminderId?: unknown;
  };
  if (notification.app === 'chat') {
    if (typeof payload.conversationId === 'string' && payload.conversationId) {
      chatIntent.openConversation(payload.conversationId);
    } else if (payload.tab === 'add' || payload.tab === 'requests') {
      chatIntent.openTab(payload.tab);
    }
    windows.open('chat', { singleton: true });
    return;
  }

  if (notification.kind === 'reminder' && typeof payload.reminderId === 'string') {
    remindersIntent.open(payload.reminderId);
    windows.open('reminders', { singleton: true });
    return;
  }

  if (notification.app && notification.app in appRegistry) {
    windows.open(notification.app as AppKey, { singleton: true });
  }
}

function clearAll(): void {
  dialog.warning({
    title: '清空通知',
    content: '所有通知记录都会被删除，此操作不可撤销。',
    positiveText: '清空',
    negativeText: '取消',
    // 通知面板遮罩 z-index 9100，弹窗必须盖在它上面
    zIndex: 9500,
    onPositiveClick: () => notifications.clear(),
  });
}

useEventListener(window, 'pointerdown', unlockNotificationSound);
useEventListener(window, 'keydown', unlockNotificationSound);
useEventListener(window, 'pointerdown', () => notifications.requestBrowserPermission(), {
  once: true,
});
useEventListener(window, 'keydown', () => notifications.requestBrowserPermission(), {
  once: true,
});

function pageIsHidden(): boolean {
  return document.visibilityState === 'hidden' || !document.hasFocus();
}

/** 通知图标优先使用发送者头像；转成 128px 居中方图，避免系统裁切和鉴权失败 */
async function resolveNotificationIcon(value: unknown): Promise<string | undefined> {
  if (typeof value !== 'string' || !value) return undefined;

  const absolute = new URL(value, window.location.origin).href;
  try {
    const response = await fetch(absolute, { credentials: 'include' });
    if (!response.ok) return absolute;

    const blob = await response.blob();
    if (typeof createImageBitmap !== 'function') return absolute;

    const bitmap = await createImageBitmap(blob);
    const size = 128;
    const canvas = document.createElement('canvas');
    canvas.width = size;
    canvas.height = size;
    const context = canvas.getContext('2d');
    if (!context) {
      bitmap.close();
      return absolute;
    }

    const scale = Math.max(size / bitmap.width, size / bitmap.height);
    const width = bitmap.width * scale;
    const height = bitmap.height * scale;
    context.drawImage(bitmap, (size - width) / 2, (size - height) / 2, width, height);
    bitmap.close();
    return canvas.toDataURL('image/png');
  } catch {
    return absolute;
  }
}

async function showBrowserNotification(notification: AppNotification): Promise<boolean> {
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return false;

  try {
    const payload = notification.payload as { avatar?: unknown };
    const icon = await resolveNotificationIcon(payload.avatar);

    const native = new Notification(notification.title, {
      body: notification.body || undefined,
      tag: notification.id,
      icon,
    });

    native.onclick = () => {
      window.focus();
      void activate(notification);
      native.close();
    };

    // 浏览器通知本身不会被页面管理，手动兜底关闭，避免一直挂在系统里
    setTimeout(() => native.close(), 15_000);
    return true;
  } catch {
    return false;
  }
}

async function showLoginBrowserNotification(
  id: string,
  title: string,
  body: string,
): Promise<boolean> {
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return false;

  try {
    const native = new Notification(title, {
      body,
      tag: id,
      icon: '/icons/icon-192.png',
    });

    native.onclick = () => {
      window.focus();
      notifications.dismissToast(id);
      native.close();
    };

    setTimeout(() => native.close(), 15_000);
    return true;
  } catch {
    return false;
  }
}

function chatConversationId(notification: AppNotification): string {
  const payload = notification.payload as { conversationId?: unknown } | null | undefined;
  if (typeof payload?.conversationId === 'string' && payload.conversationId) {
    return payload.conversationId;
  }
  return notification.kind === 'chat' ? notification.refId : '';
}

function viewingChatNotification(notification: AppNotification): boolean {
  if (notification.kind !== 'chat') return false;
  return chatViewing.isViewing(chatConversationId(notification));
}

async function handleIncoming(notification: AppNotification): Promise<void> {
  if (notification.payload?.silent === true) return;
  // 正在最前面查看该会话：已经看过消息，不再响铃或弹浏览器通知
  if (viewingChatNotification(notification)) return;

  if (pageIsHidden()) {
    const shown = await showBrowserNotification(notification);
    if (!shown) playNotificationSound();
    return;
  }

  playNotificationSound();
}

watch(
  () => notifications.lastIncoming,
  (notification) => {
    if (notification) void handleIncoming(notification);
  },
);

/**
 * 实时连接断开期间可能漏掉定向通知（服务端不保留历史），
 * 重连成功后重新拉取第一页通知与未读数。
 */
let needsReload = false;
let hasBeenOpen = realtime.status === 'open';
watch(
  () => realtime.status,
  (status) => {
    if (status !== 'open') {
      if (hasBeenOpen) needsReload = true;
      return;
    }
    hasBeenOpen = true;
    if (needsReload) {
      needsReload = false;
      void notifications.load();
    }
  },
);
</script>

<template>
  <Teleport to="body">
    <Transition name="notif-panel">
      <div v-if="notifications.open" class="notif-layer">
        <div class="notif-backdrop" @click="notifications.closePanel()" />

        <section class="notif-panel" role="dialog" aria-label="通知中心">
          <header class="notif-head">
            <div class="notif-title">
              <IconBell />
              <span>通知</span>
              <span v-if="notifications.unread > 0" class="notif-count">
                {{ notifications.unread > 99 ? '99+' : notifications.unread }}
              </span>
            </div>

            <div class="notif-actions">
              <button
                class="notif-action"
                title="全部已读"
                :disabled="notifications.unread === 0"
                @click="notifications.markAll()"
              >
                <IconCheckCheck />
              </button>
              <button
                class="notif-action"
                title="清空通知"
                :disabled="notifications.items.length === 0"
                @click="clearAll"
              >
                <IconTrash2 />
              </button>
              <button class="notif-action close" title="关闭" @click="notifications.closePanel()">
                <IconX />
              </button>
            </div>
          </header>

          <VirtualList
            class="notif-list"
            padding-x="0.375rem"
            :items="notifications.items"
            :item-size="notifItemSize"
            item-resizable
            key-field="id"
            :height="notifListHeight"
            :min-height="notifListMinHeight"
            :max-height="notifListMaxHeight"
            :has-more="notifications.hasMore"
            :loading-more="notifications.loadingMore"
            :padding-top="notifListInsetY"
            :padding-bottom="6 + notifListInsetY"
            @load-more="notifications.loadMore()"
          >
            <template #default="{ item }">
              <div class="notif-row">
                <div
                  class="notif-item"
                  :class="{ unread: item.readAt === null }"
                  role="button"
                  tabindex="0"
                  @click="activate(item)"
                  @keydown.enter.prevent="activate(item)"
                >
                  <span class="notif-icon" :data-kind="item.kind">
                    <NIcon :component="iconFor(item.kind)" />
                  </span>

                  <span class="notif-main">
                    <span class="notif-item-top">
                      <span class="notif-item-title" :title="item.title">{{ item.title }}</span>
                      <span class="notif-time">{{ formatTime(item.updatedAt) }}</span>
                    </span>
                    <span
                      v-if="item.body"
                      class="notif-body"
                      :class="{ expanded: expandedNotifications.has(item.id) }"
                      :title="item.body"
                    >
                      {{ item.body }}
                    </span>
                  </span>

                  <i v-if="item.readAt === null" class="notif-dot" />
                </div>

                <button
                  v-if="item.body && needsExpand(item.body)"
                  class="notif-expand"
                  @click.stop="toggleExpand(item.id)"
                >
                  {{ expandedNotifications.has(item.id) ? '收起' : '展开全文' }}
                </button>
              </div>
            </template>

            <template #empty>
              <p v-if="notifications.loading" class="notif-empty">加载中…</p>
              <CatEmpty v-else size="xs" text="暂时没有通知" hint="新消息和事件会先来找猫" />
            </template>
          </VirtualList>

          <footer v-if="notifications.browserPermission !== 'granted'" class="notif-foot">
            <span v-if="notifications.browserPermission === 'denied'">
              浏览器通知已被禁用，可在浏览器设置中开启
            </span>
            <button v-else @click="notifications.requestBrowserPermission()">开启浏览器通知</button>
          </footer>
        </section>
      </div>
    </Transition>

    <div class="toast-stack" aria-live="polite">
      <TransitionGroup name="toast">
        <div
          v-for="toast in notifications.toasts"
          :key="toast.id"
          class="toast"
          :data-kind="toast.kind"
          role="button"
          tabindex="0"
          @click="activate(toast)"
          @keydown.enter.prevent="activate(toast)"
          @mouseenter="notifications.pauseToast(toast.id)"
          @mouseleave="notifications.resumeToast(toast.id)"
          @focusin="notifications.pauseToast(toast.id)"
          @focusout="notifications.resumeToast(toast.id)"
        >
          <span class="toast-icon" :data-kind="toast.kind">
            <NIcon :component="iconFor(toast.kind)" />
          </span>

          <span class="toast-main">
            <span class="toast-title" :title="toast.title">{{ toast.title }}</span>
            <span v-if="toast.body" class="toast-body" :title="toast.body">{{ toast.body }}</span>
          </span>

          <button
            class="toast-close"
            title="关闭"
            @click.stop="notifications.dismissToast(toast.id)"
          >
            <IconX />
          </button>
        </div>
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<style scoped>
.notif-layer {
  position: fixed;
  inset: var(--h-taskbar) 0 0 0;
  z-index: 9100;
}

.notif-backdrop {
  position: absolute;
  inset: 0;
  background: rgba(2, 6, 16, 0.18);
}

.notif-panel {
  position: absolute;
  top: 0.75rem;
  right: 0.75rem;
  display: flex;
  flex-direction: column;
  width: min(24rem, calc(100vw - 1.5rem));
  max-height: min(34rem, calc(100dvh - var(--h-taskbar) - 1.5rem));
  overflow: hidden;
  color: var(--h-text);
  background: color-mix(in oklab, var(--h-surface) 96%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.35);
  backdrop-filter: blur(1.25rem);
  transform-origin: top right;
}

.notif-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.75rem 0.75rem 0.625rem 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.notif-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.notif-title svg {
  color: var(--h-primary);
}

.notif-count {
  min-width: 1.125rem;
  padding: 0 0.25rem;
  font-size: 0.5625rem;
  line-height: 1.125rem;
  color: #fff;
  text-align: center;
  background: #f04438;
  border-radius: 999rem;
}

.notif-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.notif-action {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.notif-action:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.notif-action:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.notif-list {
  /* 不留白，让虚拟列表滚动条贴到面板上下边缘；内容留白由列表内边距提供 */
  flex: 1;
  min-height: 0;
}

.notif-list :deep(.h-virtual-list__empty) {
  padding-right: 0.375rem;
  padding-left: 0.375rem;
}

.notif-row {
  display: flex;
  flex-direction: column;
}

.notif-empty {
  padding: 2.5rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.notif-foot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  min-height: 2.25rem;
  padding: 0.375rem 0.75rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}

.notif-foot button {
  padding: 0.1875rem 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 0.3125rem;
}

.notif-foot button:hover {
  background: var(--h-primary-soft);
}

.notif-item {
  display: flex;
  gap: 0.5rem;
  align-items: flex-start;
  width: 100%;
  padding: 0.5625rem;
  font-family: inherit;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5625rem;
}

.notif-item:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: -2px;
}

.notif-item:hover {
  background: var(--h-hover);
}

.notif-item.unread {
  background: var(--h-primary-soft);
}

.notif-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  font-size: 0.9375rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.5rem;
}

.notif-icon[data-kind='friend'] {
  color: #07c160;
  background: color-mix(in oklab, #07c160 14%, transparent);
}

.notif-icon[data-kind='presence'] {
  color: #0ea5e9;
  background: color-mix(in oklab, #0ea5e9 14%, transparent);
}

.notif-icon[data-kind='system'] {
  color: #f59e0b;
  background: color-mix(in oklab, #f59e0b 14%, transparent);
}

.notif-icon[data-kind='music'] {
  color: #a855f7;
  background: color-mix(in oklab, #a855f7 14%, transparent);
}

.notif-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}

.notif-item-top {
  display: flex;
  gap: 0.375rem;
  align-items: baseline;
  min-width: 0;
}

.notif-item-title {
  flex: 1;
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.notif-time {
  flex-shrink: 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.notif-body {
  overflow: hidden;
  font-size: 0.6875rem;
  line-height: 1.45;
  color: var(--h-text-dim);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
}

.notif-body.expanded {
  display: block;
  -webkit-line-clamp: unset;
}

.notif-expand {
  align-self: flex-end;
  padding: 0 0.75rem 0.25rem;
  margin-top: -0.125rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.notif-expand:hover {
  text-decoration: underline;
}

.notif-dot {
  flex-shrink: 0;
  width: 0.375rem;
  height: 0.375rem;
  margin-top: 0.75rem;
  background: #f04438;
  border-radius: 50%;
}

.toast-stack {
  position: fixed;
  top: calc(var(--h-taskbar) + 0.75rem);
  right: 0.75rem;
  z-index: 9300;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  width: min(21rem, calc(100vw - 1.5rem));
  pointer-events: none;
}

.toast {
  display: flex;
  gap: 0.5rem;
  align-items: flex-start;
  padding: 0.625rem 0.5rem 0.625rem 0.625rem;
  color: var(--h-text);
  cursor: pointer;
  pointer-events: auto;
  background: color-mix(in oklab, var(--h-surface) 96%, transparent);
  border: 1px solid var(--h-border);
  border-left: 0.1875rem solid var(--h-primary);
  border-radius: 0.625rem;
  box-shadow: 0 1rem 2.5rem rgba(0, 0, 0, 0.3);
  backdrop-filter: blur(1.25rem);
}

.toast-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  font-size: 0.8125rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-radius: 0.4375rem;
}

.toast-icon[data-kind='friend'] {
  color: #07c160;
  background: color-mix(in oklab, #07c160 14%, transparent);
}

.toast-icon[data-kind='presence'] {
  color: #0ea5e9;
  background: color-mix(in oklab, #0ea5e9 14%, transparent);
}

.toast-icon[data-kind='music'] {
  color: #a855f7;
  background: color-mix(in oklab, #a855f7 14%, transparent);
}

.toast[data-kind='login'] {
  border-left-color: #f59e0b;
}

.toast-icon[data-kind='login'] {
  color: #f59e0b;
  background: color-mix(in oklab, #f59e0b 14%, transparent);
}

.toast-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.toast-title {
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.toast-body {
  overflow: hidden;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.toast-close {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.toast-close:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.notif-panel-enter-active,
.notif-panel-leave-active {
  transition: opacity 0.16s ease;
}

.notif-panel-enter-active .notif-panel,
.notif-panel-leave-active .notif-panel {
  transition:
    transform 0.2s cubic-bezier(0.2, 0.9, 0.2, 1),
    opacity 0.2s ease;
}

.notif-panel-enter-from,
.notif-panel-leave-to {
  opacity: 0;
}

.notif-panel-enter-from .notif-panel,
.notif-panel-leave-to .notif-panel {
  opacity: 0;
  transform: translateY(-0.5rem) scale(0.97);
}

.toast-enter-active,
.toast-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.18s ease;
}

.toast-enter-from,
.toast-leave-to {
  opacity: 0;
  transform: translateX(1rem);
}

@media (max-width: 767px) {
  .notif-panel {
    top: 0.5rem;
    right: 0.5rem;
    left: 0.5rem;
    width: auto;
    max-height: calc(100dvh - var(--h-taskbar) - 1rem);
  }

  .toast-stack {
    top: calc(var(--h-taskbar) + 0.5rem);
    right: 0.5rem;
    left: 0.5rem;
    width: auto;
  }
}
</style>
