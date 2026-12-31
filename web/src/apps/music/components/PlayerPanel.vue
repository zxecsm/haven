<script setup lang="ts">
import { useStorage } from '@vueuse/core';
import IconAlignCenter from '~icons/lucide/align-center';
import IconAlignLeft from '~icons/lucide/align-left';
import IconAlignRight from '~icons/lucide/align-right';
import IconCast from '~icons/lucide/cast';
import IconChevronDown from '~icons/lucide/chevron-down';
import IconDownload from '~icons/lucide/download';
import IconEllipsis from '~icons/lucide/ellipsis';
import IconFilm from '~icons/lucide/film';
import IconHeart from '~icons/lucide/heart';
import IconListPlus from '~icons/lucide/list-plus';
import IconMaximize2 from '~icons/lucide/maximize-2';
import IconMinimize2 from '~icons/lucide/minimize-2';
import IconMinus from '~icons/lucide/minus';
import IconMusic from '~icons/lucide/music';
import IconPencil from '~icons/lucide/pencil';
import IconPlus from '~icons/lucide/plus';
import IconRepeat from '~icons/lucide/repeat';
import IconRepeat1 from '~icons/lucide/repeat-1';
import IconShuffle from '~icons/lucide/shuffle';
import IconTrash2 from '~icons/lucide/trash-2';
import { computed, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import type { MusicDevice, MusicTrack } from '@/types/api';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import LyricsView from './LyricsView.vue';
import PlayerControls from './PlayerControls.vue';
import PlayerProgress from './PlayerProgress.vue';
import PlayerQueue from './PlayerQueue.vue';
import PlayerRate from './PlayerRate.vue';
import PlayerVolume from './PlayerVolume.vue';
import RemoteDevices from './RemoteDevices.vue';

type LyricAlign = 'left' | 'center' | 'right';

const props = defineProps<{
  track: MusicTrack | null;
  playing: boolean;
  buffering: boolean;
  clientId: string;
  currentTime: number;
  duration: number;
  volume: number;
  rate: number;
  mode: 'all' | 'one' | 'shuffle';
  lyrics: Array<{ time: number; text: string; translation: string }>;
  queue: MusicTrack[];
  canEdit: boolean;
  canDelete: boolean;
  favoriteBusy: boolean;
  isActiveDevice: boolean;
  remoteDevice: string;
  remotePlaying: boolean;
  remoteControllingName: string;
  remoteTargetId: string;
  remoteTargetVolume: number;
  devices: MusicDevice[];
  selfDeviceId: string;
  activeDeviceId: string;
}>();

const emit = defineEmits<{
  close: [];
  toggle: [];
  previous: [];
  next: [];
  seek: [value: number];
  'seek-start': [];
  'seek-end': [];
  'update:volume': [value: number];
  'update:rate': [value: number];
  cycleMode: [];
  favorite: [];
  addPlaylist: [];
  properties: [];
  download: [];
  openVideo: [];
  edit: [];
  delete: [];
  takeover: [];
  playQueue: [track: MusicTrack];
  removeQueue: [trackId: string];
  clearQueue: [];
  selectDevice: [device: MusicDevice];
  exitRemote: [];
}>();

const rightTab = useStorage<'lyrics' | 'queue' | 'devices'>(
  `haven:music:rightTab:${props.clientId}`,
  'lyrics',
  sessionStorage,
);
const showTranslation = useStorage(
  `haven:music:showTranslation:${props.clientId}`,
  true,
  sessionStorage,
);
const lyricsAlign = useStorage<LyricAlign>(`haven:music:lyricsAlign:${props.clientId}`, 'center');
const LYRICS_FONT_MIN = 0.7;
const LYRICS_FONT_MAX = 2;
const LYRICS_FONT_STEP = 0.1;
const lyricsFontScale = useStorage<number>(`haven:music:lyricsFontScale:${props.clientId}`, 1);

/** 全屏歌词：隐藏左侧封面区和底部控制区，只保留歌词面板 */
const lyricsFullscreen = ref(false);
/** 歌词设置弹窗 */
const lyricsSettingsOpen = ref(false);

watch(rightTab, (tab) => {
  if (tab !== 'lyrics') lyricsFullscreen.value = false;
});

watch(
  () => props.track,
  (track) => {
    if (!track) lyricsFullscreen.value = false;
  },
);

const modeLabel = computed(
  () => ({ all: '列表循环', one: '单曲循环', shuffle: '随机播放' })[props.mode],
);
const alignOptions = [
  { key: 'left', label: '靠左', icon: IconAlignLeft },
  { key: 'center', label: '居中', icon: IconAlignCenter },
  { key: 'right', label: '靠右', icon: IconAlignRight },
] as const;
const clampedFontScale = computed(() =>
  Math.min(LYRICS_FONT_MAX, Math.max(LYRICS_FONT_MIN, Number(lyricsFontScale.value) || 1)),
);

function adjustFontScale(delta: number): void {
  const next = Math.round((clampedFontScale.value + delta) * 100) / 100;
  lyricsFontScale.value = Math.min(LYRICS_FONT_MAX, Math.max(LYRICS_FONT_MIN, next));
}

function coverStyle(): Record<string, string> {
  return props.track?.coverUrl ? { backgroundImage: `url(${props.track.coverUrl})` } : {};
}
</script>

<template>
  <section
    class="player-panel"
    :class="{ 'lyrics-fullscreen': lyricsFullscreen }"
    aria-label="音乐播放器"
  >
    <div class="panel-bg" :style="coverStyle()" />

    <button type="button" class="panel-head" title="收起播放器" @click="emit('close')">
      <span class="panel-kicker">正在播放</span>
      <span class="head-btn" aria-hidden="true">
        <IconChevronDown />
      </span>
    </button>

    <div v-if="!track" class="panel-empty">
      <CatEmpty text="还没有播放歌曲" hint="去音乐库挑一首，猫把舞台准备好">
        <button class="head-btn" @click="emit('close')">返回音乐库</button>
      </CatEmpty>
    </div>

    <template v-else>
      <div v-if="remoteControllingName" class="remote-note controlling">
        <IconCast />
        <span>正在远程控制 {{ remoteControllingName }}</span>
        <button @click="emit('exitRemote')">退出</button>
      </div>
      <div v-else-if="!isActiveDevice && !playing" class="remote-note">
        <IconCast />
        <span>
          同步自 {{ remoteDevice || '另一台设备' }}
          {{ remotePlaying ? '正在播放' : '已暂停' }}
        </span>
        <button @click="emit('takeover')">在此设备播放</button>
      </div>

      <div class="panel-body">
        <div class="panel-left">
          <button
            type="button"
            class="big-cover"
            title="查看歌曲属性"
            aria-label="查看歌曲属性"
            @click="emit('properties')"
          >
            <img
              v-if="track.coverUrl && !imageFailed(track.coverUrl)"
              :src="track.coverUrl"
              :alt="track.title"
              @error="markImageFailed(track.coverUrl)"
            />
            <IconMusic v-else />
          </button>

          <div class="track-meta">
            <MarqueeText as="h2" class="track-name" mode="always" :speed="30" :text="track.title" />
            <MarqueeText
              as="p"
              class="track-sub"
              mode="always"
              :speed="30"
              :text="[track.artist, track.album].filter(Boolean).join(' · ') || '未知歌手'"
            />
          </div>

          <div class="track-tools">
            <button
              class="tool"
              :class="{ on: track.favorite, 'h-busy': favoriteBusy }"
              :aria-busy="favoriteBusy"
              :disabled="favoriteBusy"
              @click="emit('favorite')"
            >
              <IconHeart />
              <span>{{ track.favorite ? '已收藏' : '收藏' }}</span>
            </button>
            <button class="tool" @click="emit('addPlaylist')">
              <IconListPlus />
              <span>歌单</span>
            </button>
            <button class="tool" @click="emit('download')">
              <IconDownload />
              <span>下载</span>
            </button>
            <button v-if="track.hasVideo" class="tool" @click="emit('openVideo')">
              <IconFilm />
              <span>MV</span>
            </button>
            <button v-if="canEdit" class="tool" @click="emit('edit')">
              <IconPencil />
              <span>编辑</span>
            </button>
            <button v-if="canDelete" class="tool danger" @click="emit('delete')">
              <IconTrash2 />
              <span>删除</span>
            </button>
          </div>
        </div>

        <div class="panel-right">
          <div class="right-tabs">
            <button
              class="right-tab"
              :class="{ active: rightTab === 'lyrics' }"
              @click="rightTab = 'lyrics'"
            >
              歌词
            </button>
            <button
              class="right-tab"
              :class="{ active: rightTab === 'queue' }"
              @click="rightTab = 'queue'"
            >
              播放列表
              <span class="tab-count">{{ queue.length }}</span>
            </button>
            <button
              class="right-tab"
              :class="{ active: rightTab === 'devices' }"
              @click="rightTab = 'devices'"
            >
              设备
              <span class="tab-count">{{ devices.length }}</span>
            </button>
            <div v-if="rightTab === 'lyrics'" class="lyrics-tools">
              <button
                v-if="lyrics.some((line) => line.translation)"
                class="translation-toggle"
                :class="{ on: showTranslation }"
                :title="showTranslation ? '隐藏翻译' : '显示翻译'"
                @click="showTranslation = !showTranslation"
              >
                译
              </button>
              <button
                class="translation-toggle"
                :class="{ on: lyricsSettingsOpen }"
                title="歌词设置"
                aria-label="歌词设置"
                @click="lyricsSettingsOpen = true"
              >
                <IconEllipsis />
              </button>
              <button
                class="translation-toggle"
                :class="{ on: lyricsFullscreen }"
                :title="lyricsFullscreen ? '退出全屏歌词' : '全屏歌词'"
                :aria-label="lyricsFullscreen ? '退出全屏歌词' : '全屏歌词'"
                :aria-pressed="lyricsFullscreen"
                @click="lyricsFullscreen = !lyricsFullscreen"
              >
                <IconMinimize2 v-if="lyricsFullscreen" />
                <IconMaximize2 v-else />
              </button>
            </div>
          </div>

          <div class="right-body">
            <LyricsView
              v-if="rightTab === 'lyrics'"
              :lines="lyrics"
              :align="lyricsAlign"
              :show-translation="showTranslation"
              :font-scale="clampedFontScale"
              :current-time="currentTime"
              :empty-text="canEdit ? '暂无歌词' : '这首歌还没有歌词'"
              :empty-hint="canEdit ? '点「编辑」，把 LRC 歌词粘贴进去' : ''"
              @seek="emit('seek', $event)"
            />
            <PlayerQueue
              v-else-if="rightTab === 'queue'"
              :tracks="queue"
              :current-id="track.id"
              :playing="playing"
              :editable="isActiveDevice && !remoteControllingName"
              @play="emit('playQueue', $event)"
              @remove="emit('removeQueue', $event)"
              @clear="emit('clearQueue')"
            />
            <RemoteDevices
              v-else
              :devices="devices"
              :self-id="selfDeviceId"
              :target-id="remoteTargetId"
              :target-volume="remoteTargetVolume"
              :active-device-id="activeDeviceId"
              :playing="remotePlaying || playing"
              @select="emit('selectDevice', $event)"
              @exit="emit('exitRemote')"
              @update-volume="emit('update:volume', $event)"
            />
          </div>
        </div>
      </div>

      <footer class="panel-footer">
        <div class="panel-progress">
          <PlayerProgress
            :current-time="currentTime"
            :duration="duration"
            @seek="emit('seek', $event)"
            @seek-start="emit('seek-start')"
            @seek-end="emit('seek-end')"
          />
        </div>

        <div class="footer-row">
          <span class="footer-spacer" />
          <div class="footer-controls">
            <PlayerRate :rate="rate" @update:rate="emit('update:rate', $event)" />
            <PlayerControls
              :playing="playing"
              :buffering="buffering"
              :can-play="true"
              @toggle="emit('toggle')"
              @previous="emit('previous')"
              @next="emit('next')"
            />
            <button
              class="mode-btn"
              :class="{ on: mode !== 'all' }"
              :title="modeLabel"
              :aria-label="modeLabel"
              @click="emit('cycleMode')"
            >
              <IconShuffle v-if="mode === 'shuffle'" />
              <IconRepeat1 v-else-if="mode === 'one'" />
              <IconRepeat v-else />
            </button>
          </div>
          <div class="footer-volume">
            <PlayerVolume :volume="volume" @update:volume="emit('update:volume', $event)" />
          </div>
        </div>
      </footer>

      <FormDialog
        v-model:show="lyricsSettingsOpen"
        title="歌词设置"
        width="sm"
        mask-closable
        close-on-esc
      >
        <div class="lyrics-settings">
          <div class="setting-row">
            <span class="setting-label">对齐方式</span>
            <div class="align-options" role="radiogroup" aria-label="歌词对齐方式">
              <button
                v-for="option in alignOptions"
                :key="option.key"
                type="button"
                class="align-option"
                :class="{ active: lyricsAlign === option.key }"
                role="radio"
                :aria-checked="lyricsAlign === option.key"
                @click="lyricsAlign = option.key"
              >
                <component :is="option.icon" />
                <span>{{ option.label }}</span>
              </button>
            </div>
          </div>

          <div class="setting-row">
            <span class="setting-label">字体大小</span>
            <div class="font-size-control">
              <button
                type="button"
                class="font-btn"
                title="缩小歌词字体"
                aria-label="缩小歌词字体"
                :disabled="clampedFontScale <= LYRICS_FONT_MIN"
                @click="adjustFontScale(-LYRICS_FONT_STEP)"
              >
                <IconMinus />
              </button>
              <span class="font-value">{{ Math.round(clampedFontScale * 100) }}%</span>
              <button
                type="button"
                class="font-btn"
                title="放大歌词字体"
                aria-label="放大歌词字体"
                :disabled="clampedFontScale >= LYRICS_FONT_MAX"
                @click="adjustFontScale(LYRICS_FONT_STEP)"
              >
                <IconPlus />
              </button>
              <button
                type="button"
                class="font-reset"
                :disabled="clampedFontScale === 1"
                @click="lyricsFontScale = 1"
              >
                重置
              </button>
            </div>
          </div>
        </div>
      </FormDialog>
    </template>
  </section>
</template>

<style scoped>
.player-panel {
  position: absolute;
  inset: 0;
  z-index: 30;
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  background: var(--h-surface);
  container-type: size;
  container-name: player;
}

.panel-bg {
  position: absolute;
  inset: -10%;
  background-position: center;
  background-size: cover;
  opacity: 0.14;
  filter: blur(4rem);
  pointer-events: none;
}

.panel-head {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  height: 2.75rem;
  padding: 0 0.75rem 0 1rem;
  font: inherit;
  color: inherit;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-bottom: 1px solid var(--h-border);
  transition: background-color 0.15s ease;
}

.panel-head:hover {
  background: var(--h-hover);
}

.panel-kicker {
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.12em;
  transition: color 0.15s ease;
}

.panel-head:hover .panel-kicker {
  color: var(--h-text-strong);
}

.head-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 50%;
}

