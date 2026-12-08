import { Router } from 'express';
import busboy from 'busboy';
import { z } from 'zod';

import { getConfig } from '../../config/index.js';
import { requireAuth } from '../../middleware/auth.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { isUlid } from '../../utils/id.js';
import { wallpaperService, type WallpaperType } from './service.js';

export const wallpaperRoutes = Router();
wallpaperRoutes.use(requireAuth);

/** 壁纸库变更：一次操作/批量操作只通知一次 */
function notifyWallpaperLibrary(userId: string): void {
  publishToUser(userId, 'wallpapers', { type: 'library' });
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
    })
    .parse(req.query);
  res.json(
    wallpaperService.list(req.user!.id, query.scope, query.type, query.page, query.pageSize),
  );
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

wallpaperRoutes.get('/display/:id', async (req, res) => {
  const { id } = z.object({ id: idString }).parse(req.params);
  const { w, h } = z
    .object({
      w: z.coerce.number().int().min(320).max(3840).default(1920),
      h: z.coerce.number().int().min(240).max(2400).default(1080),
    })
    .parse(req.query);
  const file = await wallpaperService.display(req.user!.id, id, w, h);

  res.setHeader('Cache-Control', 'private, max-age=31536000, immutable');
  res.setHeader('X-Content-Type-Options', 'nosniff');
  res.type('webp');
  res.sendFile(file, { dotfiles: 'allow' });
});

const WallpaperIdsInput = z.object({ ids: z.array(idString).min(1).max(200) });

wallpaperRoutes.get('/trash', (req, res) => {
  const query = z
    .object({
      page: z.coerce.number().int().min(1).default(1),
      pageSize: z.coerce.number().int().min(1).max(200).default(60),
    })
    .parse(req.query);
  res.json(wallpaperService.trashList(req.user!.id, query.page, query.pageSize));
});

wallpaperRoutes.post('/trash/restore', (req, res) => {
  const input = WallpaperIdsInput.parse(req.body ?? {});
  const result = wallpaperService.restore(req.user!.id, input.ids);
  notifyWallpaperLibrary(req.user!.id);
  wallpaperService.notifySlots(req.user!.id);
  res.json(result);
});

wallpaperRoutes.post('/trash/purge', async (req, res) => {
  const input = WallpaperIdsInput.parse(req.body ?? {});
  const result = await wallpaperService.purge(req.user!.id, input.ids);
  notifyWallpaperLibrary(req.user!.id);
  wallpaperService.notifySlots(req.user!.id);
  res.json(result);
});

wallpaperRoutes.delete('/trash', async (req, res) => {
  const result = await wallpaperService.emptyTrash(req.user!.id);
  notifyWallpaperLibrary(req.user!.id);
  wallpaperService.notifySlots(req.user!.id);
  res.json(result);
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
  notifyWallpaperLibrary(req.user!.id);
  wallpaperService.notifySlots(req.user!.id);
  res.json(result);
});

wallpaperRoutes.post('/batch/visibility', (req, res) => {
  const input = WallpaperIdsInput.extend({ visibility: visibilitySchema }).parse(req.body ?? {});
  const result = wallpaperService.setVisibilityMany(req.user!.id, input.ids, input.visibility);
  if (result.updated > 0) notifyWallpaperLibrary(req.user!.id);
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
  notifyWallpaperLibrary(req.user!.id);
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
  await wallpaperService.remove(req.user!.id, id);
  notifyWallpaperLibrary(req.user!.id);
  wallpaperService.notifySlots(req.user!.id);
  res.status(204).end();
});

/** 上传：单张图片，字段 type/title/visibility */
wallpaperRoutes.post('/upload', (req, res, next) => {
  const parser = busboy({
    headers: req.headers,
    limits: { files: 1, fileSize: getConfig().uploads.wallpaper, fields: 10 },
  });

  let type: WallpaperType = 'desktop';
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
    let total = 0;

    stream.on('data', (chunk: Buffer) => {
      total += chunk.length;
      if (total > 20 * 1024 * 1024) {
        sizeExceeded = true;
        stream.resume();
        return;
      }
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
        notifyWallpaperLibrary(req.user!.id);
        res.status(201).json(item);
      } catch (error) {
        next(error);
      }
    })();
  });

  req.pipe(parser);
});
