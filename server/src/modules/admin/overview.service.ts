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
import { resourceSnapshot } from './resources.js';
import { logStats } from './logs.service.js';
import { reclaimableStats } from '../library/service.js';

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
  process: {
    cpu: number;
    rss: number;
    heapUsed: number;
    heapTotal: number;
    external: number;
    arrayBuffers: number;
  };
  host: {
    cpu: { model: string; cores: number; usage: number; load: number[] };
    memory: {
      total: number;
      free: number;
      used: number;
      usage: number;
      swapTotal: number;
      swapUsed: number;
      swapFree: number;
      swapUsage: number;
    };
  };
  disk: { path: string; total: number; free: number; used: number; usage: number } | null;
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
    notesTrashed: number;
    notebooks: number;
    images: number;
    imagesTrashed: number;
    bookmarks: number;
    bookmarkGroups: number;
    bookmarksTrashed: number;
    musicTracks: number;
    musicPlaylists: number;
    musicTracksTrashed: number;
    musicPlaylistsTrashed: number;
    wallpapers: number;
    wallpapersTrashed: number;
    shares: number;
    remindersPending: number;
    remindersCompleted: number;
    notifications: number;
    tasksRunning: number;
    tasksQueued: number;
    tasksDone: number;
    tasksFailed: number;
    libraryBlobs: number;
    libraryBytes: number;
    libraryReclaimableBlobs: number;
    libraryReclaimableBytes: number;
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

let appCache: { at: number; value: Overview['app'] } | null = null;
const APP_CACHE_MS = 30_000;

