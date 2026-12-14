<script setup lang="ts">
import { onClickOutside, onKeyStroke } from '@vueuse/core';
import { computed, ref } from 'vue';

import IconGithub from '~icons/lucide/github';
import IconMinus from '~icons/lucide/minus';
import IconPlus from '~icons/lucide/plus';
import IconSliders from '~icons/lucide/sliders-horizontal';

import {
  ACCENT_OPTIONS,
  THEME_OPTIONS,
  WINDOW_STYLE_OPTIONS,
  useSettingsStore,
} from '@/stores/settings';

/**
 * 全局外观控制：界面缩放 / 主题 / 窗口风格 / 强调色。
 * 任务栏和登录页、分享页等独立路由共用同一个组件，保证行为一致。
 * 窗口风格只影响桌面窗口，和壁纸效果一样通过 showDesktopOptions 控制。
 */
withDefaults(
  defineProps<{
    showDesktopOptions?: boolean;
  }>(),
  {
    showDesktopOptions: true,
  },
);

const settings = useSettingsStore();
const root = ref<HTMLElement>();
const open = ref(false);

const blurValue = computed(() => {
  const value = Number(settings.wallpaperBlur);
  if (!Number.isFinite(value)) return 0;
  return Math.min(24, Math.max(0, Math.round(value)));
});

const grayscaleValue = computed(() => {
  const value = Number(settings.wallpaperGrayscale);
  if (!Number.isFinite(value)) return 0;
  return Math.min(100, Math.max(0, Math.round(value)));
});

function onWallpaperBlur(event: Event): void {
  settings.setWallpaperBlur((event.target as HTMLInputElement).valueAsNumber);
}

function onWallpaperGrayscale(event: Event): void {
  settings.setWallpaperGrayscale((event.target as HTMLInputElement).valueAsNumber);
}

onClickOutside(root, () => {
  open.value = false;
});
onKeyStroke('Escape', () => {
  open.value = false;
});
</script>

<template>
  <div ref="root" class="appearance-control">
    <button
      class="trigger"
      :class="{ 'is-open': open }"
      title="外观与缩放"
      aria-label="外观与缩放"
      @click="open = !open"
    >
      <IconSliders />
    </button>

    <Transition name="panel">
      <div v-if="open" class="panel">
        <div class="panel-head">
          <div class="panel-title">外观与缩放</div>
          <a
            class="panel-github"
            href="https://github.com/zxecsm/haven"
            target="_blank"
            rel="noopener noreferrer"
            title="项目 GitHub"
            aria-label="项目 GitHub"
          >
            <IconGithub />
          </a>
        </div>

        <div class="panel-body">
          <div class="row">
            <span class="label-text">界面缩放</span>
            <div class="zoom">
              <button class="step" :disabled="!settings.canZoomOut" @click="settings.zoomOut">
                <IconMinus />
              </button>
              <span class="value">{{ settings.percent }}</span>
              <button class="step" :disabled="!settings.canZoomIn" @click="settings.zoomIn">
                <IconPlus />
              </button>
              <button class="reset" @click="settings.resetZoom">重置</button>
            </div>
          </div>

          <div class="row">
            <span class="label-text">主题</span>
            <div class="segmented">
              <button
                v-for="option in THEME_OPTIONS"
                :key="option.value"
                :class="{ active: settings.theme === option.value }"
                @click="settings.theme = option.value"
              >
                <component :is="option.icon" />
                <span>{{ option.label }}</span>
              </button>
            </div>
          </div>

          <div v-if="showDesktopOptions" class="row">
            <span class="label-text">窗口风格</span>
            <div class="segmented">
              <button
                v-for="option in WINDOW_STYLE_OPTIONS"
                :key="option.value"
                :class="{ active: settings.windowStyle === option.value }"
                @click="settings.windowStyle = option.value"
              >
                <span>{{ option.label }}</span>
              </button>
            </div>
          </div>

          <div class="row">
            <span class="label-text">主题色</span>
            <div class="swatches">
              <button
                v-for="accent in ACCENT_OPTIONS"
                :key="accent.value"
                class="swatch"
                :class="{ active: settings.accent === accent.value }"
                :style="{ background: accent.color }"
                :title="accent.label"
                @click="settings.accent = accent.value"
              />
            </div>
          </div>

          <template v-if="showDesktopOptions">
            <div class="group-title">壁纸效果</div>

            <div class="row">
              <span class="label-text">模糊度</span>
              <div class="slider-row">
                <input
                  class="slider"
                  type="range"
                  min="0"
                  max="24"
                  step="1"
                  :value="blurValue"
                  :aria-valuetext="`${blurValue}px`"
                  @input="onWallpaperBlur"
                />
                <span class="slider-value">{{ blurValue }}px</span>
              </div>
            </div>

            <div class="row">
              <span class="label-text">黑白度</span>
              <div class="slider-row">
                <input
                  class="slider"
                  type="range"
                  min="0"
                  max="100"
                  step="1"
                  :value="grayscaleValue"
                  :aria-valuetext="`${grayscaleValue}%`"
                  @input="onWallpaperGrayscale"
                />
                <span class="slider-value">{{ grayscaleValue }}%</span>
              </div>
            </div>
          </template>

          <div class="row">
            <span class="label-text">点击爱心</span>
            <div class="segmented">
              <button
                :class="{ active: settings.clickHearts }"
                @click="settings.clickHearts = true"
              >
                <span>显示</span>
              </button>
              <button
                :class="{ active: !settings.clickHearts }"
                @click="settings.clickHearts = false"
              >
                <span>隐藏</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.appearance-control {
  position: relative;
}

