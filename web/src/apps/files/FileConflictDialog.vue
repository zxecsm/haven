<script setup lang="ts">
import { NButton } from 'naive-ui';
import { computed } from 'vue';

import FormDialog from '@/components/ui/FormDialog.vue';
import type { FileConflictChoice } from '@/composables/useFileConflict';

const props = withDefaults(
  defineProps<{
    show: boolean;
    names: string[];
    dangerousNames?: string[];
  }>(),
  { dangerousNames: () => [] },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  choose: [choice: FileConflictChoice | null];
}>();

const hasDangerous = computed(() =>
  props.names.some((name) => props.dangerousNames.includes(name)),
);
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
      <p v-if="hasDangerous" class="conflict-warning">
        以下同名项与源文件或文件夹相同/包含源路径，覆盖会丢失源数据，不能覆盖：{{
          dangerousNames.join('、')
        }}。请选择「重命名」或「取消」。
      </p>
      <p class="conflict-tip">
        「覆盖」会删除或替换目标位置的同名文件或文件夹；如果目标是文件夹，将整体替换该文件夹及其全部内容。
        「重命名」会自动加上 (2)、(3)。
      </p>
    </div>
    <template #footer>
      <div class="conflict-actions">
        <NButton size="small" @click="emit('choose', null)">取消</NButton>
        <NButton size="small" @click="emit('choose', 'rename')">重命名</NButton>
        <NButton
          size="small"
          type="primary"
          :disabled="hasDangerous"
          :title="hasDangerous ? '目标与源路径重叠，覆盖会丢失源数据' : undefined"
          @click="emit('choose', 'overwrite')"
        >
          覆盖
        </NButton>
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

.conflict-warning {
  padding: 0.5rem;
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-danger);
  word-break: break-all;
  background: var(--h-danger-soft);
  border-radius: 0.375rem;
}

.conflict-actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
