<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue';

const props = defineProps<{ value: string }>();

const display = ref(props.value);
const incoming = ref(props.value);
const animating = ref(false);
let timer: ReturnType<typeof setTimeout> | null = null;

watch(
  () => props.value,
  (value) => {
    if (value === display.value && !animating.value) return;
    if (timer) clearTimeout(timer);

    incoming.value = value;
    animating.value = true;

    timer = setTimeout(() => {
      display.value = value;
      incoming.value = value;
      animating.value = false;
      timer = null;
    }, 500);
  },
);

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer);
});
</script>

<template>
  <span class="scroll-digit" :class="{ animating }">
    <span class="digit old">{{ display }}</span>
    <span class="digit new">{{ incoming }}</span>
  </span>
</template>

<style scoped>
.scroll-digit {
  position: relative;
  display: inline-block;
  width: 1ch;
  height: 1em;
  overflow: hidden;
  vertical-align: top;
}

.digit {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  will-change: transform;
}

.digit.new {
  transform: translateY(100%);
}

.scroll-digit.animating .digit.old {
  animation: digit-out 0.5s ease-in-out both;
}

.scroll-digit.animating .digit.new {
  animation: digit-in 0.5s ease-in-out both;
}

@keyframes digit-out {
  from {
    transform: translateY(0);
  }

  to {
    transform: translateY(-100%);
  }
}

@keyframes digit-in {
  from {
    transform: translateY(100%);
  }

  to {
    transform: translateY(0);
  }
}

@media (prefers-reduced-motion: reduce) {
  .scroll-digit.animating .digit.old,
  .scroll-digit.animating .digit.new {
    animation-duration: 0.01s;
  }
}
</style>
