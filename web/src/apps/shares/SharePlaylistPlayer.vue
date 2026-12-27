<script setup lang="ts">
import IconFilm from '~icons/lucide/film';
import IconMusic from '~icons/lucide/music';
import IconPause from '~icons/lucide/pause';
import IconPlay from '~icons/lucide/play';
import IconRepeat from '~icons/lucide/repeat';
import IconRepeat1 from '~icons/lucide/repeat-1';
import IconSave from '~icons/lucide/save';
import IconShuffle from '~icons/lucide/shuffle';
import IconX from '~icons/lucide/x';
import { useEventListener } from '@vueuse/core';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import { formatDuration, parseLyrics } from '@/api/music';
import PlayerControls from '@/apps/music/components/PlayerControls.vue';
import PlayerProgress from '@/apps/music/components/PlayerProgress.vue';
import PlayerRate from '@/apps/music/components/PlayerRate.vue';
import PlayerVolume from '@/apps/music/components/PlayerVolume.vue';
import LyricsView from '@/apps/music/components/LyricsView.vue';
import VirtualList from '@/components/VirtualList.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import { useSettingsStore } from '@/stores/settings';
import { useVolumeHudStore } from '@/stores/volumeHud';
import type { PublicPlaylistShare } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { usePlayModePref, useVolumePref } from '@/utils/musicPrefs';
import { createShuffleOrder, stepShuffleOrder, syncShuffleOrder } from '@/utils/musicShuffle';
import { BASE_FONT_SIZE } from '@/utils/rem';

type ShareTrack = PublicPlaylistShare['tracks'][number];

const props = withDefaults(
  defineProps<{
    tracks: ShareTrack[];
    canSave?: boolean;
    savingTrackId?: string;
    loadLyrics?: (trackId: string) => Promise<string>;
  }>(),
  {
    canSave: true,
    savingTrackId: '',
    loadLyrics: undefined,
  },
);

const emit = defineEmits<{
  'save-track': [trackId: string];
}>();

const audio = ref<HTMLAudioElement | null>(null);
const currentIndex = ref(0);
/** 本次随机会话的播放顺序；离开随机模式即丢弃，再次进入重新生成 */
const shuffleOrder = ref<string[]>([]);
const playing = ref(false);
/** 缓冲中：已经发出播放指令，浏览器还没攒够可播放的数据 */
const buffering = ref(false);
const currentTime = ref(0);
const duration = ref(0);
/** 音量和播放模式与音乐播放器共用同一份 localStorage 偏好 */
const volume = useVolumePref();
const rate = ref(1);
const mode = usePlayModePref();
const error = ref('');
const showLyrics = ref(true);
const showTranslation = ref(true);
const showVideo = ref(false);
const lyricsLoading = ref(false);
const lyricsLines = ref<Array<{ time: number; text: string; translation: string }>>([]);
const lyricsCache = new Map<string, Array<{ time: number; text: string; translation: string }>>();
let lyricsSeq = 0;

const settings = useSettingsStore();
const volumeHud = useVolumeHudStore();
const currentTrack = computed(() => props.tracks[currentIndex.value] ?? null);
/** 歌单里只要有一首带 MV，就给所有行预留 MV 按钮位，保证时长列对齐 */
const hasAnyVideo = computed(() => props.tracks.some((track) => track.hasVideo));
const trackRowSize = computed(() => Math.round(3 * BASE_FONT_SIZE * settings.scale));
/** 列表上下留白移入滚动内容内部，滚动条贴卡片上下边缘 */
const trackInsetY = computed(() => Math.round(0.75 * BASE_FONT_SIZE * settings.scale));
const trackListHeight = computed(() => {
  const rows = Math.max(1, props.tracks.length);
  return `min(50vh, ${rows * trackRowSize.value + 4 + trackInsetY.value * 2}px)`;
});
const hasTranslation = computed(() => lyricsLines.value.some((line) => line.translation));
const modeLabel = computed(
  () => ({ all: '列表循环', one: '单曲循环', shuffle: '随机播放' })[mode.value],
);
const coverStyle = computed(() => {
  const url = currentTrack.value?.coverUrl;
  return url ? { backgroundImage: `url(${JSON.stringify(url)})` } : {};
});
const currentSubtitle = computed(() => {
  const track = currentTrack.value;
  if (!track) return '';
  return [track.artist, track.album].filter(Boolean).join(' · ') || '未知歌手';
});

