<script lang="ts">
/** 同一页面会话内同一用户只提示一次，重新挂载桌面时避免重复弹窗 */
let pendingTodoPromptedFor: string | null = null;

const WELCOME_SEEN_PREFIX = 'haven:welcome-seen:';

/** 首次进入桌面自动打开欢迎页：按用户记录；读不到本地存储时视为已看过，避免反复弹 */
function hasSeenWelcome(userId: string): boolean {
  try {
    return localStorage.getItem(`${WELCOME_SEEN_PREFIX}${userId}`) === '1';
  } catch {
    return true;
  }
}

function markWelcomeSeen(userId: string): void {
  try {
    localStorage.setItem(`${WELCOME_SEEN_PREFIX}${userId}`, '1');
  } catch {
    // 隐私模式下无法写入，下次进入仍会提示一次
  }
}
</script>

<script setup lang="ts">
import { useDebounceFn, useEventListener, useWindowSize } from '@vueuse/core';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { remindersApi } from '@/api/reminders';
import PasswordlessApproval from '@/components/PasswordlessApproval.vue';
import PwaInstallPrompt from '@/components/PwaInstallPrompt.vue';
import ScrollDigit from '@/components/ScrollDigit.vue';
import { useClock } from '@/composables/useClock';
import { useDesktopGestures } from '@/composables/useDesktopGestures';
import { useDesktopShortcuts } from '@/composables/useDesktopShortcuts';
import { useWallpaperTone } from '@/composables/useWallpaperTone';
import { installWindowScrollMemory } from '@/composables/useWindowScrollMemory';
import { useAuthStore } from '@/stores/auth';
import { useChatIntentStore } from '@/stores/chatIntent';
import { useClipboardStore } from '@/stores/clipboard';
import { useNotificationStore } from '@/stores/notifications';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import { useWallpaperStore, type WallpaperSlotType } from '@/stores/wallpaper';
import { useWindowStore } from '@/stores/window';
import type { Wallpaper } from '@/types/api';
import { startKeepAwake, stopKeepAwake } from '@/utils/keepAwake';
import AppLauncher from './AppLauncher.vue';
import ClipboardDialog from './ClipboardDialog.vue';
import ClipboardPanel from './ClipboardPanel.vue';
import DesktopScenery from './DesktopScenery.vue';
import MobileAppSwitcher from './MobileAppSwitcher.vue';
import MobileSwitcherDot from './MobileSwitcherDot.vue';
import NotificationPanel from './NotificationPanel.vue';
import TaskPanel from './TaskPanel.vue';
import Taskbar from './Taskbar.vue';
import UploadManager from './UploadManager.vue';
import WindowLayer from './WindowLayer.vue';

const windows = useWindowStore();
const chatIntent = useChatIntentStore();
const realtime = useRealtimeStore();
const auth = useAuthStore();
const clipboard = useClipboardStore();
const notifications = useNotificationStore();
const settings = useSettingsStore();
const wallpaper = useWallpaperStore();
const dialog = useSafeDialog();

/** 切到别的浏览器标签页再回来时，记住并恢复各窗口的滚动位置 */
let disposeScrollMemory: (() => void) | null = null;
let pendingTodoTimer: number | null = null;
let welcomeTimer: number | null = null;
let checkingPendingTodos = false;

const wallpaperRef = ref<HTMLElement | null>(null);
useDesktopShortcuts();
useDesktopGestures(wallpaperRef);

const now = useClock();
const { width: viewportWidth } = useWindowSize();
const activeType = computed<WallpaperSlotType>(() =>
  viewportWidth.value > 0 && viewportWidth.value < 768 ? 'mobile' : 'desktop',
);
const activeWallpaper = computed(() => {
  const userId = auth.user?.id;
  return userId ? wallpaper.get(userId, activeType.value) : null;
});

const clock = computed(() =>
  now.value.toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  }),
);

const clockParts = computed(() => {
  const digits = clock.value.replace(/:/g, '').split('');
  const parts: Array<
    { key: string; type: 'digit'; value: string } | { key: string; type: 'colon'; value: string }
  > = [];

  digits.forEach((value, index) => {
    parts.push({ key: `digit-${index}`, type: 'digit', value });
    if (index === 1 || index === 3) {
      parts.push({ key: `colon-${index}`, type: 'colon', value: ':' });
    }
  });

  return parts;
});

const dateText = computed(() => {
  const date = now.value.toLocaleDateString('zh-CN', {
    year: 'numeric',
    month: 'long',
    day: 'numeric',
  });
  const weekday = now.value.toLocaleDateString('zh-CN', { weekday: 'long' });
  return `${date} ${weekday}`;
});

