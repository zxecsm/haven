<script setup lang="ts">
import IconRefresh from '~icons/lucide/refresh-cw';
import { NButton, NCheckbox, NCheckboxGroup, NSwitch, useMessage } from 'naive-ui';
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import { useElementSize } from '@vueuse/core';

import { adminApi } from '@/api/admin';
import CatEmpty from '@/components/CatEmpty.vue';
import HighlightText from '@/components/HighlightText.vue';
import ListSkeleton from '@/components/ListSkeleton.vue';
import SearchInput from '@/components/SearchInput.vue';
import TopProgress from '@/components/TopProgress.vue';
import VirtualList from '@/components/VirtualList.vue';
import type { VirtualListAnchor } from '@/composables/useVirtualListController';
import { useSettingsStore } from '@/stores/settings';
import type { AdminLogEntry, AdminLogStats } from '@/types/api';
import { BASE_FONT_SIZE } from '@/utils/rem';

const message = useMessage();
const settings = useSettingsStore();
const root = ref<HTMLElement>();
const { width } = useElementSize(root);
const compact = computed(() => width.value > 0 && width.value < 640);
const entries = ref<AdminLogEntry[]>([]);
const listRef = ref<{
  capturePosition: () => VirtualListAnchor;
  restorePosition: (anchor: VirtualListAnchor) => Promise<boolean>;
  scrollToTop: () => void;
} | null>(null);
/**
 * 不定高列表的 item-size 是「最小行高」而不是平均行高：
 * vueuc 按 `ceil(视口高 / item-size) + 1` 决定渲染多少行，
 * 估大了滚动时底部就会少渲染一段空白。日志行最小约 1.75rem，这里取 1.5rem 留余量。
 */
const logRowSize = computed(() => Math.round(1.5 * BASE_FONT_SIZE * settings.scale));
const stats = ref<AdminLogStats | null>(null);
const loading = ref(false);
const loadingOlder = ref(false);
const hasMore = ref(false);
const nextBefore = ref<number | null>(null);
const autoRefresh = ref(true);
const expanded = ref<Set<string>>(new Set());

const filters = reactive({
  levels: ['debug', 'info', 'warn', 'error', 'fatal'] as string[],
  q: '',
});

const levelOptions = [
  { label: 'Trace', value: 'trace' },
  { label: 'Debug', value: 'debug' },
  { label: 'Info', value: 'info' },
  { label: 'Warn', value: 'warn' },
  { label: 'Error', value: 'error' },
  { label: 'Fatal', value: 'fatal' },
];

let timer: ReturnType<typeof setInterval> | null = null;
let polling = false;

const newest = computed(() => entries.value[0]?.time ?? 0);

function formatTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function formatBytes(value: number): string {
  if (value <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB'];
  let size = value;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index += 1;
  }
  return `${size.toFixed(size >= 100 ? 0 : 1)} ${units[index]}`;
}

function levelClass(level: string): string {
  return `level-${level}`;
}

