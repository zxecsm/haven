import { createServer } from 'node:http';
import { networkInterfaces } from 'node:os';

import { createApp } from './app.js';
import { purgeExpiredSessions } from './auth/session.js';
import { getConfig } from './config/index.js';
import { env } from './config/env.js';
import { closeDatabase } from './db/client.js';
import { cleanupLogs } from './modules/admin/logs.service.js';
import { startMetricsSampler, stopMetricsSampler } from './modules/admin/metrics.js';
import { startResourceSampler, stopResourceSampler } from './modules/admin/resources.js';
import { cleanupAllStaleUploads } from './modules/uploads/service.js';
import { cleanupOrphanRefs } from './modules/library/service.js';
import { cancelPendingForwards } from './modules/notifications/forward.js';
import { shutdownTasks, type TaskContext } from './modules/tasks/service.js';
import { sweepClearedMessages } from './modules/chat/service.js';
import { initPresenceNotifications } from './modules/presence/service.js';
import { initReminderScheduler, stopReminderScheduler } from './modules/reminders/scheduler.js';
import { closeAllSftpSessions } from './modules/ssh/sftp.js';
import { cleanupRevokedShares } from './modules/shares/service.js';
import { cleanupFriendRequests } from './modules/chat/friends.js';
import { attachRealtime, closeRealtime, onlineCount, publish } from './realtime/hub.js';
import { TOPICS } from './realtime/protocol.js';
import { attachTerminal, closeTerminal } from './realtime/terminal.js';
import { registerRestartHandler } from './runtime/restart.js';
import { buildStartupSummary } from './utils/console.js';
import { flushLogger, logger } from './utils/logger.js';
import { watchWebBuild } from './web/build.js';

// 让 ps / docker top 显示为 haven，而不是 node
process.title = 'haven';

logger.level = getConfig().runtime.logLevel;

const app = await createApp();

const server = createServer(app);
attachRealtime(server);
attachTerminal(server);

// 检测前端构建变化：静态文件热替换（不重启进程）时，通知在线客户端刷新页面
const stopBuildWatch = watchWebBuild((build) => {
  logger.info({ buildId: build.id }, '前端构建已更新，通知在线客户端刷新');
  publish(TOPICS.app, { buildId: build.id });
});

initPresenceNotifications();
initReminderScheduler();
startMetricsSampler();
startResourceSampler();
cleanupLogs();

const cleanupIntervals: NodeJS.Timeout[] = [];
function registerCleanupInterval(timer: NodeJS.Timeout): void {
  cleanupIntervals.push(timer);
}

// 每小时清理一次过期会话，避免 session 表无限增长
const sessionCleanup = setInterval(
  () => {
    const removed = purgeExpiredSessions();
    if (removed > 0) logger.info({ removed }, '已清理过期会话');
  },
  60 * 60 * 1000,
);
sessionCleanup.unref();
registerCleanupInterval(sessionCleanup);

// 日志每天清理一次，保留 14 天
const logCleanup = setInterval(
  () => {
    try {
      cleanupLogs();
    } catch (error) {
      logger.warn({ err: error }, '清理日志失败');
    }
  },
  24 * 60 * 60 * 1000,
);
logCleanup.unref();
registerCleanupInterval(logCleanup);

/** 删除上月及更早的已撤销分享，避免 share 表无限增长 */
function cleanupRevokedShareRows(): void {
  try {
    const removed = cleanupRevokedShares();
    if (removed > 0) logger.info({ removed }, '已清理历史撤销分享');
  } catch (error) {
    logger.warn({ err: error }, '清理历史撤销分享失败');
  }
}

cleanupRevokedShareRows();
const shareCleanup = setInterval(cleanupRevokedShareRows, 24 * 60 * 60 * 1000);
shareCleanup.unref();
registerCleanupInterval(shareCleanup);

/** 过期未处理的好友申请静默取消，并清理保留期满的历史申请，避免 friend_request 表无限增长 */
function cleanupStaleFriendRequests(): void {
  try {
    const result = cleanupFriendRequests();
    if (result.expired > 0 || result.removed > 0) {
      logger.info(result, '已清理过期的好友申请');
    }
  } catch (error) {
    logger.warn({ err: error }, '清理好友申请失败');
  }
}

cleanupStaleFriendRequests();
const friendRequestCleanup = setInterval(cleanupStaleFriendRequests, 24 * 60 * 60 * 1000);
friendRequestCleanup.unref();
registerCleanupInterval(friendRequestCleanup);

/**
 * 定时清理文件库失效引用：只删数据库里的 library_ref 行，不删除任何 blob 文件。
 * 文件库的物理文件仅在超级管理员手动清理时移入临时目录，避免自动删除后无法秒传恢复。
 */
function cleanupLibraryRefs(): void {
  const context: TaskContext = {
    signal: new AbortController().signal,
    set: () => undefined,
    add: () => undefined,
  };
  try {
    const result = cleanupOrphanRefs(context);
    if (result.removedRefs > 0) {
      logger.info({ removedRefs: result.removedRefs }, '已清理文件库失效引用');
    }
  } catch (error) {
    logger.warn({ err: error }, '清理文件库失效引用失败');
  }
}

