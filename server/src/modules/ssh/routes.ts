import { Router } from 'express';
import { ipKeyGenerator, rateLimit } from 'express-rate-limit';
import busboy from 'busboy';
import { pipeline } from 'node:stream/promises';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { publishToUser } from '../../realtime/hub.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { sshQuickService } from './quick.js';
import { sshService } from './service.js';
import {
  closeSession,
  createReadStream,
  createSftpSession,
  createWriteStream,
  getSftpSession,
  isProbablyText,
  listDir,
  mkdirPath,
  MAX_SFTP_READ_BYTES,
  normalizePath,
  readFile,
  realpath,
  removePaths,
  renamePath,
  sanitizeName,
  SftpFileTooLargeError,
  statPath,
  writeFile,
} from './sftp.js';

export const sshRoutes = Router();

function publishSshHosts(userId: string): void {
  publishToUser(userId, 'ssh', { type: 'hosts' });
}

function publishSshQuick(userId: string): void {
  publishToUser(userId, 'ssh', { type: 'quick' });
}
sshRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');

/** SSH 测试会发起真实 TCP 连接，按用户严格限流，避免被当作扫描器 */
const sshTestLimiter = rateLimit({
  windowMs: 60_000,
  limit: () => getConfig().rateLimits.sshTestPerMinute,
  standardHeaders: 'draft-8',
  legacyHeaders: false,
  keyGenerator: (req) => req.user?.id ?? ipKeyGenerator(req.ip ?? ''),
  handler: (req, res) => {
    res
      .status(429)
      .type('application/problem+json')
      .json({
        type: 'about:blank',
        title: '请求过于频繁',
        status: 429,
        detail: `SSH 测试每分钟最多 ${getConfig().rateLimits.sshTestPerMinute} 次，请稍后再试`,
        code: 'RATE_LIMITED',
        instance: req.originalUrl,
        requestId: req.requestId,
      });
  },
});

const TreeBatchInput = z.object({ ids: withBulkLimit(z.array(idString).min(1)) });
const TreeAnchorInput = z
  .object({ beforeId: idString.nullish(), afterId: idString.nullish() })
  .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点');
const HostPositionInput = TreeBatchInput.merge(TreeAnchorInput).extend({
  groupId: idString.nullish(),
});
const GroupPositionInput = TreeBatchInput.merge(TreeAnchorInput).extend({
  parentId: idString.nullish(),
});

const HostInput = z.object({
  title: z.string().trim().min(1).max(100),
  host: z.string().trim().min(1).max(255),
  port: z.number().int().min(1).max(65535).default(22),
  username: z.string().trim().min(1).max(100),
  authType: z.enum(['password', 'key']),
  password: z.string().max(10_000).optional(),
  privateKey: z.string().max(50_000).optional(),
  passphrase: z.string().max(10_000).optional(),
  groupId: idString.nullish(),
});

const HostUpdateInput = HostInput.partial().refine(
  (value) => Object.keys(value).length > 0,
  '至少提供一个字段',
);

const ImportGroupInput = z.object({
  name: z.string().trim().min(1).max(64),
  path: z.array(z.string().trim().min(1).max(64)).max(4).optional(),
  sortOrder: z.number().int().optional(),
});

const ImportHostInput = z.object({
  title: z.string().trim().min(1).max(100),
  host: z.string().trim().min(1).max(255),
  port: z.number().int().min(1).max(65535).optional(),
  username: z.string().trim().min(1).max(100),
  authType: z.enum(['password', 'key']),
  password: z.string().max(10_000).optional(),
  privateKey: z.string().max(50_000).optional(),
  passphrase: z.string().max(10_000).optional(),
  groupPath: z.array(z.string().trim().min(1).max(64)).max(4).optional(),
  sortOrder: z.number().int().optional(),
});

const ImportQuickCommandInput = z.object({
  title: z.string().trim().min(1).max(64),
  command: z.string().min(1).max(10_000),
  enter: z.boolean().optional(),
  sortOrder: z.number().int().optional(),
});

