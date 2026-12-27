<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import IconUserPlus from '~icons/lucide/user-plus';
import IconX from '~icons/lucide/x';
import { NVirtualList, useMessage, type VirtualListInst } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';

import BackToTop from '@/components/BackToTop.vue';
import SearchInput from '@/components/SearchInput.vue';
import HighlightText from '@/components/HighlightText.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import { useBackToTopClearance } from '@/composables/useBackToTopClearance';
import { useVirtualScrollContainer } from '@/composables/useVirtualScrollContainer';

import { chatApi } from '@/api/chat';
import { useRealtimeStore } from '@/stores/realtime';
import { useSettingsStore } from '@/stores/settings';
import type {
  ChatConversation,
  FriendRequest,
  FriendRequests,
  FriendSearchUser,
  ChatUser,
} from '@/types/api';
import { avatarThumb } from '@/utils/avatar';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { BASE_FONT_SIZE } from '@/utils/rem';

const props = defineProps<{
  open: boolean;
  tab?: 'add' | 'requests';
}>();

const emit = defineEmits<{
  'update:open': [value: boolean];
  changed: [friend?: ChatUser, conversation?: ChatConversation];
}>();

const message = useMessage();
const realtime = useRealtimeStore();
const settings = useSettingsStore();
const activeTab = ref<'add' | 'requests'>('add');
const keyword = ref('');
const results = ref<FriendSearchUser[]>([]);
const total = ref(0);
const nextCursor = ref<string | null>(null);
const pageSize = 50;
const searching = ref(false);
const searchingMore = ref(false);
const listRef = ref<VirtualListInst | null>(null);
const listContainer = useVirtualScrollContainer(listRef);
const backToTopClearance = useBackToTopClearance();
/** 虚拟列表 item-size 单位是 px，必须等于 .user-row 的 3rem 行高（虚拟列表里没有行间距） */
const userItemSize = computed(() => 3 * BASE_FONT_SIZE * settings.scale);
const requests = ref<FriendRequests>({ incoming: [], outgoing: [] });
const loadingRequests = ref(false);
const busyId = ref('');
/** 同一条申请 / 用户上具体正在执行的操作，用于只给被点击的按钮显示转圈 */
const busyKind = ref<'' | 'add' | 'accept' | 'reject' | 'cancel'>('');
const searchInput = ref<{ focus: () => void }>();

const pendingTotal = computed(() => requests.value.incoming.length);

let searchSeq = 0;

/** 加载搜索结果：reset 时从第一页重新拉取，否则滚动加载下一页 */
async function loadPage(reset = true): Promise<void> {
  const seq = ++searchSeq;
  if (reset) {
    searching.value = true;
    searchingMore.value = false;
  } else {
    searchingMore.value = true;
  }
  try {
    const result = await chatApi.searchFriends(
      keyword.value.trim(),
      1,
      pageSize,
      reset ? undefined : (nextCursor.value ?? undefined),
    );
    // 只接受最后一次请求的结果，避免快速输入或续页时旧结果覆盖新结果
    if (seq !== searchSeq) return;
    if (reset) {
      results.value = result.items;
    } else {
      const known = new Set(results.value.map((user) => user.id));
      results.value = [...results.value, ...result.items.filter((user) => !known.has(user.id))];
    }
    total.value = result.total;
    nextCursor.value = result.nextCursor;
  } catch (error) {
    if (seq === searchSeq) message.error((error as Error).message);
  } finally {
    if (seq === searchSeq) {
      searching.value = false;
      searchingMore.value = false;
    }
  }
}

function onResultsScroll(event: Event): void {
  const element = event.target as HTMLElement | null;
  if (!element) return;
  if (searching.value || searchingMore.value || !nextCursor.value) return;
  const distanceToBottom = element.scrollHeight - element.scrollTop - element.clientHeight;
  if (distanceToBottom <= 120) void loadPage(false);
}

