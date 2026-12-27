<script setup lang="ts">
import { NButton, NCheckbox, NForm, NInput, useMessage } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import IconCopy from '~icons/lucide/copy';
import IconLink from '~icons/lucide/link';

import { sharesApi } from '@/api/shares';
import { useDirtyForm } from '@/composables/useDirtyForm';
import type { ShareItem } from '@/types/api';
import { writeClipboardText } from '@/utils/clipboard';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import Select from '@/components/ui/Select.vue';

const props = defineProps<{
  show: boolean;
  kind: 'note' | 'bookmark_group' | 'playlist' | 'file' | 'notebook';
  target: string;
  title: string;
  allowPrivateTracks?: boolean;
  isDirectory?: boolean;
}>();

const emit = defineEmits<{ 'update:show': [value: boolean] }>();

const message = useMessage();
const busy = ref(false);
const password = ref('');
const expiresHours = ref(24 * 7);
const includePrivate = ref(false);
const created = ref<ShareItem | null>(null);

const EXPIRY_PRESETS = [
  { label: '1 小时', value: 1 },
  { label: '1 天', value: 24 },
  { label: '7 天', value: 24 * 7 },
  { label: '30 天', value: 24 * 30 },
  { label: '永久有效', value: 0 },
];
const maxExpireDays = ref(365);
const passwordMinLength = ref(4);
const monthlyUsed = ref(0);
const monthlyLimit = ref(0);
const quotaExceeded = computed(
  () => monthlyLimit.value > 0 && monthlyUsed.value >= monthlyLimit.value,
);
const expiryOptions = computed(() =>
  EXPIRY_PRESETS.filter((item) => item.value === 0 || item.value <= maxExpireDays.value * 24),
);

function isExpiryAllowed(hours: number): boolean {
  return hours === 0 || hours <= maxExpireDays.value * 24;
}

function defaultExpiryHours(): number {
  const maxHours = maxExpireDays.value * 24;
  if (24 * 7 <= maxHours) return 24 * 7;
  if (24 <= maxHours) return 24;
  return 1;
}

const guard = useDirtyForm(
  () => [expiresHours.value, password.value, includePrivate.value],
  () => emit('update:show', false),
  '分享设置已经修改，关闭后不会保留。',
);
const { closeNow: closeShareDialogNow, confirmMaskClose: confirmShareDialogMask } = guard;

async function loadExpiryLimit(): Promise<void> {
  try {
    const limits = await sharesApi.options();
    maxExpireDays.value = Math.max(1, limits.maxExpireDays);
    passwordMinLength.value = Math.max(1, limits.passwordMinLength ?? 4);
    monthlyUsed.value = limits.monthlyUsed ?? 0;
    monthlyLimit.value = limits.monthlyLimit ?? 0;
  } catch {
    // 获取失败时保留默认上限
  }
  if (!isExpiryAllowed(expiresHours.value)) {
    const wasDirty = guard.isDirty();
    expiresHours.value = defaultExpiryHours();
    if (!wasDirty) guard.markClean();
  }
}

const shareLink = computed(() => (created.value ? `${location.origin}${created.value.url}` : ''));

const directLink = computed(() => {
  const item = created.value;
  if (!item || item.kind !== 'file' || item.hasPassword) return '';
  return `${location.origin}/api/public/shares/${item.token}/download`;
});

