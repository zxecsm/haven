import { access } from 'node:fs/promises';

import { Router } from 'express';
import { z } from 'zod';

import { requireAuth } from '../../middleware/auth.js';
import { chatRepo } from '../../db/repos/chat.repo.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { sendFileResponse } from '../files/serve.js';
import { isBlobHash } from '../library/service.js';
import { friendService } from './friends.js';
import { chatService } from './service.js';
import { chatThumbnail } from './thumbnails.js';

export const chatRoutes = Router();
chatRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');

const ContactsQuery = z.object({
  page: z.coerce.number().int().min(1).default(1),
  pageSize: z.coerce.number().int().min(1).max(200).default(200),
  limit: z.coerce.number().int().min(1).max(200).optional(),
  cursor: z.string().max(4096).optional(),
  q: z.string().trim().max(64).default(''),
});

chatRoutes.get('/contacts', (req, res) => {
  const query = ContactsQuery.parse(req.query);
  res.json(
    chatService.contacts(req.user!.id, {
      page: query.page,
      pageSize: query.limit ?? query.pageSize,
      q: query.q,
      cursor: query.cursor,
    }),
  );
});

chatRoutes.get('/contacts/:peerId', (req, res) => {
  const peerId = idString.parse(req.params.peerId);
  res.json(chatService.contact(req.user!.id, peerId));
});

chatRoutes.get('/unread', (req, res) => {
  res.json({ count: chatService.totalUnread(req.user!.id) });
});

chatRoutes.get('/messages', (req, res) => {
  const query = z
    .object({
      peerId: idString,
      before: z.coerce.number().int().positive().optional(),
      after: z.coerce.number().int().positive().optional(),
      limit: z.coerce.number().int().min(1).max(200).default(50),
      // 关键词 + 日期范围过滤（毫秒时间戳，含边界）
      q: z.string().trim().max(200).optional(),
      from: z.coerce.number().int().positive().optional(),
      to: z.coerce.number().int().positive().optional(),
    })
    .parse(req.query);

  res.json({
    items: chatService.messages(req.user!.id, query.peerId, {
      before: query.before ?? null,
      after: query.after ?? null,
      limit: query.limit,
      q: query.q,
      from: query.from ?? null,
      to: query.to ?? null,
    }),
  });
});

const IdList = z.array(idString).min(1).max(200);

chatRoutes.post('/messages/recall', (req, res) => {
  const { peerId, ids } = z.object({ peerId: idString, ids: IdList }).parse(req.body ?? {});
  res.json(chatService.recall(req.user!.id, peerId, ids));
});

chatRoutes.post('/messages/clear', (req, res) => {
  const { peerId } = z.object({ peerId: idString }).parse(req.body ?? {});
  res.json(chatService.clear(req.user!.id, peerId));
});

chatRoutes.post('/messages/forward', (req, res) => {
  const { peerId, toPeerId, ids } = z
    .object({ peerId: idString, toPeerId: idString, ids: IdList })
    .parse(req.body ?? {});
  res.json(chatService.forward(req.user!.id, peerId, ids, toPeerId));
});

const SendInput = z.object({
  peerId: idString,
  type: z.enum(['text', 'image', 'file', 'voice']),
  text: z.string().max(4000).optional(),
  key: z.string().max(100).optional(),
  name: z.string().max(200).optional(),
  duration: z.number().min(0).max(3600).optional(),
});

chatRoutes.post('/messages', (req, res) => {
  const input = SendInput.parse(req.body ?? {});
  res.status(201).json(chatService.send(req.user!.id, input));
});

chatRoutes.post('/read', (req, res) => {
  const { peerId } = z.object({ peerId: idString }).parse(req.body ?? {});
  res.json({ read: chatService.markRead(req.user!.id, peerId) });
});

chatRoutes.post('/read/batch', (req, res) => {
  const { peerIds } = z
    .object({ peerIds: z.array(idString).min(1).max(200) })
    .parse(req.body ?? {});
  res.json(chatService.markReadMany(req.user!.id, peerIds));
});

chatRoutes.post('/read/all', (req, res) => {
  res.json(chatService.markAllRead(req.user!.id));
});

chatRoutes.post('/nudge', (req, res) => {
  const { peerId } = z.object({ peerId: idString }).parse(req.body ?? {});
  res.json(chatService.nudge(req.user!.id, peerId));
});

