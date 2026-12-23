import { readonly, ref } from 'vue';

/** 所有 MarqueeText 共享的页面可见性与减少动态效果状态，避免每个实例重复挂全局监听 */
const pageVisible = ref(typeof document === 'undefined' ? true : !document.hidden);
const reduceMotion = ref(false);

let initialized = false;

function init(): void {
  if (initialized || typeof window === 'undefined') return;
  initialized = true;

  const motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
  reduceMotion.value = motionQuery.matches;
  motionQuery.addEventListener('change', () => {
    reduceMotion.value = motionQuery.matches;
  });

  document.addEventListener('visibilitychange', () => {
    pageVisible.value = !document.hidden;
  });
}

export function useMarqueeEnvironment() {
  init();
  return {
    pageVisible: readonly(pageVisible),
    reduceMotion: readonly(reduceMotion),
  };
}
