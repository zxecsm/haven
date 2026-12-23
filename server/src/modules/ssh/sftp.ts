import { createRequire } from 'node:module';
import { posix } from 'node:path';

import type { Client, FileEntryWithStats, SFTPWrapper, Stats } from 'ssh2';

import { sessionDeadline } from '../../auth/session.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { logger } from '../../utils/logger.js';
import { sshService } from './service.js';

const { Client: SshClient } = createRequire(import.meta.url)('ssh2') as typeof import('ssh2');

const IDLE_TIMEOUT_MS = 30 * 60 * 1000;
const MAX_SESSIONS_PER_USER = 4;

interface SftpSession {
  id: string;
  userId: string;
  sessionId: string;
  hostId: string;
  client: Client;
  sftp: SFTPWrapper;
  timer: NodeJS.Timeout;
  expiryTimer: NodeJS.Timeout | null;
  closed: boolean;
}

const MAX_TIMER_DELAY_MS = 2_147_483_647;

const sessions = new Map<string, SftpSession>();
const userCount = new Map<string, number>();

function touch(session: SftpSession): void {
  if (session.closed) return;
  clearTimeout(session.timer);
  session.timer = setTimeout(() => closeSession(session.id), IDLE_TIMEOUT_MS);
  session.timer.unref();
}

function scheduleExpiry(session: SftpSession): void {
  if (session.expiryTimer) {
    clearTimeout(session.expiryTimer);
    session.expiryTimer = null;
  }
  if (session.closed) return;
  const deadline = sessionDeadline(session.sessionId);
  if (deadline === null) {
    cleanup(session);
    return;
  }
  const delay = Math.max(0, Math.min(deadline - Date.now(), MAX_TIMER_DELAY_MS));
  session.expiryTimer = setTimeout(() => {
    session.expiryTimer = null;
    scheduleExpiry(session);
  }, delay);
  session.expiryTimer.unref();
}

function cleanup(session: SftpSession): void {
  if (session.closed) return;
  session.closed = true;
  clearTimeout(session.timer);
  if (session.expiryTimer) {
    clearTimeout(session.expiryTimer);
    session.expiryTimer = null;
  }
  sessions.delete(session.id);
  const count = (userCount.get(session.userId) ?? 1) - 1;
  if (count <= 0) userCount.delete(session.userId);
  else userCount.set(session.userId, count);
  try {
    session.client.end();
    const timer = setTimeout(() => {
      try {
        session.client.destroy();
      } catch {
        // 连接已关闭
      }
    }, 500);
    timer.unref();
  } catch {
    // 忽略关闭异常
  }
}

export function closeSession(id: string): void {
  const session = sessions.get(id);
  if (!session) return;
  cleanup(session);
}

