<script setup lang="ts">
import IconVolume1 from '~icons/lucide/volume-1';
import IconVolume2 from '~icons/lucide/volume-2';
import IconVolumeX from '~icons/lucide/volume-x';
import { storeToRefs } from 'pinia';
import { computed } from 'vue';

import { useVolumeHudStore } from '@/stores/volumeHud';

const hud = useVolumeHudStore();
const { visible, volume } = storeToRefs(hud);

const percent = computed(() => Math.round(volume.value * 100));
const muted = computed(() => percent.value === 0);
const icon = computed(() => {
  if (muted.value) return IconVolumeX;
  if (volume.value < 0.5) return IconVolume1;
  return IconVolume2;
});
</script>

<template>
  <Teleport to="body">
    <Transition name="h-volume-hud">
      <div
        v-if="visible"
        class="h-volume-hud"
        :class="{ muted }"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        <span class="h-volume-hud__icon" aria-hidden="true">
          <component :is="icon" />
        </span>
        <div class="h-volume-hud__body">
          <div class="h-volume-hud__meta">
            <span class="h-volume-hud__label">{{ muted ? '已静音' : '音量' }}</span>
            <strong class="h-volume-hud__value">{{ percent }}%</strong>
          </div>
          <div class="h-volume-hud__track" aria-hidden="true">
            <div class="h-volume-hud__fill" :style="{ width: `${percent}%` }" />
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.h-volume-hud {
  position: fixed;
  top: clamp(5rem, 14vh, 8rem);
  left: 50%;
  z-index: 9700;
  display: flex;
  gap: 0.75rem;
  align-items: center;
  width: min(19rem, calc(100vw - 2rem));
  padding: 0.75rem 0.875rem;
  pointer-events: none;
  background: color-mix(in oklab, var(--h-panel) 92%, var(--h-surface));
  border: 1px solid var(--h-border-strong);
  border-radius: 1rem;
  box-shadow: var(--h-shadow);
  backdrop-filter: blur(1rem) saturate(1.2);
}

.h-volume-hud__icon {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.h-volume-hud.muted .h-volume-hud__icon {
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-color: var(--h-border);
}

.h-volume-hud__icon svg {
  width: 1.125rem;
  height: 1.125rem;
}

.h-volume-hud__body {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
}

.h-volume-hud__meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  line-height: 1.1;
}

.h-volume-hud__label {
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.04em;
}

.h-volume-hud__value {
  font-size: 0.875rem;
  font-weight: 700;
  color: var(--h-text-strong);
  font-variant-numeric: tabular-nums;
}

.h-volume-hud__track {
  height: 0.3125rem;
  overflow: hidden;
  background: var(--h-surface-2);
  border-radius: 999px;
}

.h-volume-hud__fill {
  height: 100%;
  background: var(--h-primary);
  border-radius: inherit;
  box-shadow: 0 0 0.5rem color-mix(in oklab, var(--h-primary) 55%, transparent);
  transition: width 0.12s linear;
}

.h-volume-hud.muted .h-volume-hud__fill {
  background: var(--h-text-dim);
  box-shadow: none;
}

.h-volume-hud-enter-active,
.h-volume-hud-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.22s cubic-bezier(0.22, 1, 0.36, 1);
}

.h-volume-hud-enter-from,
.h-volume-hud-leave-to {
  opacity: 0;
  transform: translate(-50%, -0.625rem) scale(0.96);
}

.h-volume-hud-enter-to,
.h-volume-hud-leave-from {
  transform: translate(-50%, 0) scale(1);
}

/* 进入/离开都从屏幕中轴定位，避免 Transition 重置 transform 时横向跳动 */
.h-volume-hud {
  transform: translate(-50%, 0);
}

@media (prefers-reduced-motion: reduce) {
  .h-volume-hud,
  .h-volume-hud-enter-active,
  .h-volume-hud-leave-active,
  .h-volume-hud__fill {
    transition: opacity 0.01s linear;
  }

  .h-volume-hud-enter-from,
  .h-volume-hud-leave-to {
    transform: translate(-50%, 0);
  }
}
</style>
