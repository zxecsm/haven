<script setup lang="ts">
import IconImagePlus from '~icons/lucide/image-plus';
import IconMusic from '~icons/lucide/music';
import { NButton, NForm, NInput, NSelect, useMessage } from 'naive-ui';
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue';

import { musicApi, type MusicUpdateInput } from '@/api/music';
import { useDirtyForm } from '@/composables/useDirtyForm';
import type { MusicTrack, MusicVisibility } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { musicCoverThumb } from '@/utils/musicCover';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';

const props = defineProps<{
  show: boolean;
  track: MusicTrack | null;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  saved: [track: MusicTrack];
}>();

const message = useMessage();
const form = reactive({
  title: '',
  artist: '',
  album: '',
  lyrics: '',
  visibility: 'private' as MusicVisibility,
});
const visibilityOptions = [
  { label: '公开（所有人可搜索和播放）', value: 'public' },
  { label: '私密（只有自己可见）', value: 'private' },
];
const base = ref<MusicTrack | null>(null);
const loading = ref(false);
const saving = ref(false);
const coverFile = ref<File | null>(null);
const coverPreview = ref('');
const coverInput = ref<HTMLInputElement>();

const previewUrl = computed(
  () => coverPreview.value || musicCoverThumb(base.value?.coverUrl) || '',
);

const guard = useDirtyForm(
  () => [
    form.title,
    form.artist,
    form.album,
    form.lyrics,
    form.visibility,
    coverFile.value ? `${coverFile.value.name}:${coverFile.value.size}` : '',
  ],
  () => emit('update:show', false),
  '歌曲信息已经修改，关闭后不会保留。',
);
const { closeNow: closeTrackEditNow, confirmMaskClose: confirmTrackEditMask } = guard;

function releasePreview(): void {
  if (coverPreview.value) URL.revokeObjectURL(coverPreview.value);
  coverPreview.value = '';
  coverFile.value = null;
}

watch(
  () => props.show,
  async (open) => {
    if (!open || !props.track) return;

    releasePreview();
    loading.value = true;
    try {
      const detail = await musicApi.get(props.track.id);
      base.value = detail;
      form.title = detail.title;
      form.artist = detail.artist;
      form.album = detail.album;
      form.lyrics = detail.lyrics ?? '';
      form.visibility = detail.visibility;
      guard.markClean();
    } catch (error) {
      message.error((error as Error).message);
      emit('update:show', false);
    } finally {
      loading.value = false;
    }
  },
);

onBeforeUnmount(releasePreview);

function pickCover(): void {
  coverInput.value?.click();
}

function onCoverChange(event: Event): void {
  const file = (event.target as HTMLInputElement).files?.[0] ?? null;
  if (!file) return;
  if (!file.type.startsWith('image/')) {
    message.warning('请选择图片文件');
    return;
  }
  if (file.size > 5 * 1024 * 1024) {
    message.warning('封面不能超过 5MB');
    return;
  }

  releasePreview();
  coverFile.value = file;
  coverPreview.value = URL.createObjectURL(file);
}

async function save(): Promise<void> {
  const track = props.track;
  const source = base.value;
  if (!track || !source) return;

  const title = form.title.trim();
  if (!title) {
    message.warning('标题不能为空');
    return;
  }

  const changes: MusicUpdateInput = {};
  if (title !== source.title) changes.title = title;
  if (form.artist.trim() !== source.artist) changes.artist = form.artist.trim();
  if (form.album.trim() !== source.album) changes.album = form.album.trim();
  if (form.lyrics !== (source.lyrics ?? '')) changes.lyrics = form.lyrics;
  if (form.visibility !== source.visibility) changes.visibility = form.visibility;

  if (Object.keys(changes).length === 0 && !coverFile.value) {
    message.warning('没有需要保存的修改');
    return;
  }

  saving.value = true;
  try {
    const updated = await musicApi.updateWithCover(track.id, changes, coverFile.value);
    emit('saved', updated);
    closeTrackEditNow();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <FormDialog
    :show="show"
    title="编辑歌曲"
    width="md"
    @mask-click="confirmTrackEditMask"
    @esc="guard.closeNow"
    @update:show="(value) => !value && closeTrackEditNow()"
  >
    <NForm label-placement="top" size="small" :class="{ loading }">
      <div class="cover-row">
        <div class="cover-preview">
          <img
            v-if="previewUrl && !imageFailed(previewUrl)"
            :src="previewUrl"
            alt="封面预览"
            @error="markImageFailed(previewUrl)"
          />
          <IconMusic v-else />
        </div>
        <div class="cover-side">
          <span class="cover-title">封面</span>
          <span class="cover-hint">相同封面会自动复用文件库中的内容</span>
          <div class="cover-actions">
            <NButton size="tiny" :disabled="loading" @click="pickCover">
              <template #icon><IconImagePlus /></template>
              {{ previewUrl ? '更换封面' : '上传封面' }}
            </NButton>
            <NButton v-if="coverFile" size="tiny" quaternary @click="releasePreview">撤销</NButton>
          </div>
          <input ref="coverInput" type="file" accept="image/*" hidden @change="onCoverChange" />
        </div>
      </div>

      <FormField label="标题">
        <NInput v-model:value="form.title" :disabled="loading" />
      </FormField>
      <div class="two-col">
        <FormField label="歌手">
          <NInput v-model:value="form.artist" :disabled="loading" />
        </FormField>
        <FormField label="专辑">
          <NInput v-model:value="form.album" :disabled="loading" />
        </FormField>
      </div>
      <FormField
        label="歌词（LRC）"
        hint="翻译行和原文使用相同时间标签，会归为同一句；播放时可选择显示或隐藏翻译。"
      >
        <NInput
          v-model:value="form.lyrics"
          type="textarea"
          :autosize="{ minRows: 8, maxRows: 18 }"
          :disabled="loading"
          placeholder="每行格式：[00:00.00]歌词&#10;翻译使用相同时间标签再写一行：[00:00.00]翻译"
        />
      </FormField>
      <FormField label="歌曲可见性">
        <NSelect
          v-model:value="form.visibility"
          :options="visibilityOptions"
          :virtual-scroll="false"
          :disabled="loading"
        />
      </FormField>
    </NForm>

    <template #footer>
      <FormActions
        :loading="saving"
        :disabled="loading"
        @cancel="closeTrackEditNow()"
        @submit="save"
      />
    </template>
  </FormDialog>
</template>

<style scoped>
.cover-row {
  display: flex;
  gap: 0.75rem;
  align-items: center;
}

.cover-preview {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 5.5rem;
  height: 5.5rem;
  overflow: hidden;
  font-size: 1.75rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.cover-preview img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cover-side {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  min-width: 0;
}

.cover-title {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.cover-hint {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.cover-actions {
  display: flex;
  gap: 0.375rem;
  margin-top: 0.25rem;
}

.two-col {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0.625rem;
}

@media (max-width: 480px) {
  .two-col {
    grid-template-columns: 1fr;
  }
}
</style>
