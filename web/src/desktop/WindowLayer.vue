<script setup lang="ts">
import { useWindowStore } from '@/stores/window';
import WindowFrame from './WindowFrame.vue';

const store = useWindowStore();
</script>

<template>
  <div class="window-layer">
    <WindowFrame v-for="win in store.windows" :key="win.id" :win="win" />
  </div>
</template>

<style scoped>
.window-layer {
  position: fixed;
  inset: 0;
  z-index: 1;
  pointer-events: none;
}

.window-layer > * {
  pointer-events: auto;
}
</style>
