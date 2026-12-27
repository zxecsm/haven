<script setup lang="ts">
import { NCheckbox, NForm, NInput, useMessage } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import { sharesApi } from '@/api/shares';
import { useDirtyForm } from '@/composables/useDirtyForm';
import type { ShareItem } from '@/types/api';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import Select from '@/components/ui/Select.vue';

const props = defineProps<{
  show: boolean;
  share: ShareItem | null;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  saved: [item: ShareItem];
}>();

const message = useMessage();
const busy = ref(false);
const expiresHours = ref<number | 'keep'>('keep');
const password = ref('');
const removePassword = ref(false);
const includePrivate = ref(false);

const EXPIRY_PRESETS = [
  { label: '1 小时', value: 1 },
  { label: '1 天', value: 24 },
  { label: '7 天', value: 24 * 7 },
  { label: '30 天', value: 24 * 30 },
  { label: '永久有效', value: 0 },
];
const maxExpireDays = ref(365);
const passwordMinLength = ref(4);
const nowMs = ref(Date.now());
const expired = computed(() => {
  const expiresAt = props.share?.expiresAt;
  return expiresAt != null && expiresAt <= nowMs.value;
});
const expiryOptions = computed(() => [
  ...(expired.value ? [] : [{ label: '保持当前有效期', value: 'keep' as const }]),
  ...EXPIRY_PRESETS.filter((item) => item.value === 0 || item.value <= maxExpireDays.value * 24),
]);

function defaultExpiryHours(): number {
  const maxHours = maxExpireDays.value * 24;
  if (24 * 7 <= maxHours) return 24 * 7;
  if (24 <= maxHours) return 24;
  return 1;
}

const guard = useDirtyForm(
  () => [expiresHours.value, password.value, removePassword.value, includePrivate.value],
  () => emit('update:show', false),
  '分享设置已经修改，关闭后不会保留。',
);
const { closeNow: closeShareEditNow, confirmMaskClose: confirmShareEditMask } = guard;

watch(
  () => props.show,
  (value) => {
    if (!value) return;
    busy.value = false;
    nowMs.value = Date.now();
    expiresHours.value = expired.value ? defaultExpiryHours() : 'keep';
    password.value = '';
    removePassword.value = false;
    includePrivate.value = props.share?.allowPrivateTracks ?? false;
    guard.markClean();
    void sharesApi
      .options()
      .then((limits) => {
        const max = Math.max(1, limits.maxExpireDays);
        maxExpireDays.value = max;
        passwordMinLength.value = Math.max(1, limits.passwordMinLength ?? 4);
        if (
          expiresHours.value !== 'keep' &&
          expiresHours.value !== 0 &&
          expiresHours.value > max * 24
        ) {
          const wasDirty = guard.isDirty();
          expiresHours.value = expired.value ? defaultExpiryHours() : 'keep';
          if (!wasDirty) guard.markClean();
        }
      })
      .catch(() => {
        // 获取失败时保留默认上限
      });
  },
);

async function submit(): Promise<void> {
  if (busy.value) return;
  const share = props.share;
  if (!share) return;
  if (expired.value && expiresHours.value === 'keep') {
    message.error('分享已过期，请选择新的有效期或改为永久有效');
    return;
  }
  if (
    expiresHours.value !== 'keep' &&
    expiresHours.value !== 0 &&
    expiresHours.value > maxExpireDays.value * 24
  ) {
    message.error(`有效期不能超过 ${maxExpireDays.value} 天`);
    return;
  }
  const trimmedPassword = password.value.trim();
  if (!removePassword.value && trimmedPassword && trimmedPassword.length < passwordMinLength.value) {
    message.error(`访问密码至少需要 ${passwordMinLength.value} 个字符`);
    return;
  }

  const payload: {
    expiresHours?: number | null;
    password?: string;
    allowPrivateTracks?: boolean;
  } = {};

  if (expiresHours.value !== 'keep') {
    payload.expiresHours = expiresHours.value === 0 ? null : expiresHours.value;
  }

  if (removePassword.value) {
    payload.password = '';
  } else if (password.value.trim()) {
    payload.password = password.value.trim();
  }

  if (share.kind === 'playlist') {
    payload.allowPrivateTracks = includePrivate.value;
  }

  busy.value = true;
  try {
    const updated = await sharesApi.update(share.id, payload);
    message.success(
      updated.token !== share.token ? '分享已重新生效，并生成了新链接' : '分享已更新',
    );
    emit('saved', updated);
    closeShareEditNow();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <FormDialog
    :show="show"
    title="编辑分享"
    width="sm"
    @mask-click="confirmShareEditMask"
    @esc="guard.closeNow"
    @update:show="(value) => !value && closeShareEditNow()"
  >
    <template v-if="share">
      <p class="target">
        <span class="name">{{ share.title }}</span>
        <span class="badge" :class="{ on: share.hasPassword }">
          {{ share.hasPassword ? '有密码' : '无密码' }}
        </span>
      </p>

      <NForm label-placement="top" size="small">
        <FormField label="有效期">
          <Select v-model:value="expiresHours" :options="expiryOptions" />
        </FormField>

        <FormField label="访问密码">
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            :disabled="removePassword"
            :placeholder="
              share.hasPassword
                ? '留空表示保持原密码'
                : `留空表示不需要密码（至少 ${passwordMinLength} 个字符）`
            "
            maxlength="128"
          />
        </FormField>

        <NCheckbox v-if="share.hasPassword" v-model:checked="removePassword">
          移除访问密码
        </NCheckbox>

        <NCheckbox
          v-if="share.kind === 'playlist'"
          v-model:checked="includePrivate"
          class="private"
        >
          包含歌单里的私有歌曲
        </NCheckbox>

        <p v-if="expired" class="hint warn">
          该分享已过期。设置新的有效期或改为永久有效后保存，会重新生效并生成新链接，旧链接不会恢复。
        </p>
        <p class="hint">
          修改有效期会从当前时间重新计算；改密码后旧密码与已解锁的旧 Cookie 立即失效。
        </p>
      </NForm>
    </template>
    <template #footer>
      <FormActions :loading="busy" @cancel="closeShareEditNow()" @submit="submit" />
    </template>
  </FormDialog>
</template>

<style scoped>
.target {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin: 0 0 0.875rem;
  font-size: 0.8125rem;
}

.target .name {
  overflow: hidden;
  font-weight: 600;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.badge {
  flex: none;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-radius: 0.25rem;
}

.badge.on {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.private {
  margin-top: 0.625rem;
}

.hint {
  margin: 0.75rem 0 0;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.hint.warn {
  color: var(--h-warning);
}
</style>
