<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import { NButton } from 'naive-ui';
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    allSelected?: boolean;
    disabled?: boolean;
    /** 未全选时的提示文案，例如「全选已加载」「全选本页」 */
    selectTitle?: string;
  }>(),
  {
    allSelected: false,
    disabled: false,
    selectTitle: '全选',
  },
);

const emit = defineEmits<{
  toggle: [];
}>();

const title = computed(() => (props.allSelected ? '取消全选' : props.selectTitle));
</script>

<template>
  <NButton
    class="select-all-btn h-icon-btn"
    :class="{ 'is-checked': allSelected }"
    quaternary
    size="small"
    :disabled="disabled"
    :title="title"
    :aria-label="title"
    :aria-pressed="allSelected"
    @click="emit('toggle')"
  >
    <span class="select-all-box" aria-hidden="true">
      <IconCheck v-if="allSelected" class="select-all-box__icon" />
    </span>
  </NButton>
</template>

<style scoped>
.select-all-box {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1rem;
  height: 1rem;
  color: transparent;
  background: transparent;
  border: 1px solid var(--h-border-strong);
  border-radius: 0.3125rem;
  transition:
    color 0.12s ease,
    background 0.12s ease,
    border-color 0.12s ease;
}

.select-all-btn .select-all-box__icon {
  width: 0.625rem !important;
  height: 0.625rem !important;
  stroke-width: 3;
}

.select-all-btn :deep(.n-button__content) {
  display: flex;
  align-items: center;
  justify-content: center;
}

.select-all-btn.is-checked .select-all-box {
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: var(--h-primary);
}

@media (hover: hover) {
  .select-all-btn:hover:not(:disabled) .select-all-box {
    border-color: var(--h-primary-border);
  }

  .select-all-btn.is-checked:hover:not(:disabled) .select-all-box {
    background: var(--h-primary-hover);
    border-color: var(--h-primary-hover);
  }
}
</style>
