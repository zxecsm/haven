<script setup lang="ts">
import { NButton } from 'naive-ui';

import FormDialog from '@/components/ui/FormDialog.vue';
import type { FileConflictChoice } from '@/composables/useFileConflict';

defineProps<{
  show: boolean;
  names: string[];
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  choose: [choice: FileConflictChoice | null];
}>();
</script>

<template>
  <FormDialog
    :show="show"
    title="发现同名项目"
    width="sm"
    mask-closable
    close-on-esc
    @update:show="emit('update:show', $event)"
  >
    <div class="conflict-body">
      <p class="conflict-tip">目标目录已有以下同名项：</p>
      <p class="conflict-list">{{ names.join('、') }}</p>
      <p class="conflict-tip">
        「覆盖」会删除目标位置的同名文件或文件夹；「重命名」会自动加上 (2)、(3)。
      </p>
    </div>
    <template #footer>
      <div class="conflict-actions">
        <NButton size="small" @click="emit('choose', null)">取消</NButton>
        <NButton size="small" @click="emit('choose', 'rename')">重命名</NButton>
        <NButton size="small" type="primary" @click="emit('choose', 'overwrite')">覆盖</NButton>
      </div>
    </template>
  </FormDialog>
</template>

<style scoped>
.conflict-body {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
}

.conflict-tip {
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.conflict-list {
  padding: 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text);
  word-break: break-all;
  background: var(--h-surface-2);
  border-radius: 0.375rem;
}

.conflict-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
