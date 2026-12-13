<script setup lang="ts">
import IconChevronUp from '~icons/lucide/chevron-up';
import IconLoaderCircle from '~icons/lucide/loader-circle';
import IconMusic from '~icons/lucide/music';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconSkipForward from '~icons/lucide/skip-forward';
import { computed } from 'vue';

import MarqueeText from '@/components/ui/MarqueeText.vue';
import type { MusicTrack } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { musicCoverThumb } from '@/utils/musicCover';

const props = defineProps<{
  track: MusicTrack | null;
  playing: boolean;
  buffering: boolean;
  currentTime: number;
  duration: number;
  expanded: boolean;
  isActiveDevice: boolean;
  remoteDevice: string;
  remotePlaying: boolean;
  remoteControllingName: string;
}>();

const emit = defineEmits<{
  expand: [];
  toggle: [];
  next: [];
}>();

const percent = computed(() => {
  if (props.duration <= 0) return 0;
  return Math.min(100, Math.max(0, (props.currentTime / props.duration) * 100));
});

const subtitle = computed(() => {
  if (!props.track) return '从音乐库选择一首歌开始播放';
  if (props.remoteControllingName) {
    return `远程控制 · ${props.remoteControllingName}`;
  }
  if (!props.isActiveDevice) {
    return `同步自 ${props.remoteDevice || '其他设备'} · ${props.remotePlaying ? '正在播放' : '已暂停'}`;
  }
  return [props.track.artist, props.track.album].filter(Boolean).join(' · ') || '未知歌手';
});

const toggleTitle = computed(() => {
  if (!props.isActiveDevice) return '在此设备播放';
  if (props.buffering) return '缓冲中…';
  return props.playing ? '暂停' : '播放';
});
</script>

<template>
  <footer
    class="player-bar"
    :class="{ empty: !track, expanded, remote: !isActiveDevice && track }"
    role="button"
    tabindex="0"
    :aria-label="expanded ? '收起播放器' : track ? `展开播放器：${track.title}` : '展开播放器'"
    @click="emit('expand')"
    @keydown.enter.prevent="emit('expand')"
  >
    <div class="bar-line">
      <span :style="{ width: `${percent}%` }" />
    </div>

    <div class="bar-cover">
      <img
        v-if="track?.coverUrl && !imageFailed(track.coverUrl)"
        :src="musicCoverThumb(track.coverUrl)"
        :alt="track.title"
        @error="markImageFailed(track.coverUrl)"
      />
      <IconMusic v-else />
    </div>

    <div class="bar-info">
      <MarqueeText class="bar-title" mode="always" :speed="30" :text="track?.title ?? '音乐'" />
      <MarqueeText class="bar-sub" mode="always" :speed="30" :text="subtitle" />
    </div>

    <div class="bar-actions">
      <button class="bar-btn" :disabled="!track" :title="toggleTitle" @click.stop="emit('toggle')">
        <IconLoaderCircle v-if="buffering && isActiveDevice" class="spin" />
        <IconPause v-else-if="playing" />
        <IconPlay v-else />
      </button>
      <button class="bar-btn" :disabled="!track" title="下一首" @click.stop="emit('next')">
        <IconSkipForward />
      </button>
      <button
        class="bar-btn chevron"
        :class="{ open: expanded }"
        :title="expanded ? '收起播放器' : '展开播放器'"
        @click.stop="emit('expand')"
      >
        <IconChevronUp />
      </button>
    </div>
  </footer>
</template>

<style scoped>
.player-bar {
  position: relative;
  z-index: 12;
  display: flex;
  flex-shrink: 0;
  gap: 0.625rem;
  align-items: center;
  height: var(--player-bar);
  padding: 0 0.75rem;
  cursor: pointer;
  background: color-mix(in oklab, var(--h-surface) 92%, transparent);
  border-top: 1px solid var(--h-border);
  backdrop-filter: blur(1rem);
}

.bar-line {
  position: absolute;
  top: 0;
  right: 0;
  left: 0;
  height: 2px;
  overflow: hidden;
  background: var(--h-border);
}

.bar-line span {
  display: block;
  height: 100%;
  background: var(--h-primary);
  transition: width 0.15s linear;
}

.bar-cover {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  overflow: hidden;
  font-size: 1rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.4375rem;
}

.bar-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.bar-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.bar-title {
  overflow: hidden;
  font-size: 0.8125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.bar-sub {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.player-bar.empty .bar-title {
  color: var(--h-text-dim);
}

.player-bar.remote .bar-sub {
  color: var(--h-primary);
}

.bar-actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
}

.bar-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.bar-btn:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.bar-btn:disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.spin {
  animation: bar-spin 0.9s linear infinite;
}

@keyframes bar-spin {
  to {
    transform: rotate(360deg);
  }
}

.chevron svg {
  transition: transform 0.2s ease;
}

.chevron.open svg {
  transform: rotate(180deg);
}

@media (max-width: 767px) {
  .player-bar {
    padding: 0 0.5rem;
  }
}
</style>
