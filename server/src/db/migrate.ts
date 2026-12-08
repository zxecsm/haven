import { createHash } from 'node:crypto';

import { db } from './client.js';
import { nowMs } from '../utils/time.js';
import { migrations } from './migrations/index.js';

interface AppliedRow {
  version: number;
  name: string;
  checksum: string;
}

function checksum(sql: string): string {
  return createHash('sha256').update(sql).digest('hex');
}

/**
 * 启动时按序执行迁移；checksum 不一致直接拒绝启动，
 * 防止有人手改了已执行过的 SQL 导致环境之间 schema 漂移。
 */
export function migrate(): void {
  db.exec(`
    CREATE TABLE IF NOT EXISTS schema_version (
      version   INTEGER PRIMARY KEY,
      name      TEXT    NOT NULL,
      checksum  TEXT    NOT NULL,
      applied_at INTEGER NOT NULL
    );
  `);

  const applied = new Map<number, AppliedRow>();
  const rows = db
    .prepare('SELECT version, name, checksum FROM schema_version')
    .all() as AppliedRow[];
  for (const row of rows) applied.set(row.version, row);

  const pending = migrations
    .filter((migration) => !applied.has(migration.version))
    .sort((a, b) => a.version - b.version);

  for (const migration of pending) {
    const sum = checksum(migration.sql);
    const run = db.transaction(() => {
      db.exec(migration.sql);
      db.prepare(
        'INSERT INTO schema_version (version, name, checksum, applied_at) VALUES (?, ?, ?, ?)',
      ).run(migration.version, migration.name, sum, nowMs());
    });

    run();
    // eslint-disable-next-line no-console
    console.log(`[db] applied migration ${migration.version} - ${migration.name}`);
  }

  for (const row of rows) {
    const known = migrations.find((migration) => migration.version === row.version);
    if (known && checksum(known.sql) !== row.checksum) {
      throw new Error(
        `迁移 ${row.version} (${row.name}) 的 SQL 已被修改。请新增迁移而不是修改历史迁移。`,
      );
    }
  }
}
