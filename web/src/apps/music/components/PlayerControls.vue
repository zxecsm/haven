<script setup lang="ts">
import IconLoaderCircle from '~icons/lucide/loader-circle';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconSkipBack from '~icons/lucide/skip-back';
import IconSkipForward from '~icons/lucide/skip-forward';

defineProps<{
  playing: boolean;
  /** 缓冲中：网络还没攒够可播放的数据 */
  buffering?: boolean;
  canPlay: boolean;
}>();

const emit = defineEmits<{
  toggle: [];
  previous: [];
  next: [];
}>();
</script>

<template>
  <div class="controls">
    <button class="ctrl" title="上一首" @click="emit('previous')">
      <IconSkipBack />
    </button>
    <button
      class="play-btn"
      :disabled="!canPlay"
      :title="buffering ? '缓冲中…' : '播放 / 暂停'"
      @click="emit('toggle')"
    >
      <IconLoaderCircle v-if="buffering" class="spin" />
      <IconPause v-else-if="playing" />
      <IconPlay v-else />
    </button>
    <button class="ctrl" title="下一首" @click="emit('next')">
      <IconSkipForward />
    </button>
  </div>
</template>

<style scoped>
.controls {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
}

.ctrl {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
  transition:
    color 0.15s ease,
    background 0.15s ease;
}

@media (hover: hover) {
  .ctrl:hover {
    color: var(--h-text-strong);
    background: var(--h-hover);
  }
}

.play-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 3rem;
  height: 3rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 50%;
  box-shadow: 0 0.375rem 1rem color-mix(in oklab, var(--h-primary) 40%, transparent);
  transition: transform 0.12s ease;
}

.play-btn:hover:not(:disabled) {
  transform: scale(1.05);
  background: var(--h-primary-hover);
}

.play-btn:disabled {
  cursor: not-allowed;
  opacity: 0.4;
  box-shadow: none;
}

.spin {
  animation: play-spin 0.9s linear infinite;
}

@keyframes play-spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
