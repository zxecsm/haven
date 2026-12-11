<script setup lang="ts">
import IconListMusic from '~icons/lucide/list-music';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconX from '~icons/lucide/x';
import { nextTick, onMounted, ref, watch } from 'vue';

import { formatDuration } from '@/api/music';
import CatEmpty from '@/components/CatEmpty.vue';
import type { MusicTrack } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { musicCoverThumb } from '@/utils/musicCover';

const props = defineProps<{
  tracks: MusicTrack[];
  currentId: string;
  playing: boolean;
  editable: boolean;
}>();

const emit = defineEmits<{
  play: [track: MusicTrack];
  remove: [trackId: string];
  clear: [];
}>();

const list = ref<HTMLElement>();

function scrollToCurrent(behavior: ScrollBehavior = 'auto'): void {
  const container = list.value;
  const item = container?.querySelector<HTMLElement>('.queue-item.current');
  if (!container || !item) return;

  // offsetTop 参照的是最近的定位祖先（面板），不是滚动容器本身，
  // 直接用 rect 差值才能得到相对列表顶部的真实偏移，避免滚动过量把当前项顶出可视区。
  const offset =
    item.getBoundingClientRect().top -
    container.getBoundingClientRect().top +
    container.scrollTop;
  const center = Math.max(0, (container.clientHeight - item.clientHeight) / 2);
  const max = Math.max(0, container.scrollHeight - container.clientHeight);

  container.scrollTo({
    top: Math.min(Math.max(0, offset - center), max),
    behavior,
  });
}

onMounted(() => {
  void nextTick(() => scrollToCurrent());
});

watch(
  () => [props.currentId, props.tracks.length],
  () => {
    void nextTick(() => scrollToCurrent('smooth'));
  },
);
</script>

<template>
  <div class="queue">
    <div class="queue-head">
      <span class="queue-title"><IconListMusic /> 播放列表</span>
      <span class="queue-count">{{ tracks.length }} 首</span>
      <button
        v-if="editable && tracks.length > 0"
        class="queue-clear"
        title="清空播放列表"
        @click="emit('clear')"
      >
        清空
      </button>
    </div>

    <div ref="list" class="queue-list">
      <CatEmpty
        v-if="tracks.length === 0"
        size="xs"
        text="播放列表为空，播放一首歌后会出现在这里"
        hint="也可以从音乐库继续添加歌曲"
      />

      <div
        v-for="track in tracks"
        :key="track.id"
        class="queue-item"
        :class="{ current: track.id === currentId }"
        role="button"
        tabindex="0"
        @click="emit('play', track)"
        @keydown.enter.prevent="emit('play', track)"
      >
        <span class="queue-cover" :class="{ current: track.id === currentId }">
          <img
            v-if="track.coverUrl && !imageFailed(track.coverUrl)"
            :src="musicCoverThumb(track.coverUrl)"
            :alt="track.title"
            loading="lazy"
            @error="markImageFailed(track.coverUrl)"
          />
          <IconListMusic v-else />
          <span v-if="track.id === currentId" class="queue-state">
            <IconPause v-if="playing" />
            <IconPlay v-else />
          </span>
        </span>
        <span class="queue-info">
          <span class="queue-name">{{ track.title }}</span>
          <span class="queue-artist">{{ track.artist || '未知歌手' }}</span>
        </span>
        <span class="queue-time">{{ formatDuration(track.duration) }}</span>
        <button
          v-if="editable"
          class="queue-remove"
          title="从播放列表移除"
          @click.stop="emit('remove', track.id)"
        >
          <IconX />
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.queue {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.queue-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.25rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.queue-title {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.queue-title svg {
  color: var(--h-primary);
}

.queue-count {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.queue-clear {
  padding: 0.125rem 0.375rem;
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.queue-clear:hover {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 40%, var(--h-border));
}

.queue-list {
  flex: 1;
  min-height: 0;
  padding: 0.25rem;
  overflow-y: auto;
}

.queue-empty {
  padding: 3rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.queue-item {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: 2.75rem;
  padding: 0 0.375rem;
  cursor: pointer;
  border-radius: 0.4375rem;
}

.queue-item:hover {
  background: var(--h-hover);
}

.queue-item.current {
  background: var(--h-primary-soft);
}

.queue-cover {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

.queue-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.queue-state {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: #fff;
  pointer-events: none;
  background: color-mix(in oklab, #000 48%, transparent);
}

.queue-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.queue-name {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.queue-item.current .queue-name {
  font-weight: 600;
  color: var(--h-primary);
}

.queue-artist {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.queue-time {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.queue-remove {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  opacity: 0;
}

.queue-item:hover .queue-remove {
  opacity: 1;
}

.queue-remove:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

@media (hover: none) {
  .queue-remove {
    opacity: 1;
  }
}
</style>
