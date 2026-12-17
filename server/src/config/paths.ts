import { mkdirSync } from 'node:fs';
import { join } from 'node:path';

import { env } from './env.js';

export const CONFIG_DIR_NAME = '.h_config';
export const TRASH_DIR_NAME = '.h_trash';

export function appConfigDir(): string {
  return join(env.dataDir, CONFIG_DIR_NAME);
}

export function appPath(...parts: string[]): string {
  return join(appConfigDir(), ...parts);
}

export function appConfigFile(): string {
  return appPath('config.json');
}

export function databaseFile(): string {
  return appPath('db', 'haven.db');
}

/** 成员和管理员的文件根目录（仅超级管理员直接使用挂载目录） */
export function memberFilesRoot(userId: string): string {
  return appPath('userFiles', userId);
}

/** 启动时确保配置目录存在 */
export function ensureConfigDir(): void {
  mkdirSync(appConfigDir(), { recursive: true });
}
