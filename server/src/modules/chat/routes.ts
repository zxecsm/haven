import { access } from 'node:fs/promises';

import { Router } from 'express';
import { z } from 'zod';

import { chatRepo } from '../../db/repos/chat.repo.js';
import { requireAuth } from '../../middleware/auth.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { sendFileResponse } from '../files/serve.js';
import { isBlobHash } from '../library/service.js';
import { friendService } from './friends.js';
import { groupService } from './groups.js';
import { chatService } from './service.js';
import { chatThumbnail } from './thumbnails.js';

export const chatRoutes = Router();
chatRoutes.use(requireAuth);

const idString = z.string().refine(isUlid, 'ID 格式不正确');
const IdList = withBulkLimit(z.array(idString).min(1));
/** 群成员 ID 列表：这里仅设置配置允许的最大群成员数，实际上限由 limits.chat.groupMembers 在服务层动态校验 */
const GroupMemberIdList = z.array(idString).min(1).max(10_000);

/** 群聊用户选择列表：与「添加朋友」搜索同款游标分页参数 */
const GroupUserQuery = z.object({
  q: z.string().trim().max(32).default(''),
  page: z.coerce.number().int().min(1).max(100_000).default(1),
  limit: z.coerce.number().int().min(1).max(50).default(20),
  cursor: z.string().max(4096).optional(),
});

/* ------------------------------ 会话 ------------------------------ */

const ConversationsQuery = z.object({
  page: z.coerce.number().int().min(1).default(1),
  pageSize: z.coerce.number().int().min(1).max(200).default(200),
  limit: z.coerce.number().int().min(1).max(200).optional(),
  cursor: z.string().max(4096).optional(),
  q: z.string().trim().max(64).default(''),
});

chatRoutes.get('/conversations', (req, res) => {
  const query = ConversationsQuery.parse(req.query);
  res.json(
    chatService.conversations(req.user!.id, {
      page: query.page,
      pageSize: query.limit ?? query.pageSize,
      q: query.q,
      cursor: query.cursor,
    }),
  );
});

chatRoutes.get('/unread', (req, res) => {
  res.json({ count: chatService.totalUnread(req.user!.id) });
});

chatRoutes.get('/conversations/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(chatService.conversation(req.user!.id, id));
});

chatRoutes.get('/conversations/:id/messages', (req, res) => {
  const id = idString.parse(req.params.id);
  const query = z
    .object({
      before: z.coerce.number().int().positive().optional(),
      beforeId: z.string().max(64).optional(),
      after: z.coerce.number().int().positive().optional(),
      afterId: z.string().max(64).optional(),
      limit: z.coerce.number().int().min(1).max(200).default(50),
      // 关键词 + 日期范围过滤（毫秒时间戳，含边界）
      q: z.string().trim().max(200).optional(),
      from: z.coerce.number().int().positive().optional(),
      to: z.coerce.number().int().positive().optional(),
    })
    .parse(req.query);

  res.json({
    items: chatService.messages(req.user!.id, id, {
      before: query.before ?? null,
      beforeId: query.beforeId ?? null,
      after: query.after ?? null,
      afterId: query.afterId ?? null,
      limit: query.limit,
      q: query.q,
      from: query.from ?? null,
      to: query.to ?? null,
    }),
  });
});

const SendInput = z.object({
  type: z.enum(['text', 'image', 'file', 'voice']),
  text: z.string().max(4000).optional(),
  key: z.string().max(100).optional(),
  name: z.string().max(200).optional(),
  duration: z.number().min(0).max(3600).optional(),
  replyToId: idString.optional(),
});

chatRoutes.post('/conversations/:id/messages', (req, res) => {
  const id = idString.parse(req.params.id);
  const input = SendInput.parse(req.body ?? {});
  res.status(201).json(chatService.send(req.user!.id, { ...input, conversationId: id }));
});