const ImportQuickGroupInput = z.object({
  title: z.string().trim().min(1).max(64),
  sortOrder: z.number().int().optional(),
  commands: withBulkLimit(z.array(ImportQuickCommandInput)).optional(),
});

const ImportConfigInput = z.object({
  format: z.literal('haven-ssh'),
  version: z.literal(1),
  exportedAt: z.string().optional(),
  hosts: z
    .object({
      groups: withBulkLimit(z.array(ImportGroupInput)).optional(),
      items: withBulkLimit(z.array(ImportHostInput)).optional(),
    })
    .optional(),
  quickCommands: z
    .object({
      groups: withBulkLimit(z.array(ImportQuickGroupInput)).optional(),
    })
    .optional(),
});

sshRoutes.get('/tree', (req, res) => {
  res.json(sshService.tree(req.user!.id));
});

sshRoutes.get('/export', (req, res) => {
  const { scope, includeSecrets } = z
    .object({
      scope: z.enum(['hosts', 'quick', 'all']).default('all'),
      includeSecrets: z.enum(['true', 'false']).default('false'),
    })
    .parse(req.query);
  const date = new Date().toISOString().slice(0, 10);
  const suffix = scope === 'all' ? 'all' : scope === 'hosts' ? 'hosts' : 'quick';
  res.setHeader('Content-Disposition', `attachment; filename="haven-ssh-${suffix}-${date}.json"`);
  res.setHeader('Cache-Control', 'no-store');
  res.json(sshService.exportConfig(req.user!.id, scope, includeSecrets === 'true'));
});

