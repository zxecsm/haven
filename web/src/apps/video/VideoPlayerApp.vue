<script setup lang="ts">
import { ref } from 'vue';
import IconDownload from '~icons/lucide/download';

const props = defineProps<{
  src: string;
  title?: string;
  poster?: string;
  downloadUrl?: string;
}>();

const failed = ref(false);
</script>

<template>
  <div class="video-app">
    <div v-if="failed" class="video-fallback">
      <p>这个视频无法在浏览器里直接播放。</p>
      <a v-if="downloadUrl || src" class="video-download" :href="downloadUrl || src" download>
        <IconDownload />
        下载原视频
      </a>
    </div>
    <video
      v-else
      :src="src"
      :poster="poster"
      :title="title"
      controls
      autoplay
      playsinline
      @error="failed = true"
    />
    <div v-if="title && !failed" class="video-title">{{ title }}</div>
  </div>
</template>

<style scoped>
.video-app {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  overflow: hidden;
  background: #000;
}

video {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #000;
}

.video-title {
  position: absolute;
  top: 0;
  right: 0;
  left: 0;
  padding: 0.5rem 0.75rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: rgba(255, 255, 255, 0.82);
  text-overflow: ellipsis;
  white-space: nowrap;
  pointer-events: none;
  background: linear-gradient(rgba(0, 0, 0, 0.55), transparent);
}

.video-fallback {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  align-items: center;
  font-size: 0.8125rem;
  color: rgba(255, 255, 255, 0.75);
}

.video-download {
  display: inline-flex;
  gap: 0.375rem;
  align-items: center;
  padding: 0.375rem 0.75rem;
  color: var(--h-on-primary);
  text-decoration: none;
  background: var(--h-primary);
  border-radius: 0.5rem;
}
</style>