.panel-head:hover .head-btn {
  color: var(--h-text-strong);
}

.head-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.panel-body {
  position: relative;
  display: grid;
  flex: 1;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.15fr);
  gap: clamp(0.75rem, 2vw, 1.75rem);
  min-height: 0;
  padding: clamp(0.75rem, 2vw, 1.5rem);
}

/* 全屏歌词：隐藏左侧封面信息和底部控制区，只保留歌词面板 */
.player-panel.lyrics-fullscreen .panel-left,
.player-panel.lyrics-fullscreen .panel-footer {
  display: none;
}

.player-panel.lyrics-fullscreen .panel-body {
  grid-template-columns: minmax(0, 1fr);
  gap: 0;
  padding: 0;
}

.player-panel.lyrics-fullscreen .panel-right {
  border: 0;
  border-radius: 0;
}

.panel-left {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  align-items: center;
  justify-content: center;
  min-height: 0;
  overflow-y: auto;
}

.big-cover {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: min(100%, 16rem);
  padding: 0;
  aspect-ratio: 1;
  overflow: hidden;
  font: inherit;
  font-size: 4rem;
  color: var(--h-primary);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 1rem;
  box-shadow: 0 1.25rem 3rem rgba(0, 0, 0, 0.28);
  transition:
    border-color 0.15s ease,
    transform 0.15s ease;
}