chatRoutes.post('/conversations/:id/messages/recall', (req, res) => {
  const id = idString.parse(req.params.id);
  const { ids } = z.object({ ids: IdList }).parse(req.body ?? {});
  res.json(chatService.recall(req.user!.id, id, ids));
});

chatRoutes.post('/conversations/:id/messages/clear', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(chatService.clear(req.user!.id, id));
});

chatRoutes.post('/conversations/:id/messages/forward', (req, res) => {
  const id = idString.parse(req.params.id);
  const { toConversationId, ids } = z
    .object({ toConversationId: idString, ids: IdList })
    .parse(req.body ?? {});
  res.json(chatService.forward(req.user!.id, id, ids, toConversationId));
});

chatRoutes.post('/conversations/:id/read', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json({ read: chatService.markRead(req.user!.id, id) });
});

chatRoutes.post('/conversations/:id/nudge', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(chatService.nudge(req.user!.id, id));
});

chatRoutes.patch('/conversations/:id/pinned', (req, res) => {
  const id = idString.parse(req.params.id);
  const { pinned } = z.object({ pinned: z.boolean() }).parse(req.body ?? {});
  res.json(chatService.setPinned(req.user!.id, id, pinned));
});

chatRoutes.get('/conversations/:id/draft', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(chatService.getDraft(req.user!.id, id));
});

chatRoutes.patch('/conversations/:id/draft', (req, res) => {
  const id = idString.parse(req.params.id);
  const { content } = z.object({ content: z.string().max(4000) }).parse(req.body ?? {});
  res.json(chatService.saveDraft(req.user!.id, id, content));
});

chatRoutes.post('/read/batch', (req, res) => {
  const { conversationIds } = z
    .object({ conversationIds: withBulkLimit(z.array(idString).min(1)) })
    .parse(req.body ?? {});
  res.json(chatService.markReadMany(req.user!.id, conversationIds));
});

chatRoutes.post('/read/all', (req, res) => {
  res.json(chatService.markAllRead(req.user!.id));
});

chatRoutes.post('/conversations/batch/pin', (req, res) => {
  const { conversationIds, pinned } = z
    .object({ conversationIds: withBulkLimit(z.array(idString).min(1)), pinned: z.boolean() })
    .parse(req.body ?? {});
  res.json(chatService.setPinnedMany(req.user!.id, conversationIds, pinned));
});

chatRoutes.post('/conversations/batch/mute', (req, res) => {
  const { conversationIds, muted } = z
    .object({ conversationIds: withBulkLimit(z.array(idString).min(1)), muted: z.boolean() })
    .parse(req.body ?? {});
  res.json(chatService.setMutedMany(req.user!.id, conversationIds, muted));
});

/* ------------------------------ 群聊 ------------------------------ */

const GroupCreateInput = z.object({
  name: z.string().trim().min(1).max(30),
  memberIds: z.array(idString).max(10_000).optional(),
  avatar: z.string().max(100).optional(),
});

chatRoutes.post('/groups', async (req, res) => {
  const input = GroupCreateInput.parse(req.body ?? {});
  res.status(201).json(await groupService.create(req.user!.id, input));
});

chatRoutes.get('/groups/users', (req, res) => {
  const { q, page, limit, cursor } = GroupUserQuery.parse(req.query);
  res.json(groupService.searchUsers(req.user!.id, q, page, limit, cursor));
});

chatRoutes.get('/groups/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(groupService.detail(req.user!.id, id));
});

chatRoutes.patch('/groups/:id', async (req, res) => {
  const id = idString.parse(req.params.id);
  const input = z
    .object({
      name: z.string().trim().min(1).max(30).optional(),
      announcement: z.string().max(500).optional(),
      avatar: z.string().max(100).optional(),
    })
    .refine((value) => Object.keys(value).length > 0, '至少提供一个字段')
    .parse(req.body ?? {});
  res.json(await groupService.update(req.user!.id, id, input));
});

