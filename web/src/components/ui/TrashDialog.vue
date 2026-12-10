<script setup lang="ts">
import { NButton } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import CatEmpty from '@/components/CatEmpty.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import Pager from '@/components/Pager.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import TopProgress from '@/components/TopProgress.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import SelectionCheck from '@/components/ui/SelectionCheck.vue';
import TrashIcon from '@/components/ui/TrashIcon.vue';
import type { TrashItem } from '@/components/ui/trash';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { imageFailed, markImageFailed } from '@/utils/imageError';
import { scrollListToTop } from '@/utils/scroll';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title: string;
    items: TrashItem[];
    loading?: boolean;
    total?: number;
    page?: number;
    pageSize?: number;
    unit?: string;
    emptyText?: string;
    emptyHint?: string;
    sizes?: number[];
  }>(),
  {
    loading: false,
    total: 0,
    page: 1,
    pageSize: 60,
    unit: '项',
    emptyText: '回收站是空的',
    emptyHint: '删除的内容会先来到这里',
    sizes: () => [60, 100, 200],
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  restore: [ids: string[]];
  purge: [ids: string[]];
  empty: [];
  'update:page': [page: number];
  'update:pageSize': [size: number];
}>();

const dialog = useSafeDialog();
const selectedIds = ref<Set<string>>(new Set());
const rootRef = ref<HTMLElement | null>(null);
const selectedCount = computed(() => selectedIds.value.size);
const allSelected = computed(
  () => props.items.length > 0 && props.items.every((item) => selectedIds.value.has(item.id)),
);

watch(
  () => props.items,
  () => {
    const visible = new Set(props.items.map((item) => item.id));
    selectedIds.value = new Set([...selectedIds.value].filter((id) => visible.has(id)));
  },
);

watch(
  () => props.show,
  (show) => {
    if (!show) selectedIds.value = new Set();
  },
);

function toggle(id: string): void {
  const next = new Set(selectedIds.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  selectedIds.value = next;
}

function toggleAll(): void {
  selectedIds.value = allSelected.value ? new Set() : new Set(props.items.map((item) => item.id));
}

function restore(): void {
  if (selectedCount.value === 0) return;
  emit('restore', [...selectedIds.value]);
  selectedIds.value = new Set();
}

function confirmPurge(ids: string[]): void {
  if (ids.length === 0) return;
  dialog.warning({
    title: '彻底删除',
    content: `选中的 ${ids.length} ${props.unit}将无法恢复，确定继续吗？`,
    positiveText: '彻底删除',
    negativeText: '取消',
    onPositiveClick: () => {
      emit('purge', ids);
      selectedIds.value = new Set();
    },
  });
}

function purgeSelected(): void {
  confirmPurge([...selectedIds.value]);
}

function emptyTrash(): void {
  if (props.total <= 0) return;
  dialog.warning({
    title: '清空回收站',
    content: '回收站中的所有内容将被彻底删除，无法恢复。',
    positiveText: '清空',
    negativeText: '取消',
    onPositiveClick: () => {
      emit('empty');
      selectedIds.value = new Set();
    },
  });
}

function close(): void {
  emit('update:show', false);
}

function changePage(next: number): void {
  emit('update:page', next);
  scrollListToTop(rootRef.value);
}

function changePageSize(size: number): void {
  emit('update:pageSize', size);
  scrollListToTop(rootRef.value);
}
</script>

<template>
  <FormDialog
    :show="show"
    :title="title"
    width="lg"
    mask-closable
    close-on-esc
    @update:show="emit('update:show', $event)"
  >
    <div ref="rootRef" class="trash-dialog">
      <TopProgress :active="loading && items.length > 0" />
      <slot name="tabs" />
      <p class="trash-hint">回收站中的内容仍占用数量上限，且不会自动清理，彻底删除后释放。</p>

      <SelectionBar
        v-if="selectedCount > 0"
        :count="selectedCount"
        :unit="unit"
        :all-selected="allSelected"
        class="trash-selection"
        @toggle-all="toggleAll"
        @clear="selectedIds = new Set()"
      >
        <NButton size="tiny" @click="restore">恢复</NButton>
        <NButton size="tiny" type="error" ghost @click="purgeSelected">彻底删除</NButton>
      </SelectionBar>

      <ListSkeleton v-if="loading && items.length === 0" variant="list" :count="6" />
      <CatEmpty v-else-if="items.length === 0" size="sm" :text="emptyText" :hint="emptyHint" />

      <div v-else class="trash-list">
        <div
          v-for="item in items"
          :key="item.id"
          class="trash-row"
          :class="{ picked: selectedIds.has(item.id) }"
          @click="toggle(item.id)"
        >
          <SelectionCheck
            :checked="selectedIds.has(item.id)"
            :label="`选择 ${item.title}`"
            @pick="toggle(item.id)"
          />
          <span class="trash-thumb">
            <img
              v-if="item.thumbUrl && !imageFailed(item.thumbUrl)"
              :src="item.thumbUrl"
              alt=""
              loading="lazy"
              @error="markImageFailed(item.thumbUrl)"
            />
            <TrashIcon v-else />
          </span>
          <span class="trash-main">
            <span class="trash-title">{{ item.title }}</span>
            <span v-if="item.subtitle" class="trash-subtitle">{{ item.subtitle }}</span>
          </span>
        </div>
      </div>

      <Pager
        v-if="total > pageSize"
        :page="page"
        :page-size="pageSize"
        :total="total"
        :sizes="sizes"
        :unit="unit"
        @update:page="changePage"
        @update:page-size="changePageSize"
      />
    </div>

    <template #footer>
      <div class="trash-footer">
        <NButton size="small" type="error" ghost :disabled="total <= 0" @click="emptyTrash">
          清空回收站
        </NButton>
        <NButton size="small" @click="close">关闭</NButton>
      </div>
    </template>
  </FormDialog>
</template>

<style scoped>
.trash-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  min-height: 12rem;
}

.trash-hint {
  margin: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.trash-selection {
  flex-shrink: 0;
}

.trash-list {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  max-height: min(58vh, 30rem);
  overflow-y: auto;
}

.trash-row {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  padding: 0.375rem 0.5rem;
  cursor: pointer;
  border-radius: 0.5rem;
}

.trash-row:hover {
  background: var(--h-hover);
}

.trash-row.picked {
  background: var(--h-primary-soft);
}

.trash-thumb {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 2.25rem;
  height: 2.25rem;
  overflow: hidden;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.trash-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.trash-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
}

.trash-title {
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.trash-subtitle {
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.trash-empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.25rem;
  align-items: center;
  justify-content: center;
  min-height: 10rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.trash-empty small {
  font-size: 0.625rem;
  opacity: 0.8;
}

.trash-footer {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
  width: 100%;
}
</style>
