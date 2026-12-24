import { statfs } from 'node:fs/promises';

import si from 'systeminformation';

import { env } from '../../config/env.js';

export interface DiskUsage {
  path: string;
  total: number;
  free: number;
  used: number;
  usage: number;
}

export interface ResourceSnapshot {
  at: number;
  totalMem: number;
  availableMem: number;
  swapTotal: number;
  swapFree: number;
  cpuUsage: number;
  disk: DiskUsage | null;
}

/**
 * 按 df 的口径换算磁盘占用：
 * - 已用 = blocks - bfree（包含文件系统为 root 保留的块）
 * - 可用 = bavail（普通用户实际可用块数，不含保留块）
 * - 使用率 = 已用 / (已用 + 可用)，与 df 的 Use% 一致
 */
export function diskUsageFromStatfs(
  fs: {
    blocks: number | bigint;
    bfree: number | bigint;
    bavail: number | bigint;
    bsize: number | bigint;
  },
  path: string,
): DiskUsage {
  const bsize = Number(fs.bsize);
  const total = Number(fs.blocks) * bsize;
  const free = Number(fs.bavail) * bsize;
  const used = (Number(fs.blocks) - Number(fs.bfree)) * bsize;
  const denom = used + free;
  return {
    path,
    total,
    free,
    used,
    usage: denom > 0 ? used / denom : 0,
  };
}

let snapshot: ResourceSnapshot | null = null;
let timer: ReturnType<typeof setTimeout> | null = null;
let running = false;
let stopped = false;

async function sample(): Promise<void> {
  if (running) return;
  running = true;
  try {
    const [mem, load, fs] = await Promise.all([
      si.mem(),
      si.currentLoad(),
      statfs(env.dataDir).catch(() => null),
    ]);
    let disk: ResourceSnapshot['disk'] = null;
    if (fs) disk = diskUsageFromStatfs(fs, env.dataDir);
    snapshot = {
      at: Date.now(),
      totalMem: mem.total,
      availableMem: mem.available ?? mem.free,
      swapTotal: mem.swaptotal ?? 0,
      swapFree: mem.swapfree ?? 0,
      cpuUsage: load.currentLoad ?? 0,
      disk,
    };
  } catch {
    // 采集失败时继续使用上一次数据
  } finally {
    running = false;
    if (!stopped) {
      timer = setTimeout(() => void sample(), 10_000);
      timer.unref();
    }
  }
}

export function startResourceSampler(): void {
  stopped = false;
  if (timer || running) return;
  void sample();
}

export function stopResourceSampler(): void {
  stopped = true;
  if (!timer) return;
  clearTimeout(timer);
  timer = null;
}

export function resourceSnapshot(): ResourceSnapshot | null {
  return snapshot;
}
