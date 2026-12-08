<script setup lang="ts">
withDefaults(
  defineProps<{
    label?: string;
    fullscreen?: boolean;
  }>(),
  {
    label: '加载中…',
    fullscreen: false,
  },
);
</script>

<template>
  <div
    class="cat-walk-loader"
    :class="{ fullscreen }"
    role="status"
    aria-live="polite"
    :aria-label="label"
  >
    <div class="cat-walk" aria-hidden="true">
      <span class="paw paw-1" />
      <span class="paw paw-2" />
      <span class="paw paw-3" />
      <span class="paw paw-4" />
    </div>
    <p v-if="label" class="label">{{ label }}</p>
  </div>
</template>

<style scoped>
.cat-walk-loader {
  position: absolute;
  inset: 0;
  z-index: 40;
  display: flex;
  flex-direction: column;
  gap: 0.6rem;
  align-items: center;
  justify-content: center;
  min-height: 6rem;
  color: var(--h-text-dim);
  background:
    radial-gradient(circle at 50% 42%, var(--h-primary-soft), transparent 60%),
    color-mix(in oklab, var(--h-surface) 94%, transparent);
  backdrop-filter: blur(0.5rem);
}

.cat-walk-loader.fullscreen {
  position: fixed;
  z-index: 9500;
}

.cat-walk {
  position: relative;
  width: 4.6rem;
  height: 7rem;
  --rise: 6rem;
  --paw-size: 1.1rem;
}

.paw {
  position: absolute;
  bottom: 0;
  width: var(--paw-size);
  height: var(--paw-size);
  background-color: var(--cat-paw);
  opacity: 0;
  --paw-flip: 1;
  transform: rotate(var(--paw-rotate, 0deg)) scaleX(var(--paw-flip, 1));
  transform-origin: 50% 60%;
  -webkit-mask-image: url('/assets/images/icon-visible.svg');
  mask-image: url('/assets/images/icon-visible.svg');
  -webkit-mask-repeat: no-repeat;
  mask-repeat: no-repeat;
  -webkit-mask-position: center;
  mask-position: center;
  -webkit-mask-size: contain;
  mask-size: contain;
  filter: drop-shadow(0 0.2rem 0.35rem color-mix(in oklab, var(--cat-paw) 24%, transparent));
  animation: cat-walk 2.2s linear infinite;
  will-change: opacity, transform;
}

.paw-1 {
  left: 8%;
  --paw-rotate: -8deg;
  animation-delay: 0s;
}

.paw-2 {
  right: 8%;
  --paw-flip: -1;
  --paw-rotate: 8deg;
  animation-delay: -0.55s;
}

.paw-3 {
  left: 18%;
  --paw-rotate: -6deg;
  animation-delay: -1.1s;
}

.paw-4 {
  right: 18%;
  --paw-flip: -1;
  --paw-rotate: 6deg;
  animation-delay: -1.65s;
}

.label {
  margin: 0;
  font-size: 0.75rem;
  letter-spacing: 0.06em;
  color: var(--h-text-dim);
}

.cat-walk-loader:not(.fullscreen) {
  gap: 0.5rem;
  min-height: 5.5rem;
}

.cat-walk-loader:not(.fullscreen) .cat-walk {
  width: 3.8rem;
  height: 5.6rem;
  --rise: 4.8rem;
  --paw-size: 0.9rem;
}

.cat-walk-loader:not(.fullscreen) .label {
  font-size: 0.6875rem;
}

@keyframes cat-walk {
  0% {
    opacity: 0;
    transform: translateY(calc(var(--rise) * -1)) scale(0.92) rotate(var(--paw-rotate, 0deg))
      scaleX(var(--paw-flip, 1));
  }

  14% {
    opacity: 1;
    transform: translateY(calc(var(--rise) * -0.86)) scale(1) rotate(var(--paw-rotate, 0deg))
      scaleX(var(--paw-flip, 1));
  }

  56% {
    opacity: 1;
    transform: translateY(calc(var(--rise) * -0.44)) scale(1) rotate(var(--paw-rotate, 0deg))
      scaleX(var(--paw-flip, 1));
  }

  92% {
    opacity: 0;
    transform: translateY(calc(var(--rise) * -0.08)) scale(0.72) rotate(var(--paw-rotate, 0deg))
      scaleX(var(--paw-flip, 1));
  }

  100% {
    opacity: 0;
    transform: translateY(0) scale(0.72) rotate(var(--paw-rotate, 0deg)) scaleX(var(--paw-flip, 1));
  }
}

@media (prefers-reduced-motion: reduce) {
  .paw {
    opacity: 0.75;
    animation: none;
  }

  .paw-1 {
    bottom: 0;
  }

  .paw-2 {
    bottom: 25%;
  }

  .paw-3 {
    bottom: 50%;
  }

  .paw-4 {
    bottom: 75%;
  }
}
</style>