async function copyLink(): Promise<void> {
  if (!shareLink.value) return;
  try {
    await writeClipboardText(shareLink.value);
    message.success('分享链接已复制');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function copyDirectLink(): Promise<void> {
  if (!directLink.value) return;
  try {
    await writeClipboardText(directLink.value);
    message.success('文件直链已复制');
  } catch (error) {
    message.error((error as Error).message);
  }
}

async function submit(): Promise<void> {
  if (busy.value) return;
  if (!isExpiryAllowed(expiresHours.value)) {
    message.error(`有效期不能超过 ${maxExpireDays.value} 天`);
    return;
  }
  if (quotaExceeded.value) {
    message.error(`本月最多创建 ${monthlyLimit.value} 条分享`);
    return;
  }
  const trimmedPassword = password.value.trim();
  if (trimmedPassword && trimmedPassword.length < passwordMinLength.value) {
    message.error(`访问密码至少需要 ${passwordMinLength.value} 个字符`);
    return;
  }
  busy.value = true;
  try {
    created.value = await sharesApi.create({
      kind: props.kind,
      target: props.target,
      expiresHours: expiresHours.value === 0 ? null : expiresHours.value,
      password: password.value.trim() || undefined,
      allowPrivateTracks: props.kind === 'playlist' ? includePrivate.value : undefined,
    });
  } catch (error) {
    message.error((error as Error).message);
    return;
  } finally {
    busy.value = false;
  }
  guard.markClean();
  await copyLink();
}

watch(
  () => props.show,
  (value) => {
    if (!value) return;
    busy.value = false;
    password.value = '';
    expiresHours.value = 24 * 7;
    includePrivate.value = false;
    created.value = null;
    guard.markClean();
    void loadExpiryLimit();
  },
);
</script>

<template>
  <FormDialog
    :show="show"
    :title="created ? '分享已创建' : '创建分享链接'"
    width="sm"
    :closable="!created"
    @mask-click="confirmShareDialogMask"
    @esc="guard.closeNow"
    @update:show="(value) => !value && closeShareDialogNow()"
  >
    <template v-if="created">
      <p class="target">
        <IconLink />
        <span>{{ created.title }}</span>
      </p>
      <NInput :value="shareLink" readonly size="small" />
      <template v-if="directLink">
        <p class="direct-label">文件直链（可被外部直接引用）</p>
        <NInput :value="directLink" readonly size="small" />
      </template>
      <p v-else-if="created.kind === 'file' && created.hasPassword" class="hint">
        带密码的分享不能作为公开直链。
      </p>
      <p class="hint">
        {{ created.hasPassword ? '访问者需要输入你设置的密码。' : '任何拿到链接的人都可以访问。' }}
        {{ created.expiresAt ? '链接到期后自动失效。' : '链接永久有效，可随时取消分享。' }}
      </p>
      <div class="actions">
        <NButton size="small" type="primary" @click="copyLink">
          <template #icon><IconCopy /></template>
          复制分享页
        </NButton>
        <NButton v-if="directLink" size="small" @click="copyDirectLink">
          <template #icon><IconLink /></template>
          复制直链
        </NButton>
        <NButton size="small" @click="closeShareDialogNow()">完成</NButton>
      </div>
    </template>

    <template v-else>
      <p class="target">
        <IconLink />
        <span>{{ title }}</span>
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
            :placeholder="`留空表示不需要密码（至少 ${passwordMinLength} 个字符）`"
            maxlength="128"
          />
        </FormField>

        <NCheckbox
          v-if="allowPrivateTracks && kind === 'playlist'"
          v-model:checked="includePrivate"
        >
          包含歌单里的私有歌曲
        </NCheckbox>

        <p v-if="isDirectory" class="hint warn">
          文件夹里的隐藏文件和目录（例如 .env、.git）也会对访问者可见并可下载，请确认不包含敏感内容。
        </p>
        <p v-if="monthlyLimit > 0" class="hint" :class="{ error: quotaExceeded }">
          本月已创建 {{ monthlyUsed }} / {{ monthlyLimit }} 条分享（取消或过期不返还额度）{{
            quotaExceeded ? '，已达上限。' : ''
          }}
        </p>
        <p class="hint">创建后会自动复制链接，可随时在「分享」窗口里取消。</p>
      </NForm>
    </template>

    <template v-if="!created" #footer>
      <FormActions
        submit-text="创建并复制"
        :loading="busy"
        :disabled="quotaExceeded"
        @cancel="closeShareDialogNow()"
        @submit="submit"
      />
    </template>
  </FormDialog>
</template>

<style scoped>
.target {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  margin: 0 0 0.75rem;
  font-size: 0.8125rem;
  color: var(--h-text);
}

.target svg {
  flex: none;
  color: var(--h-primary);
}

.direct-label {
  margin: 0.75rem 0 0.375rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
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

.hint.error {
  color: var(--h-danger);
}

.actions {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
  margin-top: 1rem;
}
</style>
