<script setup lang="ts">
import IconClock from '~icons/lucide/clock';
import IconFolderTree from '~icons/lucide/folder-tree';
import IconSettings from '~icons/lucide/settings';
import IconStar from '~icons/lucide/star';
import { NButton } from 'naive-ui';
import { computed, onMounted, ref, watch } from 'vue';

import { filesApi } from '@/api/files';
import CatEmpty from '@/components/CatEmpty.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import { useAuthStore } from '@/stores/auth';
import type { FileFavorite, FileHistoryEntry } from '@/types/api';
import DirTreeItem from './DirTreeItem.vue';

const props = defineProps<{
  activePath: string | null;
  refreshToken: number;
}>();

const emit = defineEmits<{
  open: [path: string];
  'open-file': [path: string];
  'open-trash': [];
  'open-config': [];
}>();

const root = { path: '/', name: '根目录', kind: 'dir' as const };
const auth = useAuthStore();
const isAdmin = computed(() => auth.user?.role === 'superadmin');

type SideTab = 'tree' | 'favorites' | 'history';
const tab = ref<SideTab>('tree');
const favorites = ref<FileFavorite[]>([]);
const history = ref<FileHistoryEntry[]>([]);
const loadingExtras = ref(false);

async function loadExtras(): Promise<void> {
  if (tab.value === 'tree') return;
  loadingExtras.value = true;
  try {
    if (tab.value === 'favorites') favorites.value = await filesApi.favorites();
    else history.value = await filesApi.history();
  } catch {
    // 侧栏加载失败不打断文件管理
  } finally {
    loadingExtras.value = false;
  }
}

function switchTab(next: SideTab): void {
  tab.value = next;
  void loadExtras();
}

async function clearHistory(): Promise<void> {
  await filesApi.clearHistory().catch(() => undefined);
  history.value = [];
}

function openEntry(path: string, kind: 'file' | 'dir'): void {
  if (kind === 'dir') emit('open', path);
  else emit('open-file', path);
}

onMounted(() => void loadExtras());

watch(
  () => props.refreshToken,
  () => {
    if (tab.value !== 'tree') void loadExtras();
  },
);
</script>

<template>
  <div class="dir-tree">
    <div class="tree-head">
      <button class="head-tab" :class="{ active: tab === 'tree' }" @click="switchTab('tree')">
        <IconFolderTree />
        目录
      </button>
      <button
        class="head-tab"
        :class="{ active: tab === 'favorites' }"
        @click="switchTab('favorites')"
      >
        <IconStar />
        收藏
      </button>
      <button class="head-tab" :class="{ active: tab === 'history' }" @click="switchTab('history')">
        <IconClock />
        最近
      </button>
    </div>

    <div v-if="tab === 'tree'" class="tree-scroll">
      <DirTreeItem
        :node="root"
        :depth="0"
        :active-path="activePath"
        :refresh-token="refreshToken"
        @open="emit('open', $event)"
        @open-file="emit('open-file', $event)"
      />
    </div>

    <div v-else class="extra-scroll">
      <p v-if="loadingExtras" class="extra-hint">加载中…</p>

      <template v-else-if="tab === 'favorites'">
        <CatEmpty
          v-if="favorites.length === 0"
          size="xs"
          text="还没有收藏"
          hint="在目录里点收藏，常用文件会出现在这里"
        />
        <button
          v-for="item in favorites"
          :key="item.id"
          class="extra-row"
          @click="openEntry(item.path, item.kind)"
        >
          <span class="extra-main">
            <span class="extra-name">{{ item.name }}</span>
            <span class="extra-path">{{ item.path }}</span>
          </span>
        </button>
      </template>

      <template v-else>
        <div class="history-head">
          <span class="extra-hint">最近访问</span>
          <NButton v-if="history.length" text size="tiny" class="clear-btn" @click="clearHistory">
            清空
          </NButton>
        </div>
        <CatEmpty
          v-if="history.length === 0"
          size="xs"
          text="还没有访问记录"
          hint="打开过的目录会自动记录下来"
        />
        <button
          v-for="item in history"
          :key="item.id"
          class="extra-row"
          @click="openEntry(item.path, item.kind)"
        >
          <span class="extra-main">
            <span class="extra-name">{{ item.name }}</span>
            <span class="extra-path">{{ item.path }}</span>
          </span>
        </button>
      </template>
    </div>

    <div class="tree-foot">
      <NButton
        v-if="isAdmin"
        text
        size="tiny"
        class="foot-btn"
        title="系统配置（仅超级管理员）"
        @click="emit('open-config')"
      >
        <template #icon><IconSettings /></template>
        <span>配置</span>
      </NButton>
      <NButton text size="tiny" class="foot-btn" @click="emit('open-trash')">
        <template #icon><TrashIcon /></template>
        <span>回收站</span>
      </NButton>
    </div>
  </div>
</template>

<style scoped>
.dir-tree {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.tree-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.125rem;
  align-items: center;
  height: 2.5rem;
  padding: 0 0.375rem;
}

.head-tab {
  display: flex;
  flex: 1;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  height: 1.75rem;
  padding: 0 0.25rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 1px solid transparent;
  border-radius: 0.375rem;
}

.head-tab:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.head-tab.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.head-tab svg {
  color: var(--h-primary);
  font-size: 0.75rem;
}

.tree-scroll {
  flex: 1;
  min-height: 0;
  padding: 0 0.375rem 0.5rem;
  overflow-y: auto;
}

.extra-scroll {
  flex: 1;
  min-height: 0;
  padding: 0.25rem 0.375rem 0.5rem;
  overflow-y: auto;
}

.extra-hint {
  padding: 0.5rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.extra-row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  width: 100%;
  padding: 0.3125rem 0.5rem;
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.extra-row:hover {
  background: var(--h-hover);
}

.extra-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.extra-name {
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.extra-path {
  overflow: hidden;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.history-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.clear-btn {
  padding: 0.125rem 0.25rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.clear-btn:hover {
  color: var(--h-danger);
}

.tree-foot {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  padding: 0.375rem;
  background: var(--h-surface);
  border-top: 1px solid var(--h-border);
}

.foot-btn {
  display: flex;
  flex: 1;
  gap: 0.3125rem;
  align-items: center;
  justify-content: center;
  height: 2rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.foot-btn:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  border-color: var(--h-primary-border);
}

.foot-btn svg {
  font-size: 0.8125rem;
  color: var(--h-primary);
}
</style>
