<script setup lang="ts">
import { formatDuration } from '@/api/music';
import MusicSlider from './MusicSlider.vue';

defineProps<{
  currentTime: number;
  duration: number;
}>();

const emit = defineEmits<{
  seek: [value: number];
  'seek-start': [];
  'seek-end': [];
}>();
</script>

<template>
  <div class="progress">
    <span>{{ formatDuration(currentTime) }}</span>
    <MusicSlider
      class="progress-slider"
      :value="currentTime"
      :max="duration"
      :step="0.1"
      :disabled="duration <= 0"
      aria-label="播放进度"
      @seek-start="emit('seek-start')"
      @seek-end="emit('seek-end')"
      @update:value="emit('seek', $event)"
    />
    <span>{{ formatDuration(duration) }}</span>
  </div>
</template>

<style scoped>
.progress {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  width: 100%;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
}

.progress span {
  flex-shrink: 0;
  width: 2.25rem;
  text-align: center;
}

.progress-slider {
  flex: 1;
  min-width: 0;
}
</style>