.trigger {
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

@media (hover: hover) {
  .trigger:hover:not(.is-open) {
    color: var(--h-text-strong);
    background: var(--h-hover);
  }
}

.trigger.is-open {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

@media (hover: hover) {
  .trigger.is-open:hover {
    background: var(--h-primary-soft-hover);
  }
}

.panel {
  position: absolute;
  top: calc(100% + 0.625rem);
  right: 0;
  z-index: 9500;
  display: flex;
  flex-direction: column;
  width: 19rem;
  max-height: calc(100dvh - var(--h-taskbar) - 1.5rem);
  padding: 0.375rem;
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius-lg);
  box-shadow: var(--h-shadow);
}

/**
 * 滚动放在内层：外层负责圆角裁切，内层留出内边距，
 * 滚动条和滚动内容都不会碰到或探出面板边框。
 */
.panel-body {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 0.875rem;
  min-height: 0;
  padding: 0.625rem;
  overflow-x: hidden;
  overflow-y: auto;
  overscroll-behavior: contain;
}

.panel-title {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.08em;
}

.panel-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.375rem 0.5rem 0.125rem;
}

.panel-github {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.5rem;
  transition: all 0.15s ease;
}

.panel-github svg {
  width: 1.125rem;
  height: 1.125rem;
}

@media (hover: hover) {
  .panel-github:hover {
    color: var(--h-text-strong);
    background: var(--h-hover);
    border-color: var(--h-border);
  }
}

.row {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.label-text {
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.group-title {
  padding-top: 0.625rem;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.08em;
  border-top: 1px solid var(--h-border);
}

.slider-row {
  display: flex;
  gap: 0.625rem;
  align-items: center;
}

.slider {
  flex: 1;
  min-width: 0;
  height: 1.25rem;
  cursor: pointer;
  background: transparent;
  accent-color: var(--h-primary);
}

.slider-value {
  flex: none;
  min-width: 3rem;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  text-align: right;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.zoom {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.step,
.reset {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 1.875rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.step {
  width: 1.875rem;
}

.step:hover:not(:disabled),
.reset:hover {
  background: var(--h-hover);
}

.step:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.value {
  flex: 1;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  text-align: center;
  font-variant-numeric: tabular-nums;
}

.reset {
  padding: 0 0.75rem;
  font-size: 0.75rem;
}

.segmented {
  display: flex;
  gap: 0.25rem;
  padding: 0.1875rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.segmented button {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
  transition: all 0.15s ease;
}

.segmented button:hover {
  color: var(--h-text);
}

.segmented button.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  box-shadow: 0 0 0 1px var(--h-primary-border);
}

.swatches {
  display: flex;
  gap: 0.5rem;
}

.swatch {
  width: 1.75rem;
  height: 1.75rem;
  cursor: pointer;
  border: 2px solid transparent;
  border-radius: 50%;
  transition: transform 0.15s ease;
}

.swatch:hover {
  transform: scale(1.08);
}

.swatch.active {
  border-color: var(--h-text-strong);
  box-shadow: 0 0 0 0.1875rem var(--h-surface);
}

.panel-enter-active,
.panel-leave-active {
  transition:
    opacity 0.16s ease,
    transform 0.16s ease;
}

.panel-enter-from,
.panel-leave-to {
  opacity: 0;
  transform: translateY(-0.5rem);
}

/* 窄屏改成从顶部任务栏下方展开的抽屉 */
@media (max-width: 767px) {
  .panel {
    position: fixed;
    top: calc(var(--h-taskbar) + 0.5rem);
    right: 0.5rem;
    left: 0.5rem;
    width: auto;
    max-height: 70vh;
  }
}
</style>
