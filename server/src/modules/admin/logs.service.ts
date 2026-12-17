import {
  closeSync,
  existsSync,
  fstatSync,
  openSync,
  readdirSync,
  readFileSync,
  readSync,
  statSync,
  unlinkSync,
} from 'node:fs';
import { basename, join } from 'node:path';

import { appPath } from '../../config/paths.js';
import { getConfig } from '../../config/index.js';

const MAX_STATS_BYTES = 16 * 1024 * 1024;
const LIVE_TAIL_BYTES = 512 * 1024;
const INITIAL_TAIL_BYTES = 1024 * 1024;

export interface LogEntry {
  id: string;
  time: number;
  level: string;
  msg: string;
  requestId?: string;
  userId?: string;
  device?: string;
  userAgent?: string;
  method?: string;
  url?: string;
  status?: number;
  durationMs?: number;
  data: Record<string, unknown>;
}

export interface LogQuery {
  after?: number;
  before?: number;
  levels?: string[];
  q?: string;
  limit: number;
}

export interface LogResult {
  items: LogEntry[];
  hasMore: boolean;
  nextBefore: number | null;
}

export interface LogStats {
  files: number;
  size: number;
  errors1h: number;
  errors24h: number;
}

const LEVEL_NAMES: Record<number, string> = {
  10: 'trace',
  20: 'debug',
  30: 'info',
  40: 'warn',
  50: 'error',
  60: 'fatal',
};

/** pino-http 的默认消息没有信息量，前端会另外展示请求行 */
const REQUEST_MESSAGES = new Set(['request completed', 'request errored', 'request aborted']);

/** 这些字段已经提升为 LogEntry 的顶层字段，或者属于纯噪音，不再放进 data */
const IGNORED_DATA_KEYS = new Set([
  'level',
  'time',
  'pid',
  'hostname',
  'app',
  'msg',
  'req',
  'res',
  'err',
  'responseTime',
  'requestId',
  'userId',
  'device',
  'userAgent',
  'method',
  'url',
  'status',
  'durationMs',
]);

function compactError(value: unknown): Record<string, unknown> | undefined {
  if (value === undefined || value === null) return undefined;
  if (typeof value === 'string') return { message: value };
  if (typeof value !== 'object') return { message: String(value) };

  const err = value as Record<string, unknown>;
  const compact: Record<string, unknown> = {};
  const type =
    typeof err.type === 'string' ? err.type : typeof err.name === 'string' ? err.name : undefined;
  if (type) compact.type = type;
  if (typeof err.message === 'string' && err.message) compact.message = err.message;
  if (typeof err.code === 'string' || typeof err.code === 'number') compact.code = err.code;
  if (typeof err.stack === 'string' && err.stack) compact.stack = err.stack;
  return Object.keys(compact).length > 0 ? compact : undefined;
}

function compactRecord(value: unknown): Record<string, unknown> | undefined {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return undefined;
  const entries = Object.entries(value as Record<string, unknown>);
  return entries.length > 0 ? Object.fromEntries(entries) : undefined;
}

function logDir(): string {
  return appPath('logs');
}

function logFiles(): Array<{ path: string; size: number; mtime: number }> {
  const dir = logDir();
  if (!existsSync(dir)) return [];

  return readdirSync(dir, { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith('.log'))
    .map((entry) => {
      const path = join(dir, entry.name);
      const info = statSync(path);
      return { path, size: info.size, mtime: info.mtimeMs };
    })
    .sort((a, b) => b.mtime - a.mtime);
}

function readTail(path: string, bytes: number): string {
  const fd = openSync(path, 'r');
  try {
    const size = fstatSync(fd).size;
    const length = Math.min(bytes, size);
    if (length <= 0) return '';
    const buffer = Buffer.allocUnsafe(length);
    readSync(fd, buffer, 0, length, size - length);
    const text = buffer.toString('utf8');
    return size > length ? text.slice(text.indexOf('\n') + 1) : text;
  } finally {
    closeSync(fd);
  }
}

function normalize(line: string, file: string, lineNumber: number): LogEntry | null {
  let raw: Record<string, unknown>;
  try {
    raw = JSON.parse(line) as Record<string, unknown>;
  } catch {
    return null;
  }

  const time = Number(raw.time ?? 0);
  if (!time) return null;

  const req = raw.req as Record<string, unknown> | undefined;
  const res = raw.res as Record<string, unknown> | undefined;
  const error = compactError(raw.err);

  const data: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(raw)) {
    if (IGNORED_DATA_KEYS.has(key) || value === undefined) continue;
    data[key] = value;
  }

  const query = compactRecord(req?.query);
  if (query) data.query = query;
  const params = compactRecord(req?.params);
  if (params) data.params = params;
  const ip =
    typeof req?.ip === 'string'
      ? req.ip
      : typeof req?.remoteAddress === 'string'
        ? req.remoteAddress
        : undefined;
  if (ip) data.ip = ip;
  if (error) data.err = error;

  const rawMessage = typeof raw.msg === 'string' ? raw.msg : '';
  const errorMessage = typeof error?.message === 'string' ? error.message : '';
  const msg = REQUEST_MESSAGES.has(rawMessage) ? errorMessage : rawMessage || errorMessage || '';

  return {
    id: `${basename(file)}:${lineNumber}:${time}`,
    time,
    level: LEVEL_NAMES[Number(raw.level)] ?? 'info',
    msg,
    requestId:
      typeof raw.requestId === 'string'
        ? raw.requestId
        : typeof req?.id === 'string'
          ? req.id
          : undefined,
    userId: typeof raw.userId === 'string' ? raw.userId : undefined,
    device: typeof raw.device === 'string' ? raw.device : undefined,
    userAgent: typeof raw.userAgent === 'string' ? raw.userAgent : undefined,
    method: typeof req?.method === 'string' ? req.method : undefined,
    url: typeof req?.url === 'string' ? req.url : undefined,
    status: typeof res?.statusCode === 'number' ? res.statusCode : undefined,
    durationMs: typeof raw.responseTime === 'number' ? raw.responseTime : undefined,
    data,
  };
}

