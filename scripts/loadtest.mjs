// 轻量本地压测脚本（无需额外依赖，Node 18+ 内置 fetch）。
// 用法：node scripts/loadtest.mjs [url] [concurrency] [durationSec]
const url = process.argv[2] ?? 'http://127.0.0.1:5555/api/health';
const concurrency = Number(process.argv[3] ?? 20);
const durationSec = Number(process.argv[4] ?? 5);

const latencies = [];
let errors = 0;
let statusCounts = new Map();
const stopAt = Date.now() + durationSec * 1000;

async function worker() {
  while (Date.now() < stopAt) {
    const start = performance.now();
    try {
      const res = await fetch(url);
      await res.arrayBuffer();
      const ms = performance.now() - start;
      latencies.push(ms);
      statusCounts.set(res.status, (statusCounts.get(res.status) ?? 0) + 1);
    } catch {
      errors++;
    }
  }
}

const startedAt = performance.now();
await Promise.all(Array.from({ length: concurrency }, () => worker()));
const elapsedSec = (performance.now() - startedAt) / 1000;
latencies.sort((a, b) => a - b);
const pct = (p) => latencies[Math.min(latencies.length - 1, Math.floor(latencies.length * p))] ?? 0;

console.log(
  JSON.stringify(
    {
      url,
      concurrency,
      durationSec: Number(elapsedSec.toFixed(2)),
      requests: latencies.length + errors,
      rps: Number(((latencies.length + errors) / elapsedSec).toFixed(1)),
      errors,
      statusCounts: Object.fromEntries(statusCounts),
      latencyMs: {
        p50: Number(pct(0.5).toFixed(2)),
        p95: Number(pct(0.95).toFixed(2)),
        p99: Number(pct(0.99).toFixed(2)),
      },
    },
    null,
    2,
  ),
);
