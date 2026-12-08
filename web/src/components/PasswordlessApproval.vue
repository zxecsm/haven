<script setup lang="ts">
import { NButton, useMessage } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import IconDeviceMobile from '~icons/lucide/smartphone';
import IconShieldCheck from '~icons/lucide/shield-check';
import IconX from '~icons/lucide/x';

import { authApi } from '@/api/auth';
import { useRealtimeStore } from '@/stores/realtime';
import { notifyPageIcon } from '@/utils/pageIcon';

interface LoginRequest {
  kind: 'login-request';
  code: string;
  ip: string;
  userAgent: string;
  expiresAt: number;
}

const realtime = useRealtimeStore();
const message = useMessage();

const queue = ref<LoginRequest[]>([]);
const busy = ref(false);
const current = computed(() => queue.value[0] ?? null);

watch(
  () => realtime.lastEvent,
  (event) => {
    if (!event || event.topic !== 'auth') return;
    const data = event.data as Partial<LoginRequest>;
    if (data.kind !== 'login-request' || !data.code) return;
    if (queue.value.some((item) => item.code === data.code)) return;

    queue.value.push({
      kind: 'login-request',
      code: data.code,
      ip: data.ip ?? '',
      userAgent: data.userAgent ?? '',
      expiresAt: data.expiresAt ?? Date.now() + 120_000,
    });
    notifyPageIcon();
  },
);

async function approve(): Promise<void> {
  const item = current.value;
  if (!item || busy.value) return;
  busy.value = true;
  try {
    await authApi.approvePasswordless(item.code);
    queue.value.shift();
    message.success('已批准登录');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    busy.value = false;
  }
}

async function deny(): Promise<void> {
  const item = current.value;
  if (!item || busy.value) return;
  busy.value = true;
  try {
    await authApi.denyPasswordless(item.code);
  } catch {
    // 拒绝失败也无所谓，直接从队列移除
  } finally {
    queue.value.shift();
    busy.value = false;
  }
}

function shortAgent(agent: string): string {
  if (!agent) return '未知设备';
  const browser = /Edg\//.test(agent)
    ? 'Edge'
    : /Chrome\//.test(agent)
      ? 'Chrome'
      : /Firefox\//.test(agent)
        ? 'Firefox'
        : /Safari\//.test(agent)
          ? 'Safari'
          : '浏览器';
  const os = /Windows/.test(agent)
    ? 'Windows'
    : /Mac OS X/.test(agent)
      ? 'macOS'
      : /Android/.test(agent)
        ? 'Android'
        : /iPhone|iPad/.test(agent)
          ? 'iOS'
          : /Linux/.test(agent)
            ? 'Linux'
            : '未知系统';
  return `${os} · ${browser}`;
}
</script>

<template>
  <div v-if="current" class="approval-overlay">
    <div class="approval-card">
      <button class="close" title="拒绝" @click="deny"><IconX /></button>

      <span class="icon"><IconShieldCheck /></span>
      <h2>免密登录请求</h2>
      <p class="lead">有设备请求登录你的账号。确认验证码一致后再批准。</p>

      <p class="code">{{ current.code.replace(/(\d{4})(\d{4})/, '$1 $2') }}</p>

      <div class="meta">
        <span class="meta-icon"><IconDeviceMobile /></span>
        <div>
          <span>{{ shortAgent(current.userAgent) }}</span>
          <small>{{ current.ip || '未知 IP' }}</small>
        </div>
      </div>

      <div class="actions">
        <NButton size="small" @click="deny">拒绝</NButton>
        <NButton size="small" type="primary" :loading="busy" @click="approve">批准登录</NButton>
      </div>
    </div>
  </div>
</template>

<style scoped>
.approval-overlay {
  position: fixed;
  inset: 0;
  z-index: 55000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem;
  background: rgba(0, 0, 0, 0.45);
  backdrop-filter: blur(2px);
}

.approval-card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  width: min(92vw, 22rem);
  padding: 1.5rem 1.25rem 1.25rem;
  text-align: center;
  background: var(--h-panel);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius-lg);
  box-shadow: var(--h-shadow);
}

.close {
  position: absolute;
  top: 0.5rem;
  right: 0.5rem;
  display: flex;
  padding: 0.25rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.icon {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 2.75rem;
  height: 2.75rem;
  font-size: 1.375rem;
  color: var(--h-on-primary);
  background: linear-gradient(140deg, var(--h-primary), #6366f1);
  border-radius: 0.75rem;
}

h2 {
  margin: 0.25rem 0 0;
  font-size: 0.9375rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.lead {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.code {
  margin: 0.25rem 0;
  font-size: 1.75rem;
  font-weight: 600;
  letter-spacing: 0.35em;
  color: var(--h-primary);
  font-variant-numeric: tabular-nums;
}

.meta {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  align-self: stretch;
  padding: 0.5rem;
  text-align: left;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.meta-icon {
  display: flex;
  color: var(--h-primary);
}

.meta div {
  display: flex;
  flex-direction: column;
  font-size: 0.6875rem;
  color: var(--h-text);
}

.meta small {
  font-size: 0.5625rem;
  color: var(--h-text-dim);
}

.actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.25rem;
}
</style>
