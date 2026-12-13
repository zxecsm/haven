<script setup lang="ts">
import IconSparkles from '~icons/lucide/sparkles';
import { NButton, NForm, NInput, useMessage } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import { bookmarksApi } from '@/api/bookmarks';
import { ApiError } from '@/api/http';
import { useDirtyForm } from '@/composables/useDirtyForm';
import type { Bookmark } from '@/types/api';
import { useUploadStore } from '@/uploads/queue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import FolderSelect from '@/components/FolderSelect.vue';
import Favicon from './Favicon.vue';

const props = defineProps<{
  show: boolean;
  bookmark: Bookmark | null;
  groups: Array<{ id: string; name: string; parentId: string | null; sortOrder?: number }>;
  defaultGroupId: string | null;
  /** 通过外部链接（例如浏览器扩展）添加时预填的网址 */
  initialUrl?: string;
}>();

const emit = defineEmits<{
  'update:show': [show: boolean];
  saved: [];
}>();

const message = useMessage();
const uploads = useUploadStore();

const url = ref('');
const title = ref('');
const description = ref('');
const tagsText = ref('');
const groupId = ref('');
const icon = ref('');
const siteName = ref('');

const fetching = ref(false);
const saving = ref(false);
const iconUploading = ref(false);
const iconInput = ref<HTMLInputElement>();
const baseUpdatedAt = ref<number | undefined>();

/** 每次打开 / 切换书签自增，异步结果回来时据此判断是否还属于当前表单 */
let session = 0;
/** 元数据抓取请求序号，后发请求覆盖先发请求 */
let fetchSeq = 0;

const isEditing = computed(() => Boolean(props.bookmark));

const UNGROUPED = '__ungrouped__';

const { markClean, closeNow, confirmMaskClose } = useDirtyForm(
  () => [url.value, title.value, description.value, tagsText.value, groupId.value, icon.value],
  () => emit('update:show', false),
  '书签内容已经修改，关闭后不会保留。',
);

function reset(): void {
  const bookmark = props.bookmark;
  url.value = bookmark?.url ?? props.initialUrl?.trim() ?? '';
  title.value = bookmark?.title ?? '';
  description.value = bookmark?.description ?? '';
  tagsText.value = bookmark?.tags.join(', ') ?? '';
  groupId.value = bookmark?.groupId ?? props.defaultGroupId ?? UNGROUPED;
  icon.value = bookmark?.icon ?? '';
  siteName.value = '';
  baseUpdatedAt.value = bookmark?.updatedAt;
  iconUploading.value = false;
  fetching.value = false;
  markClean();
}

/** 从外部链接打开时静默补全标题 / 描述 / 图标，抓取结果视为初始值 */
async function prefetchInitial(): Promise<void> {
  if (props.bookmark || !props.initialUrl || !validUrl(url.value)) return;
  const token = session;
  const applied = await fetchInfo({ silent: true });
  if (applied && token === session) markClean();
}

watch(
  () => [props.show, props.bookmark?.id] as const,
  ([show]) => {
    if (!show) return;
    session += 1;
    reset();
    if (props.initialUrl && !props.bookmark) void prefetchInitial();
  },
);

function onIconChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file) return;

  const token = session;
  const isCurrent = () => props.show && token === session;
  iconUploading.value = true;
  uploads.enqueue({
    target: 'bookmark-icon',
    file,
    onSuccess: (result) => {
      if (!isCurrent()) return;
      icon.value = (result as { file: string }).file;
      message.success('图标已更新');
    },
    onError: (error) => {
      if (!isCurrent()) return;
      message.error(error.message);
    },
    onSettled: () => {
      // 已经换到别的书签时不能误清新表单的 loading
      if (token === session) iconUploading.value = false;
    },
  });
}

