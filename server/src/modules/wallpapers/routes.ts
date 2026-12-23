import { Router } from 'express';
import busboy from 'busboy';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { publishToUser } from '../../realtime/hub.js';
import { withBulkLimit } from '../../utils/batch.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { wallpaperService, type WallpaperType } from './service.js';

export const wallpaperRoutes = Router();
wallpaperRoutes.use(requireAuth);

/** 壁纸库变更：一次操作/批量操作只通知一次 */
function notifyWallpaperLibrary(userId: string): void {
  publishToUser(userId, 'wallpapers', { type: 'library' });
}

/**
 * 壁纸变化后通知所有受影响用户：
 * - 操作者与拥有者刷新壁纸库（超管代删他人壁纸时拥有者也要收到）
 * - 把该壁纸当槽位的用户重新校验槽位并推送最新槽位
 */
function notifyWallpaperChange(
  actorId: string,
  ownerIds: Iterable<string> = [],
  slotUserIds: Iterable<string> = [],
): void {
  const slots = new Set(slotUserIds);
  const libraryUsers = new Set<string>([actorId, ...ownerIds, ...slots]);
  for (const userId of libraryUsers) notifyWallpaperLibrary(userId);
  for (const userId of slots) wallpaperService.notifySlots(userId);
}

const idString = z.string().refine(isUlid, 'ID 格式不正确');
const typeSchema = z.enum(['desktop', 'mobile']);
const visibilitySchema = z.enum(['public', 'private']);

wallpaperRoutes.get('/', (req, res) => {
  const query = z
    .object({
      type: typeSchema.optional(),
      scope: z.enum(['mine', 'public', 'favorites', 'all']).default('mine'),
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(60),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    wallpaperService.list(
      req.user!.id,
      query.scope,
      query.type,
      query.page,
      query.limit ?? query.pageSize,
      query.cursor,
    ),
  );
});

wallpaperRoutes.get('/counts', (req, res) => {
  res.json(wallpaperService.counts(req.user!.id));
});

wallpaperRoutes.get('/random', (req, res) => {
  const query = z.object({ type: typeSchema.optional() }).parse(req.query);
  res.json(wallpaperService.random(req.user!.id, query.type));
});

wallpaperRoutes.get('/slots', (req, res) => {
  res.json(wallpaperService.slots(req.user!.id));
});

wallpaperRoutes.put('/slots/:type', (req, res) => {
  const type = typeSchema.parse(req.params.type);
  const { wallpaperId } = z.object({ wallpaperId: idString.nullable() }).parse(req.body ?? {});
  res.json(wallpaperService.setSlot(req.user!.id, type, wallpaperId));
});

wallpaperRoutes.get('/file/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const file = await wallpaperService.file(req.user!.id, id);
  const ext = file.filename.split('.').pop() ?? 'jpg';

  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type(file.mime ?? (ext === 'jpg' ? 'jpeg' : ext));
  res.sendFile(file.path, { dotfiles: 'allow' });
});

wallpaperRoutes.get('/thumb/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const file = await wallpaperService.thumbnail(req.user!.id, id);

  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('webp');
  res.sendFile(file, { dotfiles: 'allow' });
});

const WallpaperIdsInput = z.object({ ids: withBulkLimit(z.array(idString).min(1)) });

wallpaperRoutes.get('/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(60),
      limit: z.coerce.number().int().min(1).max(200).optional(),
      cursor: z.string().max(4096).optional(),
    })
    .parse(req.query);
  res.json(
    wallpaperService.trashList(
      req.user!.id,
      query.page,
      query.limit ?? query.pageSize,
      query.cursor,
    ),
  );
});

wallpaperRoutes.post('/trash/restore', (req, res) => {
  const input = WallpaperIdsInput.parse(req.body ?? {});
  const result = wallpaperService.restore(req.user!.id, input.ids);
  const slotUsers = new Set<string>();
  for (const id of input.ids) {
    for (const uid of wallpaperService.slotUsers(id)) slotUsers.add(uid);
  }
  notifyWallpaperChange(req.user!.id, result.ownerIds, slotUsers);
  wallpaperService.notifySlots(req.user!.id);
  res.json({ restored: result.restored });
});

wallpaperRoutes.post('/trash/purge', async (req, res) => {
  const input = WallpaperIdsInput.parse(req.body ?? {});
  const result = await wallpaperService.purge(req.user!.id, input.ids);
  notifyWallpaperChange(req.user!.id, result.ownerIds, result.slotUserIds);
  wallpaperService.notifySlots(req.user!.id);
  res.json({ purged: result.purged });
});

wallpaperRoutes.delete('/trash', async (req, res) => {
  const result = await wallpaperService.emptyTrash(req.user!.id);
  notifyWallpaperChange(req.user!.id, [], result.slotUserIds);
  wallpaperService.notifySlots(req.user!.id);
  res.json({ purged: result.purged });
});

