<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import IconUserPlus from '~icons/lucide/user-plus';
import IconX from '~icons/lucide/x';
import { useMessage } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import SearchInput from '@/components/SearchInput.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';

import { chatApi } from '@/api/chat';
import { useRealtimeStore } from '@/stores/realtime';
import type { FriendRequest, FriendRequests, FriendSearchUser } from '@/types/api';
import { avatarThumb } from '@/utils/avatar';
import { imageFailed, markImageFailed } from '@/utils/imageError';

const props = defineProps<{
  open: boolean;
  tab?: 'add' | 'requests';
}>();

const emit = defineEmits<{
  'update:open': [value: boolean];
  changed: [];
}>();

const message = useMessage();
const realtime = useRealtimeStore();
const activeTab = ref<'add' | 'requests'>('add');
const keyword = ref('');
const results = ref<FriendSearchUser[]>([]);
const searching = ref(false);
const nextCursor = ref<string | null>(null);
const loadingMore = ref(false);
const requests = ref<FriendRequests>({ incoming: [], outgoing: [] });
const loadingRequests = ref(false);
const busyId = ref('');
const searchInput = ref<{ focus: () => void }>();

const pendingTotal = computed(() => requests.value.incoming.length);

let searchSeq = 0;

async function search(): Promise<void> {
  const seq = ++searchSeq;
  const keywordValue = keyword.value.trim();
  if (!keywordValue) {
    results.value = [];
    nextCursor.value = null;
    return;
  }

  searching.value = true;
  try {
    const page = await chatApi.searchFriends(keywordValue);
    // 只接受最后一次搜索的结果，避免快速点两次时旧结果覆盖新结果
    if (seq === searchSeq) {
      results.value = page.items;
      nextCursor.value = page.nextCursor;
    }
  } catch (error) {
    if (seq === searchSeq) message.error((error as Error).message);
  } finally {
    if (seq === searchSeq) searching.value = false;
  }
}

async function loadMore(): Promise<void> {
  if (!nextCursor.value || loadingMore.value || searching.value) return;

  const seq = searchSeq;
  const cursor = nextCursor.value;
  loadingMore.value = true;
  try {
    const page = await chatApi.searchFriends(keyword.value.trim(), cursor);
    if (seq !== searchSeq) return;
    results.value = [...results.value, ...page.items];
    nextCursor.value = page.nextCursor;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingMore.value = false;
  }
}

async function loadRequests(): Promise<void> {
  loadingRequests.value = true;
  try {
    requests.value = await chatApi.friendRequests();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingRequests.value = false;
  }
}

function close(): void {
  emit('update:open', false);
}

function switchTab(tab: 'add' | 'requests'): void {
  activeTab.value = tab;
  if (tab === 'requests') {
    void loadRequests();
  } else {
    void nextTick(() => searchInput.value?.focus());
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) return;
    activeTab.value = props.tab ?? 'add';
    keyword.value = '';
    if (activeTab.value === 'requests') {
      void loadRequests();
    } else {
      results.value = [];
      keyword.value = '';
      void nextTick(() => searchInput.value?.focus());
    }
  },
);

watch(
  () => props.tab,
  (tab) => {
    if (props.open && tab) switchTab(tab);
  },
);

// 对话框打开时，好友相关推送到达后立即刷新列表
watch(
  () => realtime.lastEvent,
  (event) => {
    if (!props.open || !event || event.topic !== 'chat') return;
    const kind = (event.data as { kind?: string } | null)?.kind ?? '';
    if (!kind.startsWith('friend-')) return;
    void loadRequests();
  },
);

async function addFriend(user: FriendSearchUser): Promise<void> {
  if (busyId.value) return;
  busyId.value = user.id;
  try {
    if (user.relation === 'pending_in' && user.requestId) {
      await chatApi.acceptFriendRequest(user.requestId);
      message.success(`你和 ${user.displayName} 已经是朋友了`);
    } else {
      const result = await chatApi.sendFriendRequest(user.id);
      if (result.accepted) {
        message.success(`你和 ${user.displayName} 已经是朋友了`);
      } else {
        message.success('好友申请已发送，等待对方确认');
      }
    }
    emit('changed');
    await Promise.all([search(), loadRequests()]);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
  }
}

async function acceptRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  try {
    await chatApi.acceptFriendRequest(request.id);
    message.success(`你和 ${request.user.displayName} 已经是朋友了`);
    emit('changed');
    await loadRequests();
    await search();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
  }
}

async function rejectRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  try {
    await chatApi.rejectFriendRequest(request.id);
    message.info('已拒绝好友申请');
    await loadRequests();
    emit('changed');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
  }
}

async function cancelRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  try {
    await chatApi.cancelFriendRequest(request.id);
    message.info('已撤回好友申请');
    await loadRequests();
    await search();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
  }
}

function initial(name: string): string {
  return (name.trim()[0] ?? '?').toUpperCase();
}

