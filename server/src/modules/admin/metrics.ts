import type { RequestHandler } from 'express';

import { resourceSnapshot } from './resources.js';

const startedAt = Date.now();
const durations: number[] = [];
const MAX_DURATIONS = 1000;

let total = 0;
let inFlight = 0;
let status2xx = 0;
let status3xx = 0;
let status4xx = 0;
let status5xx = 0;
let errorTotal = 0;

export const requestMetrics: RequestHandler = (_req, res, next) => {
  const start = process.hrtime.bigint();
  inFlight += 1;
  let done = false;

  const complete = (finished: boolean) => {
    if (done) return;
    done = true;
    inFlight = Math.max(0, inFlight - 1);
    if (!finished) return;
    const duration = Number(process.hrtime.bigint() - start) / 1_000_000;
    total += 1;
    if (res.statusCode >= 500) {
      status5xx += 1;
      errorTotal += 1;
    } else if (res.statusCode >= 400) status4xx += 1;
    else if (res.statusCode >= 300) status3xx += 1;
    else status2xx += 1;

    durations.push(duration);
    if (durations.length > MAX_DURATIONS) durations.shift();
  };

  res.once('finish', () => complete(true));
  res.once('close', () => complete(res.writableFinished));

  next();
};

export interface RequestSnapshot {
  startedAt: number;
  total: number;
  inFlight: number;
  status2xx: number;
  status3xx: number;
  status4xx: number;
  status5xx: number;
  errorRate: number;
  avgMs: number;
  p95Ms: number;
}

export function requestSnapshot(): RequestSnapshot {
  const sorted = [...durations].sort((a, b) => a - b);
  const sum = sorted.reduce((acc, value) => acc + value, 0);
  const p95 =
    sorted.length > 0 ? sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * 0.95))] : 0;

  return {
    startedAt,
    total,
    inFlight,
    status2xx,
    status3xx,
    status4xx,
    status5xx,
    errorRate: total > 0 ? status5xx / total : 0,
    avgMs: sorted.length > 0 ? sum / sorted.length : 0,
    p95Ms: p95 ?? 0,
  };
}

export interface MetricSample {
  time: number;
  cpu: number;
  memory: number;
  hostCpu: number;
  hostMemory: number;
  hostSwap: number;
  disk: number;
  requests: number;
  errors: number;
}

const samples: MetricSample[] = [];
let lastCpu = process.cpuUsage();
let lastTime = Date.now();
let lastTotal = 0;
let lastErrors = 0;
let timer: ReturnType<typeof setInterval> | null = null;

function sample(): void {
  const now = Date.now();
  const cpu = process.cpuUsage(lastCpu);
  const elapsed = Math.max(1, now - lastTime);
  const current = requestSnapshot();
  const usage = ((cpu.user + cpu.system) / 1000 / elapsed) * 100;
  const resources = resourceSnapshot();
  const hostMemory = resources ? Math.max(0, resources.totalMem - resources.availableMem) : 0;
  const hostSwap = resources ? Math.max(0, resources.swapTotal - resources.swapFree) : 0;

  samples.push({
    time: now,
    cpu: Math.max(0, usage),
    memory: process.memoryUsage().rss,
    hostCpu: resources?.cpuUsage ?? 0,
    hostMemory,
    hostSwap,
    disk: resources?.disk?.used ?? 0,
    requests: Math.max(0, current.total - lastTotal),
    errors: Math.max(0, errorTotal - lastErrors),
  });
  if (samples.length > 120) samples.shift();

  lastCpu = process.cpuUsage();
  lastTime = now;
  lastTotal = current.total;
  lastErrors = errorTotal;
}

export function startMetricsSampler(): void {
  if (timer) return;
  sample();
  timer = setInterval(sample, 5_000);
  timer.unref();
}

export function stopMetricsSampler(): void {
  if (!timer) return;
  clearInterval(timer);
  timer = null;
}

export function metricSeries(): MetricSample[] {
  return [...samples];
}
