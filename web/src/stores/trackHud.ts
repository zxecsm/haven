import { defineStore } from 'pinia';
import { ref } from 'vue';

const HUD_HIDE_DELAY = 3000;

export interface TrackHudTrack {
  id: string;
  title: string;
  artist?: string;
  coverUrl?: string;
}

/** 全局切歌提示：音乐窗口不可见时，在顶部居中短暂展示当前曲目 */
export const useTrackHudStore = defineStore('trackHud', () => {
  const visible = ref(false);
  const track = ref<TrackHudTrack | null>(null);
  let hideTimer: number | null = null;

  function show(next: TrackHudTrack): void {
    track.value = {
      id: next.id,
      title: next.title || '未知歌曲',
      artist: next.artist ?? '',
      coverUrl: next.coverUrl ?? '',
    };
    visible.value = true;
    if (hideTimer !== null) window.clearTimeout(hideTimer);
    hideTimer = window.setTimeout(() => {
      hideTimer = null;
      visible.value = false;
    }, HUD_HIDE_DELAY);
  }

  function hide(): void {
    if (hideTimer !== null) {
      window.clearTimeout(hideTimer);
      hideTimer = null;
    }
    visible.value = false;
  }

  return { visible, track, show, hide };
});
