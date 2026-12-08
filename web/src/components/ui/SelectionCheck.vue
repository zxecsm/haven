<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import IconMinus from '~icons/lucide/minus';
import { computed, onMounted, ref, watch } from 'vue';

const props = withDefaults(
  defineProps<{
    checked: boolean;
    indeterminate?: boolean;
    disabled?: boolean;
    /** 让整个父容器都能点击，用于表格的选择列 */
    block?: boolean;
    label?: string;
  }>(),
  {
    indeterminate: false,
    disabled: false,
    block: false,
    label: '',
  },
);

const emit = defineEmits<{
  pick: [event: MouseEvent];
}>();

const input = ref<HTMLInputElement>();

const ariaChecked = computed(() =>
  props.indeterminate ? 'mixed' : props.checked ? 'true' : 'false',
);

function syncIndeterminate(): void {
  if (input.value) input.value.indeterminate = props.indeterminate;
}

watch(() => props.indeterminate, syncIndeterminate);
onMounted(syncIndeterminate);
</script>

<template>
  <label
    class="selection-check"
    :class="{
      checked,
      indeterminate,
      disabled,
      block,
    }"
    :title="label || undefined"
    @click.stop
  >
    <input
      ref="input"
      class="selection-check__input"
      type="checkbox"
      :checked="checked"
      :disabled="disabled"
      :aria-label="label || undefined"
      :aria-checked="ariaChecked"
      @click.stop="emit('pick', $event)"
      @pointerdown.stop
      @dragstart.prevent
    />
    <span class="selection-check__box" aria-hidden="true">
      <IconMinus v-if="indeterminate" class="selection-check__icon" />
      <IconCheck v-else-if="checked" class="selection-check__icon" />
    </span>
  </label>
</template>

<style scoped>
.selection-check {
  position: relative;
  display: inline-flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  cursor: pointer;
  border-radius: 0.375rem;
  transition: background-color 0.12s ease;
}

.selection-check.block {
  width: 100%;
  height: 100%;
}

.selection-check.disabled {
  cursor: not-allowed;
  opacity: 0.35;
}

.selection-check__input {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  padding: 0;
  margin: 0;
  cursor: pointer;
  opacity: 0;
}

.selection-check.disabled .selection-check__input {
  cursor: not-allowed;
}

.selection-check__box {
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
    border-color 0.12s ease,
    box-shadow 0.12s ease;
}

.selection-check__icon {
  width: 0.625rem;
  height: 0.625rem;
}

.selection-check__icon :deep(path) {
  stroke-width: 3;
}

@media (hover: hover) {
  .selection-check:hover {
    background: var(--h-hover);
  }

  .selection-check:hover .selection-check__box {
    border-color: var(--h-primary-border);
  }
}

.selection-check.checked .selection-check__box,
.selection-check.indeterminate .selection-check__box {
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: var(--h-primary);
}

@media (hover: hover) {
  .selection-check.checked:hover .selection-check__box,
  .selection-check.indeterminate:hover .selection-check__box {
    background: var(--h-primary-hover);
    border-color: var(--h-primary-hover);
  }
}

.selection-check__input:focus-visible + .selection-check__box {
  box-shadow: 0 0 0 2px var(--h-primary-soft-hover);
}
</style>
