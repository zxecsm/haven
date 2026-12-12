<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import { NInputNumber, NPopover } from 'naive-ui';
import { computed, ref, watch } from 'vue';

const props = defineProps<{
  rate: number;
}>();

const emit = defineEmits<{
  'update:rate': [value: number];
}>();

/** 常用倍速；超出范围的由自定义输入兜底 */
const PRESETS = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2];
const MIN_RATE = 0.25;
const MAX_RATE = 4;

const open = ref(false);
const custom = ref<number | null>(props.rate);

const label = computed(() => formatRate(props.rate));
const active = computed(() => Math.abs(props.rate - 1) > 0.001);

watch(open, (value) => {
  if (value) custom.value = props.rate;
});

watch(
  () => props.rate,
  (value) => {
    if (!open.value) custom.value = value;
  },
);

function formatRate(value: number): string {
  return `${Number(value.toFixed(2))}x`;
}

function normalize(value: number | null): number | null {
  if (value === null || !Number.isFinite(value)) return null;
  return Math.round(Math.min(MAX_RATE, Math.max(MIN_RATE, value)) * 100) / 100;
}

function apply(value: number | null): void {
  const next = normalize(value);
  if (next === null) return;
  emit('update:rate', next);
}

function pick(value: number): void {
  apply(value);
  open.value = false;
}

function applyCustom(): void {
  apply(custom.value);
  open.value = false;
}
</script>

<template>
  <NPopover
    v-model:show="open"
    trigger="click"
    placement="top"
    :show-arrow="false"
    :scrollable="false"
    raw
  >
    <template #trigger>
      <button
        type="button"
        class="rate-btn"
        :class="{ on: active }"
        :title="`播放速度：${label}`"
        :aria-label="`播放速度：${label}`"
      >
        {{ label }}
      </button>
    </template>

    <div class="rate-menu">
      <div class="rate-presets">
        <button
          v-for="preset in PRESETS"
          :key="preset"
          type="button"
          class="rate-option"
          :class="{ active: Math.abs(rate - preset) < 0.001 }"
          @click="pick(preset)"
        >
          <span>{{ formatRate(preset) }}</span>
          <IconCheck v-if="Math.abs(rate - preset) < 0.001" />
        </button>
      </div>

      <div class="rate-custom">
        <span class="rate-custom-label">自定义</span>
        <NInputNumber
          v-model:value="custom"
          class="rate-input"
          size="small"
          :min="MIN_RATE"
          :max="MAX_RATE"
          :step="0.05"
          :show-button="false"
          placeholder="0.25 - 4"
          @keydown.enter="applyCustom"
        />
        <button type="button" class="rate-apply" @click="applyCustom">应用</button>
      </div>
      <p class="rate-hint">支持 0.25x - 4x</p>
    </div>
  </NPopover>
</template>

<style scoped>
.rate-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  padding: 0 0.125rem;
  font-family: inherit;
  font-size: 0.625rem;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--h-text-dim);
  white-space: nowrap;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
  transition:
    color 0.15s ease,
    background 0.15s ease;
}

.rate-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.rate-btn.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.rate-btn.on:hover {
  background: var(--h-primary-soft-hover);
}

.rate-menu {
  width: 12rem;
  padding: 0.375rem;
  font-family: inherit;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  box-shadow: 0 0.5rem 1.5rem rgb(0 0 0 / 18%);
}

.rate-presets {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 0.1875rem;
}

.rate-option {
  display: flex;
  gap: 0.125rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.25rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-text);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.rate-option:hover {
  background: var(--h-hover);
}

.rate-option.active {
  font-weight: 600;
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.rate-option svg {
  width: 0.75rem;
  height: 0.75rem;
}

.rate-custom {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  margin-top: 0.375rem;
  padding-top: 0.4375rem;
  border-top: 1px solid var(--h-border);
}

.rate-custom-label {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.rate-input {
  flex: 1;
  min-width: 0;
}

.rate-apply {
  flex-shrink: 0;
  height: 1.75rem;
  padding: 0 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-primary-soft);
  border: 1px solid var(--h-primary-border);
  border-radius: 0.375rem;
}

.rate-apply:hover {
  background: var(--h-primary-soft-hover);
}

.rate-hint {
  margin: 0.3125rem 0 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  text-align: center;
}
</style>
