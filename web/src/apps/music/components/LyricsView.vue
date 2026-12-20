<script setup lang="ts">
import { useDebounceFn, useEventListener, useResizeObserver } from '@vueuse/core';
import { computed, nextTick, onMounted, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';

const props = defineProps<{
  lines: Array<{ time: number; text: string; translation: string }>;
  currentTime: number;
  align?: 'left' | 'center' | 'right';
  showTranslation?: boolean;
  emptyText?: string;
  emptyHint?: string;
}>();

const emit = defineEmits<{
  seek: [value: number];
}>();

const root = ref<HTMLElement>();
const active = computed(() => props.lines.findLastIndex((line) => line.time <= props.currentTime));

function scrollToActive(behavior: ScrollBehavior = 'smooth'): void {
  const container = root.value;
  const line = container?.querySelector<HTMLElement>('.lyric.active');
  if (!container || !line) return;

  container.scrollTo({
    top: line.offsetTop - container.clientHeight / 2 + line.clientHeight / 2,
    behavior,
  });
}

const reposition = useDebounceFn(() => {
  void nextTick(() => scrollToActive('auto'));
}, 60);

useResizeObserver(root, () => reposition());
useEventListener(window, 'resize', () => reposition());

watch(
  () => active.value,
  () => {
    void nextTick(() => scrollToActive());
  },
);

watch(
  () => props.lines,
  () => {
    void nextTick(() => scrollToActive('auto'));
  },
);

watch(
  () => props.showTranslation,
  () => reposition(),
);

onMounted(() => {
  void nextTick(() => scrollToActive('auto'));
});
</script>

<template>
  <div ref="root" class="lyrics-view" :class="`align-${align ?? 'center'}`">
    <CatEmpty
      v-if="lines.length === 0"
      size="xs"
      :text="emptyText ?? '这首歌还没有歌词'"
      :hint="emptyHint ?? ''"
    />
    <template v-else>
      <p
        v-for="(line, index) in lines"
        :key="`${line.time}-${index}`"
        class="lyric"
        :class="{ active: index === active }"
        @click="emit('seek', line.time)"
      >
        <span class="lyric-text">{{ line.text }}</span>
        <span v-if="showTranslation && line.translation" class="lyric-translation">
          {{ line.translation }}
        </span>
      </p>
    </template>
  </div>
</template>

<style scoped>
.lyrics-view {
  position: relative;
  height: 100%;
  min-height: 0;
  padding: 2rem 1.25rem;
  overflow-y: auto;
  font-size: 0.875rem;
  line-height: 2;
  color: var(--h-text-dim);
  text-align: center;
  mask-image: linear-gradient(to bottom, transparent, #000 12%, #000 88%, transparent);
}

.lyrics-view.align-left {
  text-align: left;
}

.lyrics-view.align-right {
  text-align: right;
}

.lyric {
  display: flex;
  flex-direction: column;
  gap: 0.0625rem;
  margin: 0.125rem 0;
  cursor: pointer;
  transition:
    color 0.15s ease,
    transform 0.15s ease,
    opacity 0.15s ease;
}

.lyric:hover {
  color: var(--h-text);
}

.lyric-text {
  transition: inherit;
}

.lyric-translation {
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--h-text-dim);
  opacity: 0.8;
  transition: inherit;
}

/* 只高亮原文，翻译保持辅助文字样式 */
.lyric.active .lyric-text {
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-primary);
}

.lyrics-empty {
  padding: 3rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

@media (max-width: 767px) {
  .lyrics-view {
    padding: 1.25rem 0.75rem;
    font-size: 0.8125rem;
  }

  .lyric.active .lyric-text {
    font-size: 0.9375rem;
  }
}
</style>