function resetShuffleOrder(): void {
  if (mode.value !== 'shuffle') {
    shuffleOrder.value = [];
    return;
  }
  shuffleOrder.value = createShuffleOrder(
    props.tracks.map((track) => track.id),
    currentTrack.value?.id ?? null,
  );
}

function reconcileShuffleOrder(): void {
  if (mode.value !== 'shuffle') {
    shuffleOrder.value = [];
    return;
  }
  const ids = props.tracks.map((track) => track.id);
  shuffleOrder.value =
    shuffleOrder.value.length > 0
      ? syncShuffleOrder(shuffleOrder.value, ids, currentTrack.value?.id ?? null)
      : createShuffleOrder(ids, currentTrack.value?.id ?? null);
}

watch(
  mode,
  (value) => {
    if (value === 'shuffle') resetShuffleOrder();
    else shuffleOrder.value = [];
  },
  { immediate: true },
);

watch(
  () => props.tracks.map((track) => track.id),
  () => reconcileShuffleOrder(),
);

watch(volume, (value) => {
  if (audio.value) audio.value.volume = value;
});

watch(rate, (value) => {
  if (audio.value) audio.value.playbackRate = value;
});

async function loadCurrentLyrics(): Promise<void> {
  const track = currentTrack.value;
  const seq = ++lyricsSeq;
  lyricsLines.value = [];
  if (!track?.hasLyrics || !props.loadLyrics) {
    lyricsLoading.value = false;
    return;
  }
  const cached = lyricsCache.get(track.id);
  if (cached) {
    lyricsLines.value = cached;
    lyricsLoading.value = false;
    return;
  }
  lyricsLoading.value = true;
  try {
    const raw = await props.loadLyrics(track.id);
    if (seq !== lyricsSeq) return;
    const lines = parseLyrics(raw);
    lyricsCache.set(track.id, lines);
    lyricsLines.value = lines;
  } catch {
    if (seq === lyricsSeq) lyricsLines.value = [];
  } finally {
    if (seq === lyricsSeq) lyricsLoading.value = false;
  }
}

watch(
  () => currentTrack.value?.id,
  () => {
    showVideo.value = false;
    void loadCurrentLyrics();
  },
  { immediate: true },
);

function openVideo(): void {
  if (!currentTrack.value?.hasVideo || !currentTrack.value.videoUrl) return;
  audio.value?.pause();
  showVideo.value = true;
}

/** 直接从列表某一行打开 MV：切到该曲目但暂不播放音频，避免与视频声音重叠 */
async function openTrackVideo(index: number): Promise<void> {
  const track = props.tracks[index];
  if (!track?.hasVideo || !track.videoUrl) return;
  audio.value?.pause();
  if (index !== currentIndex.value) {
    currentIndex.value = index;
    currentTime.value = 0;
    duration.value = 0;
    await nextTick();
    audio.value?.load();
  }
  showVideo.value = true;
}

function playAudio(): Promise<void> {
  const element = audio.value;
  if (!element) return Promise.resolve();
  return element
    .play()
    .then(() => {
      error.value = '';
    })
    .catch(() => {
      error.value = '播放失败，请重试';
    });
}

function toggle(): void {
  const element = audio.value;
  if (!element) return;
  if (element.paused) void playAudio();
  else element.pause();
}

async function selectTrack(index: number): Promise<void> {
  if (!props.tracks[index]) return;
  const changed = index !== currentIndex.value;
  currentIndex.value = index;
  currentTime.value = 0;
  duration.value = 0;
  if (changed) {
    await nextTick();
    audio.value?.load();
  } else if (audio.value) {
    audio.value.currentTime = 0;
  }
  await playAudio();
}

