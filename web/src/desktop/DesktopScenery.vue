<script setup lang="ts">
import { useWindowSize } from '@vueuse/core';
import { useMessage } from 'naive-ui';
import { computed } from 'vue';

import windmillPng from '@/assets/images/bgqh.png';
import dandelionGif from '@/assets/images/dandelion.gif';
import dandelionPng from '@/assets/images/dandelion.png';
import grassGif from '@/assets/images/grass.gif';
import { useAuthStore } from '@/stores/auth';
import { useWallpaperStore } from '@/stores/wallpaper';
import RunningCat from './RunningCat.vue';

const auth = useAuthStore();
const wallpaper = useWallpaperStore();
const message = useMessage();
const { width } = useWindowSize();

const activeWallpaperType = computed<'desktop' | 'mobile'>(() =>
  width.value > 0 && width.value < 768 ? 'mobile' : 'desktop',
);

async function randomWallpaper(): Promise<void> {
  const user = auth.user;
  if (!user || wallpaper.switching) return;

  try {
    const item = await wallpaper.switchRandom(user.id, activeWallpaperType.value);
    if (!item) {
      message.warning(
        activeWallpaperType.value === 'mobile'
          ? '你的手机壁纸库还是空的'
          : '你的桌面壁纸库还是空的',
      );
      return;
    }
    message.success('切换壁纸成功');
  } catch (error) {
    message.error((error as Error).message);
  }
}
</script>

<template>
  <div class="desktop-scenery">
    <div class="scenery-grass" aria-hidden="true" />
    <img
      v-image-fallback.hide
      class="scenery-dandelion"
      :src="dandelionPng"
      alt=""
      aria-hidden="true"
    />
    <img
      v-image-fallback.hide
      class="scenery-dandelion-loading"
      :src="dandelionGif"
      alt=""
      aria-hidden="true"
    />
    <img
      v-image-fallback.hide
      class="scenery-grass-tuft"
      :src="grassGif"
      alt=""
      aria-hidden="true"
    />
    <RunningCat />

    <button
      class="scenery-windmill"
      :class="{ open: wallpaper.switching }"
      title="随机切换壁纸"
      :disabled="wallpaper.switching"
      @click="randomWallpaper"
    >
      <i class="windmill-stick" aria-hidden="true" />
      <img v-image-fallback.hide :src="windmillPng" alt="" />
    </button>
  </div>
</template>

<style scoped>
.desktop-scenery {
  position: fixed;
  right: 0;
  bottom: 0;
  left: 0;
  z-index: 0;
  height: 0;
  pointer-events: none;
}

.scenery-grass {
  position: absolute;
  bottom: 0;
  left: 0;
  width: 100%;
  height: 1.6rem;
  pointer-events: none;
  background-image: url('../assets/images/grass.png');
  background-size: 16rem 1.6rem;
  opacity: 0.6;
}

.scenery-dandelion,
.scenery-dandelion-loading,
.scenery-grass-tuft {
  position: absolute;
  pointer-events: none;
  user-select: none;
}

.scenery-dandelion {
  bottom: 0;
  left: 4rem;
  width: 2.5rem;
  opacity: 0.6;
}

.scenery-dandelion-loading {
  bottom: 4rem;
  left: 6.5rem;
  width: 6rem;
  opacity: 0.6;
}

.scenery-grass-tuft {
  bottom: 0;
  left: 6.5rem;
  width: 3rem;
  opacity: 0.6;
}

.scenery-windmill {
  --windmill-offset: 1rem;

  position: absolute;
  bottom: var(--windmill-offset);
  left: 1rem;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  padding: 0;
  pointer-events: auto;
  cursor: pointer;
  background: transparent;
  border: 0;
  opacity: 0.65;
}

.scenery-windmill:hover,
.scenery-windmill.open {
  opacity: 1;
}

.scenery-windmill:disabled {
  cursor: wait;
}

.scenery-windmill img {
  position: relative;
  z-index: 1;
  width: 100%;
  animation: rotate360 2s reverse infinite linear;
}

.scenery-windmill.open img {
  animation: rotate360 0.6s reverse infinite linear;
}

/* 杆子从风车轴心垂到草坪底部，长度跟随风车的 bottom 偏移 */
.windmill-stick {
  position: absolute;
  top: 50%;
  left: 50%;
  z-index: 0;
  width: 0.125rem;
  height: calc(50% + var(--windmill-offset));
  margin-left: -0.0625rem;
  background: var(--h-text-dim);
}

@keyframes rotate360 {
  from {
    transform: rotate(0deg);
  }

  to {
    transform: rotate(360deg);
  }
}
</style>
