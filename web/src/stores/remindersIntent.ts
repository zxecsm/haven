import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

export interface RemindersIntent {
  token: number;
  id?: string;
}

let seq = 0;

/** 从通知中心点开待办时，用它让待办窗口滚动到对应条目 */
export const useRemindersIntentStore = defineStore('reminders-intent', () => {
  const intent = ref<RemindersIntent | null>(null);

  function open(id: string): void {
    seq += 1;
    intent.value = { token: seq, id };
  }

  function consume(token: number): void {
    if (intent.value?.token === token) intent.value = null;
  }

  return { intent, open, consume };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useRemindersIntentStore, import.meta.hot));
}