function validUrl(value: string): boolean {
  try {
    const parsed = new URL(value.trim());
    return parsed.protocol === 'http:' || parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

async function fetchInfo(options: { silent?: boolean } = {}): Promise<boolean> {
  if (!validUrl(url.value)) {
    if (!options.silent) message.warning('请输入有效的 http/https 网址');
    return false;
  }

  const token = session;
  const seq = ++fetchSeq;
  const requestUrl = url.value.trim();
  const titleWasEmpty = !title.value.trim();
  /** 请求返回时仍属于当前表单、仍是同一个网址才允许回填 */
  const isCurrent = () =>
    props.show && token === session && seq === fetchSeq && url.value.trim() === requestUrl;

  fetching.value = true;
  try {
    const meta = await bookmarksApi.fetchMetadata(requestUrl);
    if (!isCurrent()) return false;
    // 抓取期间用户已经自己填了标题，不要覆盖
    if (titleWasEmpty && title.value.trim()) return false;
    url.value = meta.url;
    title.value = meta.title;
    description.value = meta.description;
    icon.value = meta.icon;
    siteName.value = meta.siteName;
    if (!options.silent) {
      message.success(meta.icon ? '已获取标题、描述和图标' : '已获取标题和描述');
    }
    return true;
  } catch (error) {
    if (!isCurrent()) return false;
    if (!options.silent) message.error((error as Error).message);
    return false;
  } finally {
    if (seq === fetchSeq) fetching.value = false;
  }
}

/** 编辑时已有标题就不自动抓取；新建时失焦自动补全 */
function onUrlBlur(): void {
  if (fetching.value || title.value.trim()) return;
  if (validUrl(url.value)) void fetchInfo();
}

async function save(): Promise<void> {
  if (!validUrl(url.value)) {
    message.warning('请输入有效的 http/https 网址');
    return;
  }

  const tags = [
    ...new Set(
      tagsText.value
        .split(/[,，]/)
        .map((tag) => tag.trim())
        .filter(Boolean),
    ),
  ];

  saving.value = true;
  try {
    const payload = {
      url: url.value.trim(),
      title: title.value.trim(),
      description: description.value.trim(),
      tags,
      groupId: groupId.value === UNGROUPED ? null : groupId.value,
      icon: icon.value,
    };

    if (props.bookmark) {
      await bookmarksApi.update(props.bookmark.id, payload, baseUpdatedAt.value);
    } else {
      await bookmarksApi.create(payload);
    }

    emit('saved');
    closeNow();
  } catch (error) {
    if (props.bookmark && error instanceof ApiError && error.code === 'BOOKMARK_CONFLICT') {
      try {
        const latest = await bookmarksApi.get(props.bookmark.id);
        baseUpdatedAt.value = latest.updatedAt;
        message.warning('该书签已在其他设备修改，已同步最新版本，请确认内容后再次保存');
        return;
      } catch {
        // 取不到最新版本时退回普通错误提示
      }
    }
    message.error((error as Error).message);
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <FormDialog
    :show="show"
    :title="isEditing ? '编辑书签' : '添加书签'"
    width="md"
    @mask-click="confirmMaskClose"
    @esc="closeNow"
    @update:show="(value) => !value && closeNow()"
  >
    <NForm label-placement="top" size="small">
      <FormField
        label="网址"
        hint="只抓取 http/https 页面并做 SSRF 校验；超级管理员可以抓取内网地址"
      >
        <div class="url-row">
          <NInput
            v-model:value="url"
            placeholder="https://example.com"
            @blur="onUrlBlur"
            @keydown.enter.prevent="fetchInfo()"
          />
          <NButton size="small" secondary :loading="fetching" @click="fetchInfo()">
            <template #icon><IconSparkles /></template>
            获取信息
          </NButton>
        </div>
      </FormField>

      <FormField label="标题" :hint="siteName ? `站点：${siteName}` : ''">
        <div class="title-row">
          <Favicon :bookmark-id="bookmark?.id" :icon="icon" :title="title" :url="url" />
          <NInput v-model:value="title" placeholder="留空则使用域名" />
        </div>
      </FormField>

      <FormField label="图标" hint="支持 png / jpg / gif / webp / svg / ico，最大 512KB">
        <div class="icon-row">
          <Favicon :bookmark-id="bookmark?.id" :icon="icon" :title="title" :url="url" />
          <NButton size="small" secondary :loading="iconUploading" @click="iconInput?.click()">
            上传图标
          </NButton>
          <NButton v-if="icon" size="small" quaternary @click="icon = ''">恢复自动图标</NButton>
        </div>
      </FormField>

      <FormField label="描述">
        <NInput
          v-model:value="description"
          type="textarea"
          placeholder="可选"
          :autosize="{ minRows: 3, maxRows: 6 }"
        />
      </FormField>

      <div class="two-col">
        <FormField label="标签">
          <NInput v-model:value="tagsText" placeholder="用逗号分隔" />
        </FormField>

        <FormField label="分组">
          <FolderSelect
            v-model="groupId"
            size="small"
            :nodes="groups"
            root-label="未分类"
            :root-value="UNGROUPED"
          />
        </FormField>
      </div>
    </NForm>

    <template #footer>
      <FormActions
        :loading="saving"
        :submit-text="isEditing ? '保存' : '添加'"
        @cancel="closeNow()"
        @submit="save"
      />
    </template>
  </FormDialog>

  <input
    ref="iconInput"
    type="file"
    accept=".png,.jpg,.jpeg,.gif,.webp,.avif,.svg,.ico,image/*"
    hidden
    @change="onIconChange"
  />
</template>

<style scoped>
.url-row {
  display: flex;
  gap: 0.5rem;
}

.url-row > :first-child {
  flex: 1;
  min-width: 0;
}

.title-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.title-row > :last-child {
  flex: 1;
  min-width: 0;
}

.two-col {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0.75rem;
}

.icon-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
}

@media (max-width: 560px) {
  .two-col {
    grid-template-columns: 1fr;
  }

  .url-row {
    flex-direction: column;
  }
}
</style>
