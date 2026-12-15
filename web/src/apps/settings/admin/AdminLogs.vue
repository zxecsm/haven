<script setup lang="ts">
import IconChevronRight from '~icons/lucide/chevron-right';
import IconCopy from '~icons/lucide/copy';
import IconRefresh from '~icons/lucide/refresh-cw';
import { NButton, NSwitch, useMessage } from 'naive-ui';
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
import { writeClipboardText } from '@/utils/clipboard';
import { BASE_FONT_SIZE } from '@/utils/rem';

interface LogRow extends AdminLogEntry {
  showDay: boolean;
  dayLabel: string;
}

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
 * 估大了滚动时底部就会少渲染一段空白。日志最小行约 1.6rem，这里取 1.5rem 留余量。
 */
const logRowSize = computed(() => Math.round(1.5 * BASE_FONT_SIZE * settings.scale));
const stats = ref<AdminLogStats | null>(null);
const loading = ref(false);
const loadingOlder = ref(false);
const hasMore = ref(false);
const nextBefore = ref<number | null>(null);
const autoRefresh = ref(true);
const expanded = ref<Set<string>>(new Set());
const rawOpen = ref<Set<string>>(new Set());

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
const allLevels = levelOptions.map((level) => level.value);

let timer: ReturnType<typeof setInterval> | null = null;
let polling = false;

const timeFormatter = new Intl.DateTimeFormat('zh-CN', {
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});
const fullFormatter = new Intl.DateTimeFormat('zh-CN', {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});
const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];

const newest = computed(() => entries.value[0]?.time ?? 0);

/** 同一天只在第一条日志前显示日期，行内只留时分秒 */
const rows = computed<LogRow[]>(() => {
  let lastDay = '';
  return entries.value.map((entry) => {
    const date = new Date(entry.time);
    const day = `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`;
    const showDay = day !== lastDay;
    lastDay = day;
    return { ...entry, showDay, dayLabel: showDay ? formatDay(entry.time) : '' };
  });
});

function formatTime(ms: number): string {
  return timeFormatter.format(new Date(ms));
}

function formatDay(ms: number): string {
  const date = new Date(ms);
  const now = new Date();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  const prefix = date.getFullYear() === now.getFullYear() ? '' : `${date.getFullYear()}年`;
  return `${prefix}${month}/${day} ${WEEKDAYS[date.getDay()]}`;
}