function parseText(text: string, file: string, offset = 0): LogEntry[] {
  const entries: LogEntry[] = [];
  const lines = text.split('\n');
  lines.forEach((line, index) => {
    if (!line.trim()) return;
    const entry = normalize(line, file, offset + index);
    if (entry) entries.push(entry);
  });
  return entries;
}

function matches(entry: LogEntry, query: LogQuery): boolean {
  if (query.after !== undefined && entry.time <= query.after) return false;
  if (query.before !== undefined && entry.time >= query.before) return false;
  if (query.levels?.length && !query.levels.includes(entry.level)) return false;
  if (query.q) {
    const haystack = [
      entry.msg,
      entry.level,
      entry.method,
      entry.url,
      entry.requestId,
      entry.userId,
      entry.device,
      entry.userAgent,
      entry.status !== undefined ? String(entry.status) : '',
      entry.durationMs !== undefined ? String(entry.durationMs) : '',
      JSON.stringify(entry.data),
    ]
      .filter(Boolean)
      .join(' ');
    if (!haystack.toLowerCase().includes(query.q.toLowerCase())) return false;
  }
  return true;
}

function filterEntries(entries: LogEntry[], query: LogQuery): LogEntry[] {
  return entries.filter((entry) => matches(entry, query));
}

export function queryLogs(query: LogQuery): LogResult {
  const files = logFiles();
  if (files.length === 0) return { items: [], hasMore: false, nextBefore: null };

  const live = query.after !== undefined;
  const entries: LogEntry[] = [];
  let hasMore = false;
  let scanned = 0;

  for (const file of files) {
    if (entries.length >= query.limit + 1) break;

    const tailOnly = live || query.before === undefined;
    const text = tailOnly
      ? readTail(file.path, live ? LIVE_TAIL_BYTES : INITIAL_TAIL_BYTES)
      : readFileSync(file.path, 'utf8');
    scanned += text.length;
    entries.push(...parseText(text, file.path));

    if (tailOnly && file.size > (live ? LIVE_TAIL_BYTES : INITIAL_TAIL_BYTES)) {
      hasMore = true;
    }
    if (!live && !query.before && scanned >= INITIAL_TAIL_BYTES) {
      hasMore = true;
      break;
    }
    if (scanned >= MAX_STATS_BYTES) {
      hasMore = true;
      break;
    }
  }

  const filtered = filterEntries(entries, query)
    .sort((a, b) => b.time - a.time)
    .slice(0, query.limit + 1);

  const items = filtered.slice(0, query.limit);
  let nextBefore = items.length > 0 ? (items[items.length - 1]?.time ?? null) : null;
  let hasMoreResult = filtered.length > query.limit || hasMore;
  // 尾部窗口没有命中但文件被截断时，用扫描到的最早时间作为游标，允许继续向前翻页
  if (hasMoreResult && nextBefore === null) {
    const oldest = entries.reduce<number | null>(
      (min, entry) => (min === null || entry.time < min ? entry.time : min),
      null,
    );
    if (oldest !== null) nextBefore = oldest;
    else hasMoreResult = false;
  }
  return {
    items,
    hasMore: hasMoreResult,
    nextBefore,
  };
}

let statsCache: { at: number; value: LogStats } | null = null;

export function logStats(): LogStats {
  if (statsCache && Date.now() - statsCache.at < 30_000) return statsCache.value;

  const now = Date.now();
  const files = logFiles();
  const size = files.reduce((sum, file) => sum + file.size, 0);
  let scanned = 0;
  let errors1h = 0;
  let errors24h = 0;

  for (const file of files) {
    if (now - file.mtime > 24 * 60 * 60 * 1000) continue;
    if (scanned >= MAX_STATS_BYTES) break;
    const text = readFileSync(file.path, 'utf8');
    scanned += text.length;
    for (const entry of parseText(text, file.path)) {
      if (entry.level !== 'error' && entry.level !== 'fatal') continue;
      if (entry.time >= now - 24 * 60 * 60 * 1000) errors24h += 1;
      if (entry.time >= now - 60 * 60 * 1000) errors1h += 1;
    }
  }

  const value = { files: files.length, size, errors1h, errors24h };
  statsCache = { at: now, value };
  return value;
}

/** 每天清理超过配置天数的日志文件 */
export function cleanupLogs(): void {
  const cutoff = Date.now() - getConfig().logs.retentionDays * 24 * 60 * 60 * 1000;
  for (const file of logFiles()) {
    if (file.mtime < cutoff) unlinkSync(file.path);
  }
}