.big-cover:hover {
  border-color: var(--h-primary-border);
}

.big-cover:active {
  transform: scale(0.985);
}

.big-cover:focus-visible {
  outline: 2px solid var(--h-primary);
  outline-offset: 2px;
}

.big-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.track-meta {
  width: 100%;
  min-width: 0;
  text-align: center;
}

.track-name {
  margin: 0;
  overflow: hidden;
  font-size: 1.25rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.track-sub {
  margin: 0.25rem 0 0;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.track-tools {
  display: flex;
  flex-wrap: wrap;
  gap: 0.375rem;
  justify-content: center;
}

.tool {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.75rem;
  padding: 0 0.5625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

.tool:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tool.on {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 40%, var(--h-border));
}

.tool.on :deep(svg path) {
  fill: currentColor;
}

.tool.danger:hover {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 45%, var(--h-border));
}

.panel-right {
  position: relative;
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
  background: color-mix(in oklab, var(--h-surface) 55%, transparent);
  border: 1px solid var(--h-border);
  border-radius: 0.875rem;
}

.right-tabs {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  border-bottom: 1px solid var(--h-border);
}

.right-tab {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  height: 1.625rem;
  padding: 0 0.625rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 999rem;
}

.right-tab:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.right-tab.active {
  font-weight: 600;
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.tab-count {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.right-tab.active .tab-count {
  color: var(--h-primary);
}

.translation-toggle {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.625rem;
  height: 1.625rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.3125rem;
}

.translation-toggle.on {
  color: var(--h-primary);
  border-color: var(--h-primary-border);
  background: var(--h-primary-soft);
}

.translation-toggle svg {
  width: 0.8125rem;
  height: 0.8125rem;
}

.lyrics-tools {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  margin-left: auto;
}

.lyrics-settings {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.setting-row {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.setting-label {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-dim);
}

.align-options {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 0.375rem;
}

.align-option {
  display: flex;
  gap: 0.3125rem;
  align-items: center;
  justify-content: center;
  height: 2rem;
  padding: 0 0.5rem;
  font: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  transition:
    color 0.15s ease,
    background-color 0.15s ease,
    border-color 0.15s ease;
}

.align-option svg {
  width: 0.875rem;
  height: 0.875rem;
}

.align-option:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.align-option.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.font-size-control {
  display: flex;
  gap: 0.375rem;
  align-items: center;
}

.font-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  color: var(--h-text);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.font-btn svg {
  width: 0.875rem;
  height: 0.875rem;
}

.font-btn:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.font-btn:disabled,
.font-reset:disabled {
  cursor: not-allowed;
  opacity: 0.45;
}

.font-value {
  min-width: 3.25rem;
  font-size: 0.75rem;
  font-variant-numeric: tabular-nums;
  color: var(--h-text-strong);
  text-align: center;
}

.font-reset {
  height: 2rem;
  padding: 0 0.625rem;
  margin-left: auto;
  font: inherit;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.font-reset:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.right-body {
  flex: 1;
  min-height: 0;
}

.remote-note {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  padding: 0.375rem 0.75rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  background: var(--h-primary-soft);
  border-bottom: 1px solid var(--h-border);
}

.remote-note svg {
  flex-shrink: 0;
  color: var(--h-primary);
}

.remote-note button {
  padding: 0.125rem 0.5rem;
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 999rem;
}

.remote-note button:hover {
  background: var(--h-surface-2);
}

.remote-note.controlling {
  color: var(--h-primary);
  background: color-mix(in oklab, var(--h-primary) 12%, transparent);
}

.panel-footer {
  position: relative;
  display: flex;
  flex-shrink: 0;
  flex-direction: column;
  gap: 0.5rem;
  padding: 0 1rem 1rem;
}

.panel-progress {
  width: 100%;
  max-width: 44rem;
  margin: 0 auto;
}

.footer-row {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  gap: 0.75rem;
  align-items: center;
  width: 100%;
  max-width: 44rem;
  margin: 0 auto;
}

.footer-volume {
  width: 10.75rem;
  max-width: 100%;
  min-width: 0;
  justify-self: end;
}

.footer-controls {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
}

.footer-controls .mode-btn {
  width: 2.125rem;
  height: 2.125rem;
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

.mode-btn.on:hover {
  background: var(--h-primary-soft-hover);
}

.panel-empty {
  position: relative;
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.375rem;
  align-items: center;
  justify-content: center;
  color: var(--h-text-dim);
}

.panel-empty svg {
  font-size: 3rem;
  color: var(--h-primary);
}

.panel-empty p {
  margin: 0;
  font-size: 1rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.panel-empty span {
  font-size: 0.75rem;
}

.panel-empty .head-btn {
  width: auto;
  height: 1.75rem;
  padding: 0 0.75rem;
  margin-top: 0.5rem;
  font-size: 0.75rem;
  border: 1px solid var(--h-border);
  border-radius: 999rem;
}

/* 播放器所在区域变矮时，优先保证封面、歌曲信息和底部控制都可见 */
@container player (max-height: 640px) {
  .panel-left {
    gap: 0.5rem;
  }

  .big-cover {
    width: min(100%, 10.5rem);
    border-radius: 0.75rem;
    box-shadow: 0 0.75rem 1.75rem rgba(0, 0, 0, 0.24);
  }

  .track-name {
    font-size: 1.05rem;
  }

  .tool {
    height: 1.5rem;
    font-size: 0.625rem;
  }

  .panel-footer {
    gap: 0.375rem;
    padding-bottom: 0.75rem;
  }
}

@container player (max-width: 680px) {
  .footer-row {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    align-items: stretch;
  }

  .footer-spacer {
    display: none;
  }

  .footer-controls {
    flex-wrap: wrap;
    width: 100%;
    max-width: 22rem;
    margin: 0 auto;
  }

  .footer-volume {
    width: 100%;
    max-width: 22rem;
    margin: 0 auto;
  }

  .footer-volume :deep(.volume-slider) {
    flex: 0 1 60%;
    width: 60%;
  }
}

@container player (max-width: 560px) {
  .panel-body {
    display: flex;
    flex-direction: column;
    padding: 0.75rem;
  }

  .panel-left {
    display: grid;
    flex-shrink: 0;
    grid-template-areas:
      'cover meta'
      'tools tools';
    grid-template-columns: auto minmax(0, 1fr);
    gap: 0.5rem;
    align-items: center;
    overflow: visible;
  }

  .big-cover {
    grid-area: cover;
    width: 4rem;
    /* 图标按 1.2em 渲染：封面缩到 4rem 后要一起收小，否则音符会比方块还大、被裁成撑满的样子 */
    font-size: 2rem;
    border-radius: 0.5rem;
  }

  .track-meta {
    grid-area: meta;
    text-align: left;
  }

  .track-name {
    font-size: 0.95rem;
  }

  .track-sub {
    font-size: 0.6875rem;
  }

  .track-tools {
    grid-area: tools;
    flex-wrap: nowrap;
    justify-content: flex-start;
    width: 100%;
    padding-bottom: 0.125rem;
    overflow-x: auto;
  }

  .tool {
    flex-shrink: 0;
  }

  .panel-right {
    flex: 1;
    min-height: 0;
  }

  .footer-volume :deep(.volume) {
    width: 100%;
  }
}

@container player (max-height: 430px) {
  .big-cover {
    display: none;
  }

  .panel-left {
    grid-template-areas:
      'meta'
      'tools';
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