export async function createSftpSession(
  userId: string,
  hostId: string,
  sessionId: string,
): Promise<string> {
  // 同步预留会话名额，避免并发创建时都通过上限检查
  const current = userCount.get(userId) ?? 0;
  if (current >= MAX_SESSIONS_PER_USER) {
    throw AppError.badRequest('SFTP 会话过多，请先关闭旧文件管理器');
  }
  userCount.set(userId, current + 1);
  let reserved = true;
  const releaseSlot = () => {
    const count = (userCount.get(userId) ?? 1) - 1;
    if (count <= 0) userCount.delete(userId);
    else userCount.set(userId, count);
  };

  try {
    const config = await sshService.resolveConnectConfig(userId, hostId);
    // 解析配置期间会话可能已被吊销，建立 SSH 前重新确认
    if (sessionDeadline(sessionId) === null) {
      throw AppError.unauthorized('登录状态已失效，请重新登录');
    }
    const client = new SshClient();
    const id = ulid();

    let settled = false;
    let finish!: (error: Error | null, channel?: SFTPWrapper) => void;
    let sessionRef: SftpSession | null = null;
    // 持久 error 监听：连接阶段用于失败回调，建立后用于清理会话，绝不移除
    const onClientError = (error: Error) => {
      if (!settled) {
        finish(error);
      } else if (sessionRef) {
        logger.debug({ err: error, userId, hostId }, 'sftp client error');
        cleanup(sessionRef);
      }
    };

    const sftp = await new Promise<SFTPWrapper>((resolve, reject) => {
      const onReady = () => {
        client.sftp((error, channel) => {
          if (error) finish(error);
          else finish(null, channel);
        });
      };

      const timer = setTimeout(() => finish(new Error('SFTP 连接超时')), 12_000);
      timer.unref();

      finish = (error: Error | null, channel?: SFTPWrapper) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        client.removeListener('ready', onReady);
        if (error) {
          try {
            client.end();
          } catch {
            // 忽略关闭异常
          }
          reject(error);
        } else if (channel) {
          resolve(channel);
        }
      };

      client.on('error', onClientError);
      client.once('ready', onReady);

      try {
        client.connect(config);
      } catch (error) {
        finish(error as Error);
      }
    });

    const session: SftpSession = {
      id,
      userId,
      sessionId,
      hostId,
      client,
      sftp,
      timer: setTimeout(() => undefined, IDLE_TIMEOUT_MS),
      expiryTimer: null,
      closed: false,
    };
    sessionRef = session;
    reserved = false;
    sessions.set(id, session);
    touch(session);
    scheduleExpiry(session);

    sftp.on('close', () => cleanup(session));
    sftp.on('error', (error: Error) => {
      logger.debug({ err: error, userId, hostId }, 'sftp channel error');
      cleanup(session);
    });
    client.on('close', () => cleanup(session));

    return id;
  } catch (error) {
    if (reserved) releaseSlot();
    throw error;
  }
}

export function getSftpSession(userId: string, id: string): SftpSession {
  const session = sessions.get(id);
  if (!session || session.userId !== userId) throw AppError.notFound('SFTP 会话不存在或已过期');
  if (sessionDeadline(session.sessionId) === null) {
    cleanup(session);
    throw AppError.unauthorized('登录状态已失效，请重新登录');
  }
  touch(session);
  return session;
}

export function normalizePath(path: string): string {
  const value = (path || '/').trim();
  const normalized = posix.normalize(value.startsWith('/') ? value : `/${value}`);
  return normalized === '.' ? '/' : normalized;
}

export function joinPath(base: string, name: string): string {
  return normalizePath(posix.join(normalizePath(base), name));
}

export function sanitizeName(name: string): string {
  const value = name.trim();
  if (!value || value === '.' || value === '..' || /[/\\\0]/.test(value) || value.length > 255) {
    throw AppError.badRequest('名称不合法');
  }
  return value;
}

function call<T>(fn: (callback: (error: Error | undefined, value: T) => void) => void): Promise<T> {
  return new Promise((resolve, reject) => {
    fn((error, value) => (error ? reject(error) : resolve(value)));
  });
}

function callVoid(fn: (callback: (error?: Error | null) => void) => void): Promise<void> {
  return new Promise((resolve, reject) => {
    fn((error) => (error ? reject(error) : resolve()));
  });
}

export async function realpath(sftp: SFTPWrapper, path: string): Promise<string> {
  return call<string>((callback) => sftp.realpath(normalizePath(path), callback));
}

export async function statPath(sftp: SFTPWrapper, path: string): Promise<Stats> {
  return call<Stats>((callback) => sftp.stat(normalizePath(path), callback));
}

export async function lstatPath(sftp: SFTPWrapper, path: string): Promise<Stats> {
  return call<Stats>((callback) => sftp.lstat(normalizePath(path), callback));
}

function readlink(sftp: SFTPWrapper, path: string): Promise<string> {
  return call<string>((callback) => sftp.readlink(normalizePath(path), callback));
}

export interface RemoteFileItem {
  name: string;
  type: 'dir' | 'file';
  fileType: 'dir' | 'file' | 'symlink';
  size: number;
  mtime: number;
  mode: string;
  modeText: string;
  uid: number;
  gid: number;
  nlink: number;
  hardLink: boolean;
  linkTarget?: string;
  linkTargetType?: 'dir' | 'file' | 'unknown';
  linkBroken?: boolean;
}