wallpaperRoutes.post('/batch/favorite', async (req, res) => {
  const input = WallpaperIdsInput.extend({ favorite: z.boolean() }).parse(req.body ?? {});
  const result = await wallpaperService.favoriteMany(req.user!.id, input.ids, input.favorite);
  notifyWallpaperLibrary(req.user!.id);
  res.json(result);
});

wallpaperRoutes.post('/batch/delete', async (req, res) => {
  const input = WallpaperIdsInput.parse(req.body ?? {});
  const result = await wallpaperService.removeMany(req.user!.id, input.ids);
  const slotUsers = new Set<string>();
  for (const id of input.ids) {
    for (const uid of wallpaperService.slotUsers(id)) slotUsers.add(uid);
  }
  notifyWallpaperChange(req.user!.id, result.ownerIds, slotUsers);
  wallpaperService.notifySlots(req.user!.id);
  res.json({ removed: result.removed });
});

wallpaperRoutes.post('/batch/visibility', (req, res) => {
  const input = WallpaperIdsInput.extend({ visibility: visibilitySchema }).parse(req.body ?? {});
  const result = wallpaperService.setVisibilityMany(req.user!.id, input.ids, input.visibility);
  if (result.updated > 0) {
    const slotUsers = new Set<string>();
    for (const id of input.ids) {
      for (const uid of wallpaperService.slotUsers(id)) slotUsers.add(uid);
    }
    notifyWallpaperChange(req.user!.id, [], slotUsers);
  }
  res.json(result);
});

wallpaperRoutes.patch('/:id', (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const input = z
    .object({
      title: z.string().min(1).max(100).optional(),
      type: typeSchema.optional(),
      visibility: visibilitySchema.optional(),
    })
    .refine((value) => Object.keys(value).length > 0, '至少提供一个字段')
    .parse(req.body ?? {});

  const result = wallpaperService.update(req.user!.id, id, input);
  const slotUsers = new Set(wallpaperService.slotUsers(id));
  notifyWallpaperChange(req.user!.id, [result.ownerId], slotUsers);
  wallpaperService.notifySlots(req.user!.id);
  res.json(result);
});

wallpaperRoutes.post('/:id/favorite', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { favorite } = z.object({ favorite: z.boolean() }).parse(req.body ?? {});
  const result = await wallpaperService.favorite(req.user!.id, id, favorite);
  notifyWallpaperLibrary(req.user!.id);
  res.json(result);
});

wallpaperRoutes.post('/:id/copy', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const result = await wallpaperService.copy(req.user!.id, id);
  notifyWallpaperLibrary(req.user!.id);
  res.json(result);
});

wallpaperRoutes.delete('/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const ownerId = await wallpaperService.remove(req.user!.id, id);
  const slotUsers = new Set(wallpaperService.slotUsers(id));
  notifyWallpaperChange(req.user!.id, [ownerId], slotUsers);
  wallpaperService.notifySlots(req.user!.id);
  res.status(204).end();
});

/** 上传：单张图片，字段 type/title/visibility */
wallpaperRoutes.post('/upload', (req, res, next) => {
  const parser = busboy({
    headers: req.headers,
    limits: { files: 1, fileSize: getConfig().uploads.wallpaper, fields: 10 },
  });

  let type: WallpaperType | undefined;
  let title = '';
  let visibility: 'public' | 'private' = 'private';
  let contentType = '';
  let filename = '';
  let buffer: Buffer | null = null;
  let sizeExceeded = false;
  let aborted = false;

  // 客户端取消（xhr.abort）时不要把半截图片落库
  req.on('aborted', () => {
    aborted = true;
  });
  res.on('close', () => {
    if (!res.writableEnded) aborted = true;
  });

  parser.on('field', (name, value) => {
    if (name === 'type' && (value === 'desktop' || value === 'mobile')) type = value;
    if (name === 'title') title = value;
    if (name === 'visibility' && (value === 'public' || value === 'private')) visibility = value;
  });

  parser.on('file', (_name, stream, info) => {
    contentType = info.mimeType ?? '';
    filename = info.filename ?? '';
    const chunks: Buffer[] = [];

    stream.on('data', (chunk: Buffer) => {
      chunks.push(chunk);
    });

    stream.on('end', () => {
      if (!sizeExceeded) buffer = Buffer.concat(chunks);
    });

    stream.on('limit', () => {
      sizeExceeded = true;
    });
  });

  parser.on('error', (error) => next(error));

  parser.on('close', () => {
    void (async () => {
      if (aborted) return;
      try {
        if (sizeExceeded) throw AppError.badRequest('图片大小超过系统限制');
        if (!buffer) throw AppError.badRequest('请选择图片文件');

        const fallback = filename.replace(/\.[^.]+$/, '');
        const item = await wallpaperService.save(
          req.user!.id,
          buffer,
          contentType,
          title || fallback,
          type,
          visibility,
        );
        notifyWallpaperChange(req.user!.id);
        res.status(201).json(item);
      } catch (error) {
        next(error);
      }
    })();
  });

  req.pipe(parser);
});
