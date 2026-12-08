<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { useSettingsStore } from '@/stores/settings';

/**
 * 登录页「代码雨」背景，移植自旧版 haven 的 codeRain 插件。
 * 纯 Canvas，无第三方依赖；画布保持透明，底色用 CSS 渐变。
 */
const CHARS = 'qwertyuiopasdfghjklzxcvbnmQWERTYUIOPASDFGHJKLZXCVBNM1234567890';
const FONT_FAMILY = '微软雅黑, Microsoft YaHei, sans-serif';
const FONT_WEIGHT = 500;
const INTERVAL = 36;
const MIN_FONT_SIZE = 14;
const SMALL_SCREEN_FONT_SIZE = 16;
const LIFE = 26;
const LIFE_JITTER = 4;

const THEMES = {
  dark: {
    top: '8, 11, 15',
    bottom: '13, 21, 26',
    grey: [148, 163, 184] as [number, number, number],
    alphaMin: 0.3,
    alphaMax: 0.55,
    colors: [
      '#22d3ee',
      '#22d3ee',
      '#22d3ee',
      '#38bdf8',
      '#93c5fd',
      '#4ade80',
      '#4ade80',
      '#fde047',
    ],
  },
  light: {
    top: '248, 251, 251',
    bottom: '236, 243, 245',
    grey: [71, 85, 105] as [number, number, number],
    alphaMin: 0.6,
    alphaMax: 0.95,
    colors: [
      '#0e7490',
      '#0e7490',
      '#0e7490',
      '#0891b2',
      '#1d4ed8',
      '#15803d',
      '#15803d',
      '#b45309',
    ],
  },
};

const settings = useSettingsStore();
const canvas = ref<HTMLCanvasElement>();

let ctx: CanvasRenderingContext2D | null = null;
let drawTimer: ReturnType<typeof setInterval> | null = null;
let resizeTimer: ReturnType<typeof setTimeout> | null = null;
let dark = settings.isDark;
let fontSize = MIN_FONT_SIZE;
let columns = 0;
let width = 0;
let height = 0;
let rows = 0;
let dpr = 1;

let drops: number[] = [];
let lives: number[] = [];
let trails: string[][] = [];
let styles: string[][] = [];

function randomOf<T>(list: T[]): T {
  return list[Math.floor(Math.random() * list.length)]!;
}

function randomBetween(min: number, max: number): number {
  return min + Math.random() * (max - min);
}

function randomChar(): string {
  return CHARS.charAt(Math.floor(Math.random() * CHARS.length));
}

function hexToRgb(hex: string): [number, number, number] {
  const value = parseInt(hex.slice(1), 16);
  return [(value >> 16) & 255, (value >> 8) & 255, value & 255];
}

function theme() {
  return dark ? THEMES.dark : THEMES.light;
}

function applyTheme(): void {
  if (!canvas.value) return;
  const palette = theme();
  canvas.value.style.backgroundImage = `linear-gradient(to bottom, rgb(${palette.top}), rgb(${palette.bottom}))`;
}

function clear(): void {
  if (!ctx || !canvas.value) return;
  ctx.setTransform(1, 0, 0, 1, 0, 0);
  ctx.clearRect(0, 0, canvas.value.width, canvas.value.height);
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
}

function recolor(): void {
  const palette = theme();
  for (let index = 0; index < columns; index += 1) {
    const base = hexToRgb(randomOf(palette.colors));
    const baseAlpha = randomBetween(palette.alphaMin, palette.alphaMax);
    const life = lives[index] ?? LIFE;
    const list: string[] = [];

    for (let step = 0; step < life; step += 1) {
      const progress = step / life;
      const mix = Math.min(1, Math.max(0, (progress - 0.25) / 0.5));
      const r = Math.round(base[0] + (palette.grey[0] - base[0]) * mix);
      const g = Math.round(base[1] + (palette.grey[1] - base[1]) * mix);
      const b = Math.round(base[2] + (palette.grey[2] - base[2]) * mix);
      list.push(`rgba(${r}, ${g}, ${b}, ${(baseAlpha * (1 - progress)).toFixed(3)})`);
    }
    styles[index] = list;
  }
}

