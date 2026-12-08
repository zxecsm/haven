<script setup lang="ts">
import { NFormItem } from 'naive-ui';

withDefaults(
  defineProps<{
    label: string;
    hint?: string;
    error?: string;
    required?: boolean;
  }>(),
  {
    hint: '',
    error: '',
    required: false,
  },
);
</script>

<template>
  <NFormItem
    :label="label"
    :required="required"
    :validation-status="error ? 'error' : undefined"
    :feedback="error || hint || undefined"
    :show-feedback="Boolean(error || hint)"
  >
    <slot />
  </NFormItem>
</template>
