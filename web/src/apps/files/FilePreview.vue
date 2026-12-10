<script setup lang="ts">
import IconDownload from '~icons/lucide/download';
import IconFile from '~icons/lucide/file';
import IconX from '~icons/lucide/x';
import { computed, onMounted, ref, watch } from 'vue';

import { filesApi } from '@/api/files';
import ImageViewer from '@/components/ImageViewer.vue';

const props = defineProps<{
  path: string;
  title: string;
  ext: string;
  mime: string;
}>();

const emit = defineEmits<{ close: [] }>();

const viewerOpen = ref(false);
const viewerStart = ref(0);
const currentPath = ref(props.path);
const currentTitle = ref(props.title);
const images = ref<Array<{ path: string; name: string }>>([]);

const IMAGE = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'ico', 'svg']);
const AUDIO = new Set(['mp3', 'wav', 'ogg', 'flac', 'm4a', 'aac']);
const VIDEO = new Set(['mp4', 'webm', 'mkv', 'mov']);

const kind = computed(() => {
  if (IMAGE.has(props.ext)) return 'image';
  if (AUDIO.has(props.ext)) return 'audio';
  if (VIDEO.has(props.ext)) return 'video';
  if (props.ext === 'pdf') return 'pdf';
  return 'other';
});

const url = computed(() => filesApi.rawUrl(currentPath.value));
const downloadUrl = computed(() => filesApi.downloadUrl(currentPath.value));
const viewerImages = computed(() =>
  (images.value.length > 0 ? images.value : [{ path: props.path, name: props.title }]).map(
    (item) => ({
      src: filesApi.rawUrl(item.path),
      name: item.name,
      downloadUrl: filesApi.downloadUrl(item.path),
    }),
  ),
);

function resetCurrent(): void {
  viewerOpen.value = false;
  currentPath.value = props.path;
  currentTitle.value = props.title;
  images.value = [];
  viewerStart.value = 0;
}

async function loadSiblings(): Promise<void> {
  if (kind.value !== 'image') return;

  const slash = props.path.lastIndexOf('/');
  const dir = slash <= 0 ? '/' : props.path.slice(0, slash);

  try {
    const result = await filesApi.list(dir, { pageSize: 200, sort: 'name', dir: 'asc' });
    const list = result.entries
      .filter(
        (entry) =>
          entry.kind === 'file' && (entry.mime.startsWith('image/') || IMAGE.has(entry.ext)),
      )
      .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'));

    images.value = list.map((entry) => ({ path: entry.path, name: entry.name }));
    viewerStart.value = Math.max(
      0,
      images.value.findIndex((item) => item.path === currentPath.value),
    );
  } catch {
    images.value = [{ path: currentPath.value, name: currentTitle.value }];
    viewerStart.value = 0;
  }
}

function openViewer(): void {
  const list =
    images.value.length > 0
      ? images.value
      : [{ path: currentPath.value, name: currentTitle.value }];
  viewerStart.value = Math.max(
    0,
    list.findIndex((item) => item.path === currentPath.value),
  );
  viewerOpen.value = true;
}

function onViewerChange(index: number): void {
  const image = images.value[index];
  if (!image) return;
  currentPath.value = image.path;
  currentTitle.value = image.name;
}

watch(
  () => props.path,
  () => {
    resetCurrent();
    void loadSiblings();
  },
);

onMounted(() => {
  void loadSiblings();
});
</script>

<template>
  <div class="preview">
    <header class="preview-head">
      <span class="path" :title="currentPath">{{ currentPath }}</span>
      <a class="download" :href="downloadUrl">
        <IconDownload />
        <span>下载</span>
      </a>
      <button class="close-btn" title="关闭，返回上一级" @click="emit('close')">
        <IconX />
        <span>关闭</span>
      </button>
    </header>

    <div class="stage">
      <img
        v-if="kind === 'image'"
        v-image-fallback
        :src="url"
        :alt="currentTitle"
        class="image"
        title="点击查看大图"
        @click="openViewer"
      />

      <audio v-else-if="kind === 'audio'" :src="url" controls class="audio" />

      <video v-else-if="kind === 'video'" :src="url" controls class="video" />

      <iframe v-else-if="kind === 'pdf'" :src="url" class="pdf" title="PDF" />

      <div v-else class="other">
        <IconFile class="other-icon" />
        <p class="other-title">无法预览这个文件</p>
        <p class="other-hint">可以下载到本地打开</p>
        <a class="download primary" :href="downloadUrl">
          <IconDownload />
          下载文件
        </a>
      </div>
    </div>

    <ImageViewer
      v-if="viewerOpen"
      :images="viewerImages"
      :start="viewerStart"
      @change="onViewerChange"
      @close="viewerOpen = false"
    />
  </div>
</template>

<style scoped>
.preview {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.preview-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.75rem;
  align-items: center;
  height: 2.25rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.path {
  flex: 1;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.download {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text);
  text-decoration: none;
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.download:hover {
  background: var(--h-hover);
}

.close-btn {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.close-btn:hover {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 12%, transparent);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.download.primary {
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: transparent;
}

.stage {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  min-height: 0;
  padding: 1rem;
  overflow: hidden;
  background:
    radial-gradient(circle at 50% 0%, var(--h-primary-soft), transparent 60%), var(--h-surface-2);
}

.image,
.video,
.pdf {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  border-radius: 0.5rem;
  box-shadow: var(--h-shadow);
}

.image {
  cursor: zoom-in;
}

.pdf {
  width: 100%;
  height: 100%;
  border: 0;
}

.audio {
  width: min(28rem, 100%);
}

.other {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  align-items: center;
  color: var(--h-text-dim);
}

.other-icon {
  font-size: 3rem;
  color: var(--h-primary);
  opacity: 0.8;
}

.other-title {
  margin: 0.5rem 0 0;
  font-size: 0.875rem;
  color: var(--h-text);
}

.other-hint {
  margin: 0 0 0.75rem;
  font-size: 0.75rem;
}
</style>