/** 桌面壁纸请求原图，加载成功后再淡入 */
const displayWallpaperUrl = computed(() => activeWallpaper.value?.url ?? '');

const wallpaperImageUrl = ref('');
/** 首屏至少先绘制一帧默认渐变，再允许已保存的壁纸淡入 */
const wallpaperReady = ref(false);
let wallpaperLoadSeq = 0;

function normalizedSetting(value: unknown, max: number): number {
  const number = Number(value);
  if (!Number.isFinite(number)) return 0;
  return Math.min(max, Math.max(0, Math.round(number)));
}

const wallpaperEffectStyle = computed<Record<string, string>>(() => ({
  '--wallpaper-blur': `${normalizedSetting(settings.wallpaperBlur, 24)}px`,
  '--wallpaper-grayscale': `${normalizedSetting(settings.wallpaperGrayscale, 100)}%`,
}));

function wallpaperImageStyle(url: string) {
  if (!url) return {};
  return {
    backgroundImage: `url("${url}")`,
    backgroundSize: 'cover',
    backgroundPosition: 'center center',
    backgroundRepeat: 'no-repeat',
  };
}

function loadImage(url: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const image = new Image();
    image.onload = () => resolve();
    image.onerror = () => reject(new Error('壁纸加载失败'));
    image.src = url;
  });
}

watch(
  [displayWallpaperUrl, wallpaperReady] as const,
  ([url, ready]) => {
    if (!ready) return;
    const seq = ++wallpaperLoadSeq;
    if (!url) {
      wallpaperImageUrl.value = '';
      return;
    }

    void loadImage(url)
      .then(() => {
        if (seq === wallpaperLoadSeq) wallpaperImageUrl.value = url;
      })
      .catch(async () => {
        const fallback = activeWallpaper.value?.url ?? '';
        if (!fallback || fallback === url) return;
        try {
          await loadImage(fallback);
          if (seq === wallpaperLoadSeq) wallpaperImageUrl.value = fallback;
        } catch {
          // 加载失败时保留当前壁纸
        }
      });
  },
  { immediate: true },
);

// 底部草坪 / 蒲公英剪影按壁纸实际明暗换墨色
useWallpaperTone(wallpaperImageUrl);

// 缩放或视口变化后，把窗口重新约束到可见区域
watch(
  () => settings.scale,
  () => windows.refit(),
);
useEventListener(
  window,
  'resize',
  useDebounceFn(() => windows.refit(), 150),
);

/** 当前类型没有设置壁纸时保持默认渐变，只有用户主动切换壁纸成功后才更换 */
watch(
  () => auth.user?.id,
  async (id) => {
    if (id && !wallpaper.isLoaded(id)) await wallpaper.load(id);
  },
  { immediate: true },
);

// 连接建立或断线重连后补拉一次槽位：槽位变更走定向推送，断线期间不会回放。
watch([() => realtime.status, () => realtime.resyncSeq], async () => {
  if (realtime.status !== 'open') return;
  const id = auth.user?.id;
  if (id) await wallpaper.load(id, true);
});

watch(
  () => auth.user?.id,
  (id) => {
    if (id) void notifications.load();
    else notifications.reset();
  },
  { immediate: true },
);

/** 进入桌面时提示需要处理的待办：无期限的，或已到期 / 剩余不到 2 天的 */
async function checkPendingTodos(): Promise<void> {
  const userId = auth.user?.id ?? '';
  if (checkingPendingTodos) return;
  if (userId && pendingTodoPromptedFor === userId) return;
  checkingPendingTodos = true;

  try {
    const counts = await remindersApi.summary();
    const plain = counts.pendingPlain ?? 0;
    const soon = counts.pendingSoon ?? 0;
    // 普通有期限的待办不打扰，只有无期限或快到期时才进入页面弹窗
    if (plain === 0 && soon === 0) return;

    if (userId) pendingTodoPromptedFor = userId;

    let content: string;
    if (plain > 0 && soon > 0) {
      content = `你有 ${plain} 项无期限待办，还有 ${soon} 项待办已到期或将在 2 天内到期，要现在去处理吗？`;
    } else if (plain > 0) {
      content = `你有 ${plain} 项无期限待办，要现在去处理吗？`;
    } else {
      content = `有 ${soon} 项待办已到期或将在 2 天内到期，要现在去处理吗？`;
    }

    dialog.info({
      title: '还有需要处理的待办',
      content,
      positiveText: '查看待办',
      negativeText: '稍后再说',
      onPositiveClick: () => {
        windows.open('reminders', { singleton: true });
      },
    });
  } catch {
    // 待办加载失败不影响进入桌面
  } finally {
    checkingPendingTodos = false;
  }
}