function permissionText(mode: number): string {
  const bits = [
    [0o400, 'r'],
    [0o200, 'w'],
    [0o100, 'x'],
    [0o040, 'r'],
    [0o020, 'w'],
    [0o010, 'x'],
    [0o004, 'r'],
    [0o002, 'w'],
    [0o001, 'x'],
  ] as const;
  return bits.map(([bit, char]) => (mode & bit ? char : '-')).join('');
}

function resolveLinkTarget(linkPath: string, target: string): string {
  return normalizePath(
    target.startsWith('/') ? target : posix.join(posix.dirname(linkPath), target),
  );
}

async function resolveSymlink(sftp: SFTPWrapper, dir: string, item: RemoteFileItem): Promise<void> {
  const linkPath = joinPath(dir, item.name);
  let target = '';
  try {
    target = await readlink(sftp, linkPath);
  } catch {
    item.linkBroken = true;
    item.linkTargetType = 'unknown';
    return;
  }

  item.linkTarget = target;
  if (!target) {
    item.linkBroken = true;
    item.linkTargetType = 'unknown';
    return;
  }

  try {
    const stats = await statPath(sftp, resolveLinkTarget(linkPath, target));
    if (stats.isDirectory()) {
      item.type = 'dir';
      item.linkTargetType = 'dir';
      item.size = 0;
    } else if (stats.isFile()) {
      item.type = 'file';
      item.linkTargetType = 'file';
      item.size = Number(stats.size ?? 0);
    } else {
      item.type = 'file';
      item.linkTargetType = 'unknown';
      item.linkBroken = true;
    }
    const targetMtime = Number(stats.mtime ?? 0) * 1000;
    if (targetMtime > 0) item.mtime = targetMtime;
  } catch {
    item.type = 'file';
    item.linkTargetType = 'unknown';
    item.linkBroken = true;
  }
}

export async function listDir(sftp: SFTPWrapper, path: string): Promise<RemoteFileItem[]> {
  const target = normalizePath(path);
  const list = await call<FileEntryWithStats[]>((callback) => sftp.readdir(target, callback));

  const items: RemoteFileItem[] = list
    .filter((item) => item.filename !== '.' && item.filename !== '..')
    .map((item) => {
      const isDir = Boolean(item.attrs.isDirectory());
      const isSymlink = Boolean(item.attrs.isSymbolicLink());
      const mode = Number(item.attrs.mode ?? 0) & 0o777;
      const rawNlink = (item.attrs as Stats & { nlink?: number }).nlink;
      const nlink = Number(rawNlink ?? 1);
      return {
        name: item.filename,
        type: isDir ? 'dir' : 'file',
        fileType: isSymlink ? 'symlink' : isDir ? 'dir' : 'file',
        size: isDir || isSymlink ? 0 : Number(item.attrs.size ?? 0),
        mtime: Number(item.attrs.mtime ?? 0) * 1000,
        mode: mode.toString(8).padStart(3, '0'),
        modeText: permissionText(mode),
        uid: Number(item.attrs.uid ?? 0),
        gid: Number(item.attrs.gid ?? 0),
        nlink,
        hardLink: !isSymlink && !isDir && nlink > 1,
      };
    });

  // 符号链接需要额外解析目标类型；限制数量并分批执行，避免占满 SFTP 通道
  const links = items.filter((item) => item.fileType === 'symlink').slice(0, 200);
  for (let index = 0; index < links.length; index += 8) {
    await Promise.all(
      links.slice(index, index + 8).map((item) => resolveSymlink(sftp, target, item)),
    );
  }

  return items;
}

export async function mkdirPath(sftp: SFTPWrapper, path: string): Promise<void> {
  await callVoid((callback) => sftp.mkdir(normalizePath(path), callback));
}

/** 文本预览读取上限；真实读取层也按字节数硬限制，防止 /dev/zero 等特殊文件撑爆内存 */
export const MAX_SFTP_READ_BYTES = 1_000_000;

export class SftpFileTooLargeError extends Error {
  constructor() {
    super('文件过大');
    this.name = 'SftpFileTooLargeError';
  }
}

