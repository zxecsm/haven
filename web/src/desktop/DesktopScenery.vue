<script setup lang="ts">
import { useWindowSize } from '@vueuse/core';
import { useMessage } from 'naive-ui';
import { computed } from 'vue';

import windmillPng from '@/assets/images/bgqh.png';
import dandelionSeeds from '@/assets/images/dandelion.gif';
import grassTuft from '@/assets/images/grass.gif';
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
    <div class="scenery-grass" aria-hidden="true">
      <span class="grass-layer grass-layer-back" />
      <span class="grass-layer grass-layer-front" />
    </div>

    <div class="scenery-dandelion" aria-hidden="true" />

    <img
      v-image-fallback.hide
      class="scenery-seeds"
      :src="dandelionSeeds"
      alt=""
      aria-hidden="true"
    />
    <img
      v-image-fallback.hide
      class="scenery-grass-tuft"
      :src="grassTuft"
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
  /* 剪影墨色：默认按深色壁纸给浅墨，浅色壁纸时由 html[data-wallpaper-tone] 覆盖 */
  --scenery-ink: #f8fafc;
  --scenery-grass-ink: #a7ecbd;
  --scenery-grass-ink-soft: #5aa878;

  position: fixed;
  right: 0;
  bottom: 0;
  left: 0;
  z-index: 0;
  height: 0;
  pointer-events: none;
}

/* 浅色壁纸：退回原来的深色剪影，保证对比 */
html[data-wallpaper-tone='light'] .desktop-scenery {
  --scenery-ink: #0f172a;
  --scenery-grass-ink: #2f5a34;
  --scenery-grass-ink-soft: #27492d;
}

/* ------------------------------- 草坪 ------------------------------- */
.scenery-grass {
  position: absolute;
  right: 0;
  bottom: 0;
  left: 0;
  height: 2.2rem;
  overflow: hidden;
  pointer-events: none;
}

.grass-layer {
  position: absolute;
  inset: 0;
  display: block;
  background-color: var(--scenery-grass-ink);
  transition: background-color 0.4s ease;
  -webkit-mask-image: url('../assets/images/grass.png');
  mask-image: url('../assets/images/grass.png');
  -webkit-mask-repeat: repeat-x;
  mask-repeat: repeat-x;
  -webkit-mask-position: left bottom;
  mask-position: left bottom;
  will-change: mask-position;
}

/* 前排：清晰的草叶，缓慢横向飘动（位移刚好一个平铺宽度，无缝循环） */
.grass-layer-front {
  opacity: 0.62;
  -webkit-mask-size: 16rem 1.5rem;
  mask-size: 16rem 1.5rem;
  animation: grass-drift-front 48s linear infinite;
}

/* 后排：更高更虚的草，反方向更慢，制造层次 */
.grass-layer-back {
  background-color: var(--scenery-grass-ink-soft);
  opacity: 0.4;
  -webkit-mask-size: 20rem 2.2rem;
  mask-size: 20rem 2.2rem;
  filter: blur(0.5px);
  animation: grass-drift-back 72s linear infinite;
}

@keyframes grass-drift-front {
  from {
    -webkit-mask-position: 0 bottom;
    mask-position: 0 bottom;
  }

  to {
    -webkit-mask-position: -16rem bottom;
    mask-position: -16rem bottom;
  }
}

@keyframes grass-drift-back {
  from {
    -webkit-mask-position: 0 bottom;
    mask-position: 0 bottom;
  }

  to {
    -webkit-mask-position: 20rem bottom;
    mask-position: 20rem bottom;
  }
}

/* ----------------------------- 蒲公英 ----------------------------- */
.scenery-dandelion {
  position: absolute;
  bottom: 0;
  left: 4rem;
  width: 2.5rem;
  aspect-ratio: 120 / 220;
  pointer-events: none;
  user-select: none;
  background-color: var(--scenery-ink);
  -webkit-mask: url('../assets/images/dandelion.png') center bottom / contain no-repeat;
  mask: url('../assets/images/dandelion.png') center bottom / contain no-repeat;
  transform-origin: 50% 100%;
  opacity: 0.62;
  transition: background-color 0.4s ease;
  animation: scenery-sway 7s ease-in-out infinite alternate;
}

/* 随风飘起的蒲公英绒毛：GIF 本身是灰阶，压成纯白剪影，深浅壁纸都清楚 */
.scenery-seeds {
  position: absolute;
  bottom: 4rem;
  left: 6.5rem;
  width: 6rem;
  pointer-events: none;
  user-select: none;
  opacity: 0.62;
  filter: brightness(0) invert(1) drop-shadow(0 0 0.28rem rgb(15 23 42 / 35%));
  transition: filter 0.4s ease;
  animation: seeds-float 9s ease-in-out infinite;
}

html[data-wallpaper-tone='light'] .scenery-seeds {
  filter: brightness(0) drop-shadow(0 0 0.3rem rgb(255 255 255 / 60%));
}

.scenery-grass-tuft {
  position: absolute;
  bottom: 0;
  left: 6.5rem;
  width: 3rem;
  pointer-events: none;
  user-select: none;
  opacity: 0.62;
  filter: drop-shadow(0 0 0.25rem rgb(15 23 42 / 18%));
  transition: filter 0.4s ease;
  transform-origin: 50% 100%;
  animation: scenery-sway-tuft 6.5s ease-in-out infinite alternate;
}

/* 浅色壁纸下把浅黄麦穗压深，避免糊在背景里 */
html[data-wallpaper-tone='light'] .scenery-grass-tuft {
  filter: brightness(0.6) saturate(1.3) drop-shadow(0 0 0.25rem rgb(255 255 255 / 45%));
}

@keyframes scenery-sway {
  from {
    transform: rotate(-1.6deg);
  }

  to {
    transform: rotate(1.6deg);
  }
}

@keyframes scenery-sway-tuft {
  from {
    transform: rotate(-2deg);
  }

  to {
    transform: rotate(2.4deg);
  }
}

@keyframes seeds-float {
  0%,
  100% {
    transform: translateY(0) rotate(0deg);
  }

  50% {
    transform: translateY(-0.35rem) rotate(1.5deg);
  }
}

/* ----------------------------- 风车 ----------------------------- */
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

/* 尊重系统的「减弱动态效果」 */
@media (prefers-reduced-motion: reduce) {
  .grass-layer,
  .scenery-dandelion,
  .scenery-seeds,
  .scenery-grass-tuft {
    animation: none;
  }
}
</style>
