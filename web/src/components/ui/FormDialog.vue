<script setup lang="ts">
import { NModal } from 'naive-ui';
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title: string;
    width?: 'sm' | 'md' | 'lg';
    maskClosable?: boolean;
    closeOnEsc?: boolean;
  }>(),
  {
    width: 'md',
    maskClosable: false,
    closeOnEsc: false,
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  'mask-click': [];
  esc: [];
}>();

const widthMap = {
  sm: 'var(--h-dialog-sm)',
  md: 'var(--h-dialog-md)',
  lg: 'var(--h-dialog-lg)',
} as const;

const dialogStyle = computed(() => ({
  width: `min(94vw, ${widthMap[props.width]})`,
}));
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    :bordered="false"
    class="form-dialog"
    :style="dialogStyle"
    :mask-closable="maskClosable"
    :close-on-esc="closeOnEsc"
    @update:show="(value) => !value && emit('update:show', false)"
    @mask-click="emit('mask-click')"
    @esc="emit('esc')"
  >
    <div class="form-dialog-body">
      <slot />
    </div>
    <template v-if="$slots.footer" #footer>
      <slot name="footer" />
    </template>
  </NModal>
</template>

<style scoped>
.form-dialog-body :deep(.n-form) {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.form-dialog-body :deep(.n-select) {
  min-width: 8rem;
}
</style>
