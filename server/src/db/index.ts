import { logger } from '../utils/logger.js';
import { migrate } from './migrate.js';
import { ensureInitialUser } from './seed.js';

let initializing: Promise<void> | null = null;

/**
 * 幂等初始化：迁移 + 初始管理员。
 * 用 Promise 缓存避免并发调用重复执行（测试里会多次 createApp）。
 */
export function initDatabase(): Promise<void> {
  if (!initializing) {
    initializing = (async () => {
      migrate();
      await ensureInitialUser();
      logger.debug('数据库初始化完成');
    })();
  }
  return initializing;
}
