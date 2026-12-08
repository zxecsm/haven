<script setup lang="ts">
import { NButton, NInput, NSelect, useMessage } from 'naive-ui';
import FormField from '@/components/ui/FormField.vue';
import { useSafeDialog } from '@/composables/useSafeDialog';
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue';

import IconPower from '~icons/lucide/power';
import IconRefresh from '~icons/lucide/refresh-cw';
import IconServer from '~icons/lucide/server';

import { adminApi } from '@/api/admin';
import { useAuthStore } from '@/stores/auth';
import type { AdminConfig, AdminRuntimeInfo } from '@/types/api';

const auth = useAuthStore();
const message = useMessage();
const dialog = useSafeDialog();

const loading = ref(true);
const saving = ref(false);
const error = ref('');
const info = ref<AdminRuntimeInfo | null>(null);
const config = ref<AdminConfig | null>(null);
const restarting = ref(false);
const restartError = ref('');

const isSuper = computed(() => auth.user?.role === 'superadmin');

const form = reactive<AdminConfig['runtime']>({
  logLevel: 'info',
  cookieSecure: 'auto',
  trustProxy: 'off',
});

const logLevelOptions = ['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'silent'].map(
  (value) => ({ label: value, value }),
);

const LOG_LEVEL_HELP: Record<AdminConfig['runtime']['logLevel'], string> = {
  trace: '最详细，当前项目几乎不用',
  debug: '调试信息，排查问题时使用',
  info: '正常请求与运行状态，生产推荐',
  warn: '警告、4xx 请求和管理员操作',
  error: '5xx 错误和未捕获异常',
  fatal: '致命错误，通常表示进程无法继续',
  silent: '不输出日志',
};
const cookieSecureOptions = [
  { label: 'auto（按请求协议）', value: 'auto' },
  { label: 'always（始终 Secure）', value: 'always' },
  { label: 'never（从不 Secure）', value: 'never' },
];

const TRUST_PROXY_CUSTOM = '__custom__';
const trustProxyOptions = [
  { label: 'off（不使用反向代理）', value: 'off' },
  { label: 'loopback（本机反向代理）', value: 'loopback' },
  { label: 'linklocal（链路本地代理）', value: 'linklocal' },
  { label: 'uniquelocal（内网反向代理）', value: 'uniquelocal' },
  { label: '1（信任一层代理）', value: '1' },
  { label: '2（信任两层代理）', value: '2' },
  { label: '3（信任三层代理）', value: '3' },
  { label: '自定义 IP / CIDR…', value: TRUST_PROXY_CUSTOM },
];
const trustProxyMode = ref('off');
const trustProxyCustom = ref('');

function isTrustProxyPreset(value: string): boolean {
  return trustProxyOptions.some(
    (option) => option.value !== TRUST_PROXY_CUSTOM && option.value === value,
  );
}

let pollTimer: ReturnType<typeof setTimeout> | null = null;
let restartDeadline = 0;

function clearPoll(): void {
  if (pollTimer) clearTimeout(pollTimer);
  pollTimer = null;
}

