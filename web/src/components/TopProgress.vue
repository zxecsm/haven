<script setup lang="ts">
withDefaults(
  defineProps<{
    active: boolean;
    /** 固定到视口顶部（桌面端会自动让出任务栏），用于全局请求提示 */
    fixed?: boolean;
    label?: string;
  }>(),
  {
    fixed: false,
    label: '加载中',
  },
);
</script>

<template>
  <div
    v-if="active"
    class="top-progress"
    :class="{ 'is-fixed': fixed }"
    role="progressbar"
    :aria-label="label"
  >
    <span class="top-progress-bar" />
  </div>
</template>

<style scoped>
.top-progress {
  position: absolute;
  top: 0;
  right: 0;
  left: 0;
  z-index: 60;
  height: 2px;
  overflow: hidden;
  pointer-events: none;
  background: color-mix(in oklab, var(--h-primary) 12%, transparent);
}

/* 全局写请求提示：桌面端贴在任务栏下沿，其余页面贴在视口顶部 */
.top-progress.is-fixed {
  position: fixed;
  z-index: 8990;
}

body:not(.has-desktop-taskbar) .top-progress.is-fixed {
  top: 0;
}

body.has-desktop-taskbar .top-progress.is-fixed {
  top: var(--h-taskbar);
}

.top-progress-bar {
  display: block;
  width: 36%;
  height: 100%;
  background: var(--h-primary);
  border-radius: 999rem;
  box-shadow: 0 0 0.5rem var(--h-primary);
  animation: top-progress 1.1s ease-in-out infinite;
}

@keyframes top-progress {
  0% {
    transform: translateX(-120%);
  }

  100% {
    transform: translateX(380%);
  }
}

@media (prefers-reduced-motion: reduce) {
  .top-progress-bar {
    width: 100%;
    animation: none;
    opacity: 0.75;
  }
}
</style>
