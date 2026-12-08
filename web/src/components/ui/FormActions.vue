<script setup lang="ts">
import { NButton } from 'naive-ui';

withDefaults(
  defineProps<{
    cancelText?: string;
    submitText?: string;
    loading?: boolean;
    disabled?: boolean;
    danger?: boolean;
  }>(),
  {
    cancelText: '取消',
    submitText: '保存',
    loading: false,
    disabled: false,
    danger: false,
  },
);

defineEmits<{
  cancel: [];
  submit: [];
}>();
</script>

<template>
  <div class="form-actions">
    <div class="form-actions-extra">
      <slot name="extra" />
    </div>
    <NButton size="small" @click="$emit('cancel')">{{ cancelText }}</NButton>
    <NButton
      size="small"
      :type="danger ? 'error' : 'primary'"
      :loading="loading"
      :disabled="disabled"
      @click="$emit('submit')"
    >
      {{ submitText }}
    </NButton>
  </div>
</template>

<style scoped>
.form-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  justify-content: flex-end;
}

.form-actions-extra {
  display: flex;
  flex: 1;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  min-width: 0;
}
</style>
