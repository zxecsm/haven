<script setup lang="ts">
import { NButton } from 'naive-ui';

withDefaults(
  defineProps<{
    title?: string;
    active?: boolean;
    disabled?: boolean;
    danger?: boolean;
    size?: 'small' | 'tiny';
  }>(),
  {
    title: '',
    active: false,
    disabled: false,
    danger: false,
    size: 'small',
  },
);

defineEmits<{
  click: [event: MouseEvent];
}>();
</script>

<template>
  <NButton
    class="h-icon-btn"
    :class="{ 'is-active': active }"
    quaternary
    :size="size"
    :type="danger ? 'error' : active ? 'primary' : 'default'"
    :disabled="disabled"
    :title="title"
    @click="$emit('click', $event)"
  >
    <template #icon>
      <slot />
    </template>
  </NButton>
</template>
