<script setup lang="ts">
import IconPencil from '~icons/lucide/pencil';
import { NForm, NInput, useMessage } from 'naive-ui';
import { ref, watch } from 'vue';

import { chatApi } from '@/api/chat';
import { useDirtyForm } from '@/composables/useDirtyForm';
import type { ChatConversation } from '@/types/api';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';

const props = defineProps<{
  open: boolean;
  contact: ChatConversation | null;
}>();

const emit = defineEmits<{
  'update:open': [value: boolean];
  saved: [remark: string];
}>();

const message = useMessage();
const value = ref('');
const saving = ref(false);

const guard = useDirtyForm(
  () => [value.value],
  () => emit('update:open', false),
  '备注已经修改，关闭后不会保留。',
);
const { closeNow: closeRemarkNow, confirmMaskClose: confirmRemarkMask } = guard;

watch(
  () => props.open,
  (open) => {
    if (open) {
      value.value = props.contact?.remark ?? '';
      saving.value = false;
      guard.markClean();
    }
  },
);

function close(): void {
  emit('update:open', false);
}

async function save(): Promise<void> {
  if (!props.contact || saving.value) return;

  saving.value = true;
  try {
    const result = await chatApi.remarkFriend(props.contact.peerId, value.value);
    emit('saved', result.remark);
    message.success(result.remark ? '备注已保存' : '备注已清除');
    closeRemarkNow();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <FormDialog
    :show="open && Boolean(contact)"
    title="设置备注"
    width="sm"
    @mask-click="confirmRemarkMask"
    @esc="close"
    @update:show="(visible) => !visible && close()"
  >
    <NForm label-placement="top" size="small">
      <FormField
        label="备注名称"
        :hint="`当前昵称：${contact?.nickname || contact?.displayName || ''}，备注只影响你自己看到的名字。`"
      >
        <NInput
          v-model:value="value"
          maxlength="32"
          placeholder="留空则显示对方昵称"
          @keydown.enter.prevent="save"
        />
      </FormField>
    </NForm>
    <template #footer>
      <FormActions :loading="saving" :disabled="!contact" @cancel="close" @submit="save" />
    </template>
  </FormDialog>
</template>