function applySearch(): void {
  nextCursor.value = null;
  listRef.value?.scrollTo({ position: 'top' });
  void loadPage();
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
    void loadPage();
    void nextTick(() => searchInput.value?.focus());
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) return;
    activeTab.value = props.tab ?? 'add';
    keyword.value = '';
    nextCursor.value = null;
    if (activeTab.value === 'requests') {
      void loadRequests();
    } else {
      void loadPage();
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

// 对话框打开时，好友相关推送到达后只更新本地数据，不重新拉取列表
watch(
  () => realtime.lastEvent,
  (event) => {
    if (!props.open || !event || event.topic !== 'chat') return;
    const data = event.data as {
      kind?: string;
      request?: FriendRequest;
      friend?: ChatUser;
      friendId?: string;
      friendIds?: string[];
      requestId?: string;
    } | null;
    const kind = data?.kind ?? '';
    if (!kind.startsWith('friend-')) return;

    switch (kind) {
      case 'friend-request': {
        const request = data?.request;
        if (!request) break;
        addIncomingRequest(request);
        updateSearchRelation(request.user.id, 'pending_in', request.id);
        break;
      }
      case 'friend-accepted': {
        const friend = data?.friend;
        if (!friend) break;
        updateSearchRelation(friend.id, 'friend');
        const accepted = requests.value.outgoing.find((item) => item.user.id === friend.id);
        if (accepted) removeOutgoingRequest(accepted.id);
        break;
      }
      case 'friend-request-rejected':
      case 'friend-request-cancelled': {
        const requestId = data?.requestId;
        if (!requestId) break;
        const target = removeOutgoingRequest(requestId);
        if (target) updateSearchRelation(target.user.id, 'none');
        break;
      }
      case 'friend-removed': {
        const ids = new Set(
          data?.friendIds?.length ? data.friendIds : data?.friendId ? [data.friendId] : [],
        );
        if (ids.size === 0) break;
        results.value = results.value.map((item) =>
          ids.has(item.id) ? { ...item, relation: 'none', requestId: null } : item,
        );
        break;
      }
      default:
        break;
    }
  },
);

function updateSearchRelation(
  id: string,
  relation: FriendSearchUser['relation'],
  requestId: string | null = null,
): void {
  results.value = results.value.map((item) =>
    item.id === id ? { ...item, relation, requestId } : item,
  );
}

function setUserRelation(user: FriendSearchUser, relation: FriendSearchUser['relation']): void {
  updateSearchRelation(user.id, relation);
}

function addIncomingRequest(request: FriendRequest): void {
  if (requests.value.incoming.some((item) => item.id === request.id)) return;
  requests.value = { ...requests.value, incoming: [request, ...requests.value.incoming] };
}

function removeIncomingRequest(id: string): void {
  requests.value = {
    ...requests.value,
    incoming: requests.value.incoming.filter((item) => item.id !== id),
  };
}

function addOutgoingRequest(request: FriendRequest): void {
  if (requests.value.outgoing.some((item) => item.id === request.id)) return;
  requests.value = { ...requests.value, outgoing: [request, ...requests.value.outgoing] };
}

function removeOutgoingRequest(id: string): FriendRequest | undefined {
  const target = requests.value.outgoing.find((item) => item.id === id);
  requests.value = {
    ...requests.value,
    outgoing: requests.value.outgoing.filter((item) => item.id !== id),
  };
  return target;
}

async function addFriend(user: FriendSearchUser): Promise<void> {
  if (busyId.value) return;
  busyId.value = user.id;
  busyKind.value = 'add';
  try {
    let relation: FriendSearchUser['relation'];
    let friend: ChatUser | null = null;
    let conversation: ChatConversation | undefined;
    if (user.relation === 'pending_in' && user.requestId) {
      const result = await chatApi.acceptFriendRequest(user.requestId);
      friend = result.friend;
      conversation = result.conversation;
      removeIncomingRequest(user.requestId);
      relation = 'friend';
      message.success(`你和 ${user.displayName} 已经是朋友了`);
    } else {
      const result = await chatApi.sendFriendRequest(user.id);
      if (result.accepted) {
        friend = result.friend;
        conversation = result.conversation;
        relation = 'friend';
        message.success(`你和 ${user.displayName} 已经是朋友了`);
      } else {
        relation = 'pending_out';
        if (result.request) addOutgoingRequest(result.request);
        message.success('好友申请已发送，等待对方确认');
      }
    }
    // 原地更新关系，避免重新拉取第一页把滚动位置拉回顶部
    setUserRelation(user, relation);
    if (friend) emit('changed', friend, conversation);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
    busyKind.value = '';
  }
}

async function acceptRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  busyKind.value = 'accept';
  try {
    const result = await chatApi.acceptFriendRequest(request.id);
    message.success(`你和 ${request.user.displayName} 已经是朋友了`);
    removeIncomingRequest(request.id);
    updateSearchRelation(request.user.id, 'friend');
    emit('changed', result.friend, result.conversation);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
    busyKind.value = '';
  }
}

