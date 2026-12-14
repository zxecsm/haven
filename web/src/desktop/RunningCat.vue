<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue';

const cat = ref<HTMLElement>();
let hideTimer: ReturnType<typeof setTimeout> | null = null;
let nextTimer: ReturnType<typeof setTimeout> | null = null;

const FIRST_DELAY_MIN = 10_000;
const FIRST_DELAY_MAX = 20_000;
const NEXT_DELAY_MIN = 30_000;
const NEXT_DELAY_MAX = 120_000;

function randomDelay(min: number, max: number): number {
  return min + Math.random() * (max - min);
}

function start(): void {
  const element = cat.value;
  if (!element) return;

  element.classList.remove('running');
  element.style.display = 'block';
  element.style.left = 'calc(var(--cat-width) * -1)';
  void element.offsetWidth;

  const speed = element.offsetWidth * 2;
  const duration = window.innerWidth / speed;
  element.style.setProperty('--cat-duration', `${duration}s`);
  element.classList.add('running');

  hideTimer = setTimeout(() => {
    element.classList.remove('running');
    element.style.display = 'none';
    nextTimer = setTimeout(start, randomDelay(NEXT_DELAY_MIN, NEXT_DELAY_MAX));
  }, duration * 1000);
}

onMounted(() => {
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  nextTimer = setTimeout(start, randomDelay(FIRST_DELAY_MIN, FIRST_DELAY_MAX));
});

onBeforeUnmount(() => {
  if (hideTimer) clearTimeout(hideTimer);
  if (nextTimer) clearTimeout(nextTimer);
});
</script>

<template>
  <div ref="cat" class="running-cat" aria-hidden="true" />
</template>

<style scoped>
.running-cat {
  --cat-width: 2.5rem;
  --cat-height: 1.6667rem;

  position: fixed;
  bottom: 0;
  left: calc(var(--cat-width) * -1);
  z-index: 1;
  display: none;
  width: var(--cat-width);
  height: var(--cat-height);
  pointer-events: none;
  background-image: url('../assets/images/cat.png');
  background-repeat: repeat-x;
  background-size: calc(var(--cat-width) * 5) var(--cat-height);
}

.running-cat.running {
  display: block;
  animation:
    cat-run 0.6s steps(5) infinite,
    cat-move var(--cat-duration, 12s) linear forwards;
}

@keyframes cat-run {
  from {
    background-position: 0 0;
  }

  to {
    background-position: calc(var(--cat-width) * -5) 0;
  }
}

@keyframes cat-move {
  0% {
    left: calc(var(--cat-width) * -1);
  }

  100% {
    left: 100%;
  }
}
</style>

<style>
html[data-wallpaper-tone='dark'] .running-cat {
  filter: invert(1);
}
</style>
