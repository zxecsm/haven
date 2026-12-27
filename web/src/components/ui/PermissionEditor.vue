<script setup lang="ts">
import { NCheckbox } from 'naive-ui';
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
  const digits = value.replace(/[^0-7]/g, '');
  const three = digits.length > 3 ? digits.slice(-3) : digits.padStart(3, '0');
  const parsed = Number.parseInt(three, 8);
  return Number.isFinite(parsed) ? parsed & 0o777 : 0o644;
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
    <p class="perm-summary">
      当前权限：<code>{{ octal }}</code>
      <code>{{ symbolic }}</code>
    </p>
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

.perm-summary {
  margin: 0;
  font-size: 0.6875rem;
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
