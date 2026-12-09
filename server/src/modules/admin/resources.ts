import si from 'systeminformation';

export interface ResourceSnapshot {
  at: number;
  totalMem: number;
  availableMem: number;
  swapTotal: number;
  swapFree: number;
  cpuUsage: number;
}

let snapshot: ResourceSnapshot | null = null;
let timer: ReturnType<typeof setTimeout> | null = null;
let running = false;

async function sample(): Promise<void> {
  if (running) return;
  running = true;
  try {
    const [mem, load] = await Promise.all([si.mem(), si.currentLoad()]);
    snapshot = {
      at: Date.now(),
      totalMem: mem.total,
      availableMem: mem.available ?? mem.free,
      swapTotal: mem.swaptotal ?? 0,
      swapFree: mem.swapfree ?? 0,
      cpuUsage: load.currentLoad ?? 0,
    };
  } catch {
    // 采集失败时继续使用上一次数据
  } finally {
    running = false;
    timer = setTimeout(() => void sample(), 10_000);
    timer.unref();
  }
}

export function startResourceSampler(): void {
  if (timer || running) return;
  void sample();
}

export function stopResourceSampler(): void {
  if (!timer) return;
  clearTimeout(timer);
  timer = null;
}

export function resourceSnapshot(): ResourceSnapshot | null {
  return snapshot;
}