function formatFullTime(ms: number): string {
  return fullFormatter.format(new Date(ms));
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

function statusClass(status: number): string {
  if (status >= 500) return 'status-error';
  if (status >= 400) return 'status-warn';
  if (status >= 300) return 'status-muted';
  return 'status-ok';
}

function hasDetail(entry: AdminLogEntry): boolean {
  return Object.keys(entry.data ?? {}).length > 0;
}

function contextEntries(entry: AdminLogEntry): Array<[string, unknown]> {
  return Object.entries(entry.data ?? {}).filter(([key]) => key !== 'err');
}

function errorOf(entry: AdminLogEntry): Record<string, unknown> | undefined {
  const err = entry.data?.err;
  return err && typeof err === 'object' && !Array.isArray(err)
    ? (err as Record<string, unknown>)
    : undefined;
}

function formatValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

function requestText(entry: AdminLogEntry): string {
  const parts = [entry.method ?? '', entry.url ?? ''].filter(Boolean);
  if (entry.status !== undefined) parts.push(String(entry.status));
  if (entry.durationMs !== undefined) parts.push(`${entry.durationMs}ms`);
  return parts.join(' · ');
}

function toggle(id: string): void {
  const next = new Set(expanded.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  expanded.value = next;
}

function toggleRaw(id: string): void {
  const next = new Set(rawOpen.value);
  if (next.has(id)) next.delete(id);
  else next.add(id);
  rawOpen.value = next;
}

function onRowClick(entry: AdminLogEntry, event: MouseEvent): void {
  if (!hasDetail(entry)) return;
  const target = event.target as HTMLElement | null;
  if (target?.closest('button, a, pre')) return;
  // 用户正在选择文本时不要顺手折叠
  if (window.getSelection()?.toString()) return;
  toggle(entry.id);
}

function json(entry: AdminLogEntry): string {
  return JSON.stringify(
    {
      id: entry.id,
      time: new Date(entry.time).toISOString(),
      level: entry.level,
      msg: entry.msg,
      requestId: entry.requestId,
      userId: entry.userId,
      device: entry.device,
      userAgent: entry.userAgent,
      method: entry.method,
      url: entry.url,
      status: entry.status,
      durationMs: entry.durationMs,
      data: entry.data,
    },
    null,
    2,
  );
}

async function copyEntry(entry: AdminLogEntry): Promise<void> {
  const lines = [
    `[${formatFullTime(entry.time)}] ${entry.level.toUpperCase()}`,
    entry.msg || requestText(entry),
    ...(entry.method ? [`请求: ${requestText(entry)}`] : []),
    ...(entry.requestId ? [`请求 ID: ${entry.requestId}`] : []),
    ...(entry.userId ? [`用户: ${entry.userId}`] : []),
    ...(entry.device ? [`设备: ${entry.device}`] : []),
    ...(entry.userAgent ? [`UA: ${entry.userAgent}`] : []),
    ...Object.entries(entry.data ?? {}).map(([key, value]) => `${key}: ${formatValue(value)}`),
  ].filter(Boolean);

  try {
    await writeClipboardText(lines.join('\n'));
    message.success('已复制日志');
  } catch (error) {
    message.error((error as Error).message);
  }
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
    rawOpen.value = new Set();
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
    const result = await adminApi.logs(
      {
        after: newest.value || undefined,
        levels: filters.levels,
        q: filters.q.trim() || undefined,
        limit: 100,
      },
      { silent: true },
    );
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

function toggleLevel(level: string): void {
  const next = filters.levels.includes(level)
    ? filters.levels.filter((item) => item !== level)
    : [...filters.levels, level];
  // 至少保留一个级别；想全部打开用「全部」
  if (next.length === 0) return;
  filters.levels = next;
  applyFilters();
}

function setLevels(levels: string[]): void {
  filters.levels = [...levels];
  applyFilters();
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
      <span
        ><em>文件</em><b>{{ stats?.files ?? 0 }}</b></span
      >
      <span
        ><em>占用</em><b>{{ formatBytes(stats?.size ?? 0) }}</b></span
      >
      <span class="danger"
        ><em>1h 错误</em><b>{{ stats?.errors1h ?? 0 }}</b></span
      >
      <span class="danger"
        ><em>24h 错误</em><b>{{ stats?.errors24h ?? 0 }}</b></span
      >
      <span class="loaded"
        ><em>已加载</em><b>{{ entries.length }}</b></span
      >
    </div>

    <div class="toolbar">
      <div class="filters">
        <SearchInput
          v-model="filters.q"
          placeholder="搜索消息、路径、用户、设备或上下文…"
          :busy="loading"
          :debounce="300"
          @search="applyFilters"
        />
        <div class="level-chips" role="group" aria-label="日志级别">
          <button
            v-for="level in levelOptions"
            :key="level.value"
            type="button"
            class="chip"
            :class="[`chip-${level.value}`, { active: filters.levels.includes(level.value) }]"
            :aria-pressed="filters.levels.includes(level.value)"
            @click="toggleLevel(level.value)"
          >
            {{ level.label }}
          </button>
          <span class="chip-divider" aria-hidden="true" />
          <button type="button" class="chip chip-quiet" @click="setLevels(allLevels)">全部</button>
          <button type="button" class="chip chip-quiet" @click="setLevels(['error', 'fatal'])">
            仅错误
          </button>
        </div>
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
      :items="rows"
      :item-size="logRowSize"
      item-resizable
      key-field="id"
      height="min(36rem, 60vh)"
      :has-more="hasMore"
      :loading-more="loadingOlder"
      @load-more="loadOlder"
    >
      <template #default="{ item: row }">
        <div
          class="log-row"
          :class="[
            `row-${row.level}`,
            { 'has-detail': hasDetail(row), open: expanded.has(row.id) },
          ]"
          @click="onRowClick(row, $event)"
        >
          <div v-if="row.showDay" class="log-day">{{ row.dayLabel }}</div>

          <div class="log-line">
            <span class="log-time" :title="formatFullTime(row.time)">{{
              formatTime(row.time)
            }}</span>
            <span class="log-level" :class="levelClass(row.level)">{{
              row.level.toUpperCase()
            }}</span>
            <div class="log-main">
              <span v-if="row.msg" class="log-message">
                <HighlightText :text="row.msg" :query="filters.q" />
              </span>
              <span v-if="row.method" class="log-request" :class="{ primary: !row.msg }">
                <b class="method">{{ row.method }}</b>
                <span class="url" :title="row.url">
                  <HighlightText :text="row.url" :query="filters.q" />
                </span>
                <span
                  v-if="row.status !== undefined"
                  class="status"
                  :class="statusClass(row.status)"
                >
                  {{ row.status }}
                </span>
                <span v-if="row.durationMs !== undefined" class="duration">
                  {{ row.durationMs }}ms
                </span>
              </span>
            </div>
            <button
              v-if="hasDetail(row)"
              type="button"
              class="log-toggle"
              :aria-expanded="expanded.has(row.id)"
              :aria-label="expanded.has(row.id) ? '收起详情' : '展开详情'"
              @click="toggle(row.id)"
            >
              <IconChevronRight />
            </button>
          </div>

          <div v-if="expanded.has(row.id)" class="log-detail">
            <div class="detail-meta">
              <span
                ><em>时间</em><b>{{ formatFullTime(row.time) }}</b></span
              >
              <span
                ><em>级别</em><b>{{ row.level }}</b></span
              >
              <span v-if="row.method" class="wide"
                ><em>请求</em><b>{{ requestText(row) }}</b></span
              >
              <span v-if="row.requestId"
                ><em>请求 ID</em><b class="mono">{{ row.requestId }}</b></span
              >
              <span v-if="row.userId"
                ><em>用户</em><b class="mono">{{ row.userId }}</b></span
              >
              <span v-if="row.device"
                ><em>设备</em><b :title="row.userAgent || undefined">{{ row.device }}</b></span
              >
              <span v-if="row.userAgent" class="wide"
                ><em>UA</em><b class="mono">{{ row.userAgent }}</b></span
              >
            </div>

            <div v-if="contextEntries(row).length > 0" class="detail-context">
              <span v-for="[key, value] in contextEntries(row)" :key="key" class="context-item">
                <em>{{ key }}</em><b>{{ formatValue(value) }}</b>
              </span>
            </div>

            <div v-if="errorOf(row)" class="detail-error">
              <span class="error-title">{{ errorOf(row)?.type || '错误' }}</span>
              <span v-if="errorOf(row)?.message" class="error-message">{{
                errorOf(row)?.message
              }}</span>
              <pre v-if="errorOf(row)?.stack" class="error-stack">{{ errorOf(row)?.stack }}</pre>
            </div>

            <div class="detail-actions">
              <button type="button" class="link-btn" @click="copyEntry(row)">
                <IconCopy /> 复制
              </button>
              <button type="button" class="link-btn" @click="toggleRaw(row.id)">
                {{ rawOpen.has(row.id) ? '收起原始 JSON' : '原始 JSON' }}
              </button>
            </div>
            <pre v-if="rawOpen.has(row.id)" class="log-json">{{ json(row) }}</pre>
          </div>
        </div>
      </template>

      <template #empty>
        <ListSkeleton v-if="loading" variant="text" :count="8" />
        <CatEmpty v-else size="sm" text="没有匹配的日志" hint="换个关键词或级别再试试" />
      </template>
    </VirtualList>

    <div class="footer">
      <span v-if="autoRefresh" class="live-dot">实时刷新中 · 3 秒</span>
      <span v-else>自动刷新已暂停</span>
      <span v-if="hasMore">滚动到底部加载更早日志</span>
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
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 1rem;
  align-items: baseline;
  padding: 0.375rem 0.625rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.stats span {
  display: inline-flex;
  gap: 0.25rem;
  align-items: baseline;
}

.stats em {
  font-style: normal;
  color: var(--h-text-dim);
}

.stats b {
  font-size: 0.75rem;
  font-variant-numeric: tabular-nums;
  color: var(--h-text-strong);
}

.stats .danger b {
  color: var(--h-danger);
}

.stats .loaded b {
  color: var(--h-text-dim);
}

.toolbar,
.filters,
.actions,
.level-chips {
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

.level-chips {
  flex-wrap: wrap;
  gap: 0.25rem;
}

.chip {
  padding: 0.125rem 0.4375rem;
  font-family: inherit;
  font-size: 0.5625rem;
  font-weight: 600;
  color: var(--h-text-dim);
  cursor: pointer;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 999px;
  transition:
    color 0.15s ease,
    border-color 0.15s ease,
    background 0.15s ease;
}

.chip:hover {
  color: var(--h-text-strong);
  border-color: var(--h-primary-border);
}

.chip.chip-trace.active,
.chip.chip-debug.active {
  color: var(--h-text);
  background: var(--h-surface);
  border-color: var(--h-text-dim);
}

.chip.chip-info.active {
  color: var(--h-primary);
  background: var(--h-primary-soft);
  border-color: var(--h-primary-border);
}

.chip.chip-warn.active {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
  border-color: color-mix(in oklab, var(--h-warning) 40%, transparent);
}

.chip.chip-error.active,
.chip.chip-fatal.active {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.chip-divider {
  width: 1px;
  height: 0.75rem;
  margin: 0 0.125rem;
  background: var(--h-border);
}

.chip-quiet {
  font-weight: 500;
  color: var(--h-text-dim);
  background: transparent;
  border-style: dashed;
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

.log-row {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  padding: 0.375rem 0.5rem;
  font-size: 0.625rem;
  border-bottom: 1px solid var(--h-border);
  border-left: 2px solid transparent;
}

.log-row:last-child {
  border-bottom: 0;
}

.log-row.has-detail {
  cursor: pointer;
}

.log-row.has-detail:hover {
  background: color-mix(in oklab, var(--h-hover) 55%, transparent);
}

.log-row.row-warn {
  border-left-color: var(--h-warning);
}

.log-row.row-error,
.log-row.row-fatal {
  background: color-mix(in oklab, var(--h-danger) 6%, transparent);
  border-left-color: var(--h-danger);
}

.log-day {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  padding: 0.125rem 0 0.0625rem;
  font-size: 0.5625rem;
  font-weight: 600;
  color: var(--h-text-dim);
}

.log-day::after {
  flex: 1;
  height: 1px;
  content: '';
  background: var(--h-border);
}

.log-line {
  display: flex;
  gap: 0.5rem;
  align-items: flex-start;
  min-width: 0;
}

.log-time {
  flex: 0 0 auto;
  width: 3.25rem;
  font-variant-numeric: tabular-nums;
  color: var(--h-text-dim);
  white-space: nowrap;
}

.log-level {
  display: inline-flex;
  flex: 0 0 auto;
  justify-content: center;
  width: 2.875rem;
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
  display: flex;
  flex: 1;
  flex-wrap: wrap;
  gap: 0.125rem 0.5rem;
  align-items: baseline;
  min-width: 0;
  color: var(--h-text);
}

.log-message {
  line-height: 1.5;
  overflow-wrap: anywhere;
}

.log-request {
  display: flex;
  flex: 1 1 100%;
  gap: 0.25rem;
  align-items: baseline;
  min-width: 0;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.log-request.primary {
  font-size: 0.625rem;
  color: var(--h-text);
}

.log-request .method {
  flex: 0 0 auto;
  font-weight: 600;
  white-space: nowrap;
  color: var(--h-text-dim);
}

.log-request .url {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.log-request .status {
  flex: 0 0 auto;
  padding: 0 0.1875rem;
  font-weight: 600;
  white-space: nowrap;
  border-radius: 0.1875rem;
}

.status-ok {
  color: var(--h-success);
  background: color-mix(in oklab, var(--h-success) 12%, transparent);
}

.status-muted {
  color: var(--h-text-dim);
}

.status-warn {
  color: var(--h-warning);
  background: color-mix(in oklab, var(--h-warning) 14%, transparent);
}

.status-error {
  color: var(--h-danger);
  background: color-mix(in oklab, var(--h-danger) 14%, transparent);
}

.log-request .duration {
  flex: 0 0 auto;
  white-space: nowrap;
  color: var(--h-text-dim);
}

.log-toggle {
  display: flex;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
  opacity: 0.55;
}

.log-toggle:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
  opacity: 1;
}

.log-toggle svg {
  width: 0.75rem;
  height: 0.75rem;
  transition: transform 0.15s ease;
}

.log-row.open .log-toggle svg {
  transform: rotate(90deg);
}

.log-detail {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding: 0.5rem;
  margin-top: 0.125rem;
  font-size: 0.5625rem;
  cursor: text;
  border-top: 1px dashed var(--h-border);
}

.detail-meta {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(12rem, 1fr));
  gap: 0.25rem 0.75rem;
}

.detail-meta span,
.context-item {
  display: flex;
  gap: 0.375rem;
  align-items: baseline;
  min-width: 0;
}

.detail-meta .wide {
  grid-column: 1 / -1;
}

.detail-meta em,
.context-item em {
  flex: 0 0 auto;
  font-style: normal;
  color: var(--h-text-dim);
}

.detail-meta b,
.context-item b {
  font-weight: 500;
  color: var(--h-text-strong);
  overflow-wrap: anywhere;
}

.mono {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
}

.detail-context {
  display: flex;
  flex-wrap: wrap;
  gap: 0.25rem 1rem;
}

.context-item {
  max-width: 100%;
}

.detail-error {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  padding: 0.375rem 0.5rem;
  background: color-mix(in oklab, var(--h-danger) 8%, transparent);
  border-left: 2px solid var(--h-danger);
  border-radius: 0.25rem;
}

.error-title {
  font-weight: 600;
  color: var(--h-danger);
}

.error-message {
  color: var(--h-text);
  overflow-wrap: anywhere;
}

.error-stack,
.log-json {
  max-height: 14rem;
  padding: 0.375rem 0.5rem;
  margin: 0;
  overflow: auto;
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.5625rem;
  line-height: 1.45;
  color: var(--h-text-dim);
  white-space: pre-wrap;
  background: var(--h-surface);
  border-radius: 0.25rem;
}

.log-json {
  max-height: 16rem;
}

.detail-actions {
  display: flex;
  gap: 0.75rem;
  align-items: center;
}

.link-btn {
  display: inline-flex;
  gap: 0.1875rem;
  align-items: center;
  padding: 0;
  font-family: inherit;
  font-size: 0.5625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.link-btn:hover {
  text-decoration: underline;
}

.link-btn svg {
  width: 0.6875rem;
  height: 0.6875rem;
}

.footer {
  display: flex;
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

@media (hover: none) {
  .log-toggle {
    opacity: 1;
  }
}

@media (max-width: 720px) {
  .toolbar {
    align-items: stretch;
    flex-direction: column;
  }

  .log-time {
    width: 3rem;
  }

  .log-main {
    flex-basis: 100%;
    order: 3;
  }

  .log-toggle {
    order: 2;
    margin-left: auto;
  }
}
</style>