sshRoutes.post('/import', (req, res) => {
  const input = ImportConfigInput.parse(req.body ?? {});
  const result = sshService.importConfig(req.user!.id, input);
  publishSshHosts(req.user!.id);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.post('/hosts/batch/delete', (req, res) => {
  const input = TreeBatchInput.parse(req.body ?? {});
  const result = sshService.removeHosts(req.user!.id, input.ids);
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.post('/hosts/batch/position', (req, res) => {
  const input = HostPositionInput.parse(req.body ?? {});
  const result = sshService.positionHosts(req.user!.id, input.ids, input.groupId ?? null, {
    beforeId: input.beforeId ?? null,
    afterId: input.afterId ?? null,
  });
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.post('/hosts', (req, res) => {
  const input = HostInput.parse(req.body ?? {});
  const result = sshService.createHost(req.user!.id, input);
  publishSshHosts(req.user!.id);
  res.status(201).json(result);
});

sshRoutes.get('/hosts/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.setHeader('Cache-Control', 'no-store');
  res.json(sshService.getHost(req.user!.id, id));
});

sshRoutes.patch('/hosts/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = HostUpdateInput.parse(req.body ?? {});
  const result = sshService.updateHost(req.user!.id, id, input);
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.delete('/hosts/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  sshService.removeHost(req.user!.id, id);
  publishSshHosts(req.user!.id);
  res.status(204).end();
});

sshRoutes.post('/hosts/:id/test', sshTestLimiter, async (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(await sshService.test(req.user!.id, id));
});

sshRoutes.post('/test', sshTestLimiter, async (req, res) => {
  const input = HostInput.parse(req.body ?? {});
  res.json(await sshService.testInput(req.user!.id, input));
});

const GroupInput = z.object({
  name: z.string().trim().min(1).max(64),
  parentId: idString.nullish(),
});

const GroupUpdateInput = GroupInput.partial().refine(
  (value) => Object.keys(value).length > 0,
  '至少提供一个字段',
);

sshRoutes.post('/groups', (req, res) => {
  const input = GroupInput.parse(req.body ?? {});
  const result = sshService.createGroup(req.user!.id, input.name, input.parentId ?? null);
  publishSshHosts(req.user!.id);
  res.status(201).json(result);
});

sshRoutes.post('/groups/batch/delete', (req, res) => {
  const input = TreeBatchInput.parse(req.body ?? {});
  const result = sshService.removeGroups(req.user!.id, input.ids);
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.post('/groups/batch/position', (req, res) => {
  const input = GroupPositionInput.parse(req.body ?? {});
  const result = sshService.positionGroups(req.user!.id, input.ids, input.parentId ?? null, {
    beforeId: input.beforeId ?? null,
    afterId: input.afterId ?? null,
  });
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.patch('/groups/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = GroupUpdateInput.parse(req.body ?? {});
  const result = sshService.updateGroup(req.user!.id, id, input);
  publishSshHosts(req.user!.id);
  res.json(result);
});

sshRoutes.delete('/groups/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  sshService.removeGroup(req.user!.id, id);
  publishSshHosts(req.user!.id);
  res.status(204).end();
});

/* ----------------------------- 快捷命令 / 历史 ----------------------------- */

const QuickGroupTitle = z.object({ title: z.string().trim().min(1).max(64) });
const QuickCommandInput = z.object({
  groupId: idString,
  title: z.string().trim().min(1).max(64),
  command: z.string().min(1).max(2000),
  enter: z.boolean().default(false),
});
const QuickIdsInput = z.object({ ids: withBulkLimit(z.array(idString).min(1)) });
const PositionInput = z
  .object({ beforeId: idString.nullish(), afterId: idString.nullish() })
  .refine((value) => !(value.beforeId && value.afterId), '不能同时指定前后锚点');

sshRoutes.get('/quick', (req, res) => {
  res.json({ groups: sshQuickService.list(req.user!.id) });
});

sshRoutes.post('/quick/groups', (req, res) => {
  const input = QuickGroupTitle.parse(req.body ?? {});
  const result = sshQuickService.createGroup(req.user!.id, input.title);
  publishSshQuick(req.user!.id);
  res.status(201).json(result);
});

sshRoutes.patch('/quick/groups/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = QuickGroupTitle.parse(req.body ?? {});
  const result = sshQuickService.updateGroup(req.user!.id, id, input.title);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.delete('/quick/groups/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  sshQuickService.removeGroup(req.user!.id, id);
  publishSshQuick(req.user!.id);
  res.status(204).end();
});

sshRoutes.post('/quick/groups/:id/reorder', (req, res) => {
  const id = idString.parse(req.params.id);
  const { toId } = z.object({ toId: idString }).parse(req.body ?? {});
  sshQuickService.reorderGroups(req.user!.id, id, toId);
  publishSshQuick(req.user!.id);
  res.json({ ok: true });
});

sshRoutes.post('/quick/groups/batch/delete', (req, res) => {
  const input = QuickIdsInput.parse(req.body ?? {});
  const result = sshQuickService.removeGroups(req.user!.id, input.ids);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.post('/quick/groups/batch/position', (req, res) => {
  const input = QuickIdsInput.merge(PositionInput).parse(req.body ?? {});
  const result = sshQuickService.positionGroups(req.user!.id, input.ids, {
    beforeId: input.beforeId ?? null,
    afterId: input.afterId ?? null,
  });
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.post('/quick/commands', (req, res) => {
  const input = QuickCommandInput.parse(req.body ?? {});
  const result = sshQuickService.createCommand(req.user!.id, input);
  publishSshQuick(req.user!.id);
  res.status(201).json(result);
});

sshRoutes.post('/quick/commands/batch/delete', (req, res) => {
  const input = QuickIdsInput.parse(req.body ?? {});
  const result = sshQuickService.removeCommands(req.user!.id, input.ids);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.post('/quick/commands/batch/move', (req, res) => {
  const input = QuickIdsInput.extend({ groupId: idString }).parse(req.body ?? {});
  const result = sshQuickService.moveCommands(req.user!.id, input.ids, input.groupId);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.post('/quick/commands/batch/position', (req, res) => {
  const input = QuickIdsInput.extend({ groupId: idString })
    .merge(PositionInput)
    .parse(req.body ?? {});
  const result = sshQuickService.positionCommands(req.user!.id, input.groupId, input.ids, {
    beforeId: input.beforeId ?? null,
    afterId: input.afterId ?? null,
  });
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.patch('/quick/commands/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = QuickCommandInput.partial()
    .refine((value) => Object.keys(value).length > 0, '至少提供一个字段')
    .parse(req.body ?? {});
  const result = sshQuickService.updateCommand(req.user!.id, id, input);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.delete('/quick/commands/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  sshQuickService.removeCommand(req.user!.id, id);
  publishSshQuick(req.user!.id);
  res.status(204).end();
});

sshRoutes.post('/quick/commands/:id/reorder', (req, res) => {
  const id = idString.parse(req.params.id);
  const { groupId, toId } = z.object({ groupId: idString, toId: idString }).parse(req.body ?? {});
  sshQuickService.reorderCommands(req.user!.id, groupId, id, toId);
  publishSshQuick(req.user!.id);
  res.json({ ok: true });
});

sshRoutes.post('/quick/commands/:id/move', (req, res) => {
  const id = idString.parse(req.params.id);
  const { groupId } = z.object({ groupId: idString }).parse(req.body ?? {});
  const result = sshQuickService.moveCommand(req.user!.id, id, groupId);
  publishSshQuick(req.user!.id);
  res.json(result);
});

sshRoutes.get('/history', (req, res) => {
  res.json({ items: sshQuickService.history(req.user!.id) });
});

sshRoutes.post('/history', (req, res) => {
  const { command } = z
    .object({ command: z.string().trim().min(1).max(2000) })
    .parse(req.body ?? {});
  res.json({ items: sshQuickService.addHistory(req.user!.id, command) });
});

/* ---------------------------------- SFTP --------------------------------- */

const sftpPath = z.string().min(1).max(4096);
const sessionId = idString;

sshRoutes.post('/sftp/sessions', async (req, res) => {
  const { hostId } = z.object({ hostId: idString }).parse(req.body ?? {});
  const id = await createSftpSession(req.user!.id, hostId, req.sessionId ?? '');
  const session = getSftpSession(req.user!.id, id);
  let home = '/';
  try {
    home = await realpath(session.sftp, '.');
  } catch {
    // 某些服务器不支持 realpath，退回根目录
  }
  res.status(201).json({ id, home: normalizePath(home) });
});

sshRoutes.delete('/sftp/sessions/:id', (req, res) => {
  const id = sessionId.parse(req.params.id);
  getSftpSession(req.user!.id, id);
  closeSession(id);
  res.status(204).end();
});

sshRoutes.get('/sftp/list', async (req, res) => {
  const { sessionId: id, path } = z
    .object({ sessionId, path: sftpPath.default('/') })
    .parse(req.query);
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  res.json({ path: target, items: await listDir(session.sftp, target) });
});

sshRoutes.post('/sftp/mkdir', async (req, res) => {
  const {
    sessionId: id,
    path,
    name,
  } = z
    .object({ sessionId, path: sftpPath, name: z.string().min(1).max(255) })
    .parse(req.body ?? {});
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  await mkdirPath(session.sftp, `${target.replace(/\/$/, '')}/${sanitizeName(name)}`);
  res.json({ ok: true });
});

sshRoutes.post('/sftp/create', async (req, res) => {
  const {
    sessionId: id,
    path,
    name,
  } = z
    .object({ sessionId, path: sftpPath, name: z.string().min(1).max(255) })
    .parse(req.body ?? {});
  const session = getSftpSession(req.user!.id, id);
  const target = `${normalizePath(path).replace(/\/$/, '')}/${sanitizeName(name)}`;
  try {
    await statPath(session.sftp, target);
    throw AppError.conflict('同名文件或目录已存在');
  } catch (error) {
    if (error instanceof AppError) throw error;
  }
  await writeFile(session.sftp, target, '');
  res.status(201).json({ ok: true });
});

sshRoutes.get('/sftp/read', async (req, res) => {
  const { sessionId: id, path } = z.object({ sessionId, path: sftpPath }).parse(req.query);
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  const info = await statPath(session.sftp, target);
  if (info.isDirectory()) throw AppError.badRequest('目录不能读取为文件');
  if (info.size > MAX_SFTP_READ_BYTES) return res.json({ type: 'other' });

  let buffer: Buffer;
  try {
    buffer = await readFile(session.sftp, target, MAX_SFTP_READ_BYTES);
  } catch (error) {
    if (error instanceof SftpFileTooLargeError) return res.json({ type: 'other' });
    throw error;
  }
  if (!isProbablyText(buffer)) return res.json({ type: 'other' });
  res.json({ type: 'text', data: buffer.toString('utf8') });
});

sshRoutes.post('/sftp/write', async (req, res) => {
  const {
    sessionId: id,
    path,
    content,
  } = z
    .object({ sessionId, path: sftpPath, content: z.string().max(1_000_000) })
    .parse(req.body ?? {});
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  const info = await statPath(session.sftp, target);
  if (info.isDirectory()) throw AppError.badRequest('目录不能作为文件保存');
  await writeFile(session.sftp, target, content);
  res.json({ ok: true });
});

sshRoutes.post('/sftp/rename', async (req, res) => {
  const {
    sessionId: id,
    path,
    name,
  } = z
    .object({ sessionId, path: sftpPath, name: z.string().min(1).max(255) })
    .parse(req.body ?? {});
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  if (target === '/') throw AppError.badRequest('不能重命名根目录');
  const nextName = sanitizeName(name);
  const to = `${normalizePath(target.split('/').slice(0, -1).join('/') || '/').replace(/\/$/, '')}/${nextName}`;
  if (to === target) return res.json({ ok: true });
  try {
    await statPath(session.sftp, to);
    throw AppError.conflict('同名文件或目录已存在');
  } catch (error) {
    if (error instanceof AppError) throw error;
  }
  await renamePath(session.sftp, target, to);
  res.json({ ok: true });
});

sshRoutes.post('/sftp/delete', async (req, res) => {
  const { sessionId: id, paths } = z
    .object({ sessionId, paths: withBulkLimit(z.array(sftpPath).min(1)) })
    .parse(req.body ?? {});
  const session = getSftpSession(req.user!.id, id);
  await removePaths(session.sftp, paths);
  res.json({ ok: true });
});

sshRoutes.get('/sftp/download', async (req, res) => {
  const { sessionId: id, path } = z.object({ sessionId, path: sftpPath }).parse(req.query);
  const session = getSftpSession(req.user!.id, id);
  const target = normalizePath(path);
  const info = await statPath(session.sftp, target);
  if (info.isDirectory()) throw AppError.badRequest('目录不能下载');

  const name = target.split('/').pop() ?? 'download';
  res.setHeader('Content-Type', 'application/octet-stream');
  res.setHeader('Content-Disposition', `attachment; filename*=UTF-8''${encodeURIComponent(name)}`);
  const stream = createReadStream(session.sftp, target);
  await pipeline(stream, res);
});

sshRoutes.post('/sftp/upload', async (req, res) => {
  const {
    sessionId: id,
    path,
    name,
  } = z
    .object({
      sessionId,
      path: sftpPath,
      name: z.string().min(1).max(255),
    })
    .parse(req.query);
  const session = getSftpSession(req.user!.id, id);
  const target = `${normalizePath(path).replace(/\/$/, '')}/${sanitizeName(name)}`;
  const remote = createWriteStream(session.sftp, target);
  let started = false;

  try {
    await new Promise<void>((resolve, reject) => {
      const parser = busboy({ headers: req.headers, limits: { files: 1 } });
      parser.on('file', (_name, file) => {
        if (started) {
          file.resume();
          return;
        }
        started = true;
        void pipeline(file, remote).then(resolve).catch(reject);
      });
      parser.on('error', reject);
      parser.on('close', () => {
        if (!started) reject(new Error('未接收到文件'));
      });
      req.on('close', () => {
        if (!req.complete) reject(new Error('客户端已取消上传'));
      });
      req.pipe(parser);
    });
  } catch (error) {
    try {
      remote.destroy();
    } catch {
      // 忽略
    }
    throw error;
  }

  res.json({ ok: true });
});
