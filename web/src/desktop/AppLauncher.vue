<script setup lang="ts">
import IconLock from '~icons/lucide/lock';
import IconLogOut from '~icons/lucide/log-out';
import IconPin from '~icons/lucide/pin';
import IconX from '~icons/lucide/x';
import { useEventListener } from '@vueuse/core';
import { useMessage } from 'naive-ui';
import { computed, nextTick, ref, watch } from 'vue';
import { useRouter } from 'vue-router';

import { useGentlemanLock } from '@/composables/useGentlemanLock';
import CatEmpty from '@/components/CatEmpty.vue';
import HavenLogo from '@/components/HavenLogo.vue';
import SearchInput from '@/components/SearchInput.vue';
import { useAuthStore } from '@/stores/auth';
import { useLauncherStore } from '@/stores/launcher';
import { useRealtimeStore } from '@/stores/realtime';
import { MAX_PINNED_APPS, useSettingsStore } from '@/stores/settings';
import { useWindowStore } from '@/stores/window';
import { shouldAutofocusSearch } from '@/utils/autofocus';
import { appRegistry, type AppKey } from './registry';

const launcher = useLauncherStore();
const windows = useWindowStore();
const auth = useAuthStore();
const realtime = useRealtimeStore();
const router = useRouter();
const lock = useGentlemanLock();
const settings = useSettingsStore();
const message = useMessage();
const lockConfigured = lock.configured;

const query = ref('');
const searchInput = ref<{ focus: () => void }>();

const apps = computed(() =>
  (Object.keys(appRegistry) as AppKey[])
    .filter((key) => appRegistry[key].desktop)
    .map((key) => ({ key, ...appRegistry[key] }))
    .filter((app) =>
      query.value.trim()
        ? app.title.toLowerCase().includes(query.value.trim().toLowerCase()) ||
          app.shortcut === query.value.trim().toLowerCase()
        : true,
    ),
);

function launch(app: AppKey): void {
  windows.open(app, { singleton: true });
  launcher.close();
}

function togglePinned(app: AppKey): void {
  if (!settings.isPinned(app) && settings.pinnedApps.length >= MAX_PINNED_APPS) {
    message.warning(`最多固定 ${MAX_PINNED_APPS} 个应用到任务栏`);
    return;
  }
  settings.togglePinnedApp(app);
}

function close(): void {
  launcher.close();
}

async function logout(): Promise<void> {
  realtime.disconnect();
  close();
  await auth.logout();
  await router.replace({ name: 'login' });
}

function lockNow(): void {
  if (!auth.user) return;
  close();
  lock.lock(auth.user.id);
}

watch(
  () => launcher.open,
  async (value) => {
    if (!value) {
      query.value = '';
      return;
    }
    if (!shouldAutofocusSearch()) return;
    await nextTick();
    searchInput.value?.focus();
  },
);

useEventListener(window, 'keydown', (event: KeyboardEvent) => {
  if (!launcher.open) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    close();
  }
});
</script>

<template>
  <Transition name="launcher">
    <div v-if="launcher.open" class="launcher-layer">
      <div class="launcher-backdrop" @click="close" />

      <section class="launcher-panel" role="dialog" aria-label="应用启动器">
        <header class="launcher-head">
          <div class="launcher-brand">
            <HavenLogo
              class="launcher-logo"
              src="/assets/images/logo-paw.png"
              aspect="286 / 101"
              label="Haven"
            />
            <p class="launcher-user">
              {{ auth.user?.displayName ?? auth.user?.username ?? '朋友' }}
            </p>
          </div>
          <div class="launcher-head-actions">
            <button v-if="lockConfigured" class="head-action" title="锁定桌面" @click="lockNow">
              <IconLock />
            </button>
            <button class="head-action danger" title="退出登录" @click="logout">
              <IconLogOut />
            </button>
            <button class="close" title="关闭" @click="close"><IconX /></button>
          </div>
        </header>

        <div class="launcher-search">
          <SearchInput
            ref="searchInput"
            v-model="query"
            size="large"
            :show-button="false"
            placeholder="搜索应用…"
          />
        </div>

        <div class="launcher-scroll">
          <div v-if="apps.length" class="launcher-grid">
            <div v-for="app in apps" :key="app.key" class="launcher-item">
              <button class="launcher-app" @click="launch(app.key)">
                <span class="app-glyph"><component :is="app.icon" /></span>
                <span class="app-name">{{ app.title }}</span>
                <span v-if="app.shortcut" class="app-key">{{ app.shortcut.toUpperCase() }}</span>
              </button>
              <button
                class="app-pin"
                :class="{ pinned: settings.isPinned(app.key) }"
                :title="settings.isPinned(app.key) ? '从任务栏取消固定' : '固定到任务栏'"
                :aria-label="settings.isPinned(app.key) ? '从任务栏取消固定' : '固定到任务栏'"
                :aria-pressed="settings.isPinned(app.key)"
                @click.stop="togglePinned(app.key)"
              >
                <IconPin />
              </button>
            </div>
          </div>
          <CatEmpty v-else size="xs" text="没有匹配的应用" hint="换个应用名，或按快捷键打开" />
        </div>

        <footer class="launcher-foot">
          <span>共 {{ apps.length }} 个应用</span>
          <span class="hint">A 菜单 · X 关窗 · Q 最小化</span>
        </footer>
      </section>
    </div>
  </Transition>