function formatUptime(seconds: number): string {
  const days = Math.floor(seconds / 86_400);
  const hours = Math.floor((seconds % 86_400) / 3_600);
  const minutes = Math.floor((seconds % 3_600) / 60);
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${minutes} 分`;
  return `${minutes} 分钟`;
}

function formatDate(ms: number): string {
  return new Date(ms).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

async function load(): Promise<void> {
  loading.value = true;
  error.value = '';
  try {
    const [cfg, runtime] = await Promise.all([adminApi.config(), adminApi.runtime()]);
    config.value = cfg;
    info.value = runtime;
    form.logLevel = cfg.runtime.logLevel;
    form.cookieSecure = cfg.runtime.cookieSecure;
    const trustProxy = cfg.runtime.trustProxy.trim() || 'off';
    form.trustProxy = trustProxy;
    if (isTrustProxyPreset(trustProxy)) {
      trustProxyMode.value = trustProxy;
      trustProxyCustom.value = '';
    } else {
      trustProxyMode.value = TRUST_PROXY_CUSTOM;
      trustProxyCustom.value = trustProxy;
    }
  } catch (err) {
    error.value = (err as Error).message;
  } finally {
    loading.value = false;
  }
}

async function save(): Promise<void> {
  const trustProxy =
    trustProxyMode.value === TRUST_PROXY_CUSTOM
      ? trustProxyCustom.value.trim()
      : trustProxyMode.value;

  if (isSuper.value && !trustProxy) {
    message.warning('请填写 Trust Proxy 值，或选择 off');
    return;
  }

  saving.value = true;
  try {
    const updated = await adminApi.updateConfig({
      runtime: isSuper.value
        ? { ...form, trustProxy }
        : {
            logLevel: form.logLevel,
          },
    });
    config.value = updated;
    message.success('运行配置已保存');
    if (isSuper.value) {
      message.info('Cookie Secure 和 Trust Proxy 修改后，建议重启服务确保完全生效');
    }
  } catch (err) {
    message.error((err as Error).message);
  } finally {
    saving.value = false;
  }
}

async function pollRestart(previousStartedAt: number): Promise<void> {
  if (Date.now() > restartDeadline) {
    restarting.value = false;
    restartError.value = '服务恢复超时，请手动检查容器或进程状态';
    return;
  }

  try {
    const runtime = await adminApi.runtime();
    if (runtime.startedAt > previousStartedAt) {
      location.reload();
      return;
    }
  } catch {
    // 服务正在重启，继续等待
  }

  pollTimer = setTimeout(() => void pollRestart(previousStartedAt), 1_200);
}

function confirmRestart(): void {
  const previous = info.value?.startedAt ?? 0;
  dialog.warning({
    title: '重启服务',
    content:
      '重启会断开所有实时连接，正在进行的上传和任务可能中断。需要确保服务由 Docker、systemd 或 PM2 自动拉起。',
    positiveText: '确认重启',
    negativeText: '取消',
    onPositiveClick: async () => {
      restarting.value = true;
      restartError.value = '';
      restartDeadline = Date.now() + 30_000;

      try {
        await adminApi.restartServer();
      } catch {
        // 服务可能在响应返回前就退出，忽略网络错误，继续轮询
      }

      clearPoll();
      pollTimer = setTimeout(() => void pollRestart(previous), 1_200);
    },
  });
}

onMounted(() => void load());
onBeforeUnmount(clearPoll);
</script>

<template>
  <div class="runtime-page">
    <p v-if="loading" class="hint">加载中…</p>
    <p v-else-if="error" class="hint error">{{ error }}</p>

    <template v-else>
      <section class="block">
        <div class="block-head">
          <div>
            <h2><IconServer /> 启动参数</h2>
            <p>这些参数来自进程启动环境，页面只能查看。</p>
          </div>
          <NButton size="small" :loading="loading" @click="load">
            <template #icon><IconRefresh /></template>
            刷新
          </NButton>
        </div>

        <div v-if="info" class="info-grid">
          <div class="info">
            <span>运行环境</span><b>{{ info.nodeEnv }}</b>
          </div>
          <div class="info">
            <span>Node</span><b>{{ info.node }}</b>
          </div>
          <div class="info">
            <span>监听地址</span><b>{{ info.host }}:{{ info.port }}</b>
          </div>
          <div class="info">
            <span>PID</span><b>{{ info.pid }}</b>
          </div>
          <div class="info wide">
            <span>数据目录</span><b>{{ info.dataDir }}</b>
          </div>
          <div class="info wide">
            <span>静态目录</span><b>{{ info.publicDir }}</b>
          </div>
          <div class="info">
            <span>启动时间</span><b>{{ formatDate(info.startedAt) }}</b>
          </div>
          <div class="info">
            <span>已运行</span><b>{{ formatUptime(info.uptime) }}</b>
          </div>
        </div>
      </section>

      <section class="block">
        <div class="block-head">
          <div>
            <h2>运行时配置</h2>
            <p>日志级别保存后立即生效；Cookie Secure 每次下发 Cookie 时读取。</p>
          </div>
        </div>

        <div class="form">
          <FormField label="日志级别" :hint="LOG_LEVEL_HELP[form.logLevel]">
            <NSelect
              :virtual-scroll="false"
              v-model:value="form.logLevel"
              size="small"
              :options="logLevelOptions"
            />
          </FormField>

          <div class="level-help">
            <p v-for="(text, level) in LOG_LEVEL_HELP" :key="level">
              <b>{{ level }}</b>
              <span>{{ text }}</span>
            </p>
          </div>

          <template v-if="isSuper">
            <FormField
              label="Cookie Secure"
              hint="默认 auto，按请求协议自动判断。HTTP 部署选 always 会导致无法登录；HTTPS 选 never 会降低安全性。"
            >
              <NSelect
                :virtual-scroll="false"
                v-model:value="form.cookieSecure"
                size="small"
                :options="cookieSecureOptions"
              />
            </FormField>
            <FormField
              label="Trust Proxy"
              hint="修改后需重启服务；不确定时选 off，反向代理一般选 loopback / uniquelocal / 1。"
            >
              <NSelect
                :virtual-scroll="false"
                v-model:value="trustProxyMode"
                size="small"
                :options="trustProxyOptions"
              />
              <NInput
                v-if="trustProxyMode === TRUST_PROXY_CUSTOM"
                v-model:value="trustProxyCustom"
                size="small"
                placeholder="例如 192.168.66.0/24 或 10.0.0.1"
              />
            </FormField>
          </template>
        </div>

        <div class="actions">
          <NButton size="small" type="primary" :loading="saving" @click="save">
            保存运行配置
          </NButton>
        </div>
      </section>

      <section v-if="isSuper" class="block">
        <div class="block-head">
          <div>
            <h2><IconPower /> 重启服务</h2>
            <p>服务会优雅退出，由 Docker、systemd 或 PM2 自动拉起。重启期间页面短暂无法连接。</p>
          </div>
          <NButton
            size="small"
            type="error"
            ghost
            :disabled="!info?.restartEnabled || restarting"
            :title="info?.restartEnabled ? '重启服务进程' : '当前部署未开启页面重启'"
            @click="confirmRestart"
          >
            重启服务
          </NButton>
        </div>
        <p v-if="!info?.restartEnabled" class="tip">
          当前部署没有开启页面重启。Docker 会自动检测；裸机请配置 `HAVEN_ALLOW_RESTART=1` 并用
          systemd / PM2 守护进程。
        </p>
        <p v-if="restartError" class="tip error">{{ restartError }}</p>
      </section>

      <div v-if="restarting" class="restart-mask">
        <span class="spinner" />
        <h2>服务重启中…</h2>
        <p>正在等待服务恢复，恢复后页面会自动刷新。</p>
      </div>
    </template>
  </div>
</template>

<style scoped>
.runtime-page {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.block {
  padding: 1rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.block-head {
  display: flex;
  gap: 1rem;
  align-items: flex-start;
  justify-content: space-between;
}

.block-head h2 {
  display: flex;
  gap: 0.375rem;
  align-items: center;
  margin: 0 0 0.25rem;
  font-size: 0.875rem;
  color: var(--h-text-strong);
}

.block-head h2 svg {
  color: var(--h-primary);
}

.block-head p {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.info-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(11rem, 1fr));
  gap: 0.5rem;
  margin-top: 0.875rem;
}

.info {
  display: flex;
  flex-direction: column;
  gap: 0.1875rem;
  padding: 0.5rem 0.625rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.info.wide {
  grid-column: span 2;
}

.info span {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.info b {
  overflow: hidden;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.form {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(13rem, 1fr));
  gap: 0.75rem;
  margin-top: 0.875rem;
}

.level-help {
  grid-column: 1 / -1;
  display: grid;
  gap: 0.15rem;
  padding: 0.5rem 0.625rem;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-text-dim);
  background: var(--h-surface-muted, rgba(127, 127, 127, 0.08));
  border-radius: 0.375rem;
}

.level-help p {
  display: flex;
  gap: 0.5rem;
  margin: 0;
}

.level-help b {
  min-width: 2.75rem;
  color: var(--h-text-strong);
  font-weight: 600;
}

.actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 0.875rem;
}

.tip {
  margin: 0.625rem 0 0;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.tip.error {
  color: var(--h-danger);
}

.hint {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.hint.error {
  color: var(--h-danger);
}

.restart-mask {
  position: fixed;
  inset: 0;
  z-index: 70000;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  color: var(--h-text);
  background: color-mix(in oklab, var(--h-bg) 92%, transparent);
  backdrop-filter: blur(1rem);
}

.restart-mask h2 {
  margin: 0.5rem 0 0;
  font-size: 1rem;
}

.restart-mask p {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.spinner {
  width: 2rem;
  height: 2rem;
  border: 2px solid var(--h-border);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

@media (max-width: 520px) {
  .info.wide {
    grid-column: span 1;
  }
}
</style>
