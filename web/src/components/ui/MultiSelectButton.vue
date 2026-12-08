<script setup lang="ts">
import IconListChecks from '~icons/lucide/list-checks';
import { NButton } from 'naive-ui';

withDefaults(defineProps<{ active?: boolean; size?: 'tiny' | 'small' }>(), {
  active: false,
  size: 'small',
});

const emit = defineEmits<{ toggle: [] }>();
</script>

<template>
  <NButton
    class="h-icon-btn"
    :class="{ 'is-active': active }"
    :type="active ? 'primary' : 'default'"
    quaternary
    :size="size"
    :title="active ? '退出多选' : '多选'"
    :aria-label="active ? '退出多选' : '多选'"
    :aria-pressed="active"
    @click="emit('toggle')"
  >
    <template #icon><IconListChecks /></template>
  </NButton>
</template>
