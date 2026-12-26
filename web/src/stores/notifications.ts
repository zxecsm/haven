import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, ref } from 'vue';

import { notificationsApi } from '@/api/notifications';
import type { AppNotification } from '@/types/api';
import { notifyPageIcon } from '@/utils/pageIcon';
import { useAuthStore } from './auth';
import { useChatViewingStore } from './chatViewing';

const TOAST_MS = 6000;
const PAGE_SIZE = 30;

export const useNotificationStore = defineStore('notifications', () => {
  const auth = useAuthStore();
  const chatViewing = useChatViewingStore();
  /** 本地缓存上限跟随后端 limits.notifications.max */
  const localLimit = computed(() => auth.runtimeLimits.notificationsMax);

  const items = ref<AppNotification[]>([]);
  const toasts = ref<AppNotification[]>([]);
  const open = ref(false);
  const loading = ref(false);
  const loadingMore = ref(false);
  const loaded = ref(false);
  const ownerId = ref('');
  const unreadTotal = ref(0);
  const hasMore = ref(false);
  const nextCursor = ref<string | null>(null);
  const lastIncoming = ref<AppNotification | null>(null);
  const browserPermission = ref<NotificationPermission>(
    typeof Notification === 'undefined' ? 'denied' : Notification.permission,
  );

  const unread = computed(() => unreadTotal.value);

  const toastTimers = new Map<string, ReturnType<typeof setTimeout>>();
  const toastDeadlines = new Map<string, number>();
  const pausedToasts = new Map<string, number>();
  /** 每次收到服务端通知状态同步事件递增，避免与本地乐观更新重复扣减 */
  let syncVersion = 0;

  function reset(): void {
    syncVersion += 1;
    items.value = [];
    toasts.value = [];
    open.value = false;
    loaded.value = false;
    ownerId.value = '';
    unreadTotal.value = 0;
    hasMore.value = false;
    nextCursor.value = null;
    loadingMore.value = false;
    lastIncoming.value = null;
    for (const timer of toastTimers.values()) clearTimeout(timer);
    toastTimers.clear();
    toastDeadlines.clear();
    pausedToasts.clear();
  }

  function requestBrowserPermission(): void {
    if (typeof Notification === 'undefined') return;
    if (Notification.permission !== 'default') {
      browserPermission.value = Notification.permission;
      return;
    }

    try {
      void Notification.requestPermission().then((permission) => {
        browserPermission.value = permission;
      });
    } catch {
      // 老浏览器可能只支持回调形式，失败时保持默认
    }
  }

  async function load(): Promise<void> {
    const currentId = auth.user?.id ?? '';
    if (ownerId.value && ownerId.value !== currentId) reset();
    ownerId.value = currentId;
    if (!currentId || loading.value) return;

    loading.value = true;
    try {
      const result = await notificationsApi.list(PAGE_SIZE);
      items.value = result.items;
      unreadTotal.value = result.unread;
      hasMore.value = result.hasMore;
      nextCursor.value = result.nextCursor;
      if (!loaded.value) {
        loaded.value = true;
        // 页面打开时如果有需要提醒的未读通知，直接把通知中心弹出来；勿扰静默通知不算
        const alerting = result.items.some(
          (item) => item.readAt === null && item.payload?.silent !== true,
        );
        if (alerting) open.value = true;
      }
    } catch {
      // 通知失败不阻塞桌面
    } finally {
      loading.value = false;
    }
  }

  /** 加载下一页通知，已加载的条目按 id 去重 */
  async function loadMore(): Promise<void> {
    if (loadingMore.value || loading.value || !hasMore.value || !nextCursor.value) return;

    loadingMore.value = true;
    try {
      const result = await notificationsApi.list(PAGE_SIZE, nextCursor.value);
      const known = new Set(items.value.map((item) => item.id));
      const fresh = result.items.filter((item) => !known.has(item.id));
      items.value = [...items.value, ...fresh].slice(0, localLimit.value);
      unreadTotal.value = result.unread;
      hasMore.value = result.hasMore;
      nextCursor.value = result.nextCursor;
    } catch {
      // 加载失败时保留当前列表，用户可以再次滚动或点击重试
    } finally {
      loadingMore.value = false;
    }
  }

  function dismissToast(id: string): void {
    const timer = toastTimers.get(id);
    if (timer) clearTimeout(timer);
    toastTimers.delete(id);
    toastDeadlines.delete(id);
    pausedToasts.delete(id);
    toasts.value = toasts.value.filter((item) => item.id !== id);
  }

  function scheduleToast(id: string, delay = TOAST_MS): void {
    const timer = setTimeout(() => dismissToast(id), delay);
    toastTimers.set(id, timer);
    toastDeadlines.set(id, Date.now() + delay);
    pausedToasts.delete(id);
  }

  /** 鼠标悬停：暂停倒计时，方便看清错误信息 */
  function pauseToast(id: string): void {
    const timer = toastTimers.get(id);
    if (!timer) return;
    const deadline = toastDeadlines.get(id) ?? Date.now() + TOAST_MS;
    pausedToasts.set(id, Math.max(0, deadline - Date.now()));
    clearTimeout(timer);
    toastTimers.delete(id);
    toastDeadlines.delete(id);
  }

  /** 鼠标移出：按剩余时间继续倒计时，至少再保留 1 秒 */
  function resumeToast(id: string): void {
    const remaining = pausedToasts.get(id);
    if (remaining === undefined) return;
    pausedToasts.delete(id);
    if (!toasts.value.some((item) => item.id === id)) return;
    scheduleToast(id, Math.max(1000, remaining));
  }

  function showToast(notification: AppNotification): void {
    const index = toasts.value.findIndex((item) => item.id === notification.id);
    if (index >= 0) {
      toasts.value.splice(index, 1, notification);
      const previous = toastTimers.get(notification.id);
      if (previous) clearTimeout(previous);
    } else {
      toasts.value = [notification, ...toasts.value].slice(0, 3);
    }

    scheduleToast(notification.id);
  }

  /** 仅本地展示的临时 toast：不进入通知列表、不占未读数、不调用服务端接口 */
  function showLocalToast(input: { id: string; kind: string; title: string; body?: string }): void {
    const now = Date.now();
    showToast({
      id: input.id,
      kind: input.kind,
      title: input.title,
      body: input.body ?? '',
      app: '',
      payload: { local: true },
      refType: '',
      refId: '',
      readAt: now,
      createdAt: now,
      updatedAt: now,
    });
  }

  function chatConversationId(notification: AppNotification): string {
    const payload = notification.payload as { conversationId?: unknown } | null | undefined;
    if (typeof payload?.conversationId === 'string' && payload.conversationId) {
      return payload.conversationId;
    }
    return notification.kind === 'chat' ? notification.refId : '';
  }

  /** 用户正在最前面查看该会话：通知直接记为已读，不弹 toast / 提示音 / 浏览器通知 */
  function isViewingChat(notification: AppNotification): boolean {
    if (notification.kind !== 'chat') return false;
    return chatViewing.isViewing(chatConversationId(notification));
  }

  /** WebSocket 推送到达 */
  function receive(incoming: AppNotification): void {
    let notification = incoming;
    const viewingChat = notification.kind === 'chat' && isViewingChat(notification);
    if (viewingChat) {
      const conversationId = chatConversationId(notification);
      if (notification.readAt === null) {
        notification = { ...notification, readAt: Date.now() };
        if (conversationId) {
          void notificationsApi.readRef('chat', conversationId).catch(() => undefined);
        }
      }
    }

    const index = items.value.findIndex((item) => item.id === notification.id);
    const wasUnread = index >= 0 && items.value[index]?.readAt === null;
    if (index >= 0) items.value.splice(index, 1);
    items.value = [notification, ...items.value].slice(0, localLimit.value);
    if (notification.readAt === null) {
      if (!wasUnread) unreadTotal.value += 1;
    } else if (wasUnread) {
      // 已存在的未读通知被“正在查看”等逻辑直接记为已读，同步扣减未读数
      unreadTotal.value = Math.max(0, unreadTotal.value - 1);
    }
    if (notification.readAt === null) lastIncoming.value = notification;

    const silent = notification.payload?.silent === true;
    if (silent) {
      // 同一条通知后来合并进来的消息处于勿扰状态：撤掉此前已弹出的 toast
      [...toasts.value]
        .filter((item) => item.id === notification.id)
        .forEach((item) => dismissToast(item.id));
    }
    if (!silent && !viewingChat && notification.readAt === null) {
      notifyPageIcon();
      if (!open.value) showToast(notification);
    }
  }

  /** 其它设备标记已读（ids 为空表示全部已读） */
  function applyReadSync(ids: string[] | undefined, unread: number | undefined): void {
    syncVersion += 1;
    const now = Date.now();
    if (ids && ids.length > 0) {
      const target = new Set(ids);
      let changed = 0;
      for (const item of items.value) {
        if (target.has(item.id) && item.readAt === null) {
          item.readAt = now;
          changed += 1;
        }
      }
      for (const id of target) dismissToast(id);
      if (typeof unread === 'number') unreadTotal.value = Math.max(0, unread);
      else unreadTotal.value = Math.max(0, unreadTotal.value - changed);
    } else {
      for (const item of items.value) {
        if (item.readAt === null) item.readAt = now;
      }
      [...toasts.value].forEach((item) => dismissToast(item.id));
      unreadTotal.value = typeof unread === 'number' ? Math.max(0, unread) : 0;
    }
  }

  /** 其它设备删除通知 */
  function applyRemoveSync(ids: string[] | undefined, unread: number | undefined): void {
    syncVersion += 1;
    if (ids && ids.length > 0) {
      const target = new Set(ids);
      items.value = items.value.filter((item) => !target.has(item.id));
      for (const id of target) dismissToast(id);
    }
    if (typeof unread === 'number') unreadTotal.value = Math.max(0, unread);
  }

  /** 其它设备清空通知 */
  function applyClearSync(): void {
    syncVersion += 1;
    items.value = [];
    unreadTotal.value = 0;
    hasMore.value = false;
    nextCursor.value = null;
    [...toasts.value].forEach((item) => dismissToast(item.id));
  }

  function openPanel(): void {
    open.value = true;
  }

  function closePanel(): void {
    open.value = false;
  }

  function toggle(): void {
    open.value = !open.value;
  }

  async function markRead(id: string): Promise<void> {
    const item = items.value.find((entry) => entry.id === id);
    if (!item || item.readAt !== null) return;

    const version = syncVersion;
    const previous = item.readAt;
    item.readAt = Date.now();
    unreadTotal.value = Math.max(0, unreadTotal.value - 1);
    dismissToast(id);
    try {
      await notificationsApi.read(id);
    } catch {
      if (syncVersion !== version) return;
      item.readAt = previous;
      unreadTotal.value += 1;
    }
  }

  async function markAll(): Promise<void> {
    const version = syncVersion;
    const previous = items.value.map((item) => item.readAt);
    const previousUnread = unreadTotal.value;
    const now = Date.now();
    items.value.forEach((item) => {
      if (item.readAt === null) item.readAt = now;
    });
    unreadTotal.value = 0;
    [...toasts.value].forEach((item) => dismissToast(item.id));
    try {
      await notificationsApi.readAll();
    } catch {
      if (syncVersion !== version) return;
      items.value.forEach((item, index) => {
        item.readAt = previous[index] ?? null;
      });
      unreadTotal.value += previousUnread;
    }
  }

  async function markKind(kind: string): Promise<void> {
    const affected = items.value.filter((item) => item.kind === kind && item.readAt === null);
    if (affected.length === 0) return;

    const version = syncVersion;
    const now = Date.now();
    affected.forEach((item) => {
      item.readAt = now;
      dismissToast(item.id);
    });
    if (affected.length > 0) {
      unreadTotal.value = Math.max(0, unreadTotal.value - affected.length);
    }
    try {
      const result = await notificationsApi.readKind(kind);
      // 同步事件已带上权威未读数时不再重复扣减
      if (syncVersion === version) {
        unreadTotal.value = Math.max(
          0,
          unreadTotal.value - Math.max(0, result.updated - affected.length),
        );
      }
    } catch {
      if (syncVersion !== version) return;
      affected.forEach((item) => {
        item.readAt = null;
      });
      unreadTotal.value += affected.length;
    }
  }

  async function markRef(kind: string, refId: string): Promise<void> {
    const affected = items.value.filter(
      (item) => item.kind === kind && item.refId === refId && item.readAt === null,
    );

    const version = syncVersion;
    const now = Date.now();
    affected.forEach((item) => {
      item.readAt = now;
      dismissToast(item.id);
    });
    if (affected.length > 0) {
      unreadTotal.value = Math.max(0, unreadTotal.value - affected.length);
    }
    try {
      const result = await notificationsApi.readRef(kind, refId);
      // 未加载到本地的同类通知也可能被服务端一并标已读，按最新结果校准
      if (syncVersion === version) {
        unreadTotal.value = Math.max(
          0,
          unreadTotal.value - Math.max(0, result.updated - affected.length),
        );
      }
    } catch {
      if (syncVersion !== version) return;
      affected.forEach((item) => {
        item.readAt = null;
      });
      unreadTotal.value += affected.length;
    }
  }

  async function remove(id: string): Promise<void> {
    const target = items.value.find((item) => item.id === id);
    if (target?.readAt === null) {
      unreadTotal.value = Math.max(0, unreadTotal.value - 1);
    }
    items.value = items.value.filter((item) => item.id !== id);
    dismissToast(id);
    try {
      await notificationsApi.remove(id);
    } catch {
      await load();
    }
  }

  async function clear(): Promise<void> {
    items.value = [];
    unreadTotal.value = 0;
    hasMore.value = false;
    nextCursor.value = null;
    [...toasts.value].forEach((item) => dismissToast(item.id));
    try {
      await notificationsApi.clear();
    } catch {
      await load();
    }
  }

  return {
    items,
    toasts,
    open,
    loading,
    loadingMore,
    loaded,
    unread,
    hasMore,
    nextCursor,
    lastIncoming,
    browserPermission,
    load,
    loadMore,
    reset,
    receive,
    applyReadSync,
    applyRemoveSync,
    applyClearSync,
    showLocalToast,
    openPanel,
    closePanel,
    toggle,
    requestBrowserPermission,
    markRead,
    markAll,
    markKind,
    markRef,
    remove,
    clear,
    dismissToast,
    pauseToast,
    resumeToast,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useNotificationStore, import.meta.hot));
}
