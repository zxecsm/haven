import { stat, statfs } from 'node:fs/promises';
import {
  arch,
  cpus,
  freemem,
  hostname,
  loadavg,
  platform,
  release,
  totalmem,
  version,
} from 'node:os';

import { databaseFile } from '../../config/paths.js';
import { env } from '../../config/env.js';
import { stmt } from '../../db/client.js';
import { onlineCount, onlineUserIds } from '../../realtime/hub.js';
import {
  metricSeries,
  requestSnapshot,
  type MetricSample,
  type RequestSnapshot,
} from './metrics.js';
import { logStats } from './logs.service.js';
import { resourceSnapshot } from './resources.js';

export interface Overview {
  generatedAt: number;
  server: {
    hostname: string;
    platform: string;
    distro: string;
    release: string;
    kernel: string;
    arch: string;
    node: string;
    version: string;
    env: string;
    pid: number;
    uptime: number;
    startedAt: number;
    dataDir: string;
  };
  cpu: {
    model: string;
    cores: number;
    usage: number;
    load: number[];
  };
  memory: {
    total: number;
    free: number;
    used: number;
    usage: number;
    swapTotal: number;
    swapUsed: number;
    swapFree: number;
    swapUsage: number;
    process: {
      rss: number;
      heapUsed: number;
      heapTotal: number;
      external: number;
      arrayBuffers: number;
    };
  };
  disk: { path: string; total: number; free: number; used: number; usage: number } | null;
  network: {
    rxSec: number;
    txSec: number;
    interfaces: Array<{ iface: string; rxSec: number; txSec: number }>;
  };
  database: {
    fileSize: number;
    walSize: number;
    pageCount: number;
    pageSize: number;
    freePages: number;
  };
  app: {
    users: { total: number; active: number; disabled: number; admins: number };
    onlineUsers: number;
    connections: number;
    sessions: number;
    notes: number;
    notebooks: number;
    images: number;
    bookmarks: number;
    musicTracks: number;
    notifications: number;
    tasksRunning: number;
    tasksQueued: number;
  };
  requests: RequestSnapshot;
  series: MetricSample[];
  logs: { files: number; size: number; errors1h: number; errors24h: number };
}

let cache: { at: number; value: Overview } | null = null;
const CACHE_MS = 3_000;

async function fileSize(path: string): Promise<number> {
  try {
    return (await stat(path)).size;
  } catch {
    return 0;
  }
}

function counts(): Overview['app'] {
  const row = stmt<
    [],
    {
      users: number;
      activeUsers: number;
      disabledUsers: number;
      admins: number;
      sessions: number;
      notes: number;
      notebooks: number;
      images: number;
      bookmarks: number;
      musicTracks: number;
      notifications: number;
      tasksRunning: number;
      tasksQueued: number;
    }
  >(
    `SELECT
         (SELECT COUNT(*) FROM user) AS users,
         (SELECT COUNT(*) FROM user WHERE status = 'active') AS activeUsers,
         (SELECT COUNT(*) FROM user WHERE status = 'disabled') AS disabledUsers,
         (SELECT COUNT(*) FROM user WHERE role = 'admin' OR is_superadmin = 1) AS admins,
         (SELECT COUNT(*) FROM session) AS sessions,
         (SELECT COUNT(*) FROM note WHERE status = 'active') AS notes,
         (SELECT COUNT(*) FROM notebook WHERE deleted_at IS NULL) AS notebooks,
         (SELECT COUNT(*) FROM image_host) AS images,
         (SELECT COUNT(*) FROM bookmark) AS bookmarks,
         (SELECT COUNT(*) FROM music_track) AS musicTracks,
         (SELECT COUNT(*) FROM notification) AS notifications,
         (SELECT COUNT(*) FROM task WHERE status = 'running') AS tasksRunning,
         (SELECT COUNT(*) FROM task WHERE status = 'queued') AS tasksQueued`,
  ).get() ?? {
    users: 0,
    activeUsers: 0,
    disabledUsers: 0,
    admins: 0,
    sessions: 0,
    notes: 0,
    notebooks: 0,
    images: 0,
    bookmarks: 0,
    musicTracks: 0,
    notifications: 0,
    tasksRunning: 0,
    tasksQueued: 0,
  };

  return {
    users: {
      total: row.users,
      active: row.activeUsers,
      disabled: row.disabledUsers,
      admins: row.admins,
    },
    onlineUsers: 0,
    connections: 0,
    sessions: row.sessions,
    notes: row.notes,
    notebooks: row.notebooks,
    images: row.images,
    bookmarks: row.bookmarks,
    musicTracks: row.musicTracks,
    notifications: row.notifications,
    tasksRunning: row.tasksRunning,
    tasksQueued: row.tasksQueued,
  };
}

