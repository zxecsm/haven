<script setup lang="ts">
import { computed, ref, watch } from 'vue';

import { bookmarksApi, hostOf } from '@/api/bookmarks';

const props = defineProps<{
  icon: string;
  title: string;
  url: string;
  bookmarkId?: string;
}>();

const broken = ref(false);
const loaded = ref(false);
const useResolver = ref(!props.icon);

watch([() => props.icon, () => props.bookmarkId], () => {
  broken.value = false;
  loaded.value = false;
  useResolver.value = !props.icon;
});

const letter = computed(() => {
  const source = props.title.trim() || hostOf(props.url);
  return (source[0] ?? '?').toUpperCase();
});

const src = computed(() => {
  if (props.icon && !useResolver.value) return bookmarksApi.iconUrl(props.icon);
  if (props.bookmarkId) return bookmarksApi.iconResolveUrl(props.bookmarkId);
  return '';
});

function onError(): void {
  // 已有图标文件损坏时，改走按需解析接口再试一次
  if (props.icon && !useResolver.value) {
    useResolver.value = true;
    loaded.value = false;
    return;
  }
  broken.value = true;
}
</script>

<template>
  <span class="favicon" :class="{ 'has-image': loaded && !broken }">
    <span class="fallback" aria-hidden="true">{{ letter }}</span>
    <img
      v-if="src && !broken"
      :src="src"
      :alt="title"
      loading="lazy"
      decoding="async"
      referrerpolicy="no-referrer"
      @load="loaded = true"
      @error="onError"
    />
  </span>
</template>

<style scoped>
.favicon {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface) 18%, white 82%);
  border: 1px solid color-mix(in oklab, var(--h-border) 70%, white 30%);
  border-radius: 0.625rem;
}

.fallback {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 0.9375rem;
  font-weight: 600;
  color: var(--h-primary);
  transition: opacity 0.15s ease;
}

.favicon.has-image .fallback {
  opacity: 0;
}

img {
  position: relative;
  z-index: 1;
  width: 68%;
  height: 68%;
  object-fit: contain;
  opacity: 0;
  transition: opacity 0.15s ease;
}

.favicon.has-image img {
  opacity: 1;
}
</style>
