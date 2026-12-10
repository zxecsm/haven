import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

export type ChatIntentTab = 'add' | 'requests';

export interface ChatIntent {
  token: number;
  peerId?: string;
  tab?: ChatIntentTab;
}

let seq = 0;

export const useChatIntentStore = defineStore('chat-intent', () => {
  const intent = ref<ChatIntent | null>(null);

  function openPeer(peerId: string): void {
    seq += 1;
    intent.value = { token: seq, peerId };
  }

  function openTab(tab: ChatIntentTab): void {
    seq += 1;
    intent.value = { token: seq, tab };
  }

  function consume(token: number): void {
    if (intent.value?.token === token) intent.value = null;
  }

  return { intent, openPeer, openTab, consume };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useChatIntentStore, import.meta.hot));
}