chatRoutes.get('/drafts/:peerId', (req, res) => {
  const peerId = idString.parse(req.params.peerId);
  res.json(chatService.getDraft(req.user!.id, peerId));
});

chatRoutes.patch('/drafts/:peerId', (req, res) => {
  const peerId = idString.parse(req.params.peerId);
  const { content } = z.object({ content: z.string().max(4000) }).parse(req.body ?? {});
  res.json(chatService.saveDraft(req.user!.id, peerId, content));
});

/* ------------------------------- 好友 ------------------------------- */

chatRoutes.get('/friends/search', (req, res) => {
  res.setHeader('Cache-Control', 'no-store');
  const { q, page, limit, cursor } = z
    .object({
      q: z.string().trim().max(32).default(''),
      page: z.coerce.number().int().min(1).max(100_000).default(1),
      limit: z.coerce.number().int().min(1).max(50).default(20),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(friendService.search(req.user!.id, q, page, limit, cursor));
});

chatRoutes.get('/friends/requests', (req, res) => {
  res.json(friendService.listRequests(req.user!.id));
});

chatRoutes.post('/friends/requests', (req, res) => {
  const { userId } = z.object({ userId: idString }).parse(req.body ?? {});
  res.status(201).json(friendService.sendRequest(req.user!.id, userId));
});

chatRoutes.post('/friends/requests/:id/accept', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(friendService.accept(req.user!.id, id));
});

chatRoutes.post('/friends/requests/:id/reject', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(friendService.reject(req.user!.id, id));
});

chatRoutes.delete('/friends/requests/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(friendService.cancel(req.user!.id, id));
});

chatRoutes.patch('/friends/:userId/muted', (req, res) => {
  const userId = idString.parse(req.params.userId);
  const { muted } = z.object({ muted: z.boolean() }).parse(req.body ?? {});
  res.json(friendService.setMuted(req.user!.id, userId, muted));
});

chatRoutes.patch('/friends/:userId', (req, res) => {
  const userId = idString.parse(req.params.userId);
  const { remark } = z.object({ remark: z.string().trim().max(32) }).parse(req.body ?? {});
  res.json(friendService.setRemark(req.user!.id, userId, remark));
});

chatRoutes.delete('/friends/:userId', async (req, res) => {
  const userId = idString.parse(req.params.userId);
  res.json(await friendService.remove(req.user!.id, userId));
});

chatRoutes.post('/friends/batch-delete', async (req, res) => {
  const { friendIds } = z
    .object({ friendIds: z.array(idString).min(1).max(200) })
    .parse(req.body ?? {});
  res.json(await friendService.removeMany(req.user!.id, friendIds));
});

chatRoutes.post('/friends/batch-mute', (req, res) => {
  const { friendIds, muted } = z
    .object({ friendIds: z.array(idString).min(1).max(200), muted: z.boolean() })
    .parse(req.body ?? {});
  res.json(friendService.setMutedMany(req.user!.id, friendIds, muted));
});

/* -------------------------------- 附件 -------------------------------- */

chatRoutes.get('/thumb/:key', async (req, res) => {
  const key = z.string().refine(isBlobHash, '图片名称不合法').parse(req.params.key);
  if (!chatRepo.userCanAccessContent(req.user!.id, key)) {
    throw AppError.notFound('图片不存在');
  }

  const path = await chatThumbnail(key);
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('image/webp');
  res.sendFile(path, { dotfiles: 'allow' });
});

chatRoutes.get('/file/:key', async (req, res) => {
  const key = z
    .string()
    .regex(/^[a-f0-9]{64}$/, '附件名称不合法')
    .parse(req.params.key);

  if (!chatRepo.userCanAccessContent(req.user!.id, key)) {
    throw AppError.notFound('附件不存在');
  }

  const file = chatService.filePath(key);
  try {
    await access(file.path);
  } catch {
    throw AppError.notFound('附件不存在');
  }

  const displayName = typeof req.query.name === 'string' ? req.query.name : key;
  sendFileResponse(res, file.path, displayName, {
    // download=1 强制以附件下载，避免浏览器直接播放/打开
    inline: req.query.download !== '1',
    mime: file.mime,
    cacheControl: 'private, max-age=31536000, immutable',
  });
});
