import { env } from '../config/env.js';
import { AppError } from '../utils/errors.js';
import { logger } from '../utils/logger.js';

type RestartHandler = () => void;

const COOLDOWN_MS = 30_000;

let handler: RestartHandler | null = null;
let lastRequestAt = 0;

export function registerRestartHandler(fn: RestartHandler): void {
  handler = fn;
}

export function restartAvailable(): boolean {
  return env.allowRestart && handler !== null;
}

/** 触发进程退出，由 Docker / systemd / PM2 自动拉起 */
export function requestRestart(actorId: string): void {
  if (!restartAvailable()) {
    throw AppError.forbidden('当前部署未开启页面重启，请手动重启服务');
  }

  const now = Date.now();
  if (now - lastRequestAt < COOLDOWN_MS) {
    throw AppError.conflict('服务正在重启，请稍后再试');
  }
  lastRequestAt = now;

  logger.warn({ adminId: actorId }, '管理员请求重启服务');
  handler?.();
}