/** 收到「抖一抖」：打开聊天窗口并抖动 */
watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'chat') return;
    const data = event.data as { kind?: string; conversationId?: string } | null;
    if (data?.kind !== 'nudge' || !data.conversationId) return;

    chatIntent.openConversation(data.conversationId);
    const id = windows.open('chat', { singleton: true });

    let attempts = 0;
    const shake = (): void => {
      const frame = document.querySelector<HTMLElement>(`.window-frame[data-win-id="${id}"]`);
      if (!frame) {
        if (attempts < 6) {
          attempts += 1;
          window.setTimeout(shake, 60);
        }
        return;
      }
      frame.classList.remove('is-nudged');
      void frame.offsetWidth;
      frame.classList.add('is-nudged');
      window.setTimeout(() => frame.classList.remove('is-nudged'), 900);
    };
    void nextTick(shake);
  },
);

/** 自己在其他设备改了头像 / 昵称 */
watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'chat') return;
    const data = event.data as {
      kind?: string;
      user?: {
        id: string;
        username: string;
        displayName: string;
        avatar: string;
        updatedAt: number;
      };
    };
    if (data.kind !== 'user-profile' || !data.user || auth.user?.id !== data.user.id) return;
    auth.setUser({ ...auth.user, ...data.user });
  },
);

/** 自己在其他设备改了账号私有设置或当前壁纸 */
watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'user' || !auth.user) return;
    const data = event.data as {
      kind?: string;
      settings?: Partial<{
        stealth: boolean;
        allowRemoteLogin: boolean;
        forwardEnabled: boolean;
        forwardUrl: string;
        twoFactorEnabled: boolean;
      }>;
      slots?: {
        desktop: Wallpaper | null;
        mobile: Wallpaper | null;
      };
    };
    if (data.kind === 'account-settings' && data.settings) {
      auth.setUser({ ...auth.user, ...data.settings });
      return;
    }
    if (data.kind === 'wallpaper-slots' && data.slots) {
      wallpaper.applySlots(auth.user.id, data.slots);
    }
  },
);

// 保持常亮由设置里的开关控制，切换后立即生效；页面卸载时释放锁
watch(
  () => settings.keepAwake,
  (enabled) => {
    if (enabled) startKeepAwake();
    else stopKeepAwake();
  },
  { immediate: true },
);

onMounted(() => {
  // 首屏先画默认渐变，下一帧再允许壁纸进入，避免缓存壁纸抢在首帧出现
  requestAnimationFrame(() => {
    requestAnimationFrame(() => {
      wallpaperReady.value = true;
    });
  });

  // 弹窗 Teleport 到 body，用 body 类把它们的可用区域限制在任务栏以下
  document.body.classList.add('has-desktop-taskbar');
  realtime.connect();
  disposeScrollMemory = installWindowScrollMemory();
  pendingTodoTimer = window.setTimeout(() => {
    pendingTodoTimer = null;
    void checkPendingTodos();
  }, 900);

  const userId = auth.user?.id;
  if (userId && !hasSeenWelcome(userId)) {
    welcomeTimer = window.setTimeout(() => {
      welcomeTimer = null;
      const currentId = auth.user?.id;
      if (!currentId || hasSeenWelcome(currentId)) return;
      markWelcomeSeen(currentId);
      windows.open('welcome', { singleton: true });
    }, 450);
  }
});

onBeforeUnmount(() => {
  if (pendingTodoTimer !== null) {
    window.clearTimeout(pendingTodoTimer);
    pendingTodoTimer = null;
  }
  if (welcomeTimer !== null) {
    window.clearTimeout(welcomeTimer);
    welcomeTimer = null;
  }
  document.body.classList.remove('has-desktop-taskbar');
  stopKeepAwake();
  disposeScrollMemory?.();
  disposeScrollMemory = null;
});
</script>

