<script setup lang="ts">
import { NButton } from 'naive-ui';

import HavenLogo from '@/components/HavenLogo.vue';
</script>

<template>
  <div class="notfound">
    <HavenLogo class="cat" />
    <p class="code">404</p>
    <p class="text">这只猫把页面叼走了，可能藏进了别的窗口里。</p>
    <NButton secondary @click="$router.replace('/')">回到猫窝</NButton>
  </div>
</template>

<style scoped>
.notfound {
  display: flex;
  flex-direction: column;
  gap: 0.625rem;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100dvh;
  padding: 1.5rem;
  text-align: center;
  background:
    radial-gradient(44rem 25rem at 50% 0%, var(--h-primary-soft), transparent 70%), var(--h-bg);
}

.cat {
  width: 9.5rem;
  height: auto;
  margin-bottom: 0.25rem;
  user-select: none;
  -webkit-user-drag: none;
}

.code {
  margin: 0;
  font-size: 4.5rem;
  font-weight: 200;
  line-height: 1;
  color: var(--h-primary);
}

.text {
  margin: 0 0 0.5rem;
  font-size: 0.8125rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

@media (max-width: 767px) {
  .cat {
    width: 7.5rem;
  }

  .code {
    font-size: 3.5rem;
  }
}
</style>
