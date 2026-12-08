<script setup lang="ts">
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    values: number[];
    color?: string;
    height?: number;
  }>(),
  {
    color: 'var(--h-primary)',
    height: 28,
  },
);

const points = computed(() => {
  const values = props.values.length > 1 ? props.values : [0, 0];
  const max = Math.max(...values, 1);
  return values
    .map((value, index) => {
      const x = (index / (values.length - 1)) * 100;
      const y = 100 - (Math.max(0, value) / max) * 100;
      return `${x.toFixed(2)},${y.toFixed(2)}`;
    })
    .join(' ');
});
</script>

<template>
  <svg
    class="sparkline"
    viewBox="0 0 100 100"
    preserveAspectRatio="none"
    :style="{ height: `${height}px` }"
  >
    <polyline
      :points="points"
      fill="none"
      :stroke="color"
      stroke-width="2.5"
      vector-effect="non-scaling-stroke"
    />
  </svg>
</template>

<style scoped>
.sparkline {
  display: block;
  width: 100%;
  overflow: visible;
}
</style>
