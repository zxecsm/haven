import { reminderRepo } from '../../db/repos/reminder.repo.js';
import { logger } from '../../utils/logger.js';
import { nowMs } from '../../utils/time.js';
import { notificationService } from '../notifications/service.js';

const TICK_MS = 30_000;
const BATCH_SIZE = 100;
/** 服务停机太久时，超过这个时间的提醒只标记已处理，不再补发 */
const STALE_MS = 24 * 60 * 60 * 1000;

let timer: ReturnType<typeof setInterval> | null = null;
let firstTimer: ReturnType<typeof setTimeout> | null = null;

function dueBody(row: { note: string }): string {
  return row.note || '待办已到期';
}

/**
 * 把到点的待办写成通知。
 * - 先 claim 再发，服务重启或多进程时也不会重复；
 * - 通知写入数据库，离线时会留在通知中心；
 * - notificationService.push 会同步走现有 WebSocket 和外部转发。
 */
export function processDueReminders(now = nowMs()): number {
  // 先把长时间停机积压的旧提醒一次性标记掉，不占用正常批次
  reminderRepo.markStaleNotified(now - STALE_MS, now);

  let sent = 0;
  for (let batch = 0; batch < 20; batch += 1) {
    const rows = reminderRepo.listDue(now, BATCH_SIZE);
    if (rows.length === 0) break;

    for (const row of rows) {
      if (!reminderRepo.claimNotification(row.id, now)) continue;

      const target = row.due_at ?? row.remind_at ?? now;
      if (now - target > STALE_MS) continue;

      try {
        notificationService.push({
          userId: row.user_id,
          kind: 'reminder',
          title: row.title,
          body: dueBody(row),
          app: 'reminders',
          payload: {
            reminderId: row.id,
            dueAt: row.due_at,
            remindAt: row.remind_at,
          },
          refType: 'reminder',
          refId: row.id,
          dedupeKey: `reminder:${row.id}:${row.due_at ?? row.remind_at ?? 0}`,
        });
        sent += 1;
      } catch (error) {
        // 推送失败时释放抢占，下一轮调度还能重试
        reminderRepo.releaseNotification(row.id, now);
        logger.error({ err: error, reminderId: row.id }, '待办通知发送失败');
      }
    }

    if (rows.length < BATCH_SIZE) break;
  }

  return sent;
}

export function initReminderScheduler(): void {
  if (timer) return;

  const first = setTimeout(() => {
    try {
      processDueReminders();
    } catch (error) {
      logger.error({ err: error }, '待办调度器启动检查失败');
    }
  }, 1_000);
  first.unref();
  firstTimer = first;

  timer = setInterval(() => {
    try {
      processDueReminders();
    } catch (error) {
      logger.error({ err: error }, '待办调度器执行失败');
    }
  }, TICK_MS);
  timer.unref();
}

export function stopReminderScheduler(): void {
  if (firstTimer) {
    clearTimeout(firstTimer);
    firstTimer = null;
  }
  if (!timer) return;
  clearInterval(timer);
  timer = null;
}
