import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

/** 左下角 Haven 应用启动器 */
export const useLauncherStore = defineStore('launcher', () => {
  const open = ref(false);

  function toggle(): void {
    open.value = !open.value;
  }

  function close(): void {
    open.value = false;
  }

  function show(): void {
    open.value = true;
  }

  return { open, toggle, close, show };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useLauncherStore, import.meta.hot));
}
