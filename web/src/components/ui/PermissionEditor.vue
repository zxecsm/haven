<script setup lang="ts">
import { NCheckbox, NInput } from 'naive-ui';
import { computed } from 'vue';

const props = defineProps<{
  modelValue: string;
}>();

const emit = defineEmits<{
  'update:modelValue': [value: string];
}>();

const ROLES = [
  { key: 'owner', label: '所有者', shift: 6 },
  { key: 'group', label: '所属组', shift: 3 },
  { key: 'other', label: '其他用户', shift: 0 },
] as const;

const BITS = [
  { key: 'read', label: '可读', symbol: 'r', value: 4 },
  { key: 'write', label: '可写', symbol: 'w', value: 2 },
  { key: 'execute', label: '可执行', symbol: 'x', value: 1 },
] as const;

function normalize(value: string): number {
  const digits = value.replace(/[^0-7]/g, '').slice(0, 3);
  if (!digits) return 0;
  const parsed = Number.parseInt(digits.padEnd(3, '0'), 8);
  return Number.isFinite(parsed) ? parsed & 0o777 : 0;
}

function onInput(value: string): void {
  emit('update:modelValue', value.replace(/[^0-7]/g, '').slice(0, 3));
}

const value = computed(() => normalize(props.modelValue));
const octal = computed(() => value.value.toString(8).padStart(3, '0'));
const symbolic = computed(() =>
  ROLES.map((role) =>
    BITS.map((bit) => (has(role.shift, bit.value) ? bit.symbol : '-')).join(''),
  ).join(''),
);

function has(shift: number, bit: number): boolean {
  return (value.value & (bit << shift)) !== 0;
}

function toggle(shift: number, bit: number, checked: boolean): void {
  const mask = bit << shift;
  const next = checked ? value.value | mask : value.value & ~mask;
  emit('update:modelValue', (next & 0o777).toString(8).padStart(3, '0'));
}
</script>

<template>
  <div class="perm-editor">
    <div class="perm-grid">
      <span class="perm-corner" />
      <span v-for="bit in BITS" :key="bit.key" class="perm-head">{{ bit.label }}</span>
      <template v-for="role in ROLES" :key="role.key">
        <span class="perm-role">{{ role.label }}</span>
        <label v-for="bit in BITS" :key="bit.key" class="perm-cell">
          <NCheckbox
            size="small"
            :checked="has(role.shift, bit.value)"
            @update:checked="(checked) => toggle(role.shift, bit.value, checked)"
          />
        </label>
      </template>
    </div>
    <div class="perm-input-row">
      <span class="perm-input-label">直接输入</span>
      <NInput
        class="perm-input"
        size="small"
        :value="modelValue"
        maxlength="3"
        placeholder="644"
        @update:value="onInput"
      />
      <span class="perm-summary">
        当前权限：<code>{{ octal }}</code>
        <code>{{ symbolic }}</code>
      </span>
    </div>
    <p class="perm-tip">可直接勾选，也可输入三位八进制数字（如 644 / 755）。</p>
  </div>
</template>

<style scoped>
.perm-editor {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.perm-grid {
  display: grid;
  grid-template-columns: minmax(4rem, 1fr) repeat(3, minmax(3.25rem, 1fr));
  gap: 0.25rem 0.5rem;
  align-items: center;
  padding: 0.5rem 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.perm-head {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.perm-role {
  font-size: 0.75rem;
  color: var(--h-text);
}

.perm-cell {
  display: flex;
  justify-content: center;
  cursor: pointer;
}

.perm-input-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
}

.perm-input-label {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.perm-input {
  width: 4.5rem;
}

.perm-summary {
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.perm-tip {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.perm-summary code {
  padding: 0 0.25rem;
  font-family: var(--h-font);
  color: var(--h-text);
  background: var(--h-surface-2);
  border-radius: 0.25rem;
}
</style>