function avatarColor(id: string): string {
  const palette = ['#22d3ee', '#6366f1', '#34d399', '#fbbf24', '#fb7185', '#a78bfa'];
  const index = [...id].reduce((sum, char) => sum + char.charCodeAt(0), 0) % palette.length;
  return palette[index] as string;
}

/** 头像地址存在且没有加载失败时才显示图片，否则回退到首字色块 */
function showAvatar(url: string | null | undefined): boolean {
  return Boolean(url) && !imageFailed(url);
}

function relationLabel(user: FriendSearchUser): string {
  if (user.relation === 'friend') return '已是朋友';
  if (user.relation === 'pending_out') return '已发送';
  if (user.relation === 'pending_in') return '同意';
  return '添加';
}

function formatTime(ms: number): string {
  return new Date(ms).toLocaleDateString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

onBeforeUnmount(() => {
  searchSeq += 1;
});
</script>

<template>
  <div v-if="open" class="friend-overlay" @click.self="close">
    <section class="friend-panel">
      <header class="panel-head">
        <div class="panel-title">
          <IconUserPlus />
          <span>好友</span>
        </div>
        <button class="icon-btn" title="关闭" @click="close"><IconX /></button>
      </header>

      <div class="tabs">
        <button :class="{ active: activeTab === 'add' }" @click="switchTab('add')">添加朋友</button>
        <button :class="{ active: activeTab === 'requests' }" @click="switchTab('requests')">
          新的朋友
          <span v-if="pendingTotal > 0" class="tab-badge">{{ pendingTotal }}</span>
        </button>
      </div>

      <div v-if="activeTab === 'add'" class="panel-body">
        <SearchInput
          ref="searchInput"
          v-model="keyword"
          placeholder="搜索用户名或昵称"
          :busy="searching"
          @search="search"
        />

        <p v-if="searching" class="hint">搜索中…</p>
        <p v-else-if="!keyword.trim()" class="hint">输入用户名或昵称后搜索</p>
        <CatEmpty
          v-else-if="results.length === 0"
          size="xs"
          text="没有找到用户"
          hint="试试用户名或昵称"
        />

        <div v-else class="user-list">
          <div v-for="user in results" :key="user.id" class="user-row">
            <span
              class="avatar"
              :class="{ 'h-avatar-transparent': showAvatar(user.avatar) }"
              :style="showAvatar(user.avatar) ? undefined : { background: avatarColor(user.id) }"
            >
              <img
                v-if="showAvatar(user.avatar)"
                :src="avatarThumb(user.avatar)"
                alt=""
                loading="lazy"
                decoding="async"
                @error="markImageFailed(user.avatar)"
              />
              <template v-else>{{ initial(user.displayName) }}</template>
              <i v-if="user.online" class="online" />
            </span>

            <span class="user-main">
              <span class="user-name">
                <HighlightText :text="user.displayName" :query="keyword" />
              </span>
              <span class="user-sub"
                >@<HighlightText :text="user.username" :query="keyword"
              /></span>
            </span>

            <button
              class="action"
              :class="{ done: user.relation === 'friend' || user.relation === 'pending_out' }"
              :disabled="
                busyId === user.id || user.relation === 'friend' || user.relation === 'pending_out'
              "
              @click="addFriend(user)"
            >
              <IconCheck v-if="user.relation === 'friend'" />
              {{ relationLabel(user) }}
            </button>
          </div>
        </div>
        <button v-if="nextCursor" class="load-more" :disabled="loadingMore" @click="loadMore">
          {{ loadingMore ? '加载中…' : '加载更多' }}
        </button>
      </div>

      <div v-else class="panel-body">
        <p v-if="loadingRequests" class="hint">加载中…</p>

        <template v-else>
          <h3 class="section-title">收到的申请</h3>
          <CatEmpty
            v-if="requests.incoming.length === 0"
            size="xs"
            text="暂时没有新的好友申请"
            hint="新的申请会出现在这里"
          />
          <div v-else class="user-list">
            <div v-for="request in requests.incoming" :key="request.id" class="user-row">
              <span
                class="avatar"
                :class="{ 'h-avatar-transparent': showAvatar(request.user.avatar) }"
                :style="
                  showAvatar(request.user.avatar)
                    ? undefined
                    : { background: avatarColor(request.user.id) }
                "
              >
                <img
                  v-if="showAvatar(request.user.avatar)"
                  :src="avatarThumb(request.user.avatar)"
                  alt=""
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(request.user.avatar)"
                />
                <template v-else>{{ initial(request.user.displayName) }}</template>
              </span>
              <span class="user-main">
                <span class="user-name">{{ request.user.displayName }}</span>
                <span class="user-sub">{{ formatTime(request.createdAt) }} 请求添加你为朋友</span>
              </span>
              <span class="row-actions">
                <button
                  class="action accept"
                  :disabled="busyId === request.id"
                  @click="acceptRequest(request)"
                >
                  <IconCheck /> 同意
                </button>
                <button
                  class="action ghost"
                  :disabled="busyId === request.id"
                  @click="rejectRequest(request)"
                >
                  拒绝
                </button>
              </span>
            </div>
          </div>

          <h3 class="section-title">发出的申请</h3>
          <CatEmpty
            v-if="requests.outgoing.length === 0"
            size="xs"
            text="暂时没有等待确认的申请"
            hint="发出的申请会在这里等对方回应"
          />
          <div v-else class="user-list">
            <div v-for="request in requests.outgoing" :key="request.id" class="user-row">
              <span
                class="avatar"
                :class="{ 'h-avatar-transparent': showAvatar(request.user.avatar) }"
                :style="
                  showAvatar(request.user.avatar)
                    ? undefined
                    : { background: avatarColor(request.user.id) }
                "
              >
                <img
                  v-if="showAvatar(request.user.avatar)"
                  :src="avatarThumb(request.user.avatar)"
                  alt=""
                  loading="lazy"
                  decoding="async"
                  @error="markImageFailed(request.user.avatar)"
                />
                <template v-else>{{ initial(request.user.displayName) }}</template>
              </span>
              <span class="user-main">
                <span class="user-name">{{ request.user.displayName }}</span>
                <span class="user-sub">等待对方确认</span>
              </span>
              <button
                class="action ghost"
                :disabled="busyId === request.id"
                @click="cancelRequest(request)"
              >
                撤回
              </button>
            </div>
          </div>
        </template>
      </div>
    </section>
  </div>
</template>

<style scoped>
.friend-overlay {
  position: absolute;
  inset: 0;
  z-index: 40;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem;
  background: rgba(0, 0, 0, 0.45);
}

.friend-panel {
  display: flex;
  flex-direction: column;
  width: min(28rem, 100%);
  max-height: min(34rem, 100%);
  overflow: hidden;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: var(--h-shadow);
}

.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0.75rem 0.875rem;
  border-bottom: 1px solid var(--h-border);
}

