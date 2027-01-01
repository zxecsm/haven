<script setup lang="ts">
import { onKeyStroke, useWindowSize } from '@vueuse/core';
import { computed, watch } from 'vue';

import IconMinimize2 from '~icons/lucide/minimize-2';
import IconTrash2 from '~icons/lucide/trash-2';
import IconX from '~icons/lucide/x';

import { useWindowStore } from '@/stores/window';

const store = useWindowStore();
const { width } = useWindowSize();
const isMobile = computed(() => width.value > 0 && width.value < 768);

const ordered = computed(() =>
  [...store.windows].sort((a, b) => {
    const activeDiff =
      Number(b.id === store.topId && !b.minimized) - Number(a.id === store.topId && !a.minimized);
    return activeDiff || b.z - a.z;
  }),
);

watch(isMobile, (mobile) => {
  if (!mobile) store.closeSwitcher();
});

watch(
  () => store.windows.length,
  (count) => {
    if (count === 0 && store.switcherOpen) store.closeSwitcher();
  },
);

onKeyStroke('Escape', () => {
  if (store.switcherOpen) store.closeSwitcher();
});

function select(id: string): void {
  store.focus(id);
  store.closeSwitcher();
}

function closeWindow(id: string): void {
  store.close(id);
}

function closeAllWindows(): void {
  store.closeAll();
  store.closeSwitcher();
}

function returnToDesktop(): void {
  store.minimizeAll();
  store.closeSwitcher();
}
</script>

<template>
  <Transition name="switcher">
    <div
      v-if="store.switcherOpen && isMobile"
      class="switcher"
      role="dialog"
      aria-label="最近任务"
      aria-modal="true"
      @click.self="store.closeSwitcher()"
    >
      <div class="sheet">
        <header class="sheet-head">
          <div>
            <p class="sheet-title">最近任务</p>
            <p class="sheet-count">{{ store.windows.length }} 个打开的窗口</p>
          </div>
          <div class="sheet-actions">
            <button
              type="button"
              class="sheet-close"
              title="关闭最近任务"
              aria-label="关闭最近任务"
              @click="store.closeSwitcher()"
            >
              <IconX />
            </button>
          </div>
        </header>

        <div v-if="ordered.length" class="cards">
          <article
            v-for="win in ordered"
            :key="win.id"
            class="card"
            :class="{
              active: store.topId === win.id && !win.minimized,
              minimized: win.minimized,
            }"
          >
            <button
              type="button"
              class="card-main"
              :aria-label="`切换到 ${win.title}`"
              @click="select(win.id)"
            >
              <span class="card-icon"><component :is="win.icon" /></span>
              <span class="card-text">
                <span class="card-title">{{ win.title }}</span>
                <span class="card-state">
                  {{
                    win.minimized
                      ? '已最小化'
                      : store.topId === win.id
                        ? '当前窗口'
                        : '点击切换'
                  }}
                </span>
              </span>
            </button>
            <button
              type="button"
              class="card-close"
              :title="`关闭 ${win.title}`"
              :aria-label="`关闭 ${win.title}`"
              @click="closeWindow(win.id)"
            >
              <IconX />
            </button>
          </article>
        </div>
        <p v-else class="empty">没有打开的窗口</p>

        <footer v-if="ordered.length" class="sheet-foot">
          <button
            type="button"
            class="foot-btn"
            title="最小化所有窗口回到桌面"
            @click="returnToDesktop"
          >
            <IconMinimize2 />
            <span>回到桌面</span>
          </button>
          <button
            type="button"
            class="foot-btn danger"
            title="关闭所有窗口"
            @click="closeAllWindows"
          >
            <IconTrash2 />
            <span>全部关闭</span>
          </button>
        </footer>
      </div>
    </div>
  </Transition>
</template>

<style scoped>
.switcher {
  position: fixed;
  inset: var(--h-taskbar) 0 0 0;
  z-index: 8800;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  background: rgb(0 0 0 / 45%);
  backdrop-filter: blur(6px);
}

.sheet {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  width: 100%;
  max-height: 86%;
  padding: 0.75rem 0.75rem calc(1rem + env(safe-area-inset-bottom));
  overflow-y: auto;
  overscroll-behavior: contain;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
  border-radius: 1rem 1rem 0 0;
  box-shadow: 0 -0.5rem 1.5rem rgb(0 0 0 / 30%);
}

.sheet-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0 0.125rem;
}

.sheet-title {
  margin: 0;
  font-size: 0.9375rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.sheet-count {
  margin: 0.125rem 0 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.sheet-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
}

.sheet-foot {
  position: sticky;
  bottom: 0;
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  padding-top: 0.5rem;
  background: var(--h-surface);
}

.foot-btn {
  display: flex;
  flex: 1;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
  height: 2.75rem;
  font-size: 0.8125rem;
  font-weight: 500;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.foot-btn svg {
  width: 1rem;
  height: 1rem;
}

.foot-btn.danger {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 30%, var(--h-border));
}

.foot-btn:active {
  background: var(--h-hover);
}

.sheet-close {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.375rem;
  height: 2.375rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.sheet-close svg {
  width: 1.125rem;
  height: 1.125rem;
}

.cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(9.5rem, 1fr));
  gap: 0.625rem;
}

.card {
  position: relative;
  display: flex;
  min-height: 7.5rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}

.card.active {
  background: var(--h-primary-soft);
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.card.minimized {
  opacity: 0.72;
}

.card-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.75rem;
  align-items: flex-start;
  min-width: 0;
  padding: 0.875rem;
  color: inherit;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
}

.card-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.5rem;
  height: 2.5rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.card-icon svg {
  width: 1.25rem;
  height: 1.25rem;
}

.card-text {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  min-width: 0;
  padding-right: 1.75rem;
}

.card-title {
  overflow: hidden;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-height: 1.4;
}

.card-state {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.card-close {
  position: absolute;
  top: 0.375rem;
  right: 0.375rem;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5625rem;
}

.card-close svg {
  width: 0.875rem;
  height: 0.875rem;
}

.empty {
  padding: 2rem 0;
  margin: 0;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  text-align: center;
}

.switcher-enter-active,
.switcher-leave-active {
  transition: opacity 0.2s ease;
}

.switcher-enter-active .sheet,
.switcher-leave-active .sheet {
  transition: transform 0.24s cubic-bezier(0.2, 0.8, 0.2, 1);
}

.switcher-enter-from,
.switcher-leave-to {
  opacity: 0;
}

.switcher-enter-from .sheet,
.switcher-leave-to .sheet {
  transform: translateY(1.5rem);
}
</style>
