<script setup lang="ts">
import IconMusic from '~icons/lucide/music';
import { storeToRefs } from 'pinia';
import { computed, watch } from 'vue';

import { useTrackHudStore } from '@/stores/trackHud';
import { useVolumeHudStore } from '@/stores/volumeHud';
import { effectiveZ, useWindowStore } from '@/stores/window';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { musicCoverThumb } from '@/utils/musicCover';

const hud = useTrackHudStore();
const volumeHud = useVolumeHudStore();
const windows = useWindowStore();
const { visible, track } = storeToRefs(hud);
const { visible: volumeVisible } = storeToRefs(volumeHud);

const coverSrc = computed(() => {
  const url = track.value?.coverUrl;
  return url ? musicCoverThumb(url) : '';
});

const showCover = computed(() => {
  const url = track.value?.coverUrl;
  return Boolean(url && coverSrc.value && !imageFailed(url));
});

const artist = computed(() => track.value?.artist || '未知歌手');

/** 音乐窗口回到最前时立即收起提示，避免和播放器内容重复 */
const musicWindowOnTop = computed(() => {
  const musicWin = windows.windows.find((item) => item.app === 'music');
  if (!musicWin || musicWin.minimized) return false;
  const musicZ = effectiveZ(musicWin);
  return !windows.windows.some(
    (item) => item.id !== musicWin.id && !item.minimized && effectiveZ(item) > musicZ,
  );
});

watch(musicWindowOnTop, (onTop) => {
  if (onTop && visible.value) hud.hide();
});
</script>

<template>
  <Teleport to="body">
    <Transition name="h-track-hud">
      <div
        v-if="visible && track"
        class="h-track-hud"
        :class="{ 'is-pushed': volumeVisible }"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        <div class="h-track-hud__cover">
          <img
            v-if="showCover"
            :src="coverSrc"
            :alt="track.title"
            @error="markImageFailed(track.coverUrl)"
          />
          <IconMusic v-else aria-hidden="true" />
        </div>
        <div class="h-track-hud__body">
          <span class="h-track-hud__label">正在播放</span>
          <strong class="h-track-hud__title">{{ track.title }}</strong>
          <span class="h-track-hud__artist">{{ artist }}</span>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.h-track-hud {
  position: fixed;
  top: clamp(5rem, 14vh, 8rem);
  left: 50%;
  z-index: 9700;
  display: flex;
  gap: 0.75rem;
  align-items: center;
  width: min(23rem, calc(100vw - 2rem));
  padding: 0.7rem 0.875rem 0.7rem 0.7rem;
  pointer-events: none;
  background: color-mix(in oklab, var(--h-panel) 92%, var(--h-surface));
  border: 1px solid var(--h-border-strong);
  border-radius: 1rem;
  box-shadow: var(--h-shadow);
  backdrop-filter: blur(1rem) saturate(1.2);
  transform: translate(-50%, 0);
  transition: top 0.18s ease;
}

/* 与音量 HUD 同时出现时向下错开，避免互相遮挡 */
.h-track-hud.is-pushed {
  top: calc(clamp(5rem, 14vh, 8rem) + 4.25rem);
}

.h-track-hud__cover {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 2.75rem;
  height: 2.75rem;
  overflow: hidden;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.75rem;
}

.h-track-hud__cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.h-track-hud__cover svg {
  width: 1.25rem;
  height: 1.25rem;
}

.h-track-hud__body {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.h-track-hud__label {
  font-size: 0.6875rem;
  font-weight: 600;
  line-height: 1.1;
  color: var(--h-text-dim);
  letter-spacing: 0.04em;
}

.h-track-hud__title {
  overflow: hidden;
  font-size: 0.9375rem;
  font-weight: 700;
  line-height: 1.25;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.h-track-hud__artist {
  overflow: hidden;
  font-size: 0.75rem;
  line-height: 1.2;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.h-track-hud-enter-active,
.h-track-hud-leave-active {
  transition:
    opacity 0.18s ease,
    transform 0.22s cubic-bezier(0.22, 1, 0.36, 1);
}

.h-track-hud-enter-from,
.h-track-hud-leave-to {
  opacity: 0;
  transform: translate(-50%, -0.625rem) scale(0.96);
}

.h-track-hud-enter-to,
.h-track-hud-leave-from {
  transform: translate(-50%, 0) scale(1);
}

@media (prefers-reduced-motion: reduce) {
  .h-track-hud,
  .h-track-hud-enter-active,
  .h-track-hud-leave-active {
    transition: opacity 0.01s linear;
  }

  .h-track-hud-enter-from,
  .h-track-hud-leave-to {
    transform: translate(-50%, 0);
  }
}
</style>
