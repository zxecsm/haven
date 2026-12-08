import si from 'systeminformation';

export interface ResourceSnapshot {
  at: number;
  totalMem: number;
  availableMem: number;
  swapTotal: number;
  swapFree: number;
  cpuUsage: number;
  rxSec: number;
  txSec: number;
  interfaces: Array<{ iface: string; rxSec: number; txSec: number }>;
}

let snapshot: ResourceSnapshot | null = null;
let timer: ReturnType<typeof setTimeout> | null = null;
let running = false;

async function sample(): Promise<void> {
  if (running) return;
  running = true;
  try {
    const [mem, load, net] = await Promise.all([si.mem(), si.currentLoad(), si.networkStats()]);
    const interfaces = net
      .filter((item) => item.iface && !/^lo/i.test(item.iface))
      .map((item) => ({
        iface: item.iface,
        rxSec: Math.max(0, item.rx_sec ?? 0),
        txSec: Math.max(0, item.tx_sec ?? 0),
      }));

    snapshot = {
      at: Date.now(),
      totalMem: mem.total,
      availableMem: mem.available ?? mem.free,
      swapTotal: mem.swaptotal ?? 0,
      swapFree: mem.swapfree ?? 0,
      cpuUsage: load.currentLoad ?? 0,
      rxSec: interfaces.reduce((sum, item) => sum + item.rxSec, 0),
      txSec: interfaces.reduce((sum, item) => sum + item.txSec, 0),
      interfaces,
    };
  } catch {
    // 系统信息采集失败时继续使用上一次快照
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