function counts(): Overview['app'] {
  if (appCache && Date.now() - appCache.at < APP_CACHE_MS) {
    return { ...appCache.value, users: { ...appCache.value.users } };
  }

  const row = stmt<
    [],
    {
      users: number;
      activeUsers: number;
      disabledUsers: number;
      admins: number;
      sessions: number;
      notes: number;
      notesTrashed: number;
      notebooks: number;
      images: number;
      imagesTrashed: number;
      bookmarks: number;
      bookmarkGroups: number;
      bookmarksTrashed: number;
      musicTracks: number;
      musicPlaylists: number;
      musicTracksTrashed: number;
      musicPlaylistsTrashed: number;
      wallpapers: number;
      wallpapersTrashed: number;
      shares: number;
      remindersPending: number;
      remindersCompleted: number;
      notifications: number;
      tasksRunning: number;
      tasksQueued: number;
      tasksDone: number;
      tasksFailed: number;
      libraryBlobs: number;
      libraryBytes: number;
    }
  >(
    `SELECT
         (SELECT COUNT(*) FROM user) AS users,
         (SELECT COUNT(*) FROM user WHERE status = 'active') AS activeUsers,
         (SELECT COUNT(*) FROM user WHERE status = 'disabled') AS disabledUsers,
         (SELECT COUNT(*) FROM user WHERE role = 'admin' OR is_superadmin = 1) AS admins,
         (SELECT COUNT(*) FROM session) AS sessions,
         (SELECT COUNT(*) FROM note WHERE status = 'active') AS notes,
         (SELECT COUNT(*) FROM note WHERE status = 'trashed') AS notesTrashed,
         (SELECT COUNT(*) FROM notebook WHERE deleted_at IS NULL) AS notebooks,
         (SELECT COUNT(*) FROM image_host WHERE deleted_at IS NULL) AS images,
         (SELECT COUNT(*) FROM image_host WHERE deleted_at IS NOT NULL) AS imagesTrashed,
         (SELECT COUNT(*) FROM bookmark WHERE deleted_at IS NULL) AS bookmarks,
         (SELECT COUNT(*) FROM bmk_group) AS bookmarkGroups,
         (SELECT COUNT(*) FROM bookmark WHERE deleted_at IS NOT NULL) AS bookmarksTrashed,
         (SELECT COUNT(*) FROM music_track WHERE deleted_at IS NULL) AS musicTracks,
         (SELECT COUNT(*) FROM music_playlist WHERE deleted_at IS NULL) AS musicPlaylists,
         (SELECT COUNT(*) FROM music_track WHERE deleted_at IS NOT NULL) AS musicTracksTrashed,
         (SELECT COUNT(*) FROM music_playlist WHERE deleted_at IS NOT NULL) AS musicPlaylistsTrashed,
         (SELECT COUNT(*) FROM wallpaper WHERE deleted_at IS NULL) AS wallpapers,
         (SELECT COUNT(*) FROM wallpaper WHERE deleted_at IS NOT NULL) AS wallpapersTrashed,
         (SELECT COUNT(*) FROM share WHERE revoked_at IS NULL) AS shares,
         (SELECT COUNT(*) FROM reminder WHERE done_at IS NULL) AS remindersPending,
         (SELECT COUNT(*) FROM reminder WHERE done_at IS NOT NULL) AS remindersCompleted,
         (SELECT COUNT(*) FROM notification) AS notifications,
         (SELECT COUNT(*) FROM task WHERE status = 'running') AS tasksRunning,
         (SELECT COUNT(*) FROM task WHERE status = 'queued') AS tasksQueued,
         (SELECT COUNT(*) FROM task WHERE status = 'done') AS tasksDone,
         (SELECT COUNT(*) FROM task WHERE status IN ('error', 'cancelled', 'interrupted')) AS tasksFailed,
         (SELECT COUNT(*) FROM library_blob) AS libraryBlobs,
         (SELECT COALESCE(SUM(size), 0) FROM library_blob) AS libraryBytes`,
  ).get();

  if (!row) throw new Error('概览统计查询失败');
  const reclaimable = reclaimableStats();

  const value: Overview['app'] = {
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
    notesTrashed: row.notesTrashed,
    notebooks: row.notebooks,
    images: row.images,
    imagesTrashed: row.imagesTrashed,
    bookmarks: row.bookmarks,
    bookmarkGroups: row.bookmarkGroups,
    bookmarksTrashed: row.bookmarksTrashed,
    musicTracks: row.musicTracks,
    musicPlaylists: row.musicPlaylists,
    musicTracksTrashed: row.musicTracksTrashed,
    musicPlaylistsTrashed: row.musicPlaylistsTrashed,
    wallpapers: row.wallpapers,
    wallpapersTrashed: row.wallpapersTrashed,
    shares: row.shares,
    remindersPending: row.remindersPending,
    remindersCompleted: row.remindersCompleted,
    notifications: row.notifications,
    tasksRunning: row.tasksRunning,
    tasksQueued: row.tasksQueued,
    tasksDone: row.tasksDone,
    tasksFailed: row.tasksFailed,
    libraryBlobs: row.libraryBlobs,
    libraryBytes: row.libraryBytes,
    libraryReclaimableBlobs: reclaimable.blobs,
    libraryReclaimableBytes: reclaimable.bytes,
  };
  appCache = { at: Date.now(), value };
  return { ...value, users: { ...value.users } };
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
  const resources = resourceSnapshot();
  const [dbSize, walSize, disk] = await Promise.all([
    fileSize(databaseFile()),
    fileSize(`${databaseFile()}-wal`),
    resources?.disk ?? diskUsage(),
  ]);

  const processMemory = process.memoryUsage();
  const series = metricSeries();
  const latest = series[series.length - 1];
  const processCpu = latest?.cpu ?? 0;
  const processRss = latest?.memory ?? processMemory.rss;
  const cpuList = cpus();
  const totalMem = resources?.totalMem ?? totalmem();
  const availableMem = resources?.availableMem ?? freemem();
  const usedMem = Math.max(0, totalMem - availableMem);
  const swapTotal = resources?.swapTotal ?? 0;
  const swapFree = resources?.swapFree ?? 0;
  const swapUsed = Math.max(0, swapTotal - swapFree);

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
    process: {
      cpu: processCpu,
      rss: processRss,
      heapUsed: processMemory.heapUsed,
      heapTotal: processMemory.heapTotal,
      external: processMemory.external,
      arrayBuffers: processMemory.arrayBuffers,
    },
    host: {
      cpu: {
        model: cpuList[0]?.model?.trim() || 'CPU',
        cores: cpuList.length,
        usage: resources?.cpuUsage ?? 0,
        load: loadavg(),
      },
      memory: {
        total: totalMem,
        free: availableMem,
        used: usedMem,
        usage: totalMem > 0 ? usedMem / totalMem : 0,
        swapTotal,
        swapFree,
        swapUsed,
        swapUsage: swapTotal > 0 ? swapUsed / swapTotal : 0,
      },
    },
    disk,
    database: {
      fileSize: dbSize,
      walSize,
      pageCount,
      pageSize,
      freePages,
    },
    app,
    requests: requestSnapshot(),
    series,
    logs: logStats(),
  };
}

export async function overview(): Promise<Overview> {
  if (cache && Date.now() - cache.at < CACHE_MS) return cache.value;
  const value = await collect();
  cache = { at: Date.now(), value };
  return value;
}
