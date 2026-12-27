<script setup lang="ts">
import IconListMusic from '~icons/lucide/list-music';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconX from '~icons/lucide/x';
import { NVirtualList } from 'naive-ui';
import { computed, nextTick, onMounted, ref } from 'vue';

import { formatDuration } from '@/api/music';
import BackToTop from '@/components/BackToTop.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';
import { useSettingsStore } from '@/stores/settings';
import type { MusicTrack } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { musicCoverThumb } from '@/utils/musicCover';
import { BASE_FONT_SIZE } from '@/utils/rem';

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

const settings = useSettingsStore();
const list = ref<InstanceType<typeof NVirtualList> | null>(null);
const listContainer = useVirtualScrollContainer(list);
/** 虚拟列表行高：和原来的 2.75rem 行高一致，按界面缩放取整 */
const rowSize = computed(() => Math.round(2.75 * BASE_FONT_SIZE * settings.scale));
const queueInsetY = computed(() => Math.round(0.25 * BASE_FONT_SIZE * settings.scale));
const backToTopClearance = useBackToTopClearance(0.375);
const currentIndex = computed(() =>
  props.tracks.findIndex((track) => track.id === props.currentId),
);

function scrollToCurrent(): void {
  void nextTick(() => {
    const container = list.value?.getScrollContainer();
    const index = currentIndex.value;
    if (!container || index < 0) return;

    const size = rowSize.value;
    const offset = index * size;
    const center = Math.max(0, (container.clientHeight - size) / 2);
    const max = Math.max(0, container.scrollHeight - container.clientHeight);

    container.scrollTo({
      top: Math.min(Math.max(0, offset - center), max),
      behavior: 'auto',
    });
  });
}

// 只在切换到「播放列表」时定位正在播放的歌曲；切歌或删除其他歌曲时保持原滚动位置
onMounted(() => {
  scrollToCurrent();
});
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

    <div class="queue-list">
      <CatEmpty
        v-if="tracks.length === 0"
        size="xs"
        text="播放列表为空，播放一首歌后会出现在这里"
        hint="也可以从音乐库继续添加歌曲"
      />

      <NVirtualList
        v-else
        ref="list"
        class="queue-virtual h-vl-inset-x"
        :style="{ '--queue-row-height': `${rowSize}px` }"
        :items="tracks"
        :item-size="rowSize"
        key-field="id"
        ignore-item-resize
        :padding-top="queueInsetY"
        :padding-bottom="4 + queueInsetY + backToTopClearance"
      >
        <template #default="{ item: track }">
          <div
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
              <MarqueeText class="queue-name" mode="hover" :speed="30" :text="track.title" />
              <MarqueeText
                class="queue-artist"
                mode="hover"
                :speed="30"
                :text="track.artist || '未知歌手'"
              />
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
        </template>
      </NVirtualList>

      <BackToTop :container="listContainer" offset-right="0.375rem" offset-bottom="0.375rem" />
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
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  min-height: 0;
  /* 不留白，让虚拟列表滚动条贴到面板边缘；内容留白由列表内边距提供 */
  padding: 0;
}

.queue-list > :not(.queue-virtual):not(.h-back-to-top) {
  margin-right: 0.25rem;
  margin-bottom: 0.25rem;
  margin-left: 0.25rem;
}

.queue-virtual {
  --h-vl-padding-x: 0.25rem;
  flex: 1;
  min-height: 0;
}

.queue-empty {
  padding: 3rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.queue-item {
  box-sizing: border-box;
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: var(--queue-row-height, 2.75rem);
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
  min-width: 0;
  font-size: 0.75rem;
  color: var(--h-text);
}

.queue-item.current .queue-name {
  font-weight: 600;
  color: var(--h-primary);
}

.queue-artist {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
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