async function next(auto = false): Promise<void> {
  if (props.tracks.length === 0) return;
  if (auto && mode.value === 'one') {
    currentTime.value = 0;
    if (audio.value) audio.value.currentTime = 0;
    await playAudio();
    return;
  }

  if (mode.value === 'shuffle') {
    if (shuffleOrder.value.length === 0) resetShuffleOrder();
    const nextId = stepShuffleOrder(shuffleOrder.value, currentTrack.value?.id ?? null, 1);
    const index = nextId ? props.tracks.findIndex((track) => track.id === nextId) : -1;
    if (index >= 0) await selectTrack(index);
    return;
  }

  const nextIndex = currentIndex.value + 1;
  await selectTrack(nextIndex >= props.tracks.length ? 0 : nextIndex);
}

function previous(): void {
  const element = audio.value;
  if (!element) return;
  if (element.currentTime > 3) {
    element.currentTime = 0;
    currentTime.value = 0;
    return;
  }
  if (mode.value === 'shuffle') {
    if (shuffleOrder.value.length === 0) resetShuffleOrder();
    const prevId = stepShuffleOrder(shuffleOrder.value, currentTrack.value?.id ?? null, -1);
    const index = prevId ? props.tracks.findIndex((track) => track.id === prevId) : -1;
    if (index >= 0) void selectTrack(index);
    return;
  }
  const index = currentIndex.value - 1;
  void selectTrack(index < 0 ? props.tracks.length - 1 : index);
}

function seek(value: number): void {
  if (!audio.value) return;
  audio.value.currentTime = value;
  currentTime.value = value;
}

function cycleMode(): void {
  mode.value = mode.value === 'all' ? 'one' : mode.value === 'one' ? 'shuffle' : 'all';
}

function changeVolumeBy(delta: number): void {
  const next = Math.min(1, Math.max(0, Math.round((volume.value + delta) * 100) / 100));
  volume.value = next;
  volumeHud.show(next);
}

function isTextInputTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  return Boolean(element?.closest('input, textarea, select, [contenteditable="true"]'));
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  const element = target as HTMLElement | null;
  return Boolean(
    element?.closest(
      'input, textarea, select, button, a, [contenteditable="true"], [role="button"]',
    ),
  );
}

function onGlobalKeydown(event: KeyboardEvent): void {
  // MV 播放时把快捷键让给 video 元素（空格/方向键用于视频控制），避免同时触发后台音频
  if (showVideo.value) {
    if (event.key === 'Escape') showVideo.value = false;
    return;
  }
  if (event.code === 'Space') {
    if (
      event.ctrlKey ||
      event.metaKey ||
      event.altKey ||
      event.repeat ||
      isInteractiveTarget(event.target)
    ) {
      return;
    }
    event.preventDefault();
    toggle();
    return;
  }

  if (isTextInputTarget(event.target)) return;
  if (!(event.ctrlKey || event.metaKey) || event.altKey) return;
  if (event.key === 'ArrowLeft') {
    event.preventDefault();
    previous();
  } else if (event.key === 'ArrowRight') {
    event.preventDefault();
    void next();
  } else if (event.key === 'ArrowUp') {
    event.preventDefault();
    changeVolumeBy(0.05);
  } else if (event.key === 'ArrowDown') {
    event.preventDefault();
    changeVolumeBy(-0.05);
  }
}

useEventListener(window, 'keydown', onGlobalKeydown);

function onLoadedMetadata(): void {
  const element = audio.value;
  if (!element) return;
  duration.value = Number.isFinite(element.duration) ? element.duration : 0;
  element.volume = volume.value;
  element.playbackRate = rate.value;
}

function onTimeUpdate(): void {
  if (audio.value) currentTime.value = audio.value.currentTime;
}

function onEnded(): void {
  buffering.value = false;
  void next(true);
}

function onAudioPause(): void {
  playing.value = false;
  buffering.value = false;
}

function onAudioError(): void {
  buffering.value = false;
  error.value = '音频加载失败，请稍后重试';
}

onBeforeUnmount(() => {
  audio.value?.pause();
});
</script>

