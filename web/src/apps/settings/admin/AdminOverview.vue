<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { useMessage } from 'naive-ui';

import { adminApi } from '@/api/admin';
import CatEmpty from '@/components/CatEmpty.vue';
import type { SystemOverview } from '@/types/api';
import Sparkline from './Sparkline.vue';

const message = useMessage();
const data = ref<SystemOverview | null>(null);
const loading = ref(false);
let timer: ReturnType<typeof setInterval> | null = null;

async function load(): Promise<void> {
  if (loading.value) return;
  loading.value = true;
  try {
    data.value = await adminApi.overview();
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
  }
}

onMounted(() => {
  void load();
  timer = setInterval(() => void load(), 5000);
});

onBeforeUnmount(() => {
  if (timer) clearInterval(timer);
});

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let size = value;
  let index = 0;
  while (size >= 1024 && index < units.length - 1) {
    size /= 1024;
    index += 1;
  }
  return `${size.toFixed(size >= 100 ? 0 : 1)} ${units[index]}`;
}

function formatPercent(value: number): string {
  return `${Math.min(100, Math.max(0, value * 100)).toFixed(1)}%`;
}

function formatUptime(seconds: number): string {
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${minutes} 分`;
  return `${minutes} 分`;
}

function formatTime(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function formatGoVersion(value: string): string {
  return value.replace(/^go/, '') || '—';
}

const series = computed(() => data.value?.series ?? []);
const cpuSeries = computed(() => series.value.map((item) => item.cpu));
const memSeries = computed(() => series.value.map((item) => item.memory));
const hostCpuSeries = computed(() => series.value.map((item) => item.hostCpu));
const hostMemSeries = computed(() => series.value.map((item) => item.hostMemory));
const hostSwapSeries = computed(() => series.value.map((item) => item.hostSwap));
const diskSeries = computed(() => series.value.map((item) => item.disk));
const requestSeries = computed(() => series.value.map((item) => item.requests));
const errorSeries = computed(() => series.value.map((item) => item.errors));
</script>

<template>
  <div class="overview">
    <p v-if="!data && loading" class="hint">加载中…</p>
    <CatEmpty v-else-if="!data" size="sm" text="统计数据还没准备好" hint="稍后刷新，猫正在数数" />

    <template v-else>
      <div class="cards">
        <article class="metric-card">
          <div class="metric-head">
            <span>宿主 CPU</span>
            <strong>{{ data.host.cpu.usage.toFixed(1) }}%</strong>
          </div>
          <Sparkline :values="hostCpuSeries" />
          <p>{{ data.host.cpu.cores }} 核 · {{ data.host.cpu.model }}</p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>宿主内存</span>
            <strong>{{ formatPercent(data.host.memory.usage) }}</strong>
          </div>
          <Sparkline :values="hostMemSeries" color="var(--h-warning)" />
          <p>
            {{ formatBytes(data.host.memory.used) }} /
            {{ formatBytes(data.host.memory.total) }}
          </p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>宿主 Swap</span>
            <strong>{{ formatPercent(data.host.memory.swapUsage) }}</strong>
          </div>
          <Sparkline :values="hostSwapSeries" color="var(--h-accent, #6366f1)" />
          <p>
            {{ formatBytes(data.host.memory.swapUsed) }} /
            {{ formatBytes(data.host.memory.swapTotal) }}
          </p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>Haven CPU</span>
            <strong>{{ data.process.cpu.toFixed(1) }}%</strong>
          </div>
          <Sparkline :values="cpuSeries" />
          <p>PID {{ data.server.pid }} · Go {{ formatGoVersion(data.server.goVersion) }}</p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>Haven 内存</span>
            <strong>{{ formatBytes(data.process.rss) }}</strong>
          </div>
          <Sparkline :values="memSeries" color="var(--h-warning)" />
          <p>
            Heap {{ formatBytes(data.process.heapUsed) }} /
            {{ formatBytes(data.process.heapTotal) }}
          </p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>数据分区</span>
            <strong>{{ data.disk ? formatPercent(data.disk.usage) : '—' }}</strong>
          </div>
          <Sparkline :values="diskSeries" color="var(--h-success)" />
          <p v-if="data.disk">
            {{ formatBytes(data.disk.used) }} / {{ formatBytes(data.disk.total) }}
          </p>
          <p v-else>无法读取磁盘信息</p>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <span>运行时间</span>
            <strong>{{ formatUptime(data.server.uptime) }}</strong>
          </div>
          <div class="metric-head small">
            <span>在线</span>
            <strong>{{ data.app.onlineUsers }} 人</strong>
          </div>
          <p>连接 {{ data.app.connections }} · 会话 {{ data.app.sessions }}</p>
        </article>
      </div>

      <div class="columns">
        <article class="panel-card">
          <h3>服务器</h3>
          <dl>
            <dt>主机名</dt>
            <dd>{{ data.server.hostname }}</dd>
            <dt>系统</dt>
            <dd>{{ data.server.distro }} {{ data.server.release }}</dd>
            <dt>内核</dt>
            <dd>{{ data.server.kernel }}</dd>
            <dt>架构</dt>
            <dd>{{ data.server.arch }}</dd>
            <dt>Go 版本</dt>
            <dd>{{ data.server.goVersion }}</dd>
            <dt>应用版本</dt>
            <dd>Haven v{{ data.server.version }} · {{ data.server.env }}</dd>
            <dt>进程</dt>
            <dd>PID {{ data.server.pid }}</dd>
            <dt>启动时间</dt>
            <dd>{{ formatTime(data.server.startedAt) }}</dd>
            <dt>数据目录</dt>
            <dd class="path" :title="data.server.dataDir">{{ data.server.dataDir }}</dd>
          </dl>
        </article>

        <article class="panel-card">
          <h3>用户与在线</h3>
          <div class="stat-grid">
            <div>
              <span>用户总数</span><b>{{ data.app.users.total }}</b>
            </div>
            <div>
              <span>启用 / 停用</span
              ><b>{{ data.app.users.active }} / {{ data.app.users.disabled }}</b>
            </div>
            <div>
              <span>管理员</span><b>{{ data.app.users.admins }}</b>
            </div>
            <div>
              <span>在线用户</span><b>{{ data.app.onlineUsers }}</b>
            </div>
            <div>
              <span>当前连接</span><b>{{ data.app.connections }}</b>
            </div>
            <div>
              <span>登录会话</span><b>{{ data.app.sessions }}</b>
            </div>
          </div>
        </article>

        <article class="panel-card">
          <h3>内容数据</h3>
          <div class="stat-grid">
            <div>
              <span>笔记</span><b>{{ data.app.notes }}</b>
            </div>
            <div>
              <span>分类</span><b>{{ data.app.notebooks }}</b>
            </div>
            <div>
              <span>图床</span><b>{{ data.app.images }}</b>
            </div>
            <div>
              <span>书签</span><b>{{ data.app.bookmarks }}</b>
            </div>
            <div>
              <span>书签分组</span><b>{{ data.app.bookmarkGroups }}</b>
            </div>
            <div>
              <span>音乐</span><b>{{ data.app.musicTracks }}</b>
            </div>
            <div>
              <span>歌单</span><b>{{ data.app.musicPlaylists }}</b>
            </div>
            <div>
              <span>壁纸</span><b>{{ data.app.wallpapers }}</b>
            </div>
            <div>
              <span>分享</span><b>{{ data.app.shares }}</b>
            </div>
            <div>
              <span>待办未完成</span><b>{{ data.app.remindersPending }}</b>
            </div>
            <div>
              <span>待办已完成</span><b>{{ data.app.remindersCompleted }}</b>
            </div>
          </div>
        </article>

        <article class="panel-card">
          <h3>回收站</h3>
          <div class="stat-grid">
            <div>
              <span>笔记</span><b>{{ data.app.notesTrashed }}</b>
            </div>
            <div>
              <span>图床</span><b>{{ data.app.imagesTrashed }}</b>
            </div>
            <div>
              <span>书签</span><b>{{ data.app.bookmarksTrashed }}</b>
            </div>
            <div>
              <span>音乐</span><b>{{ data.app.musicTracksTrashed }}</b>
            </div>
            <div>
              <span>歌单</span><b>{{ data.app.musicPlaylistsTrashed }}</b>
            </div>
            <div>
              <span>壁纸</span><b>{{ data.app.wallpapersTrashed }}</b>
            </div>
          </div>
        </article>

        <article class="panel-card">
          <h3>任务与存储</h3>
          <div class="stat-grid">
            <div>
              <span>任务运行</span><b>{{ data.app.tasksRunning }}</b>
            </div>
            <div>
              <span>任务排队</span><b>{{ data.app.tasksQueued }}</b>
            </div>
            <div>
              <span>任务完成</span><b>{{ data.app.tasksDone }}</b>
            </div>
            <div>
              <span>任务失败</span><b>{{ data.app.tasksFailed }}</b>
            </div>
            <div>
              <span>通知</span><b>{{ data.app.notifications }}</b>
            </div>
            <div>
              <span>数据库文件</span><b>{{ formatBytes(data.database.fileSize) }}</b>
            </div>
            <div>
              <span>WAL</span><b>{{ formatBytes(data.database.walSize) }}</b>
            </div>
            <div>
              <span>数据库总计</span
              ><b>{{ formatBytes(data.database.fileSize + data.database.walSize) }}</b>
            </div>
            <div>
              <span>页数</span><b>{{ data.database.pageCount }}</b>
            </div>
            <div>
              <span>页大小</span><b>{{ formatBytes(data.database.pageSize) }}</b>
            </div>
            <div>
              <span>空闲页</span><b>{{ data.database.freePages }}</b>
            </div>
            <div>
              <span>文件库条目</span><b>{{ data.app.libraryBlobs }}</b>
            </div>
            <div>
              <span>文件库数据</span><b>{{ formatBytes(data.app.libraryBytes) }}</b>
            </div>
            <div>
              <span>可回收文件</span><b>{{ data.app.libraryReclaimableBlobs }}</b>
            </div>
            <div>
              <span>可回收空间</span><b>{{ formatBytes(data.app.libraryReclaimableBytes) }}</b>
            </div>
          </div>
        </article>

        <article class="panel-card">
          <h3>本次运行</h3>
          <div class="stat-grid">
            <div>
              <span>请求</span><b>{{ data.requests.total }}</b>
            </div>
            <div>
              <span>进行中</span><b>{{ data.requests.inFlight }}</b>
            </div>
            <div>
              <span>2xx / 3xx</span
              ><b>{{ data.requests.status2xx }} / {{ data.requests.status3xx }}</b>
            </div>
            <div>
              <span>4xx / 5xx</span
              ><b>{{ data.requests.status4xx }} / {{ data.requests.status5xx }}</b>
            </div>
            <div>
              <span>平均耗时</span><b>{{ data.requests.avgMs.toFixed(1) }} ms</b>
            </div>
            <div>
              <span>P95</span><b>{{ data.requests.p95Ms.toFixed(1) }} ms</b>
            </div>
          </div>
          <div class="mini-chart">
            <div>
              <span>请求 / 5s</span>
              <Sparkline :values="requestSeries" color="var(--h-success)" :height="24" />
            </div>
            <div>
              <span>错误 / 5s</span>
              <Sparkline :values="errorSeries" color="var(--h-danger)" :height="24" />
            </div>
          </div>
        </article>

        <article class="panel-card">
          <h3>日志</h3>
          <div class="stat-grid">
            <div>
              <span>文件</span><b>{{ data.logs.files }}</b>
            </div>
            <div>
              <span>大小</span><b>{{ formatBytes(data.logs.size) }}</b>
            </div>
            <div>
              <span>1h 错误</span><b>{{ data.logs.errors1h }}</b>
            </div>
            <div>
              <span>24h 错误</span><b>{{ data.logs.errors24h }}</b>
            </div>
          </div>
          <p class="muted">日志保留天数与单文件大小可在「系统设置」中调整。</p>
        </article>
      </div>
    </template>
  </div>
</template>

<style scoped>
.overview {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.hint {
  padding: 2rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.cards {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(11.5rem, 1fr));
  gap: 0.5rem;
}

.metric-card,
.panel-card {
  min-width: 0;
  padding: 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
}

.metric-card {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
}

.metric-head {
  display: flex;
  gap: 0.5rem;
  align-items: baseline;
  justify-content: space-between;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.metric-head strong {
  font-size: 0.875rem;
  color: var(--h-text-strong);
  font-variant-numeric: tabular-nums;
}

.metric-head.small {
  font-size: 0.625rem;
}

.metric-card p {
  display: -webkit-box;
  margin: 0;
  overflow: hidden;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
}

.columns {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr));
  gap: 0.5rem;
  align-items: start;
}

.panel-card h3 {
  margin: 0 0 0.5rem;
  font-size: 0.8125rem;
  color: var(--h-text-strong);
}

dl {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 0.25rem 0.75rem;
  margin: 0;
  font-size: 0.625rem;
}

dt {
  color: var(--h-text-dim);
}

dd {
  min-width: 0;
  margin: 0;
  color: var(--h-text);
  overflow-wrap: anywhere;
}

.path {
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 0.5625rem;
  word-break: break-all;
}

.stat-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(7rem, 1fr));
  gap: 0.375rem;
}

.stat-grid div {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  min-width: 0;
  padding: 0.375rem;
  background: var(--h-surface);
  border-radius: 0.375rem;
}

.stat-grid span {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.stat-grid b {
  font-size: 0.75rem;
  line-height: 1.35;
  color: var(--h-text-strong);
  overflow-wrap: anywhere;
}

.mini-chart {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0.5rem;
  margin-top: 0.5rem;
}

.mini-chart span {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.muted {
  margin: 0.5rem 0 0;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}
</style>
