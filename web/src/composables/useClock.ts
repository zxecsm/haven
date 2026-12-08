import { useIntervalFn } from '@vueuse/core';
import { ref } from 'vue';

/** 每秒更新的时钟，替换 VueUse 15 里默认逐帧刷新的 useNow */
export function useClock(intervalMs = 1000) {
  const now = ref(new Date());
  useIntervalFn(() => {
    now.value = new Date();
  }, intervalMs);
  return now;
}