<template>
  <section class="h-share-player">
    <div class="h-share-player-bg" :style="coverStyle" />

    <div v-if="currentTrack" class="now-playing">
      <div class="cover">
        <img
          v-if="currentTrack.coverUrl && !imageFailed(currentTrack.coverUrl)"
          :src="currentTrack.coverUrl"
          :alt="currentTrack.title"
          @error="markImageFailed(currentTrack.coverUrl)"
        />
        <IconMusic v-else class="cover-placeholder" />
        <button
          class="cover-toggle"
          :title="playing ? '暂停' : '播放'"
          :aria-label="playing ? '暂停' : '播放'"
          @click="toggle"
        >
          <IconPause v-if="playing" />
          <IconPlay v-else />
        </button>
      </div>

      <div class="now-info">
        <span class="now-kicker">正在播放</span>
        <MarqueeText
          as="h3"
          class="now-title"
          mode="always"
          :speed="30"
          :text="currentTrack.title"
        />
        <MarqueeText as="p" class="now-sub" mode="always" :speed="30" :text="currentSubtitle" />

        <PlayerProgress :current-time="currentTime" :duration="duration" @seek="seek" />

        <div class="now-controls">
          <PlayerRate :rate="rate" @update:rate="rate = $event" />
          <PlayerControls
            :playing="playing"
            :buffering="buffering"
            :can-play="Boolean(currentTrack)"
            @toggle="toggle"
            @previous="previous"
            @next="next()"
          />
          <button
            class="mode-btn"
            :class="{ on: mode !== 'all' }"
            :title="modeLabel"
            :aria-label="modeLabel"
            @click="cycleMode"
          >
            <IconShuffle v-if="mode === 'shuffle'" />
            <IconRepeat1 v-else-if="mode === 'one'" />
            <IconRepeat v-else />
          </button>
          <div class="now-tools">
            <button
              v-if="currentTrack.hasVideo"
              class="lyrics-toggle"
              title="播放 MV"
              aria-label="播放 MV"
              @click="openVideo"
            >
              <IconFilm />
              MV
            </button>
            <button
              v-if="currentTrack.hasLyrics"
              class="lyrics-toggle"
              :class="{ on: showLyrics }"
              :title="showLyrics ? '收起歌词' : '显示歌词'"
              :aria-label="showLyrics ? '收起歌词' : '显示歌词'"
              @click="showLyrics = !showLyrics"
            >
              歌词
            </button>
          </div>
          <PlayerVolume :volume="volume" @update:volume="volume = $event" />
        </div>

        <p v-if="error" class="now-error">{{ error }}</p>
      </div>
    </div>

    <div v-if="currentTrack?.hasLyrics && showLyrics" class="lyrics-panel">
      <div class="lyrics-head">
        <span>歌词</span>
        <button
          v-if="hasTranslation"
          class="translation-toggle"
          :class="{ on: showTranslation }"
          :title="showTranslation ? '隐藏翻译' : '显示翻译'"
          :aria-label="showTranslation ? '隐藏翻译' : '显示翻译'"
          @click="showTranslation = !showTranslation"
        >
          译
        </button>
      </div>
      <p v-if="lyricsLoading" class="lyrics-loading">歌词加载中…</p>
      <div v-else class="lyrics-body">
        <LyricsView
          :lines="lyricsLines"
          :current-time="currentTime"
          :show-translation="showTranslation"
          empty-text="这首歌暂时没有歌词"
          @seek="seek"
        />
      </div>
    </div>

    <div class="track-list">
      <VirtualList
        class="track-virtual"
        padding-right="0.75rem"
        :style="{ '--track-row-height': `${trackRowSize}px` }"
        :items="tracks"
        :item-size="trackRowSize"
        key-field="id"
        :height="trackListHeight"
        :padding-top="trackInsetY"
        :padding-bottom="4 + trackInsetY"
      >
        <template #default="{ item: track, index }">
          <div class="track" :class="{ active: currentTrack?.id === track.id }">
            <button class="track-main" @click="selectTrack(index)">
              <span class="track-index">
                <IconPause v-if="currentTrack?.id === track.id && playing" />
                <IconPlay v-else-if="currentTrack?.id === track.id" />
                <template v-else>{{ index + 1 }}</template>
              </span>
              <img
                v-if="track.coverUrl && !imageFailed(track.coverUrl)"
                class="track-cover"
                :src="track.coverUrl"
                alt=""
                @error="markImageFailed(track.coverUrl)"
              />
              <span v-else class="track-cover blank"><IconMusic /></span>
              <span class="track-title">
                <MarqueeText
                  class="track-title-name"
                  mode="hover"
                  :speed="30"
                  :text="track.title"
                />
                <MarqueeText
                  class="track-title-sub"
                  mode="hover"
                  :speed="30"
                  :text="[track.artist, track.album].filter(Boolean).join(' · ') || '未知歌手'"
                />
              </span>
            </button>
            <div class="track-side">
              <button
                v-if="track.hasVideo"
                class="track-mv"
                title="播放 MV"
                aria-label="播放 MV"
                @click="openTrackVideo(index)"
              >
                <IconFilm />
              </button>
              <!-- 有 MV 的歌单给所有行预留位置，时长和保存按钮不会错行 -->
              <span v-else-if="hasAnyVideo" class="track-mv-placeholder" aria-hidden="true" />
              <span class="track-time">{{ formatDuration(track.duration) }}</span>
              <button
                v-if="canSave"
                class="track-save"
                :disabled="savingTrackId === track.id"
                title="保存单曲到我的音乐"
                aria-label="保存单曲到我的音乐"
                @click="emit('save-track', track.id)"
              >
                <IconSave />
              </button>
            </div>
          </div>
        </template>
      </VirtualList>
    </div>

    <audio
      ref="audio"
      class="audio"
      :src="currentTrack?.streamUrl"
      preload="auto"
      @loadedmetadata="onLoadedMetadata"
      @timeupdate="onTimeUpdate"
      @play="playing = true"
      @playing="buffering = false"
      @waiting="buffering = true"
      @stalled="buffering = true"
      @canplay="buffering = false"
      @pause="onAudioPause"
      @ended="onEnded"
      @error="onAudioError"
    />

    <Teleport to="body">
      <div v-if="showVideo && currentTrack?.videoUrl" class="mv-overlay">
        <div class="mv-window">
          <div class="mv-head">
            <span class="mv-title">{{ currentTrack.title }} · MV</span>
            <button class="mv-close" title="关闭" aria-label="关闭" @click="showVideo = false">
              <IconX />
            </button>
          </div>
          <video
            :src="currentTrack.videoUrl"
            :poster="currentTrack.coverUrl || undefined"
            controls
            autoplay
            playsinline
          />
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.h-share-player {
  position: relative;
  padding: 0.75rem;
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface-2) 55%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
}

