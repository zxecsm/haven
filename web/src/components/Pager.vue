<script setup lang="ts">
import { useElementSize } from '@vueuse/core';
import { NSelect } from 'naive-ui';
import { computed, ref } from 'vue';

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

const root = ref<HTMLElement | null>(null);
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < 520);
const jumpPage = ref('');
const sizeOptions = computed(() => props.sizes.map((size) => ({ label: `${size}`, value: size })));

const totalPages = computed(() =>
  Math.max(1, Math.ceil(props.total / Math.max(1, props.pageSize))),
);
const current = computed(() => Math.min(Math.max(1, props.page), totalPages.value));

const items = computed<Array<number | 'gap'>>(() => {
  const total = totalPages.value;
  const page = current.value;
  if (total <= 7) return Array.from({ length: total }, (_, index) => index + 1);

  const result: Array<number | 'gap'> = [1];
  const left = Math.max(2, page - 2);
  const right = Math.min(total - 1, page + 2);

  if (left > 2) result.push('gap');
  for (let value = left; value <= right; value += 1) result.push(value);
  if (right < total - 1) result.push('gap');
  result.push(total);
  return result;
});

function goTo(page: number): void {
  const next = Math.min(totalPages.value, Math.max(1, Math.trunc(page)));
  if (next !== props.page) emit('update:page', next);
}

function selectPage(item: number | 'gap'): void {
  if (item === 'gap') return;
  goTo(item);
}

function submitJump(): void {
  const value = Number.parseInt(jumpPage.value, 10);
  jumpPage.value = '';
  if (!Number.isFinite(value)) return;
  goTo(value);
}

function changeSize(value: number): void {
  emit('update:pageSize', value);
}
</script>

<template>
  <div ref="root" class="pager">
    <button class="page-step" :disabled="current <= 1" @click="goTo(current - 1)">上一页</button>

    <template v-if="!compact">
      <button
        v-for="(item, index) in items"
        :key="item === 'gap' ? `gap-${index}` : `page-${item}`"
        class="page-num"
        :class="{ active: item === current }"
        :disabled="item === 'gap'"
        @click="selectPage(item)"
      >
        {{ item === 'gap' ? '…' : item }}
      </button>
    </template>
    <span v-else class="page-info">{{ current }} / {{ totalPages }}</span>

    <button class="page-step" :disabled="current >= totalPages" @click="goTo(current + 1)">
      下一页
    </button>

    <label class="page-size">
      每页
      <NSelect
        class="page-size-select"
        size="tiny"
        :value="pageSize"
        :options="sizeOptions"
        :virtual-scroll="false"
        @update:value="changeSize"
      />
    </label>

    <label class="page-jump">
      跳至
      <input
        v-model="jumpPage"
        type="number"
        min="1"
        :max="totalPages"
        inputmode="numeric"
        @keydown.enter.prevent="submitJump"
        @blur="submitJump"
      />
      页
    </label>

    <span class="page-total">共 {{ total }} {{ unit }}</span>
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
  height: 1.625rem;
  min-width: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.pager button:disabled {
  cursor: not-allowed;
  opacity: 0.4;
}

.page-num {
  padding: 0 0.375rem;
}

.page-num.active {
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: var(--h-primary);
}

.page-num:disabled {
  cursor: default;
  background: transparent;
  border-color: transparent;
  opacity: 0.55;
}

.page-info,
.page-total {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.pager label {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  white-space: nowrap;
}

.page-jump input {
  width: 3.5rem;
  height: 1.625rem;
  padding: 0 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text);
  text-align: center;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
  outline: none;
}

.page-size-select {
  width: 4.5rem;
}
</style>