cleanupLibraryRefs();
const libraryRefCleanup = setInterval(cleanupLibraryRefs, 60 * 60 * 1000);
libraryRefCleanup.unref();
registerCleanupInterval(libraryRefCleanup);

/** 清理所有用户 7 天前未完成上传留下的 .part/.json/.hash */
async function cleanupUploadTempFiles(): Promise<void> {
  const uploads = await cleanupAllStaleUploads();
  if (uploads > 0) {
    logger.info({ uploads }, '清理过期上传分片');
  }
}

/** 回收所有成员都已清空的聊天消息及不再被引用的附件 */
async function cleanupClearedChatMessages(): Promise<void> {
  try {
    const result = await sweepClearedMessages();
    if (result.removedMessages > 0 || result.attachments > 0) {
      logger.info(
        {
          removedMessages: result.removedMessages,
          conversations: result.conversations,
          attachments: result.attachments,
        },
        '已回收全员清空的聊天消息',
      );
    }
  } catch (error) {
    logger.warn({ err: error }, '回收全员清空的聊天消息失败');
  }
}

void cleanupClearedChatMessages();
const clearedChatCleanup = setInterval(
  () => void cleanupClearedChatMessages(),
  24 * 60 * 60 * 1000,
);
clearedChatCleanup.unref();
registerCleanupInterval(clearedChatCleanup);

void cleanupUploadTempFiles().catch((error) => {
  logger.warn({ err: error }, '清理过期上传分片失败');
});
const uploadTempCleanup = setInterval(
  () => {
    void cleanupUploadTempFiles().catch((error) => {
      logger.warn({ err: error }, '清理过期上传分片失败');
    });
  },
  24 * 60 * 60 * 1000,
);
uploadTempCleanup.unref();
registerCleanupInterval(uploadTempCleanup);

function accessList(port: number): string[] {
  const list = [`http://localhost:${port}`, `http://127.0.0.1:${port}`];
  for (const [name, entries] of Object.entries(networkInterfaces())) {
    for (const entry of entries ?? []) {
      if (entry.internal) continue;
      // fe80:: 链路本地地址浏览器必须带 zone id 才能访问，直接略过
      if (entry.family === 'IPv6' && /^fe80:/i.test(entry.address)) continue;
      const host = entry.family === 'IPv6' ? `[${entry.address}]` : entry.address;
      list.push(`http://${host}:${port}  (${name})`);
    }
  }
  return [...new Set(list)];
}

server.listen(env.port, env.host, () => {
  process.stdout.write(
    buildStartupSummary('后端已启动', [
      '访问地址',
      ...accessList(env.port).map((url) => `  ${url}`),
      '数据目录',
      `  ${env.dataDir}`,
    ]),
  );
});

server.on('error', (error) => {
  logger.error({ err: error }, 'HTTP 服务启动失败');
  process.exit(1);
});

let shuttingDown = false;

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, ms);
    timer.unref();
  });
}

async function shutdown(signal: string, exitCode = 0): Promise<void> {
  if (shuttingDown) return;
  shuttingDown = true;

  logger.info({ signal, online: onlineCount() }, '正在关闭服务');
  for (const timer of cleanupIntervals) clearInterval(timer);
  cancelPendingForwards();
  stopBuildWatch();
  stopReminderScheduler();
  stopMetricsSampler();
  stopResourceSampler();
  const force = setTimeout(() => {
    logger.error('关闭超时，强制退出');
    process.exit(1);
  }, 8000);
  force.unref();

  // 先停止接收新连接，再关闭现有长连接
  const serverClosed = new Promise<void>((resolve) => server.close(() => resolve()));
  server.closeIdleConnections();
  let failed = false;
  try {
    await Promise.all([closeRealtime('shutdown'), closeTerminal('shutdown')]);
    closeAllSftpSessions();
    const tasksStopped = await shutdownTasks(3000);
    if (!tasksStopped) logger.warn('部分后台任务未能在超时前停止');

    const httpStopped = await Promise.race([
      serverClosed.then(() => true),
      delay(2000).then(() => false),
    ]);
    if (!httpStopped) {
      server.closeAllConnections();
      await Promise.race([serverClosed, delay(500)]);
    }
    closeDatabase();
  } catch (error) {
    failed = true;
    logger.error({ err: error }, '关闭过程中出错');
  }

  clearTimeout(force);
  await flushLogger();
  process.exit(failed ? 1 : exitCode);
}

process.on('SIGINT', () => void shutdown('SIGINT'));
process.on('SIGTERM', () => void shutdown('SIGTERM'));

registerRestartHandler(() => {
  // 给 HTTP 响应留出时间，再由进程管理器重新拉起
  setTimeout(() => void shutdown('restart'), 800);
});

process.on('unhandledRejection', (reason) => {
  logger.error({ err: reason }, '未处理的 Promise 拒绝');
});

process.on('uncaughtException', (error) => {
  logger.fatal({ err: error }, '未捕获异常，退出');
  void shutdown('uncaughtException', 1);
});