async function diskUsage(): Promise<Overview['disk']> {
  try {
    const info = await statfs(env.dataDir);
    const total = Number(info.blocks) * Number(info.bsize);
    const free = Number(info.bavail) * Number(info.bsize);
    const used = total - free;
    return {
      path: env.dataDir,
      total,
      free,
      used,
      usage: total > 0 ? used / total : 0,
    };
  } catch {
    return null;
  }
}

async function collect(): Promise<Overview> {
  const [dbSize, walSize, disk] = await Promise.all([
    fileSize(databaseFile()),
    fileSize(`${databaseFile()}-wal`),
    diskUsage(),
  ]);

  const cpuList = cpus();
  const resources = resourceSnapshot();
  const totalMem = resources?.totalMem ?? totalmem();
  const available = resources?.availableMem ?? freemem();
  const usedMem = Math.max(0, totalMem - available);
  const swapTotal = resources?.swapTotal ?? 0;
  const swapFree = resources?.swapFree ?? 0;
  const swapUsed = Math.max(0, swapTotal - swapFree);
  const processMemory = process.memoryUsage();
  const interfaces = resources?.interfaces ?? [];

  const pageCount = stmt<[], { page_count: number }>('PRAGMA page_count').get()?.page_count ?? 0;
  const pageSize = stmt<[], { page_size: number }>('PRAGMA page_size').get()?.page_size ?? 0;
  const freePages =
    stmt<[], { freelist_count: number }>('PRAGMA freelist_count').get()?.freelist_count ?? 0;

  const app = counts();
  app.onlineUsers = onlineUserIds().length;
  app.connections = onlineCount();

  return {
    generatedAt: Date.now(),
    server: {
      hostname: hostname(),
      platform: platform(),
      distro: platform(),
      release: release(),
      kernel: version(),
      arch: arch(),
      node: process.version,
      version: process.env.npm_package_version ?? '1.0.0',
      env: env.nodeEnv,
      pid: process.pid,
      uptime: Math.round(process.uptime()),
      startedAt: Date.now() - Math.round(process.uptime() * 1000),
      dataDir: env.dataDir,
    },
    cpu: {
      model: cpuList[0]?.model?.trim() || 'CPU',
      cores: cpuList.length,
      usage: resources?.cpuUsage ?? 0,
      load: loadavg(),
    },
    memory: {
      total: totalMem,
      free: available,
      used: usedMem,
      usage: totalMem > 0 ? usedMem / totalMem : 0,
      swapTotal,
      swapUsed,
      swapFree,
      swapUsage: swapTotal > 0 ? swapUsed / swapTotal : 0,
      process: {
        rss: processMemory.rss,
        heapUsed: processMemory.heapUsed,
        heapTotal: processMemory.heapTotal,
        external: processMemory.external,
        arrayBuffers: processMemory.arrayBuffers,
      },
    },
    disk,
    network: {
      rxSec: interfaces.reduce((sum, item) => sum + item.rxSec, 0),
      txSec: interfaces.reduce((sum, item) => sum + item.txSec, 0),
      interfaces,
    },
    database: {
      fileSize: dbSize,
      walSize,
      pageCount,
      pageSize,
      freePages,
    },
    app,
    requests: requestSnapshot(),
    series: metricSeries(),
    logs: logStats(),
  };
}

export async function overview(): Promise<Overview> {
  if (cache && Date.now() - cache.at < CACHE_MS) return cache.value;
  const value = await collect();
  cache = { at: Date.now(), value };
  return value;
}