function toggle(id: string): void {
  const next = new Set(expanded.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  expanded.value = next;
}

function json(entry: AdminLogEntry): string {
  return JSON.stringify(entry.data, null, 2);
}

async function loadStats(): Promise<void> {
  try {
    stats.value = await adminApi.logStats();
  } catch {
    // 统计失败不影响日志列表
  }
}

async function load(reset = true): Promise<void> {
  if (reset && loading.value) return;
  loading.value = true;
  try {
    const result = await adminApi.logs({
      levels: filters.levels,
      q: filters.q.trim() || undefined,
      limit: 100,
    });
    entries.value = result.items;
    hasMore.value = result.hasMore;
    nextBefore.value = result.nextBefore;
    expanded.value = new Set();
    listRef.value?.scrollToTop();
    await loadStats();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
  }
}

async function loadOlder(): Promise<void> {
  if (loadingOlder.value || !nextBefore.value) return;
  loadingOlder.value = true;
  try {
    const result = await adminApi.logs({
      before: nextBefore.value,
      levels: filters.levels,
      q: filters.q.trim() || undefined,
      limit: 100,
    });
    const ids = new Set(entries.value.map((entry) => entry.id));
    entries.value = [...entries.value, ...result.items.filter((entry) => !ids.has(entry.id))];
    hasMore.value = result.hasMore;
    nextBefore.value = result.nextBefore;
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loadingOlder.value = false;
  }
}

async function poll(): Promise<void> {
  if (!autoRefresh.value || polling || loading.value) return;
  polling = true;
  try {
    const result = await adminApi.logs({
      after: newest.value || undefined,
      levels: filters.levels,
      q: filters.q.trim() || undefined,
      limit: 100,
    });
    if (result.items.length > 0) {
      const anchor = listRef.value?.capturePosition() ?? null;
      const ids = new Set(entries.value.map((entry) => entry.id));
      entries.value = [
        ...result.items.filter((entry) => !ids.has(entry.id)),
        ...entries.value,
      ].slice(0, 500);
      if (anchor) {
        await nextTick();
        await listRef.value?.restorePosition(anchor);
      }
    }
  } catch {
    // 轮询失败保持原列表，不刷错误提示
  } finally {
    polling = false;
  }
}

function applyFilters(): void {
  void load(true);
}

onMounted(() => {
  void load();
  timer = setInterval(() => void poll(), 3000);
});

onBeforeUnmount(() => {
  if (timer) clearInterval(timer);
});
</script>

<template>
  <div ref="root" class="logs-admin" :class="{ compact }">
    <TopProgress :active="(loading || loadingOlder) && entries.length > 0" />
    <div class="stats">
      <div>
        <span>日志文件</span>
        <b>{{ stats?.files ?? 0 }}</b>
      </div>
      <div>
        <span>占用空间</span>
        <b>{{ formatBytes(stats?.size ?? 0) }}</b>
      </div>
      <div>
        <span>最近 1h 错误</span>
        <b class="danger">{{ stats?.errors1h ?? 0 }}</b>
      </div>
      <div>
        <span>最近 24h 错误</span>
        <b class="danger">{{ stats?.errors24h ?? 0 }}</b>
      </div>
    </div>

    <div class="toolbar">
      <div class="filters">
        <SearchInput
          v-model="filters.q"
          placeholder="搜索日志内容…"
          :busy="loading"
          @search="applyFilters"
        />
        <NCheckboxGroup v-model:value="filters.levels" @update:value="applyFilters">
          <div class="levels">
            <NCheckbox
              v-for="level in levelOptions"
              :key="level.value"
              :value="level.value"
              :label="level.label"
            />
          </div>
        </NCheckboxGroup>
      </div>
      <div class="actions">
        <label class="auto"><NSwitch v-model:value="autoRefresh" size="small" /> 自动刷新</label>
        <NButton class="refresh-btn" size="small" :loading="loading" @click="load(true)">
          <template #icon><IconRefresh /></template>
          <span class="refresh-text">刷新</span>
        </NButton>
      </div>
    </div>

    <VirtualList
      ref="listRef"
      class="log-list"
      :items="entries"
      :item-size="logRowSize"
      item-resizable
      key-field="id"
      height="min(32rem, 55vh)"
      :has-more="hasMore"
      :loading-more="loadingOlder"
      @load-more="loadOlder"
    >
      <template #default="{ item: entry }">
        <div class="log-row">
          <span class="log-time">{{ formatTime(entry.time) }}</span>
          <span class="log-level" :class="levelClass(entry.level)">{{
            entry.level.toUpperCase()
          }}</span>
          <div class="log-main">
            <div class="log-message">
              <span><HighlightText :text="entry.msg" :query="filters.q" /></span>
              <span v-if="entry.method" class="log-request">
                <HighlightText :text="entry.method" :query="filters.q" />
                <HighlightText :text="entry.url" :query="filters.q" />
                {{ entry.status ?? '' }}
                <template v-if="entry.durationMs !== undefined"
                  >· {{ entry.durationMs }}ms</template
                >
              </span>
            </div>
            <button
              v-if="Object.keys(entry.data).length > 0"
              class="expand"
              @click="toggle(entry.id)"
            >
              {{ expanded.has(entry.id) ? '收起详情' : '查看详情' }}
            </button>
            <pre v-if="expanded.has(entry.id)" class="log-json">{{ json(entry) }}</pre>
          </div>
        </div>
      </template>

      <template #empty>
        <ListSkeleton v-if="loading" variant="text" :count="8" />
        <CatEmpty v-else size="sm" text="没有匹配的日志" hint="换个关键词或时间范围" />
      </template>
    </VirtualList>

    <div class="footer">
      <span v-if="autoRefresh" class="live-dot">实时刷新中 · 3 秒</span>
    </div>
  </div>
</template>

<style scoped>
.logs-admin {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  min-height: 0;
}

.stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(8rem, 1fr));
  gap: 0.5rem;
}