export async function readFile(
  sftp: SFTPWrapper,
  path: string,
  maxBytes = MAX_SFTP_READ_BYTES,
): Promise<Buffer> {
  const handle = await call<Buffer>((callback) => sftp.open(normalizePath(path), 'r', callback));
  try {
    const info = await call<Stats>((callback) => sftp.fstat(handle, callback));
    if (info.isDirectory()) throw AppError.badRequest('目录不能读取为文件');
    if (Number(info.size) > maxBytes) throw new SftpFileTooLargeError();

    const chunks: Buffer[] = [];
    let total = 0;
    let position = 0;
    const chunkSize = 64 * 1024;

    while (true) {
      const size = Math.min(chunkSize, maxBytes - total + 1);
      if (size <= 0) throw new SftpFileTooLargeError();
      const buffer = Buffer.alloc(size);
      const bytesRead = await new Promise<number>((resolve, reject) => {
        sftp.read(handle, buffer, 0, size, position, (error, read) => {
          if (error) reject(error);
          else resolve(read);
        });
      });
      if (bytesRead <= 0) break;
      total += bytesRead;
      if (total > maxBytes) throw new SftpFileTooLargeError();
      chunks.push(buffer.subarray(0, bytesRead));
      position += bytesRead;
    }

    return Buffer.concat(chunks, total);
  } finally {
    await callVoid((callback) => sftp.close(handle, callback)).catch(() => undefined);
  }
}

export async function writeFile(
  sftp: SFTPWrapper,
  path: string,
  data: string | Buffer,
): Promise<void> {
  await callVoid((callback) => sftp.writeFile(normalizePath(path), data, callback));
}

export async function renamePath(sftp: SFTPWrapper, from: string, to: string): Promise<void> {
  await callVoid((callback) => sftp.rename(normalizePath(from), normalizePath(to), callback));
}

export async function removePath(sftp: SFTPWrapper, path: string): Promise<void> {
  const target = normalizePath(path);
  const info = await lstatPath(sftp, target);

  if (!info.isDirectory()) {
    await callVoid((callback) => sftp.unlink(target, callback));
    return;
  }

  const list = await call<FileEntryWithStats[]>((callback) => sftp.readdir(target, callback)).catch(
    () => [],
  );
  for (const item of list) {
    if (item.filename === '.' || item.filename === '..') continue;
    await removePath(sftp, joinPath(target, item.filename));
  }
  await callVoid((callback) => sftp.rmdir(target, callback));
}

export async function removePaths(sftp: SFTPWrapper, paths: string[]): Promise<void> {
  for (const path of [...new Set(paths.map(normalizePath))]) {
    if (path === '/') throw AppError.badRequest('不能删除根目录');
    await removePath(sftp, path);
  }
}

export function isProbablyText(buffer: Buffer): boolean {
  if (buffer.length === 0) return true;
  const sample = buffer.subarray(0, Math.min(buffer.length, 8192));
  if (sample.includes(0)) return false;
  try {
    new TextDecoder('utf-8', { fatal: false }).decode(sample);
    return true;
  } catch {
    return false;
  }
}

export function createReadStream(sftp: SFTPWrapper, path: string) {
  return sftp.createReadStream(normalizePath(path));
}

export function createWriteStream(sftp: SFTPWrapper, path: string) {
  return sftp.createWriteStream(normalizePath(path));
}

export function closeAllSftpSessions(): void {
  for (const session of [...sessions.values()]) cleanup(session);
}

/** 停用 / 删除账号时关闭该用户全部 SFTP 会话 */
export function closeUserSftpSessions(userId: string): void {
  for (const session of [...sessions.values()]) {
    if (session.userId === userId) cleanup(session);
  }
}

/** 撤销某个登录设备时关闭该设备的 SFTP 会话 */
export function closeSessionSftpSessions(sessionId: string): void {
  for (const session of [...sessions.values()]) {
    if (session.sessionId === sessionId) cleanup(session);
  }
}

/** 改密码 / 撤销其它设备时保留当前设备的 SFTP 会话 */
export function closeOtherSessionSftpSessions(userId: string, keepSessionId: string): void {
  for (const session of [...sessions.values()]) {
    if (session.userId === userId && session.sessionId !== keepSessionId) cleanup(session);
  }
}
