<script setup lang="ts">
import HavenLogo from '@/components/HavenLogo.vue';

withDefaults(
  defineProps<{
    text?: string;
    hint?: string;
    size?: 'xs' | 'sm' | 'md';
  }>(),
  {
    text: '',
    hint: '',
    size: 'md',
  },
);
</script>

<template>
  <div class="cat-empty" :class="size">
    <HavenLogo class="cat" />
    <p v-if="text" class="cat-text">{{ text }}</p>
    <p v-if="hint" class="cat-hint">{{ hint }}</p>
    <div v-if="$slots.default" class="cat-actions"><slot /></div>
  </div>
</template>

<style scoped>
.cat-empty {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  width: 100%;
  padding: 1.75rem 1rem;
  color: var(--h-text-dim);
  text-align: center;
}

.cat {
  width: 4.5rem;
  height: auto;
  margin-bottom: 0.375rem;
  user-select: none;
  -webkit-user-drag: none;
  filter: drop-shadow(0 0.35rem 1rem color-mix(in oklab, var(--h-primary) 14%, transparent));
}

.cat-text {
  margin: 0;
  font-size: 0.8125rem;
  line-height: 1.5;
  color: var(--h-text);
}

.cat-hint {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.cat-actions {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  margin-top: 0.5rem;
}

.cat-empty.sm {
  gap: 0.125rem;
  padding: 1rem 0.75rem;
}

.cat-empty.sm .cat {
  width: 3rem;
  margin-bottom: 0.25rem;
}

.cat-empty.sm .cat-text {
  font-size: 0.75rem;
}

.cat-empty.sm .cat-hint {
  font-size: 0.625rem;
}

.cat-empty.xs {
  gap: 0.125rem;
  padding: 0.5rem 0.5rem;
}

.cat-empty.xs .cat {
  width: 2rem;
  margin-bottom: 0.125rem;
}

.cat-empty.xs .cat-text {
  font-size: 0.6875rem;
}

.cat-empty.xs .cat-hint {
  font-size: 0.5625rem;
}
</style>
