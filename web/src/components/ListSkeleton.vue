<script setup lang="ts">
withDefaults(
  defineProps<{
    variant?: 'grid' | 'list' | 'text';
    count?: number;
  }>(),
  {
    variant: 'list',
    count: 8,
  },
);
</script>

<template>
  <div class="list-skeleton" :class="variant" aria-hidden="true">
    <div v-for="index in count" :key="index" class="skeleton-item">
      <template v-if="variant === 'grid'">
        <span class="skeleton-block" />
        <span class="skeleton-line w-70" />
        <span class="skeleton-line w-45" />
      </template>
      <template v-else>
        <span v-if="variant === 'list'" class="skeleton-avatar" />
        <span class="skeleton-lines">
          <span class="skeleton-line w-55" />
          <span class="skeleton-line w-35" />
        </span>
      </template>
    </div>
  </div>
</template>

<style scoped>
.list-skeleton {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  width: 100%;
}

.list-skeleton.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(11rem, 1fr));
  gap: 0.75rem;
}

.skeleton-item {
  display: flex;
  gap: 0.625rem;
  align-items: center;
  padding: 0.5rem;
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface-2) 72%, transparent);
  border: 1px solid color-mix(in oklab, var(--h-border) 60%, transparent);
  border-radius: 0.5rem;
}

.list-skeleton.grid .skeleton-item {
  flex-direction: column;
  align-items: stretch;
  padding: 0.375rem;
  border-radius: 0.75rem;
}

.skeleton-avatar {
  flex-shrink: 0;
  width: 2.25rem;
  height: 2.25rem;
  border-radius: 0.5rem;
}

.skeleton-block {
  width: 100%;
  aspect-ratio: 16 / 10;
  border-radius: 0.5rem;
}

.skeleton-lines {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  min-width: 0;
}

.skeleton-line {
  height: 0.5rem;
  border-radius: 999rem;
}

.skeleton-item + .skeleton-item {
  margin-top: 0;
}

.list-skeleton.grid .skeleton-line {
  margin: 0 0.25rem;
}

.w-70 {
  width: 70%;
}

.w-55 {
  width: 55%;
}

.w-45 {
  width: 45%;
}

.w-35 {
  width: 35%;
}

.skeleton-avatar,
.skeleton-block,
.skeleton-line {
  position: relative;
  background: color-mix(in oklab, var(--h-text-dim) 12%, transparent);
}

.list-skeleton.grid .skeleton-item:first-child,
.list-skeleton.grid .skeleton-item:last-child {
  /* 保持网格两侧留白一致 */
  margin-top: 0;
}
</style>