.stats div {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  padding: 0.5rem 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.stats span {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.stats b {
  font-size: 0.875rem;
  color: var(--h-text-strong);
}

.stats b.danger {
  color: var(--h-danger);
}

.toolbar,
.filters,
.actions,
.levels,
.footer,
.log-message {
  display: flex;
  gap: 0.5rem;
  align-items: center;
}

.toolbar {
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: flex-start;
}

.filters {
  flex: 1;
  flex-wrap: wrap;
  min-width: 0;
}

.filters .h-search {
  flex: 1;
  min-width: 12rem;
}

.levels {
  flex-wrap: wrap;
  gap: 0.25rem 0.5rem;
  padding: 0.1875rem 0.375rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.actions {
  flex-shrink: 0;
  flex-wrap: wrap;
}

.logs-admin.compact .refresh-text {
  display: none;
}

.logs-admin.compact .refresh-btn {
  justify-content: center;
  width: 2rem;
  padding: 0;
}

.auto {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.log-list {
  flex: none;
  overflow: hidden;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.empty {
  padding: 2rem;
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  text-align: center;
}

.log-row {
  display: grid;
  grid-template-columns: 6.5rem 3.5rem 1fr;
  gap: 0.5rem;
  align-items: start;
  padding: 0.375rem 0.5rem;
  border-bottom: 1px solid var(--h-border);
  font-size: 0.625rem;
}

.log-row:last-child {
  border-bottom: 0;
}

.log-time {
  color: var(--h-text-dim);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.log-level {
  justify-self: start;
  padding: 0.0625rem 0.25rem;
  font-size: 0.5rem;
  font-weight: 600;
  border-radius: 0.25rem;
}

.level-debug,
.level-trace {
  color: var(--h-text-dim);
  background: var(--h-surface);
}

.level-info {
  color: var(--h-primary);
  background: var(--h-primary-soft);
}

.level-warn {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.level-error,
.level-fatal {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.log-main {
  min-width: 0;
}

.log-message {
  flex-wrap: wrap;
  color: var(--h-text);
  overflow-wrap: anywhere;
}

.log-request {
  color: var(--h-text-dim);
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.5625rem;
}

.expand {
  padding: 0;
  margin-top: 0.125rem;
  font-family: inherit;
  font-size: 0.5625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.expand:hover {
  text-decoration: underline;
}

.log-json {
  max-height: 18rem;
  padding: 0.5rem;
  margin: 0.375rem 0 0;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.5625rem;
  line-height: 1.45;
  color: var(--h-text-dim);
  white-space: pre-wrap;
  background: var(--h-surface);
  border-radius: 0.375rem;
}

.footer {
  justify-content: space-between;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.live-dot::before {
  display: inline-block;
  width: 0.375rem;
  height: 0.375rem;
  margin-right: 0.25rem;
  content: '';
  background: var(--h-success);
  border-radius: 50%;
}

@media (max-width: 720px) {
  .toolbar {
    align-items: stretch;
    flex-direction: column;
  }

  .log-row {
    grid-template-columns: 5.5rem 3rem 1fr;
  }
}
</style>