</template>

<style scoped>
.launcher-layer {
  position: fixed;
  inset: var(--h-taskbar) 0 0 0;
  z-index: 8500;
}

.launcher-backdrop {
  position: absolute;
  inset: 0;
  background: rgba(2, 6, 16, 0.32);
  backdrop-filter: blur(0.25rem);
}

.launcher-panel {
  position: absolute;
  top: 0.75rem;
  left: 0.75rem;
  display: flex;
  flex-direction: column;
  width: min(28rem, calc(100vw - 1.5rem));
  max-height: min(38rem, calc(100dvh - var(--h-taskbar) - 1.5rem));
  overflow: hidden;
  color: var(--h-text);
  background: color-mix(in oklab, var(--h-surface) 94%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 1rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.35);
  backdrop-filter: blur(1.25rem);
}

.launcher-head {
  display: flex;
  flex-shrink: 0;
  align-items: flex-start;
  justify-content: space-between;
  padding: 1rem 1rem 0.5rem;
}

.launcher-brand {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
}

.launcher-logo {
  width: 6.5rem;
  margin-bottom: 0.125rem;
}

.launcher-user {
  margin: 0.125rem 0 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.launcher-head-actions {
  display: flex;
  gap: 0.125rem;
  align-items: center;
}

.head-action {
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

.head-action:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.head-action.danger:hover {
  color: var(--h-danger);
}

.close {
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

.close:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.launcher-search {
  flex-shrink: 0;
  margin: 0 0.75rem 0.5rem;
}

.launcher-scroll {
  flex: 1;
  min-height: 0;
  padding: 0.25rem 0.75rem 0.75rem;
  overflow-y: auto;
}

.launcher-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(4.75rem, 1fr));
  gap: 0.25rem;
}

.launcher-item {
  position: relative;
  display: flex;
}

.launcher-app {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  padding: 0.625rem 0.25rem;
  color: var(--h-text);
  text-align: center;
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.625rem;
  transition: all 0.12s ease;
}

.app-key {
  position: absolute;
  top: 0.25rem;
  right: 0.25rem;
  min-width: 1rem;
  padding: 0 0.1875rem;
  font-size: 0.5rem;
  font-weight: 600;
  line-height: 1rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.app-pin {
  position: absolute;
  top: 0.25rem;
  left: 0.25rem;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: color-mix(in oklab, var(--h-surface) 82%, transparent);
  border: 1px solid transparent;
  border-radius: 0.375rem;
  opacity: 0;
  transition:
    opacity 0.12s ease,
    color 0.12s ease,
    background 0.12s ease,
    border-color 0.12s ease;
}

.launcher-item:hover .app-pin,
.launcher-item:focus-within .app-pin,
.app-pin.pinned {
  opacity: 1;
}

@media (hover: hover) {
  .app-pin:hover:not(.pinned) {
    color: var(--h-text-strong);
    background: var(--h-hover-strong);
    border-color: var(--h-border-strong);
  }
}

.app-pin.pinned {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

@media (hover: hover) {
  .app-pin.pinned:hover {
    background: var(--h-primary-soft-hover);
  }
}

.app-pin svg {
  width: 0.75rem;
  height: 0.75rem;
}

@media (hover: none), (max-width: 767px) {
  .app-pin {
    opacity: 1;
  }
}

.launcher-app:hover {
  background: var(--h-hover);
  border-color: var(--h-border);
}

.app-glyph {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.5rem;
  height: 2.5rem;
  font-size: 1.25rem;
  color: var(--h-on-primary);
  background: linear-gradient(
    140deg,
    color-mix(in oklab, var(--h-primary) 95%, white),
    color-mix(in oklab, var(--h-primary) 45%, #6366f1)
  );
  border-radius: 0.625rem;
  box-shadow: 0 0.5rem 1.25rem color-mix(in oklab, var(--h-primary) 28%, transparent);
}

.app-name {
  max-width: 100%;
  overflow: hidden;
  font-size: 0.6875rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.launcher-empty {
  padding: 1.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.launcher-foot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.5rem 0.875rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  border-top: 1px solid var(--h-border);
}

.hint {
  opacity: 0.7;
}

.launcher-enter-active,
.launcher-leave-active {
  transition: opacity 0.16s ease;
}

.launcher-enter-active .launcher-panel,
.launcher-leave-active .launcher-panel {
  transition:
    transform 0.2s cubic-bezier(0.2, 0.9, 0.2, 1),
    opacity 0.2s ease;
}

.launcher-enter-from,
.launcher-leave-to {
  opacity: 0;
}

.launcher-enter-from .launcher-panel,
.launcher-leave-to .launcher-panel {
  opacity: 0;
  transform: translateY(-0.75rem) scale(0.96);
  transform-origin: top left;
}

@media (max-width: 767px) {
  .launcher-panel {
    top: 0.5rem;
    right: 0.5rem;
    left: 0.5rem;
    width: auto;
    max-height: calc(100dvh - var(--h-taskbar) - 1rem);
    border-radius: 0.875rem;
  }
}
</style>