<template>
  <main class="desktop">
    <!-- 桌面装饰层：壁纸、时钟、图标。独立 stacking context，窗口一定盖在上面 -->
    <div ref="wallpaperRef" class="wallpaper" :class="{ 'has-wallpaper': wallpaperImageUrl }">
      <div class="wallpaper-layer" :style="wallpaperEffectStyle">
        <div
          v-if="wallpaperImageUrl"
          class="wallpaper-image"
          :style="wallpaperImageStyle(wallpaperImageUrl)"
        />
      </div>

      <section class="hero">
        <p class="haven">你好，{{ auth.user?.displayName ?? auth.user?.username ?? '朋友' }}</p>
        <h1 class="clock" :aria-label="clock">
          <button
            type="button"
            class="clock-button"
            title="打开剪贴板"
            aria-label="打开剪贴板"
            @click="clipboard.openPanel()"
          >
            <template v-for="part in clockParts" :key="part.key">
              <ScrollDigit v-if="part.type === 'digit'" :value="part.value" />
              <span v-else class="clock-separator">{{ part.value }}</span>
            </template>
          </button>
        </h1>
        <p class="date">{{ dateText }}</p>
      </section>
    </div>

    <DesktopScenery />
    <WindowLayer />
    <MobileSwitcherDot />
    <MobileAppSwitcher />
    <AppLauncher />
    <Taskbar />
    <TaskPanel />
    <UploadManager />
    <NotificationPanel />
    <ClipboardPanel />
    <ClipboardDialog />
    <PwaInstallPrompt />

    <!-- 免密登录批准请求（来自其它设备） -->
    <PasswordlessApproval />
  </main>
</template>

<style scoped>
.desktop {
  position: relative;
  width: 100%;
  height: 100dvh;
  overflow: hidden;
}

/* 桌面根节点禁止浏览器自带下拉刷新/边缘滚动 */
:global(body.has-desktop-taskbar) {
  overscroll-behavior: none;
}

.wallpaper {
  position: absolute;
  inset: 0;
  z-index: 0;
  overflow: hidden;
  touch-action: none;
  user-select: none;
}

.wallpaper-layer {
  position: absolute;
  inset: calc(var(--wallpaper-blur, 0px) * -2);
  background: var(--h-wallpaper);
  filter: blur(var(--wallpaper-blur, 0px)) grayscale(var(--wallpaper-grayscale, 0%));
  transition: filter 0.25s ease;
}

.wallpaper.has-wallpaper .wallpaper-layer {
  background: var(--h-bg);
}

.wallpaper-image {
  position: absolute;
  inset: 0;
  background-position: center center;
  background-size: cover;
  background-repeat: no-repeat;
  opacity: 0.89;
  animation: wallpaper-fade-in 0.5s ease;
}

@keyframes wallpaper-fade-in {
  from {
    opacity: 0;
  }

  to {
    opacity: 0.89;
  }
}

.hero {
  position: absolute;
  top: calc(var(--h-taskbar) + clamp(1rem, 5vh, 4rem));
  left: clamp(1.5rem, 4vw, 4rem);
  max-width: calc(100vw - 3rem);
  padding: 0.875rem 1.125rem 1rem;
  user-select: none;
  background: color-mix(in oklab, var(--h-surface) 62%, transparent);
  border: 1px solid color-mix(in oklab, var(--h-border) 72%, transparent);
  border-radius: 1.125rem;
  box-shadow: 0 0.875rem 2.5rem color-mix(in oklab, #000 18%, transparent);
  transition:
    background-color 0.25s ease,
    border-color 0.25s ease,
    opacity 0.25s ease,
    transform 0.25s ease;
}

.hero:hover {
  background: var(--h-surface);
  border-color: var(--h-border);
}

/*
 * 大时钟始终保留：打开窗口后仍然显示在左上角。
 * 窗口本身有独立 stacking context，不会被时钟覆盖。
 */
.haven {
  margin: 0 0 0.375rem;
  font-size: 0.875rem;
  letter-spacing: 0.12em;
  color: color-mix(in oklab, var(--h-text-strong) 68%, transparent);
}

.clock {
  margin: 0;
  font-size: clamp(2.75rem, 7vw, 5.5rem);
  font-weight: 200;
  font-variant-numeric: tabular-nums;
  line-height: 1;
  color: var(--h-text-strong);
  text-shadow: 0 0 2.5rem color-mix(in oklab, var(--h-primary) 25%, transparent);
}

.clock-button {
  display: flex;
  align-items: center;
  padding: 0;
  font: inherit;
  color: inherit;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5rem;
  transition: opacity 0.15s ease;
}

.clock-button:hover {
  opacity: 0.88;
}

.clock-button:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 0.5rem;
}

.clock-separator {
  padding: 0 0.04em;
}

.date {
  margin: 0.625rem 0 0;
  font-size: 0.875rem;
  color: color-mix(in oklab, var(--h-text-strong) 68%, transparent);
}

/* --------------------------- 移动端 / 窄屏 --------------------------- */
@media (max-width: 767px) {
  .hero {
    top: calc(var(--h-taskbar) + 1rem);
    left: 1.25rem;
  }

  .clock {
    font-size: 2.5rem;
  }

  .date {
    font-size: 0.75rem;
  }
}
</style>
