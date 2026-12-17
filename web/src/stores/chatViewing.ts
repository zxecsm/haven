import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

/**
 * 当前聊天窗口的查看状态：只有窗口处于最前、页面可见且有焦点时，
 * 收到当前会话的消息才算“正在看”，用于抑制提示音 / 浏览器通知。
 */
export const useChatViewingStore = defineStore('chat-viewing', () => {
  const conversationId = ref('');
  const windowActive = ref(false);

  function setActive(id: string, active: boolean): void {
    conversationId.value = id;
    windowActive.value = active;
  }

  function isViewing(id: string): boolean {
    if (!id || !windowActive.value || conversationId.value !== id) return false;
    return document.visibilityState === 'visible' && document.hasFocus();
  }

  return { conversationId, windowActive, setActive, isViewing };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useChatViewingStore, import.meta.hot));
}
