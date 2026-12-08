<script setup lang="ts">
import IconChevronDown from '~icons/lucide/chevron-down';
import IconChevronUp from '~icons/lucide/chevron-up';
import IconX from '~icons/lucide/x';
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue';

import SearchInput from '@/components/SearchInput.vue';

const props = withDefaults(
  defineProps<{
    modelValue: string;
    total: number;
    current: number;
    caseSensitive: boolean;
    placeholder?: string;
  }>(),
  { placeholder: '搜索…' },
);

const emit = defineEmits<{
  'update:modelValue': [value: string];
  'update:caseSensitive': [value: boolean];
  next: [];
  prev: [];
  close: [];
}>();

const searchInput = ref<{ focus: () => void; select: () => void }>();

onMounted(() => {
  void nextTick(() => {
    searchInput.value?.focus();
    searchInput.value?.select();
  });
  window.addEventListener('keydown', onWindowKeydown);
});

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown);
});

function onWindowKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
  }
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Enter') {
    event.preventDefault();
    if (event.shiftKey) emit('prev');
    else emit('next');
  } else if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
  }
}

function toggleCase(): void {
  emit('update:caseSensitive', !props.caseSensitive);
}
</script>

<template>
  <SearchInput
    ref="searchInput"
    class="editor-search"
    :model-value="modelValue"
    :placeholder="placeholder"
    :show-button="false"
    :clearable="false"
    :submit-on-enter="false"
    size="medium"
    @update:model-value="emit('update:modelValue', $event)"
    @keydown="onKeydown"
  >
    <template #suffix>
      <span class="count">{{
        total > 0 ? `${current >= 0 ? current + 1 : '–'} / ${total}` : '0 / 0'
      }}</span>

      <button
        class="icon case"
        :class="{ on: caseSensitive }"
        title="区分大小写"
        @click="toggleCase"
      >
        Aa
      </button>
      <button class="icon" title="上一个 (Shift+Enter)" @click="emit('prev')">
        <IconChevronUp />
      </button>
      <button class="icon" title="下一个 (Enter)" @click="emit('next')">
        <IconChevronDown />
      </button>
      <button class="icon" title="关闭 (Esc)" @click="emit('close')">
        <IconX />
      </button>
    </template>
  </SearchInput>
</template>

<style scoped>
.editor-search.h-search {
  position: absolute;
  top: 2.875rem;
  right: 0.75rem;
  z-index: 30;
  width: min(23rem, calc(100% - 1.5rem));
}

.editor-search.h-search :deep(.h-search__shell) {
  height: 2.125rem;
  background: color-mix(in oklab, var(--h-surface) 94%, transparent);
  box-shadow: 0 0.75rem 2rem rgba(0, 0, 0, 0.22);
  backdrop-filter: blur(0.75rem);
}

.count {
  flex-shrink: 0;
  padding: 0 0.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.3125rem;
}

.icon:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.icon.case {
  font-size: 0.625rem;
  font-weight: 600;
}

.icon.case.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

@media (max-width: 767px) {
  .editor-search.h-search {
    top: 2.75rem;
    right: 0.5rem;
    width: calc(100% - 1rem);
  }
}
</style>
