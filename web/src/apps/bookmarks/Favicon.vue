<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue';

import { bookmarksApi, hostOf } from '@/api/bookmarks';

const props = defineProps<{
  icon: string;
  title: string;
  url: string;
  bookmarkId?: string;
  size?: string;
}>();

const MAX_RETRIES = 3;
const RETRY_DELAYS = [800, 1800, 3500];

const broken = ref(false);
const loaded = ref(false);
const useResolver = ref(!props.icon);
const retryCount = ref(0);
let retryTimer: ReturnType<typeof setTimeout> | null = null;

function clearRetry(): void {
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
}

watch([() => props.icon, () => props.bookmarkId], () => {
  clearRetry();
  broken.value = false;
  loaded.value = false;
  useResolver.value = !props.icon;
  retryCount.value = 0;
});

onBeforeUnmount(clearRetry);

const letter = computed(() => {
  const source = props.title.trim() || hostOf(props.url);
  return (source[0] ?? '?').toUpperCase();
});

const src = computed(() => {
  if (props.icon && !useResolver.value) return bookmarksApi.iconUrl(props.icon);
  if (props.bookmarkId) {
    const base = bookmarksApi.iconResolveUrl(props.bookmarkId);
    return retryCount.value > 0 ? `${base}?retry=${retryCount.value}` : base;
  }
  return '';
});

function scheduleRetry(): void {
  if (!props.bookmarkId || retryCount.value >= MAX_RETRIES) {
    broken.value = true;
    return;
  }
  const delay = RETRY_DELAYS[retryCount.value] ?? 2000;
  clearRetry();
  retryTimer = setTimeout(() => {
    retryTimer = null;
    retryCount.value += 1;
    loaded.value = false;
  }, delay);
}

function onError(): void {
  // 已有图标文件损坏时，改走按需解析接口再试一次
  if (props.icon && !useResolver.value) {
    useResolver.value = true;
    retryCount.value = 0;
    loaded.value = false;
    return;
  }
  // 懒解析首次请求会触发后台抓取并返回 404，有限重试等待结果，避免永久回退成字母
  if (useResolver.value && props.bookmarkId) {
    scheduleRetry();
    return;
  }
  broken.value = true;
}
</script>

<template>
  <span
    class="favicon"
    :class="{ 'has-image': loaded && !broken }"
    :style="size ? { '--favicon-size': size } : undefined"
  >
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
  width: var(--favicon-size, 2.25rem);
  height: var(--favicon-size, 2.25rem);
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface) 18%, white 82%);
  border: 1px solid color-mix(in oklab, var(--h-border) 70%, white 30%);
  border-radius: calc(var(--favicon-size, 2.25rem) * 0.2778);
}

.fallback {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: calc(var(--favicon-size, 2.25rem) * 0.4167);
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
