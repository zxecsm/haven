<script setup lang="ts">
import IconVolume1 from '~icons/lucide/volume-1';
import IconVolume2 from '~icons/lucide/volume-2';
import IconVolumeX from '~icons/lucide/volume-x';
import { computed, ref, watch } from 'vue';
import MusicSlider from './MusicSlider.vue';

const props = defineProps<{ volume: number }>();

const emit = defineEmits<{
  'update:volume': [value: number];
}>();

const lastAudible = ref(props.volume > 0 ? props.volume : 0.8);
const icon = computed(() => {
  if (props.volume <= 0) return IconVolumeX;
  if (props.volume < 0.5) return IconVolume1;
  return IconVolume2;
});

watch(
  () => props.volume,
  (value) => {
    if (value > 0) lastAudible.value = value;
  },
);

function toggleMute(): void {
  emit('update:volume', props.volume > 0 ? 0 : lastAudible.value);
}
</script>

<template>
  <div class="volume">
    <button class="volume-btn" :title="volume > 0 ? '静音' : '取消静音'" @click="toggleMute">
      <component :is="icon" />
    </button>
    <MusicSlider
      class="volume-slider"
      :value="volume"
      :max="1"
      :step="0.01"
      aria-label="音量"
      @update:value="emit('update:volume', $event)"
    />
    <span class="volume-value">{{ Math.round(volume * 100) }}%</span>
  </div>
</template>

<style scoped>
.volume {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
}

.volume-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.volume-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.volume-slider {
  flex: 1;
  width: 6rem;
  min-width: 4rem;
}

.volume-value {
  flex-shrink: 0;
  width: 2.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: right;
  font-variant-numeric: tabular-nums;
}
</style>
