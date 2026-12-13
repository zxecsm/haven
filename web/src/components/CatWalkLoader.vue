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
    <div class="paw-stamp" aria-hidden="true">
      <span class="stamp-ring ring-1" />
      <span class="stamp-ring ring-2" />
      <span class="stamp-paw" />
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

.paw-stamp {
  position: relative;
  display: grid;
  width: 4.6rem;
  height: 4.6rem;
  --paw-width: 2.2rem;
  place-items: center;
}

.stamp-paw {
  position: relative;
  z-index: 1;
  display: block;
  width: var(--paw-width);
  aspect-ratio: 121 / 101;
  background-color: var(--cat-paw);
  -webkit-mask-image: url('../assets/images/icon-visible.svg');
  mask-image: url('../assets/images/icon-visible.svg');
  -webkit-mask-position: center;
  mask-position: center;
  -webkit-mask-size: contain;
  mask-size: contain;
  -webkit-mask-repeat: no-repeat;
  mask-repeat: no-repeat;
  filter: drop-shadow(0 0.35rem 0.5rem color-mix(in oklab, var(--cat-paw) 26%, transparent));
  animation: paw-stamp 2.4s cubic-bezier(0.22, 0.8, 0.3, 1) infinite;
  will-change: opacity, transform;
}

.stamp-ring {
  position: absolute;
  width: 100%;
  height: 100%;
  border: 1px solid color-mix(in oklab, var(--cat-paw) 42%, transparent);
  border-radius: 50%;
  opacity: 0;
  animation: paw-ripple 2.4s cubic-bezier(0.16, 0.7, 0.25, 1) infinite;
}

.ring-2 {
  animation-delay: 0.5s;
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

.cat-walk-loader:not(.fullscreen) .paw-stamp {
  width: 3.8rem;
  height: 3.8rem;
  --paw-width: 1.8rem;
}

.cat-walk-loader:not(.fullscreen) .label {
  font-size: 0.6875rem;
}

@keyframes paw-stamp {
  0% {
    opacity: 0;
    transform: translateY(0.3rem) scale(0.82);
  }

  14% {
    opacity: 1;
    transform: translateY(0) scale(1.05);
  }

  28% {
    opacity: 1;
    transform: translateY(0) scale(1);
  }

  58% {
    opacity: 0.9;
    transform: translateY(0) scale(1);
  }

  76%,
  100% {
    opacity: 0;
    transform: translateY(0) scale(1.02);
  }
}

@keyframes paw-ripple {
  0% {
    opacity: 0;
    transform: scale(0.35);
  }

  16% {
    opacity: 0.45;
  }

  60% {
    opacity: 0.18;
  }

  100% {
    opacity: 0;
    transform: scale(1.18);
  }
}

@media (prefers-reduced-motion: reduce) {
  .stamp-paw {
    opacity: 1;
    animation: none;
    transform: none;
  }

  .stamp-ring {
    display: none;
  }
}
</style>
