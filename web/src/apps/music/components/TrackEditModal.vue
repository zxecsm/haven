<script setup lang="ts">
import IconFilm from '~icons/lucide/film';
import IconImagePlus from '~icons/lucide/image-plus';
import IconMusic from '~icons/lucide/music';
import IconPlay from '~icons/lucide/play';
import IconTrash2 from '~icons/lucide/trash-2';
import IconUpload from '~icons/lucide/upload';
import { NButton, NForm, NInput, useMessage } from 'naive-ui';
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue';

import { musicApi, type MusicUpdateInput } from '@/api/music';
import { useAuthStore } from '@/stores/auth';
import { useDirtyForm } from '@/composables/useDirtyForm';
import { useSafeDialog } from '@/composables/useSafeDialog';
import type { MusicTrack, MusicVisibility } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { formatLimitSize } from '@/utils/limits';
import { musicCoverThumb } from '@/utils/musicCover';
import {
  MUSIC_VIDEO_ACCEPT,
  formatMusicVideoSize,
  validateMusicVideoFile,
} from '@/utils/musicVideo';
import { useUploadStore } from '@/uploads/queue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import Select from '@/components/ui/Select.vue';

const props = defineProps<{
  show: boolean;
  track: MusicTrack | null;
}>();

const emit = defineEmits<{
  'update:show': [value: boolean];
  saved: [track: MusicTrack];
  /** 后台任务（MV 上传 / 删除）改了歌曲，只同步列表，不提示「歌曲信息已更新」 */
  patched: [track: MusicTrack];
  playVideo: [track: MusicTrack];
}>();

const message = useMessage();
const dialog = useSafeDialog();
const uploads = useUploadStore();
const auth = useAuthStore();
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
/** 详情请求序号：快速关闭 / 换歌时丢弃迟到的响应 */
let loadSeq = 0;
/** 详情请求在途时完成的 MV 结果，详情返回后补回去 */
let videoPatch: MusicTrack | null = null;
const loading = ref(false);
const saving = ref(false);
const coverFile = ref<File | null>(null);
const coverPreview = ref('');
const coverInput = ref<HTMLInputElement>();
const videoInput = ref<HTMLInputElement>();
const videoLimit = ref(0);
const videoHint = computed(
  () =>
    `支持 MP4 / M4V / WebM${videoLimit.value > 0 ? `，最大 ${formatMusicVideoSize(videoLimit.value)}` : ''}；建议 MP4（H.264 + AAC）。上传会进入后台队列，可以关闭弹窗继续传。`,
);
const videoBusy = computed(() =>
  uploads.tasks.some(
    (task) =>
      task.target === 'music-video' &&
      task.meta.trackId === props.track?.id &&
      (task.status === 'queued' || task.status === 'uploading'),
  ),
);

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

async function loadVideoLimit(): Promise<void> {
  try {
    videoLimit.value = (await musicApi.videoLimit()).maxBytes;
  } catch {
    videoLimit.value = 0;
  }
}

/**
 * MV 上传 / 删除完成后只回写视频相关字段：
 * 必须弹窗还开着、编辑的还是同一首歌，否则会覆盖用户正在编辑的其它歌曲。
 */
function applyVideoResult(updated: MusicTrack): void {
  const current = base.value;
  if (!props.show || !current || current.id !== updated.id || props.track?.id !== updated.id)
    return;

  // 详情请求发出后、返回前完成的 MV 变更，等详情回来再合并一次
  if (loading.value) videoPatch = updated;
  base.value = { ...current, ...videoFieldsOf(updated) };
}

/** 只取视频相关字段，避免把整条歌曲数据盖到正在编辑的表单上 */
function videoFieldsOf(track: MusicTrack): Pick<MusicTrack, 'hasVideo' | 'videoUrl' | 'videoSize'> {
  return {
    hasVideo: track.hasVideo,
    videoUrl: track.videoUrl,
    videoSize: track.videoSize,
  };
}