function resetColumn(index: number, initial: boolean): void {
  const trail = trails[index];
  if (!trail) return;
  trail.length = 0;

  if (initial) {
    const pause = rows;
    const cycle = pause + rows + (lives[index] ?? LIFE);
    const head = Math.floor(Math.random() * cycle) - pause;
    drops[index] = head;

    const visible = Math.min(lives[index] ?? LIFE, Math.max(0, head + 1));
    for (let step = 0; step < visible; step += 1) trail.push(randomChar());
    return;
  }

  drops[index] = -Math.floor(rows * (0.2 + Math.random() * 1.4));
}

function draw(): void {
  if (!ctx || !canvas.value) return;
  clear();
  ctx.font = `${FONT_WEIGHT} ${fontSize}px ${FONT_FAMILY}`;

  for (let index = 0; index < columns; index += 1) {
    const trail = trails[index];
    const life = lives[index] ?? LIFE;
    if (!trail) continue;
    const x = index * fontSize;

    trail.unshift(randomChar());
    if (trail.length > life) trail.length = life;

    for (let step = 0; step < trail.length; step += 1) {
      const row = (drops[index] ?? 0) - step;
      if (row < 0) break;
      const y = row * fontSize;
      if (y > height) continue;
      ctx.fillStyle = styles[index]?.[step] ?? 'rgba(148, 163, 184, 0.3)';
      ctx.fillText(trail[step]!, x, y);
    }

    drops[index] = (drops[index] ?? 0) + 1;
    if ((drops[index] ?? 0) > rows + life) resetColumn(index, false);
  }
}

function resize(): void {
  const el = canvas.value;
  if (!el) return;

  width = window.innerWidth;
  height = window.innerHeight;
  dpr = window.devicePixelRatio || 1;

  el.width = Math.max(1, Math.floor(width * dpr));
  el.height = Math.max(1, Math.floor(height * dpr));
  ctx = el.getContext('2d');
  if (!ctx) return;

  fontSize = width <= 800 ? SMALL_SCREEN_FONT_SIZE : MIN_FONT_SIZE;
  columns = Math.max(1, Math.floor(width / fontSize));
  rows = Math.ceil(height / fontSize);

  drops = [];
  lives = [];
  trails = [];
  styles = [];

  for (let index = 0; index < columns; index += 1) {
    lives.push(LIFE + Math.floor(Math.random() * (LIFE_JITTER * 2 + 1)) - LIFE_JITTER);
    trails.push([]);
    drops.push(0);
  }

  recolor();
  for (let index = 0; index < columns; index += 1) resetColumn(index, true);

  applyTheme();
  clear();
}

function start(): void {
  if (drawTimer || document.visibilityState === 'hidden') return;
  drawTimer = setInterval(draw, INTERVAL);
}

function stop(): void {
  if (!drawTimer) return;
  clearInterval(drawTimer);
  drawTimer = null;
}

function onResize(): void {
  if (resizeTimer) clearTimeout(resizeTimer);
  resizeTimer = setTimeout(resize, 300);
}

function onVisibility(): void {
  if (document.visibilityState === 'hidden') stop();
  else start();
}

onMounted(() => {
  resize();
  start();
  window.addEventListener('resize', onResize);
  document.addEventListener('visibilitychange', onVisibility);
});

onBeforeUnmount(() => {
  stop();
  if (resizeTimer) clearTimeout(resizeTimer);
  window.removeEventListener('resize', onResize);
  document.removeEventListener('visibilitychange', onVisibility);
});

watch(
  () => settings.isDark,
  (next) => {
    dark = next;
    recolor();
    applyTheme();
    clear();
  },
);
</script>

<template>
  <canvas ref="canvas" class="code-rain" aria-hidden="true" />
</template>

<style scoped>
.code-rain {
  position: fixed;
  inset: 0;
  z-index: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}
</style>