.h-share-player-bg {
  position: absolute;
  inset: -20%;
  background-position: center;
  background-size: cover;
  opacity: 0.16;
  filter: blur(3rem);
  pointer-events: none;
}

.now-playing {
  position: relative;
  display: grid;
  grid-template-columns: minmax(7rem, 10rem) minmax(0, 1fr);
  gap: 1.25rem;
  align-items: center;
  padding: 1rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.cover {
  position: relative;
  width: 100%;
  overflow: hidden;
  aspect-ratio: 1;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: 0 0.75rem 1.75rem rgba(0, 0, 0, 0.24);
}

.cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cover-placeholder {
  width: 100%;
  height: 100%;
  padding: 2rem;
}

.cover-toggle {
  position: absolute;
  right: 0.5rem;
  bottom: 0.5rem;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 0;
  border-radius: 50%;
  box-shadow: 0 0.25rem 0.75rem color-mix(in oklab, var(--h-primary) 45%, transparent);
  transition: transform 0.12s ease;
}

.cover-toggle:hover {
  transform: scale(1.06);
  background: var(--h-primary-hover);
}

.now-info {
  min-width: 0;
}

.now-kicker {
  font-size: 0.625rem;
  font-weight: 600;
  color: var(--h-primary);
  letter-spacing: 0.12em;
}

.now-title {
  margin: 0.1875rem 0 0;
  overflow: hidden;
  font-size: 1.125rem;
  font-weight: 600;
  color: var(--h-text-strong);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.now-sub {
  margin: 0.1875rem 0 0.75rem;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.now-controls {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem 0.5rem;
  align-items: center;
  justify-content: space-between;
  margin-top: 0.5rem;
}

.now-tools {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.mode-btn {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
  transition:
    color 0.15s ease,
    background 0.15s ease;
}

.mode-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.mode-btn.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.now-error {
  margin: 0.5rem 0 0;
  font-size: 0.6875rem;
  color: var(--h-danger);
}

.lyrics-toggle {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.5rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

/* 图标按文字基线排版会偏下，统一用 flex 居中 */
.lyrics-toggle svg {
  display: block;
  flex: none;
}

.lyrics-toggle:hover,
.lyrics-toggle.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.lyrics-panel {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 13rem;
  margin-top: 0.75rem;
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface) 65%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.mv-overlay {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1.5rem;
  background: rgba(0, 0, 0, 0.72);
}

.mv-window {
  width: min(72rem, 100%);
  overflow: hidden;
  background: #000;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 0.75rem;
  box-shadow: 0 1.5rem 4rem rgba(0, 0, 0, 0.45);
}

.mv-head {
  position: relative;
  display: flex;
  gap: 0.75rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.5rem 0.75rem;
  font-size: 0.75rem;
  color: rgba(255, 255, 255, 0.86);
  background: #111;
}

.mv-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mv-close {
  position: relative;
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  color: inherit;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.mv-close:hover {
  background: rgba(255, 255, 255, 0.12);
}

.mv-window video {
  display: block;
  width: 100%;
  max-height: calc(100vh - 8rem);
  background: #000;
}

.lyrics-head {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  padding: 0.375rem 0.5rem 0 0.75rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.translation-toggle {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  font-family: inherit;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

.translation-toggle:hover,
.translation-toggle.on {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.lyrics-body {
  flex: 1;
  min-height: 0;
}

.lyrics-loading {
  display: flex;
  flex: 1;
  align-items: center;
  justify-content: center;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.track-list {
  position: relative;
  /* 抵消外层 .h-share-player 的右 / 下内边距，让虚拟列表滚动条贴到卡片右侧和底部 */
  margin-right: -0.75rem;
  margin-bottom: -0.75rem;
}

.track-virtual {
  width: 100%;
}

.track {
  box-sizing: border-box;
  display: flex;
  gap: 0.125rem;
  align-items: center;
  width: 100%;
  height: var(--track-row-height, 3rem);
  padding: 0 0.125rem 0 0;
  border-radius: 0.5rem;
}

@media (hover: hover) {
  .track:hover:not(.active) {
    background: var(--h-hover);
  }
}

.track.active {
  background: var(--h-primary-soft);
  box-shadow: inset 2px 0 0 var(--h-primary);
}

.track-main {
  display: flex;
  flex: 1;
  gap: 0.625rem;
  align-items: center;
  min-width: 0;
  padding: 0.4375rem 0.375rem 0.4375rem 0.5rem;
  font-family: inherit;
  color: var(--h-text);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.5rem;
}

.track-side {
  display: flex;
  flex: none;
  gap: 0.125rem;
  align-items: center;
}

/* MV 按钮和占位条等宽：歌单里出现 MV 后，各行的时长与保存按钮仍能对齐 */
.track-mv,
.track-mv-placeholder {
  flex: none;
  width: 2rem;
  height: 2rem;
}

.track-mv {
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.track-mv:hover {
  background: var(--h-primary-soft);
}

.track-save {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.track-save:hover:not(:disabled) {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.track-save:disabled {
  cursor: wait;
  opacity: 0.45;
}

.track-index {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.track-cover {
  width: 2rem;
  height: 2rem;
  object-fit: cover;
  border-radius: 0.375rem;
}

.track-cover.blank {
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
}

.track-title {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.track-title-name {
  min-width: 0;
  font-size: 0.75rem;
  font-weight: 600;
}

.track-title-sub {
  min-width: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.track-time {
  flex: none;
  min-width: 2.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.audio {
  display: none;
}

@media (max-width: 640px) {
  .now-playing {
    grid-template-columns: 1fr;
    gap: 0.75rem;
    justify-items: center;
    text-align: center;
  }

  .cover {
    width: 7.5rem;
  }

  .now-info {
    width: 100%;
  }

  .now-sub {
    margin-bottom: 0.5rem;
  }

  .now-controls {
    justify-content: center;
  }

  .now-tools {
    margin-left: 0;
  }
}
</style>
