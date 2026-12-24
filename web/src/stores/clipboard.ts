import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, ref, watch } from 'vue';

import { clipboardApi, type ClipboardContent } from '@/api/clipboard';
import { deviceLabel } from '@/utils/device';
import { textBytes } from '@/utils/clipboard';
import { useAuthStore } from './auth';
import { useRealtimeStore } from './realtime';

export type IncomingClipboard = ClipboardContent;

interface ClipboardEventData {
  text?: unknown;
  source?: unknown;
  updatedAt?: unknown;
  fromConnId?: unknown;
}

export const useClipboardStore = defineStore('clipboard', () => {
  const auth = useAuthStore();
  const realtime = useRealtimeStore();

  const text = ref('');
  const source = ref('');
  const updatedAt = ref(0);
  const loading = ref(false);
  const sending = ref(false);
  const open = ref(false);
  const incoming = ref<IncomingClipboard | null>(null);
  const ownerId = ref('');

  const hasContent = computed(() => text.value.length > 0);
  const maxMb = computed(() => auth.runtimeLimits.clipboardMaxMb);

  function reset(): void {
    text.value = '';
    source.value = '';
    updatedAt.value = 0;
    loading.value = false;
    sending.value = false;
    open.value = false;
    incoming.value = null;
  }

  function apply(content: ClipboardContent): void {
    text.value = content.text;
    source.value = content.source;
    updatedAt.value = content.updatedAt;
  }

  async function load(): Promise<void> {
    const userId = auth.user?.id ?? '';
    if (userId !== ownerId.value) {
      reset();
      ownerId.value = userId;
    }
    if (!userId || loading.value) return;

    loading.value = true;
    try {
      apply(await clipboardApi.get());
    } catch {
      // 刷新失败时保留当前内容，不阻塞桌面
    } finally {
      loading.value = false;
    }
  }

  /** 发送到服务端；由界面负责把错误转成提示 */
  async function send(input: { text: string; source?: string }): Promise<ClipboardContent> {
    if (!input.text) throw new Error('剪贴板内容为空');
    if (textBytes(input.text) > maxMb.value * 1024 * 1024) {
      throw new Error(`剪贴板内容不能超过 ${maxMb.value}MB`);
    }

    sending.value = true;
    try {
      const content = await clipboardApi.send({
        text: input.text,
        source: input.source?.trim() || deviceLabel(),
        clientConnId: realtime.connId,
      });
      apply(content);
      return content;
    } finally {
      sending.value = false;
    }
  }

  /** WebSocket 推送到达：更新本地内容，返回新内容由界面决定如何提醒 */
  function receive(data: ClipboardEventData): ClipboardContent | null {
    const nextText = typeof data.text === 'string' ? data.text : '';
    if (!nextText) return null;

    const fromConnId = typeof data.fromConnId === 'string' ? data.fromConnId : '';
    if (fromConnId && fromConnId === realtime.connId) return null;

    const content: ClipboardContent = {
      text: nextText,
      source: typeof data.source === 'string' ? data.source : '',
      updatedAt: typeof data.updatedAt === 'number' ? data.updatedAt : Date.now(),
    };

    apply(content);
    return content;
  }

  /** 展示收到的剪贴板弹窗 */
  function showIncoming(content: ClipboardContent): void {
    incoming.value = content;
  }

  function openPanel(): void {
    open.value = true;
    void load();
  }

  function closePanel(): void {
    open.value = false;
  }

  function toggle(): void {
    if (open.value) closePanel();
    else openPanel();
  }

  function dismissIncoming(): void {
    incoming.value = null;
  }

  watch(
    () => auth.user?.id,
    (userId) => {
      if ((userId ?? '') === ownerId.value) return;
      reset();
      ownerId.value = userId ?? '';
      if (userId) void load();
    },
    { immediate: true },
  );

  return {
    text,
    source,
    updatedAt,
    loading,
    sending,
    open,
    incoming,
    hasContent,
    maxMb,
    load,
    send,
    receive,
    showIncoming,
    openPanel,
    closePanel,
    toggle,
    dismissIncoming,
    reset,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useClipboardStore, import.meta.hot));
}
