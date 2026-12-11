<script setup lang="ts">
import { NDropdown, NInput, NPopover, type DropdownOption, type InputInst } from 'naive-ui';
import { computed, h, nextTick, ref, watch } from 'vue';

import IconCheck from '~icons/lucide/check';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconChevronLeft from '~icons/lucide/chevron-left';
import IconChevronRight from '~icons/lucide/chevron-right';

const props = withDefaults(
  defineProps<{
    page: number;
    pageSize: number;
    total: number;
    sizes?: number[];
    unit?: string;
  }>(),
  {
    sizes: () => [50, 100, 200],
    unit: '项',
  },
);

const emit = defineEmits<{
  'update:page': [page: number];
  'update:pageSize': [pageSize: number];
}>();

const totalPages = computed(() =>
  Math.max(1, Math.ceil(props.total / Math.max(1, props.pageSize))),
);
const current = computed(() => Math.min(Math.max(1, props.page), totalPages.value));

const sizeOptions = computed<DropdownOption[]>(() =>
  props.sizes.map((size) => ({
    key: size,
    label: `每页 ${size} ${props.unit}`,
    icon: size === props.pageSize ? () => h(IconCheck) : undefined,
  })),
);
const canChangeSize = computed(() => sizeOptions.value.length > 1);

const jumpOpen = ref(false);
const jumpValue = ref('');
const jumpInput = ref<InputInst | null>(null);

function goTo(page: number): void {
  const next = Math.min(totalPages.value, Math.max(1, Math.trunc(page)));
  jumpOpen.value = false;
  if (next !== props.page) emit('update:page', next);
}

function openJump(): void {
  jumpValue.value = String(current.value);
}

watch(jumpOpen, (open) => {
  if (!open) return;
  void nextTick(() => {
    jumpInput.value?.focus();
    jumpInput.value?.select();
  });
});

function submitJump(): void {
  const value = Number.parseInt(jumpValue.value, 10);
  if (!Number.isFinite(value)) {
    jumpValue.value = String(current.value);
    return;
  }
  goTo(value);
}

function changeSize(key: string | number): void {
  const size = Number(key);
  if (!Number.isFinite(size) || size <= 0 || size === props.pageSize) return;
  emit('update:pageSize', size);
}
</script>

<template>
  <div v-if="totalPages > 1" class="pager" role="navigation" aria-label="分页">
    <button
      type="button"
      class="pager-step"
      :disabled="current <= 1"
      aria-label="上一页"
      title="上一页"
      @click="goTo(current - 1)"
    >
      <IconChevronLeft />
    </button>

    <NPopover
      v-model:show="jumpOpen"
      trigger="click"
      placement="top"
      size="small"
      :show-arrow="false"
    >
      <template #trigger>
        <button
          type="button"
          class="pager-pages pager-current"
          :aria-label="`第 ${current} 页，点击跳转到指定页`"
          title="跳转到指定页"
          @click="openJump"
        >
          <b>{{ current }}</b>
        </button>
      </template>
      <form class="pager-jump" @submit.prevent="submitJump">
        <NInput
          ref="jumpInput"
          v-model:value="jumpValue"
          size="small"
          :input-props="{ inputmode: 'numeric' }"
          :placeholder="`1-${totalPages}`"
          @keydown.enter.prevent="submitJump"
          @keydown.esc="jumpOpen = false"
        />
        <button type="submit" class="pager-jump-btn">跳转</button>
      </form>
    </NPopover>

    <span class="pager-slash">/</span>

    <NDropdown
      v-if="canChangeSize"
      trigger="click"
      placement="bottom"
      size="small"
      :options="sizeOptions"
      @select="changeSize"
    >
      <button
        type="button"
        class="pager-pages"
        :aria-label="`共 ${totalPages} 页，点击选择每页条数`"
        title="切换每页条数"
      >
        <span>{{ totalPages }}</span>
        <IconChevronDown class="pager-caret" />
      </button>
    </NDropdown>
    <span v-else class="pager-pages pager-static" :title="`共 ${totalPages} 页`">
      {{ totalPages }}
    </span>

    <button
      type="button"
      class="pager-step"
      :disabled="current >= totalPages"
      aria-label="下一页"
      title="下一页"
      @click="goTo(current + 1)"
    >
      <IconChevronRight />
    </button>

    <span class="pager-total">共 {{ total }} {{ unit }}</span>
  </div>
</template>

<style scoped>
.pager {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
  padding: 0.75rem 0 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.pager button {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.5rem;
  font: inherit;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
  user-select: none;
}

.pager button:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.pager button:active:not(:disabled) {
  background: var(--h-hover-strong);
}

.pager button:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 1px;
}

.pager button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.pager-step {
  width: 1.75rem;
  padding: 0;
}

.pager-step svg {
  width: 0.875rem;
  height: 0.875rem;
}

.pager-current b {
  font-weight: 600;
  color: var(--h-text-strong);
}

.pager-static {
  display: inline-flex;
  align-items: center;
  height: 1.75rem;
  padding: 0 0.5rem;
  color: var(--h-text);
  user-select: none;
}

.pager-slash {
  color: var(--h-text-dim);
}

.pager-caret {
  width: 0.75rem;
  height: 0.75rem;
  color: var(--h-text-dim);
}

.pager-total {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.pager-jump {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.6875rem;
}

.pager-jump :deep(.n-input) {
  width: 6rem;
}

.pager-jump-btn {
  height: 1.75rem;
  padding: 0 0.625rem;
  font: inherit;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
  user-select: none;
}

.pager-jump-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.pager-jump-btn:active {
  background: var(--h-hover-strong);
}

.pager-jump-btn:focus-visible {
  outline: 2px solid var(--h-primary-border);
  outline-offset: 1px;
}
</style>