chatRoutes.get('/groups/:id/members', (req, res) => {
  const id = idString.parse(req.params.id);
  const { q } = z.object({ q: z.string().trim().max(32).default('') }).parse(req.query);
  res.json(groupService.members(req.user!.id, id, q));
});

chatRoutes.post('/groups/:id/members', (req, res) => {
  const id = idString.parse(req.params.id);
  const { userIds } = z.object({ userIds: GroupMemberIdList }).parse(req.body ?? {});
  res.json(groupService.addMembers(req.user!.id, id, userIds));
});

const GroupNicknameInput = z.object({
  nickname: z.string().trim().max(32),
});

chatRoutes.patch('/groups/:id/members/me', (req, res) => {
  const id = idString.parse(req.params.id);
  const { nickname } = GroupNicknameInput.parse(req.body ?? {});
  res.json(groupService.setMemberNickname(req.user!.id, id, req.user!.id, nickname));
});

chatRoutes.patch('/groups/:id/members/:userId', (req, res) => {
  const id = idString.parse(req.params.id);
  const targetId = idString.parse(req.params.userId);
  const { nickname } = GroupNicknameInput.parse(req.body ?? {});
  res.json(groupService.setMemberNickname(req.user!.id, id, targetId, nickname));
});

chatRoutes.delete('/groups/:id/members/:userId', (req, res) => {
  const id = idString.parse(req.params.id);
  const targetId = idString.parse(req.params.userId);
  res.json(groupService.removeMember(req.user!.id, id, targetId));
});

chatRoutes.post('/groups/:id/leave', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(groupService.leave(req.user!.id, id));
});

chatRoutes.post('/groups/:id/transfer', (req, res) => {
  const id = idString.parse(req.params.id);
  const { userId } = z.object({ userId: idString }).parse(req.body ?? {});
  res.json(groupService.transfer(req.user!.id, id, userId));
});

chatRoutes.post('/groups/:id/dissolve', async (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(await groupService.dissolve(req.user!.id, id));
});

chatRoutes.patch('/groups/:id/muted', (req, res) => {
  const id = idString.parse(req.params.id);
  const { muted } = z.object({ muted: z.boolean() }).parse(req.body ?? {});
  res.json(groupService.setMuted(req.user!.id, id, muted));
});

chatRoutes.get('/groups/:id/candidates', (req, res) => {
  const id = idString.parse(req.params.id);
  const { q, page, limit, cursor } = GroupUserQuery.parse(req.query);
  res.json(groupService.candidates(req.user!.id, id, q, page, limit, cursor));
});

/* ------------------------------- 好友 ------------------------------- */

chatRoutes.get('/users/:id', (req, res) => {
  const id = idString.parse(req.params.id);
  res.json(friendService.profile(req.user!.id, id));
});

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
    .object({ friendIds: withBulkLimit(z.array(idString).min(1)) })
    .parse(req.body ?? {});
  res.json(await friendService.removeMany(req.user!.id, friendIds));
});

chatRoutes.post('/friends/batch-mute', (req, res) => {
  const { friendIds, muted } = z
    .object({ friendIds: withBulkLimit(z.array(idString).min(1)), muted: z.boolean() })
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

chatRoutes.get('/avatar/:key', async (req, res) => {
  const key = z
    .string()
    .regex(/^[a-f0-9]{64}$/, '头像名称不合法')
    .parse(req.params.key);
  if (!chatRepo.userCanAccessAvatar(req.user!.id, key)) {
    throw AppError.notFound('头像不存在');
  }

  const file = chatService.filePath(key);
  try {
    await access(file.path);
  } catch {
    throw AppError.notFound('头像不存在');
  }
  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  // 即使内容被伪装成图片也禁止执行脚本，兜底防存储型 XSS
  res.setHeader('Content-Security-Policy', "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox");
  res.type(file.mime);
  res.sendFile(file.path, { dotfiles: 'allow' });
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
