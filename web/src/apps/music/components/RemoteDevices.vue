<script setup lang="ts">
import IconCast from '~icons/lucide/cast';
import IconMonitor from '~icons/lucide/monitor';
import IconVolume2 from '~icons/lucide/volume-2';
import IconX from '~icons/lucide/x';
import { NButton } from 'naive-ui';

import CatEmpty from '@/components/CatEmpty.vue';
import type { MusicDevice } from '@/types/api';

const emit = defineEmits<{
  select: [device: MusicDevice];
  exit: [];
  updateVolume: [value: number];
}>();

defineProps<{
  devices: MusicDevice[];
  selfId: string;
  targetId: string;
  targetVolume: number;
  activeDeviceId: string;
  playing: boolean;
}>();

function onVolumeInput(event: Event): void {
  emit('updateVolume', Number((event.target as HTMLInputElement).value));
}
</script>

<template>
  <div class="devices">
    <div class="devices-head">
      <span class="devices-title"><IconCast /> 在线客户端</span>
      <span class="devices-count">{{ devices.length }} 台</span>
      <button v-if="targetId" class="devices-exit" @click="emit('exit')">
        <IconX />
        退出远程
      </button>
    </div>

    <p class="devices-hint">
      未选择目标时，各客户端独立播放；空闲客户端只会同步显示正在播放的会话。选择另一台在线客户端后，播放、进度、播放模式、倍速和音量才会发送到该客户端。
    </p>

    <div v-if="targetId" class="remote-volume">
      <IconVolume2 />
      <input
        type="range"
        min="0"
        max="1"
        step="0.01"
        :value="targetVolume"
        aria-label="远程音量"
        @input="onVolumeInput"
      />
      <span>{{ Math.round((Number(targetVolume) || 0) * 100) }}%</span>
    </div>

    <div class="device-list">
      <CatEmpty
        v-if="devices.length === 0"
        size="xs"
        text="暂无在线客户端"
        hint="同一账号登录另一台设备后，可以在这里遥控播放"
      />

      <div
        v-for="device in devices"
        :key="device.id"
        class="device-item"
        :class="{
          self: device.id === selfId,
          target: device.id === targetId,
          active: device.id === activeDeviceId,
        }"
      >
        <span class="device-icon"><IconMonitor /></span>
        <span class="device-info">
          <span class="device-name">
            {{ device.name }}
            <span v-if="device.id === selfId" class="device-badge">本机</span>
            <span v-else-if="device.id === targetId" class="device-badge target">远程控制中</span>
            <span v-else-if="device.id === activeDeviceId" class="device-badge active">
              {{ playing ? '正在播放' : '当前播放设备' }}
            </span>
          </span>
          <span class="device-meta">音量 {{ Math.round(device.volume * 100) }}%</span>
        </span>
        <NButton
          v-if="device.id !== selfId"
          size="tiny"
          class="device-action"
          :type="device.id === targetId ? 'primary' : 'default'"
          @click="device.id === targetId ? emit('exit') : emit('select', device)"
        >
          {{ device.id === targetId ? '停止控制' : '远程控制' }}
        </NButton>
        <span v-else class="device-self">本机</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.devices {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.devices-head {
  display: flex;
  flex-shrink: 0;
  gap: 0.375rem;
  align-items: center;
  height: 2.25rem;
  padding: 0 0.75rem;
  border-bottom: 1px solid var(--h-border);
}

.devices-title {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.devices-title svg {
  color: var(--h-primary);
}

.devices-count {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.devices-exit {
  display: flex;
  gap: 0.1875rem;
  align-items: center;
  padding: 0.125rem 0.375rem;
  margin-left: auto;
  font-size: 0.625rem;
  color: var(--h-danger);
  cursor: pointer;
  background: transparent;
  border: 1px solid color-mix(in oklab, var(--h-danger) 35%, var(--h-border));
  border-radius: 0.25rem;
}

.devices-exit:hover {
  background: color-mix(in oklab, var(--h-danger) 10%, transparent);
}

.devices-hint {
  flex-shrink: 0;
  padding: 0.5rem 0.75rem 0.25rem;
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.remote-volume {
  display: flex;
  flex-shrink: 0;
  gap: 0.5rem;
  align-items: center;
  padding: 0.25rem 0.75rem 0.5rem;
  color: var(--h-text-dim);
}

.remote-volume input {
  flex: 1;
  min-width: 0;
  accent-color: var(--h-primary);
}

.remote-volume span {
  flex-shrink: 0;
  width: 2rem;
  font-size: 0.625rem;
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.device-list {
  flex: 1;
  min-height: 0;
  padding: 0.25rem;
  overflow-y: auto;
}

.devices-empty {
  padding: 2.5rem 1rem;
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  text-align: center;
}

.device-item {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  min-height: 2.75rem;
  padding: 0.375rem;
  border-radius: 0.4375rem;
}

.device-item:hover {
  background: var(--h-hover);
}

.device-item.target {
  background: var(--h-primary-soft);
}

.device-icon {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.875rem;
  height: 1.875rem;
  color: var(--h-primary);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.device-info {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.0625rem;
  min-width: 0;
}

.device-name {
  display: flex;
  gap: 0.25rem;
  align-items: center;
  overflow: hidden;
  font-size: 0.75rem;
  color: var(--h-text);
  white-space: nowrap;
  text-overflow: ellipsis;
}

.device-badge {
  flex-shrink: 0;
  padding: 0 0.25rem;
  font-size: 0.5625rem;
  line-height: 1rem;
  color: var(--h-text-dim);
  background: var(--h-surface-2);
  border-radius: 999rem;
}

.device-badge.target,
.device-badge.active {
  color: var(--h-primary);
  background: color-mix(in oklab, var(--h-primary) 14%, transparent);
}

.device-meta {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.device-action {
  flex-shrink: 0;
  height: 1.5rem;
  padding: 0 0.5rem;
  font-size: 0.625rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 1px solid var(--h-primary-border);
  border-radius: 999rem;
}

@media (hover: hover) {
  .device-action:hover:not(.on) {
    color: var(--h-primary);
    background: var(--h-primary-soft);
    border-color: var(--h-primary-border);
  }
}

.device-action.on {
  color: var(--h-on-primary);
  background: var(--h-primary);
  border-color: var(--h-primary);
}

@media (hover: hover) {
  .device-action.on:hover {
    background: var(--h-primary-hover);
    border-color: var(--h-primary-hover);
  }
}

.device-self {
  flex-shrink: 0;
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

@container player (max-height: 640px) {
  .devices-hint {
    display: none;
  }
}
</style>
