<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconFolder from '~icons/lucide/folder';
import IconFolderOpen from '~icons/lucide/folder-open';
import { computed, onMounted, ref, watch } from 'vue';

import { filesApi } from '@/api/files';
import { fileIcon } from './icons';

defineOptions({ name: 'DirTreeItem' });

/** 单个节点一次最多渲染多少个子目录，避免超大目录把整棵树撑爆 */
const PAGE_SIZE = 200;

const props = defineProps<{
  node: { path: string; name: string; kind: 'dir' | 'file' };
  depth: number;
  activePath: string | null;
  refreshToken: number;
}>();

const emit = defineEmits<{ open: [path: string]; 'open-file': [path: string] }>();

const open = ref(props.depth === 0 && props.node.kind === 'dir');
const loaded = ref(false);
const loading = ref(false);
const children = ref<Array<{ path: string; name: string; kind: 'dir' | 'file' }>>([]);
const limit = ref(PAGE_SIZE);

const shownChildren = computed(() => children.value.slice(0, limit.value));
const remaining = computed(() => Math.max(0, children.value.length - shownChildren.value.length));

async function load(): Promise<void> {
  if (props.node.kind !== 'dir' || loading.value) return;
  loading.value = true;
  try {
    children.value = await filesApi.tree(props.node.path);
    limit.value = PAGE_SIZE;
    loaded.value = true;
  } catch {
    children.value = [];
  } finally {
    loading.value = false;
  }
}

async function toggle(): Promise<void> {
  if (props.node.kind !== 'dir') return;
  open.value = !open.value;
  if (open.value && !loaded.value) await load();
}

function select(): void {
  if (props.node.kind === 'file') {
    emit('open-file', props.node.path);
    return;
  }
  emit('open', props.node.path);
  if (!open.value) void toggle();
}

function handleChevron(event: MouseEvent): void {
  event.stopPropagation();
  void toggle();
}

onMounted(() => {
  if (open.value) void load();
});

// 文件操作后刷新已展开的节点
watch(
  () => props.refreshToken,
  () => {
    if (loaded.value) void load();
  },
);
</script>

<template>
  <div class="tree-node">
    <div
      class="row"
      :class="{ active: activePath === node.path }"
      :style="{ paddingLeft: `${0.375 + depth * 0.875}rem` }"
      @click="select"
    >
      <button v-if="node.kind === 'dir'" class="chevron" :class="{ open }" @click="handleChevron">
        <IconChevronRight />
      </button>
      <span v-else class="chevron-spacer" />

      <component
        :is="
          node.kind === 'dir' ? (open ? IconFolderOpen : IconFolder) : fileIcon(node.name, 'file')
        "
        class="icon"
        :class="{ 'file-icon': node.kind === 'file' }"
      />
      <span class="name">{{ node.name }}</span>
      <span v-if="loading" class="loading" />
    </div>

    <div v-if="open && node.kind === 'dir'" class="children">
      <DirTreeItem
        v-for="child in shownChildren"
        :key="child.path"
        :node="child"
        :depth="depth + 1"
        :active-path="activePath"
        :refresh-token="refreshToken"
        @open="emit('open', $event)"
        @open-file="emit('open-file', $event)"
      />
      <button
        v-if="remaining > 0"
        class="more"
        :style="{ paddingLeft: `${1.75 + depth * 0.875}rem` }"
        @click="limit += PAGE_SIZE"
      >
        还有 {{ remaining }} 个目录…
      </button>
      <p
        v-else-if="loaded && children.length === 0"
        class="empty"
        :style="{ paddingLeft: `${1.75 + depth * 0.875}rem` }"
      >
        空目录
      </p>
    </div>
  </div>
</template>

<style scoped>
.row {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  height: 1.75rem;
  padding-right: 0.5rem;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
  cursor: pointer;
  border-radius: 0.4375rem;
  transition: background 0.12s ease;
}

.row:hover {
  color: var(--h-text);
  background: var(--h-hover);
}

.row.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.chevron {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 0.875rem;
  height: 0.875rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  transition: transform 0.15s ease;
}

.chevron.open {
  transform: rotate(90deg);
}

.chevron-spacer {
  flex-shrink: 0;
  width: 0.875rem;
  height: 0.875rem;
}

.icon {
  flex-shrink: 0;
  font-size: 0.875rem;
  color: var(--h-primary);
}

.file-icon {
  color: var(--h-text-dim);
}

.name {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.loading {
  width: 0.375rem;
  height: 0.375rem;
  background: var(--h-primary);
  border-radius: 50%;
}

.empty {
  margin: 0.125rem 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  opacity: 0.7;
}

.more {
  display: block;
  width: 100%;
  padding-top: 0.1875rem;
  padding-bottom: 0.1875rem;
  padding-right: 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-primary);
  text-align: left;
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.4375rem;
}

.more:hover {
  background: var(--h-hover);
}
</style>
