<script setup lang="ts">
import IconX from '~icons/lucide/x';
import { NButton } from 'naive-ui';

withDefaults(
  defineProps<{
    count: number;
    unit?: string;
    countText?: string;
    allSelected?: boolean;
    showSelectAll?: boolean;
  }>(),
  {
    unit: '项',
    countText: '',
    allSelected: false,
    showSelectAll: true,
  },
);

defineEmits<{
  toggleAll: [];
  clear: [];
}>();
</script>

<template>
  <div class="selection-bar">
    <span class="selection-count">{{ countText || `已选 ${count} ${unit}` }}</span>
    <NButton v-if="showSelectAll" text type="primary" size="small" @click="$emit('toggleAll')">
      {{ allSelected ? '取消全选' : '全选' }}
    </NButton>
    <span class="selection-sep" />
    <div class="selection-actions">
      <slot />
    </div>
    <NButton
      class="selection-clear h-icon-btn"
      quaternary
      size="small"
      title="取消选择"
      aria-label="取消选择"
      @click="$emit('clear')"
    >
      <template #icon><IconX /></template>
    </NButton>
  </div>
</template>

<style scoped>
.selection-bar {
  position: relative;
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  min-height: 2.25rem;
  padding: 0.25rem 2.25rem 0.25rem 0.625rem;
  background: color-mix(in oklab, var(--h-primary-soft) 70%, var(--h-surface));
  border: 1px solid var(--h-primary-border);
  border-radius: 0.5rem;
}

.selection-count {
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
}

.selection-sep {
  width: 1px;
  height: 1rem;
  background: var(--h-border);
}

.selection-actions {
  display: flex;
  flex: 1 1 12rem;
  flex-wrap: wrap;
  gap: 0.25rem;
  align-items: center;
  min-width: 0;
}

.selection-actions > :deep(*) {
  box-sizing: border-box;
  max-width: 100%;
}

.selection-clear {
  position: absolute;
  top: 0.25rem;
  right: 0.375rem;
}
</style>
