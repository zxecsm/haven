import { onBeforeUnmount, ref } from 'vue';

import { formatRelativeTime } from '@/utils/relativeTime';

/** 相对时间每 30 秒刷新一次，避免页面长时间打开后「刚刚」不再变化 */
const TICK_MS = 30_000;

export function useRelativeTime(): (ms: number) => string {
  const now = ref(Date.now());
  const timer = setInterval(() => {
    now.value = Date.now();
  }, TICK_MS);

  onBeforeUnmount(() => clearInterval(timer));

  return (ms: number) => formatRelativeTime(ms, now.value);
}