async function rejectRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  busyKind.value = 'reject';
  try {
    await chatApi.rejectFriendRequest(request.id);
    message.info('已拒绝好友申请');
    removeIncomingRequest(request.id);
    updateSearchRelation(request.user.id, 'none');
    emit('changed');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
    busyKind.value = '';
  }
}

async function cancelRequest(request: FriendRequest): Promise<void> {
  if (busyId.value) return;
  busyId.value = request.id;
  busyKind.value = 'cancel';
  try {
    await chatApi.cancelFriendRequest(request.id);
    message.info('已撤回好友申请');
    removeOutgoingRequest(request.id);
    updateSearchRelation(request.user.id, 'none');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busyId.value = '';
    busyKind.value = '';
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

      <div v-if="activeTab === 'add'" class="panel-body add-body">
        <div class="add-search">
          <SearchInput
            ref="searchInput"
            v-model="keyword"
            placeholder="搜索用户名或昵称"
            :busy="searching"
            :show-button="true"
            @search="applySearch"
          />
        </div>

        <div class="add-viewport">
          <p v-if="searching && results.length === 0" class="hint">加载中…</p>
          <CatEmpty
            v-else-if="results.length === 0"
            size="xs"
            :text="keyword.trim() ? '没有找到用户' : '暂时没有可以添加的用户'"
            :hint="keyword.trim() ? '试试用户名或昵称' : '新用户注册后会出现在这里'"
          />

          <NVirtualList
            v-else
            ref="listRef"
            class="friends-virtual h-vl-inset-x"
            :items="results"
            :item-size="userItemSize"
            key-field="id"
            ignore-item-resize
            :padding-bottom="4 + backToTopClearance"
            @scroll="onResultsScroll"
          >
            <template #default="{ item: user }">
              <div :key="user.id" class="user-row">
                <span
                  class="avatar"
                  :class="{ 'h-avatar-transparent': showAvatar(user.avatar) }"
                  :style="
                    showAvatar(user.avatar) ? undefined : { background: avatarColor(user.id) }
                  "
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
                  :class="{
                    done: user.relation === 'friend' || user.relation === 'pending_out',
                    'h-busy': busyId === user.id && busyKind === 'add',
                  }"
                  :aria-busy="busyId === user.id && busyKind === 'add'"
                  :disabled="
                    busyId === user.id ||
                    user.relation === 'friend' ||
                    user.relation === 'pending_out'
                  "
                  @click="addFriend(user)"
                >
                  <IconCheck v-if="user.relation === 'friend'" />
                  {{ relationLabel(user) }}
                </button>
              </div>
            </template>
          </NVirtualList>

          <BackToTop :container="listContainer" />
        </div>

        <p v-if="searchingMore" class="hint">加载中…</p>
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
                  :class="{ 'h-busy': busyId === request.id && busyKind === 'accept' }"
                  :aria-busy="busyId === request.id && busyKind === 'accept'"
                  :disabled="busyId === request.id"
                  @click="acceptRequest(request)"
                >
                  <IconCheck /> 同意
                </button>
                <button
                  class="action ghost"
                  :class="{ 'h-busy': busyId === request.id && busyKind === 'reject' }"
                  :aria-busy="busyId === request.id && busyKind === 'reject'"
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
                :class="{ 'h-busy': busyId === request.id && busyKind === 'cancel' }"
                :aria-busy="busyId === request.id && busyKind === 'cancel'"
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
  height: min(34rem, 100%);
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
  min-height: 0;
  padding: 0.75rem;
  overflow-y: auto;
}

.panel-body.add-body {
  display: flex;
  flex-direction: column;
  /* 横向不留白，让虚拟列表滚动条贴到弹窗最右侧；内容留白由列表项提供 */
  padding: 0.75rem 0 0;
  overflow: hidden;
}

.panel-body.add-body > :not(.add-viewport) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.add-search {
  flex-shrink: 0;
}

.add-viewport {
  position: relative;
  flex: 1;
  min-height: 0;
  margin-top: 0.5rem;
}

.add-viewport > :not(.h-vl-inset-x):not(.h-back-to-top) {
  width: auto;
  margin-right: 0.75rem;
  margin-left: 0.75rem;
}

.friends-virtual {
  --h-vl-padding-x: 0.75rem;
}

.user-list {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  margin-top: 0.5rem;
}

.user-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: 3rem;
  padding: 0.4375rem;
  box-sizing: border-box;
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
    height: 88%;
    max-height: 88%;
    border-radius: 0.75rem 0.75rem 0 0;
  }
}
</style>
