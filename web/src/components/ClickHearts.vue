<script setup lang="ts">
import { useEventListener } from '@vueuse/core';
import { ref } from 'vue';

import { useSettingsStore } from '@/stores/settings';
import { isClickEffectSuppressed } from '@/utils/clickGuard';

interface Heart {
  id: number;
  x: number;
  y: number;
  size: number;
  rotate: number;
  drift: number;
  hue: number;
  duration: number;
}

const settings = useSettingsStore();
const hearts = ref<Heart[]>([]);
const MAX_HEARTS = 24;
let nextId = 1;

function spawn(event: MouseEvent): void {
  if (!settings.clickHearts) return;
  if (isClickEffectSuppressed()) return;
  if (event.button !== 0) return;
  // 键盘触发的 click 没有坐标，不在这里生成
  if (event.detail === 0) return;

  const size = 14 + Math.random() * 14;
  const heart: Heart = {
    id: nextId++,
    x: event.clientX,
    y: event.clientY,
    size,
    rotate: -18 + Math.random() * 36,
    drift: -26 + Math.random() * 52,
    hue: 320 + Math.random() * 40,
    duration: 0.8 + Math.random() * 0.35,
  };

  hearts.value.push(heart);
  if (hearts.value.length > MAX_HEARTS) {
    hearts.value.splice(0, hearts.value.length - MAX_HEARTS);
  }
}

function removeHeart(id: number): void {
  hearts.value = hearts.value.filter((heart) => heart.id !== id);
}

useEventListener(window, 'click', spawn, { capture: true });
</script>

<template>
  <Teleport to="body">
    <div class="click-hearts" aria-hidden="true">
      <span
        v-for="heart in hearts"
        :key="heart.id"
        class="click-heart"
        :style="{
          left: `${heart.x}px`,
          top: `${heart.y}px`,
          '--heart-size': `${heart.size}px`,
          '--heart-rotate': `${heart.rotate}deg`,
          '--heart-drift': `${heart.drift}px`,
          '--heart-hue': `${heart.hue}`,
          '--heart-duration': `${heart.duration}s`,
        }"
        @animationend="removeHeart(heart.id)"
      >
        <svg viewBox="0 0 24 24" focusable="false">
          <path
            d="M12 21s-7.05-4.35-9.33-8.02C.83 9.9 2.1 6.5 5.2 5.6c1.9-.55 3.85.16 4.95 1.72L12 9.3l1.85-1.98c1.1-1.56 3.05-2.27 4.95-1.72 3.1.9 4.37 4.3 2.53 7.38C19.05 16.65 12 21 12 21z"
          />
        </svg>
      </span>
    </div>
  </Teleport>
</template>

<style scoped>
.click-hearts {
  position: fixed;
  inset: 0;
  z-index: 99999;
  overflow: hidden;
  pointer-events: none;
}

.click-heart {
  position: absolute;
  width: var(--heart-size);
  height: var(--heart-size);
  color: hsl(var(--heart-hue) 90% 66%);
  filter: drop-shadow(0 0.25rem 0.35rem rgb(0 0 0 / 18%));
  animation: haven-heart-float var(--heart-duration) ease-out forwards;
}

.click-heart svg {
  display: block;
  width: 100%;
  height: 100%;
  fill: currentColor;
}

@keyframes haven-heart-float {
  0% {
    opacity: 0;
    transform: translate(-50%, -50%) scale(0.35) rotate(var(--heart-rotate));
  }

  15% {
    opacity: 1;
  }

  100% {
    opacity: 0;
    transform: translate(calc(-50% + var(--heart-drift)), calc(-50% - 4.25rem)) scale(1.15)
      rotate(var(--heart-rotate));
  }
}

@media (prefers-reduced-motion: reduce) {
  .click-heart {
    animation-name: haven-heart-fade;
  }

  @keyframes haven-heart-fade {
    0% {
      opacity: 0;
    }

    20% {
      opacity: 1;
    }

    100% {
      opacity: 0;
    }
  }
}
</style>
