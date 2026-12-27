import { defineStore } from 'pinia';
import { ref } from 'vue';

const HUD_HIDE_DELAY = 1400;

/** 全局音量提示：音乐窗口和公开歌单播放器共享同一份短暂 HUD 状态 */
export const useVolumeHudStore = defineStore('volumeHud', () => {
  const visible = ref(false);
  const volume = ref(0);
  let hideTimer: number | null = null;

  function show(value: number): void {
    const normalized = Number.isFinite(value) ? Math.min(1, Math.max(0, value)) : 0;
    volume.value = normalized;
    visible.value = true;
    if (hideTimer !== null) window.clearTimeout(hideTimer);
    hideTimer = window.setTimeout(() => {
      hideTimer = null;
      visible.value = false;
    }, HUD_HIDE_DELAY);
  }

  return { visible, volume, show };
});
