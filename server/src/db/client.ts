import { mkdirSync, statSync } from 'node:fs';
import { dirname } from 'node:path';

import Database, { type Statement } from 'better-sqlite3';

import { appConfigDir, databaseFile } from '../config/paths.js';
import { logger } from '../utils/logger.js';

mkdirSync(appConfigDir(), { recursive: true });

const dbFile = databaseFile();
mkdirSync(dirname(dbFile), { recursive: true });

export const db = new Database(dbFile);

/**
 * SQLite 调优（单进程、读多写少的个人应用场景）：
 * - WAL：读写不互相阻塞，崩溃恢复更稳；
 * - busy_timeout：遇到写锁时等待而不是立刻报错；
 * - synchronous=NORMAL：WAL 下兼顾安全与写入速度，只可能丢最后几个事务；
 * - cache_size 负数表示 KiB，这里给 64MB 页缓存；
 * - mmap_size 让 SQLite 用内存映射读页，减少系统调用；
 * - temp_store=MEMORY：排序/临时表放内存，FTS 排序更快。
 */
db.pragma('journal_mode = WAL');
db.pragma('synchronous = NORMAL');
db.pragma('busy_timeout = 5000');
db.pragma('foreign_keys = ON');
db.pragma('cache_size = -64000');
db.pragma('mmap_size = 268435456');
db.pragma('temp_store = MEMORY');

logger.debug({ db: databaseFile }, 'sqlite 已连接');

/**
 * 预编译语句缓存。
 *
 * better-sqlite3 的 prepare 本身有开销，热点 SQL 复用同一个 Statement 能明显减少分配；
 * 同时把 prepare 推迟到首次使用，避免模块加载早于迁移执行（表还不存在）。
 */
const statementCache = new Map<string, Statement<never, unknown>>();

export function stmt<B extends unknown[] | Record<string, unknown> = unknown[], R = unknown>(
  sql: string,
): Statement<B, R> {
  const cached = statementCache.get(sql);
  if (cached) return cached as unknown as Statement<B, R>;

  const prepared = db.prepare<B, R>(sql);
  statementCache.set(sql, prepared as unknown as Statement<never, unknown>);
  return prepared;
}

/** 事务封装：所有多语句写操作都应该走这里 */
export function transaction<T>(fn: () => T): T {
  return db.transaction(fn)();
}

export function closeDatabase(): void {
  if (!db.open) return;
  // 关闭前让 SQLite 根据查询统计调整索引/统计信息
  try {
    db.pragma('optimize');
  } catch {
    // 忽略：只影响优化建议，不影响数据
  }
  statementCache.clear();
  db.close();
}

export interface VacuumResult {
  beforeBytes: number;
  afterBytes: number;
  freedBytes: number;
  durationMs: number;
}

function fileBytes(path: string): number {
  try {
    return statSync(path).size;
  } catch {
    return 0;
  }
}

/** 回收 SQLite 空闲页，返回数据库 + WAL 的实际大小变化 */
export function vacuumDatabase(): VacuumResult {
  const walFile = `${dbFile}-wal`;
  const beforeBytes = fileBytes(dbFile) + fileBytes(walFile);
  const started = Date.now();

  // 先尽量把 WAL 合并回主库，VACUUM 后再截断一次，避免文件看起来没变小
  try {
    db.pragma('wal_checkpoint(TRUNCATE)');
  } catch {
    // 有其它读连接时 checkpoint 可能失败，仍然可以执行 VACUUM
  }

  db.exec('VACUUM');
  try {
    db.pragma('optimize');
    db.pragma('wal_checkpoint(TRUNCATE)');
  } catch {
    // 优化失败不影响 VACUUM 的结果
  }

  const afterBytes = fileBytes(dbFile) + fileBytes(walFile);
  return {
    beforeBytes,
    afterBytes,
    freedBytes: Math.max(0, beforeBytes - afterBytes),
    durationMs: Date.now() - started,
  };
}