.panel-title {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  font-size: 0.875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.panel-title svg {
  color: var(--h-primary);
}

.icon-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.75rem;
  height: 1.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.icon-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.tabs {
  display: flex;
  gap: 0.25rem;
  padding: 0.5rem 0.75rem 0;
  border-bottom: 1px solid var(--h-border);
}

.tabs button {
  position: relative;
  padding: 0.5rem 0.625rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-bottom: 2px solid transparent;
}

.tabs button.active {
  color: var(--h-primary);
  border-bottom-color: var(--h-primary);
}

.tab-badge {
  display: inline-block;
  min-width: 1rem;
  padding: 0 0.25rem;
  margin-left: 0.25rem;
  font-size: 0.5625rem;
  line-height: 1rem;
  color: #fff;
  text-align: center;
  background: #f04438;
  border-radius: 999rem;
}

.panel-body {
  flex: 1;
  min-height: 8rem;
  padding: 0.75rem;
  overflow-y: auto;
}

.user-list {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  margin-top: 0.5rem;
}

.load-more {
  display: block;
  width: 100%;
  padding: 0.4375rem;
  margin-top: 0.5rem;
  font-family: inherit;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.load-more:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.load-more:disabled {
  cursor: default;
  opacity: 0.6;
}

.user-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.4375rem;
  border-radius: 0.5rem;
}

.user-row:hover {
  background: var(--h-hover);
}

.avatar {
  position: relative;
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.125rem;
  height: 2.125rem;
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: #fff;
  border-radius: 0.5625rem;
}

.avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  object-position: center;
}

.online {
  position: absolute;
  right: -0.0625rem;
  bottom: -0.0625rem;
  width: 0.5rem;
  height: 0.5rem;
  background: #22c55e;
  border: 2px solid var(--h-surface);
  border-radius: 50%;
}

.user-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.user-name {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.user-sub {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.row-actions {
  display: flex;
  gap: 0.25rem;
  align-items: center;
}

.action {
  display: flex;
  flex-shrink: 0;
  gap: 0.1875rem;
  align-items: center;
  justify-content: center;
  height: 1.625rem;
  padding: 0 0.5rem;
  font-family: inherit;
  font-size: 0.6875rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: var(--h-primary);
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.action svg {
  font-size: 0.75rem;
}

.action:disabled {
  cursor: not-allowed;
  opacity: 0.5;
}

.action.done {
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-color: var(--h-border);
  opacity: 1;
}

.action.accept {
  color: #fff;
  background: #07c160;
}

.action.ghost {
  color: var(--h-text-dim);
  background: transparent;
  border-color: var(--h-border);
}

.action.ghost:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.section-title {
  margin: 0.75rem 0 0.25rem;
  font-size: 0.625rem;
  font-weight: 600;
  color: var(--h-text-dim);
  letter-spacing: 0.03em;
}

.section-title:first-child {
  margin-top: 0;
}

.hint {
  padding: 1.25rem 0.5rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

@media (max-width: 719px) {
  .friend-overlay {
    align-items: flex-end;
    padding: 0;
  }

  .friend-panel {
    width: 100%;
    max-height: 88%;
    border-radius: 0.75rem 0.75rem 0 0;
  }
}
</style>