watch(
  () => [props.show, props.track?.id] as const,
  async ([open]) => {
    const track = props.track;
    const seq = ++loadSeq;
    releasePreview();
    loading.value = false;

    // 弹窗关闭或换歌时先清掉上一首的详情，避免封面 / MV 状态短暂串到当前歌曲
    base.value = track ? { ...track } : null;
    if (!open || !track) {
      videoPatch = null;
      return;
    }
    if (videoPatch?.id !== track.id) videoPatch = null;

    // 列表项缺歌词和完整封面，先填一版，详情返回后再覆盖
    form.title = track.title;
    form.artist = track.artist;
    form.album = track.album;
    form.lyrics = track.lyrics ?? '';
    form.visibility = track.visibility;
    guard.markClean();

    void loadVideoLimit();
    loading.value = true;
    try {
      const detail = await musicApi.get(track.id);
      if (seq !== loadSeq) return;
      base.value = videoPatch ? { ...detail, ...videoFieldsOf(videoPatch) } : detail;
      videoPatch = null;
      form.title = detail.title;
      form.artist = detail.artist;
      form.album = detail.album;
      form.lyrics = detail.lyrics ?? '';
      form.visibility = detail.visibility;
      guard.markClean();
    } catch (error) {
      if (seq !== loadSeq) return;
      message.error((error as Error).message);
      emit('update:show', false);
    } finally {
      if (seq === loadSeq) loading.value = false;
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
  if (file.size > auth.runtimeLimits.musicCoverMaxBytes) {
    message.warning(`封面不能超过 ${formatLimitSize(auth.runtimeLimits.musicCoverMaxBytes)}`);
    return;
  }

  releasePreview();
  coverFile.value = file;
  coverPreview.value = URL.createObjectURL(file);
}

function pickVideo(): void {
  videoInput.value?.click();
}

function onVideoChange(event: Event): void {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0] ?? null;
  input.value = '';
  const track = props.track;
  if (!file || !track) return;

  const problem = validateMusicVideoFile(file, videoLimit.value);
  if (problem) {
    message.warning(problem);
    return;
  }

  uploads.enqueue({
    target: 'music-video',
    file,
    meta: { trackId: track.id },
    onSuccess: (result) => {
      const updated = result as MusicTrack;
      // 后台任务属于这首歌：列表 / 播放条始终同步
      emit('patched', updated);
      // 只有还在编辑同一首歌时才动表单
      applyVideoResult(updated);
      message.success(`《${updated.title}》MV 已上传`);
    },
    onError: (error) => message.error(error.message),
  });
}

function deleteVideo(): void {
  const track = props.track;
  const current = base.value;
  if (!track || !current || current.id !== track.id || !current.hasVideo) return;

  dialog.warning({
    title: '删除 MV',
    content: `确定删除《${track.title}》的 MV 吗？音频和歌曲信息不会受影响。`,
    positiveText: '删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const updated = await musicApi.removeVideo(track.id);
        emit('patched', updated);
        applyVideoResult(updated);
        message.success('MV 已删除');
      } catch (error) {
        message.error((error as Error).message);
      }
    },
  });
}

async function save(): Promise<void> {
  const track = props.track;
  const source = base.value;
  if (!track || !source || source.id !== track.id) return;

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

      <FormField label="MV" :hint="videoHint">
        <div class="mv-row">
          <NButton
            size="tiny"
            :loading="videoBusy"
            :disabled="loading || videoBusy"
            @click="pickVideo"
          >
            <template #icon><IconUpload /></template>
            {{ base?.hasVideo ? '更换 MV' : '上传 MV' }}
          </NButton>
          <NButton v-if="base?.hasVideo" size="tiny" @click="emit('playVideo', base)">
            <template #icon><IconPlay /></template>
            播放
          </NButton>
          <NButton
            v-if="base?.hasVideo"
            size="tiny"
            quaternary
            type="error"
            :disabled="videoBusy"
            @click="deleteVideo"
          >
            <template #icon><IconTrash2 /></template>
            删除
          </NButton>
          <span class="mv-meta">
            <template v-if="base?.hasVideo">
              <IconFilm />
              已上传 · {{ formatMusicVideoSize(base.videoSize) }}
            </template>
            <template v-else>未上传</template>
          </span>
        </div>
        <input
          ref="videoInput"
          type="file"
          :accept="MUSIC_VIDEO_ACCEPT"
          hidden
          @change="onVideoChange"
        />
      </FormField>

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
      <FormField label="歌曲可见性">
        <Select v-model:value="form.visibility" :options="visibilityOptions" :disabled="loading" />
      </FormField>
      <FormField
        label="歌词（LRC）"
        hint="翻译行和原文使用相同时间标签，会归为同一句；播放时可选择显示或隐藏翻译。"
      >
        <NInput
          v-model:value="form.lyrics"
          type="textarea"
          :autosize="{ minRows: 6, maxRows: 18 }"
          :disabled="loading"
          placeholder="每行格式：[00:00.00]歌词&#10;翻译使用相同时间标签再写一行：[00:00.00]翻译"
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

.cover-actions {
  display: flex;
  gap: 0.375rem;
  margin-top: 0.25rem;
}

.mv-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  align-items: center;
}

.mv-meta {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  margin-left: 0.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.mv-meta svg {
  width: 0.75rem;
  height: 0.75rem;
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
