import { relative, sep } from 'node:path';

import { hashPassword, verifyPassword } from '../../auth/password.js';
import { getConfig } from '../../config/index.js';
import { CONFIG_DIR_NAME, TRASH_DIR_NAME } from '../../config/paths.js';
import { transaction } from '../../db/client.js';
import { bookmarkGroupRepo, bookmarkRepo, type BookmarkRow } from '../../db/repos/bookmark.repo.js';
import { musicRepo } from '../../db/repos/music.repo.js';
import { noteRepo } from '../../db/repos/note.repo.js';
import { notebookRepo } from '../../db/repos/notebook.repo.js';
import {
  shareRepo,
  type ShareKind,
  type ShareListCursor,
  type ShareRow,
} from '../../db/repos/share.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { decodeCursor, encodeCursor, toCursorPage } from '../../utils/cursor.js';
import { AppError } from '../../utils/errors.js';
import { ulid, randomToken } from '../../utils/id.js';
import { nowMs } from '../../utils/time.js';
import { bookmarkIconPath, bookmarkService } from '../bookmarks/service.js';
import {
  baseName,
  isWithinRoot,
  normalizeRelRead,
  resolveExisting,
  type ResolvedPath,
} from '../files/paths.js';
import { filesService } from '../files/service.js';
import { blobPath, libraryService } from '../library/service.js';
import { musicCoverThumbnail } from '../music/thumbnails.js';
import { musicService } from '../music/service.js';
import { noteService } from '../notes/service.js';
import { startTask } from '../tasks/service.js';
import { publishToUser } from '../../realtime/hub.js';

function maxExpireHours(): number {
  return getConfig().limits.shares.maxExpireDays * 24;
}

function assertExpireHours(hours: number): void {
  if (!Number.isFinite(hours) || hours <= 0) {
    throw AppError.badRequest('有效期不合法');
  }
  const max = maxExpireHours();
  if (hours > max) {
    throw AppError.badRequest(`有效期不能超过 ${Math.max(1, Math.floor(max / 24))} 天`);
  }
}
const TOKEN_BYTES = 18;

function publishShares(userId: string): void {
  publishToUser(userId, 'shares', { type: 'shares' });
}

export interface CreateShareInput {
  kind: 'file' | 'note' | 'bookmark_group' | 'playlist' | 'notebook';
  target: string;
  expiresHours?: number | null;
  password?: string;
  allowPrivateTracks?: boolean;
}

export interface UpdateShareInput {
  expiresHours?: number | null;
  password?: string;
  allowPrivateTracks?: boolean;
}

function monthStart(now = nowMs()): number {
  const date = new Date(now);
  return new Date(date.getFullYear(), date.getMonth(), 1).getTime();
}

const EXPIRED_SHARE_RETENTION_MS = 30 * 24 * 60 * 60 * 1000;

/** 清理上月及更早的已撤销分享，以及保留期满的过期分享 */
export function cleanupRevokedShares(): number {
  const now = nowMs();
  return (
    shareRepo.pruneRevoked(monthStart(now)) +
    shareRepo.pruneExpired(now - EXPIRED_SHARE_RETENTION_MS)
  );
}

/** 笔记、分类、分组、歌单改名后分享页与分享列表都展示实时名称 */
function liveShareTitle(row: ShareRow): string {
  if (row.kind === 'note') {
    const note = noteRepo.findById(row.user_id, row.target_id);
    return note ? note.title || '无标题笔记' : row.title;
  }
  if (row.kind === 'notebook') {
    return notebookRepo.findOwned(row.user_id, row.target_id)?.name || row.title;
  }
  if (row.kind === 'bookmark_group') {
    return bookmarkGroupRepo.findOwned(row.user_id, row.target_id)?.name || row.title;
  }
  if (row.kind === 'playlist') {
    return musicRepo.findPlaylist(row.user_id, row.target_id)?.name || row.title;
  }
  return row.title;
}

function view(row: ShareRow) {
  return {
    id: row.id,
    kind: row.kind,
    target: row.target_id,
    title: liveShareTitle(row),
    token: row.token,
    url: `/s/${row.token}`,
    hasPassword: Boolean(row.password_hash),
    allowPrivateTracks: row.allow_private_tracks === 1,
    expiresAt: row.expires_at,
    createdAt: row.created_at,
    lastAccessAt: row.last_access_at,
    views: row.views,
    downloads: row.downloads,
  };
}

function resolveShare(token: string): ShareRow {
  const row = shareRepo.findByToken(token);
  if (!row) throw AppError.notFound('分享不存在或已取消');
  if (row.expires_at !== null && row.expires_at <= nowMs()) {
    throw AppError.notFound('分享链接已过期');
  }
  const owner = userRepo.findById(row.user_id);
  if (!owner || owner.status !== 'active') {
    throw AppError.notFound('分享不存在或已取消');
  }
  return row;
}

/** 分享路径永远不能进入系统配置目录（包括通过符号链接实际落到配置目录） */
function assertShareablePath(rel: string): void {
  const first = normalizeRelRead(rel).split('/').filter(Boolean)[0]?.toLowerCase();
  if (first === CONFIG_DIR_NAME) throw AppError.notFound('分享路径不存在');
}

function assertShareableResolved(resolved: Pick<ResolvedPath, 'rootReal' | 'real' | 'rel'>): void {
  assertShareablePath(resolved.rel);
  const relReal = relative(resolved.rootReal, resolved.real);
  if (
    relReal === '..' ||
    relReal.startsWith(`..${sep}`) ||
    relReal.startsWith('/') ||
    /^[A-Za-z]:/.test(relReal)
  ) {
    throw AppError.notFound('分享路径不存在');
  }
  const firstReal = relReal.split(sep).filter(Boolean)[0]?.toLowerCase();
  if (firstReal === CONFIG_DIR_NAME || firstReal === TRASH_DIR_NAME) {
    throw AppError.notFound('分享路径不存在');
  }
}

/** 目录分享的访问边界是分享目录本身，而不是分享者的整个用户根目录 */
async function resolveShareDirRoot(row: ShareRow): Promise<string> {
  const resolved = await resolveExisting(row.user_id, row.target_id).catch(() => null);
  if (!resolved?.targetStat?.isDirectory()) throw AppError.notFound('分享的目录不存在');
  assertShareableResolved(resolved);
  return resolved.real;
}

function assertWithinShare(
  shareRootReal: string,
  resolved: Pick<ResolvedPath, 'rootReal' | 'real' | 'rel'>,
): void {
  assertShareableResolved(resolved);
  if (!isWithinRoot(shareRootReal, resolved.real)) {
    throw AppError.notFound('分享路径不存在');
  }
}

async function assertPassword(
  row: ShareRow,
  password: string | undefined,
  unlocked: boolean,
): Promise<void> {
  if (!row.password_hash || unlocked) return;
  const matched = password
    ? await verifyPassword(password, row.password_hash).catch(() => false)
    : false;
  if (!matched) {
    throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
  }
}

function notePayload(row: ShareRow) {
  const note = noteRepo.findById(row.user_id, row.target_id);
  if (!note) throw AppError.notFound('分享的笔记不存在');
  return {
    note: {
      id: note.id,
      title: note.title,
      content: note.content,
      tags: note.tags_text ? note.tags_text.split(' ') : [],
      updatedAt: note.updated_at,
    },
  };
}

function notebookPayload(row: ShareRow) {
  const notebook = notebookRepo.findOwned(row.user_id, row.target_id);
  if (!notebook) throw AppError.notFound('分享的笔记分类不存在');
  return {
    notebook: {
      id: notebook.id,
      name: notebook.name,
      updatedAt: notebook.updated_at,
    },
  };
}

/** 被分享分类及其所有子分类的 id */
function notebookSubtreeIds(userId: string, rootId: string): Set<string> {
  const all = notebookRepo.listByUser(userId);
  const children = new Map<string, string[]>();
  for (const item of all) {
    if (!item.parent_id) continue;
    const list = children.get(item.parent_id) ?? [];
    list.push(item.id);
    children.set(item.parent_id, list);
  }

  const ids = new Set<string>([rootId]);
  const queue = [rootId];
  while (queue.length > 0) {
    const current = queue.shift()!;
    for (const child of children.get(current) ?? []) {
      if (ids.has(child)) continue;
      ids.add(child);
      queue.push(child);
    }
  }
  return ids;
}

function assertNotebookInShare(userId: string, rootId: string, folderId: string): void {
  if (!notebookSubtreeIds(userId, rootId).has(folderId)) {
    throw AppError.notFound('分类不存在');
  }
}

function bookmarkGroupContext(row: ShareRow) {
  const group = bookmarkGroupRepo.findOwned(row.user_id, row.target_id);
  if (!group) throw AppError.notFound('分享的分组不存在');

  const groups = bookmarkGroupRepo.listByUser(row.user_id);
  const ids = new Set<string>([group.id]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const item of groups) {
      if (item.parent_id && ids.has(item.parent_id) && !ids.has(item.id)) {
        ids.add(item.id);
        grew = true;
      }
    }
  }

  return {
    group,
    groups: groups.filter((item) => ids.has(item.id)),
    ids,
  };
}

function splitBookmarkTags(tagsText: string): string[] {
  return tagsText ? tagsText.split(/\s+/).filter(Boolean) : [];
}

function publicBookmark(row: ShareRow, item: BookmarkRow) {
  return {
    id: item.id,
    title: item.title,
    url: item.url,
    description: item.description,
    tags: splitBookmarkTags(item.tags_text),
    iconUrl: item.icon ? `/api/public/shares/${row.token}/icon/${item.id}` : '',
    createdAt: item.created_at,
  };
}

function bookmarkGroupPayload(row: ShareRow) {
  const { group, groups, ids } = bookmarkGroupContext(row);

  return {
    group: {
      id: group.id,
      name: group.name,
      icon: group.icon,
    },
    groups: groups.map((item) => ({ id: item.id, name: item.name, parentId: item.parent_id })),
    total: bookmarkRepo.countByGroups(row.user_id, [...ids]),
  };
}

function bookmarkPagePayload(row: ShareRow, page: number, pageSize: number, rawCursor?: string) {
  const { ids } = bookmarkGroupContext(row);
  const total = bookmarkRepo.countByGroups(row.user_id, [...ids]);
  const scope = `public:bookmarks:${row.id}`;

  if (rawCursor) {
    const values = decodeCursor(rawCursor, scope);
    if (
      !values ||
      typeof values[0] !== 'number' ||
      typeof values[1] !== 'number' ||
      typeof values[2] !== 'string'
    ) {
      throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
    }
    const pageData = toCursorPage(
      bookmarkRepo.listAfterByGroups(
        row.user_id,
        [...ids],
        { sortOrder: values[0], timestamp: values[1], id: values[2] },
        pageSize + 1,
      ),
      pageSize,
      (item) => encodeCursor(scope, [item.sort_order, item.updated_at, item.id]),
    );
    return {
      items: pageData.items.map((item) => publicBookmark(row, item)),
      total,
      page: 1,
      pageSize,
      nextCursor: pageData.nextCursor,
    };
  }

  const { rows } = bookmarkRepo.listPageByGroups(
    row.user_id,
    [...ids],
    pageSize,
    (page - 1) * pageSize,
  );
  const last = rows[rows.length - 1];

  return {
    items: rows.map((item) => publicBookmark(row, item)),
    total,
    page,
    pageSize,
    nextCursor:
      page * pageSize < total && last
        ? encodeCursor(scope, [last.sort_order, last.updated_at, last.id])
        : null,
  };
}

export interface SaveShareInput {
  name?: string;
  bookmarkId?: string;
  groupId?: string;
  notebookId?: string;
  trackId?: string;
  playlistId?: string;
  entryPath?: string;
  destPath?: string;
}

async function saveSharedNote(row: ShareRow, userId: string, notebookId?: string) {
  const note = noteRepo.findById(row.user_id, row.target_id);
  if (!note) throw AppError.notFound('分享的笔记不存在');
  const created = noteService.create(
    userId,
    {
      title: note.title,
      content: note.content,
      tags: note.tags_text ? note.tags_text.split(' ') : [],
      notebookId: notebookId ?? null,
    },
    true,
    true,
  );
  return { kind: 'note' as const, note: created };
}

async function saveSharedPlaylist(row: ShareRow, userId: string, input: SaveShareInput) {
  if (input.trackId) {
    const track = await musicService.saveSharedTrack(
      userId,
      row.target_id,
      input.trackId,
      row.allow_private_tracks === 1,
      input.playlistId,
    );
    return { kind: 'track' as const, track };
  }

  const playlist = await musicService.copySharedPlaylist(
    userId,
    row.target_id,
    row.allow_private_tracks === 1,
    input.name,
    input.playlistId,
  );
  return { kind: 'playlist' as const, playlist };
}

async function saveSharedBookmarks(
  row: ShareRow,
  userId: string,
  bookmarkId?: string,
  groupId?: string,
) {
  const { group, groups, ids } = bookmarkGroupContext(row);

  if (bookmarkId) {
    const source = bookmarkRepo.findOwned(row.user_id, bookmarkId);
    if (!source || !source.group_id || !ids.has(source.group_id)) {
      throw AppError.notFound('分享的书签不存在');
    }
    const bookmark = await bookmarkService.copySharedBookmark(userId, {
      title: source.title,
      url: source.url,
      description: source.description,
      tags: splitBookmarkTags(source.tags_text),
      icon: source.icon,
      groupId: groupId ?? null,
    });
    return { kind: 'bookmark' as const, bookmark };
  }

  const bookmarks = bookmarkRepo
    .listByUser(row.user_id)
    .filter((item) => item.group_id && ids.has(item.group_id));
  const result = bookmarkService.copySharedGroup(
    userId,
    {
      rootId: group.id,
      name: group.name,
      groups: groups.map((item) => ({
        id: item.id,
        parentId: item.parent_id,
        name: item.name,
      })),
      bookmarks: bookmarks.map((item) => ({
        groupId: item.group_id,
        title: item.title,
        url: item.url,
        description: item.description,
        tags: splitBookmarkTags(item.tags_text),
        createdAt: item.created_at,
        icon: item.icon,
      })),
    },
    groupId ?? null,
  );
  await Promise.all(
    result.iconRefs.map((item) =>
      libraryService.setRef('bookmark_icon', item.id, userId, item.icon),
    ),
  );
  return { kind: 'bookmarks' as const, group: result.group, bookmarks: result.bookmarks };
}

async function saveSharedFile(row: ShareRow, userId: string, destPath = '/', entryPath?: string) {
  assertShareablePath(row.target_id);
  if (row.kind === 'file') {
    const resolved = await resolveExisting(row.user_id, row.target_id);
    assertShareableResolved(resolved);
    const result = await filesService.saveSharedPath(
      userId,
      row.user_id,
      row.target_id,
      destPath,
      undefined,
      assertShareableResolved,
    );
    return { kind: 'file' as const, result };
  }

  const shareRootReal = await resolveShareDirRoot(row);
  const sourceRel = entryPath
    ? normalizeRelRead(
        `${row.target_id === '/' ? '' : row.target_id}/${normalizeRelRead(entryPath)}`,
      )
    : row.target_id;
  assertShareablePath(sourceRel);
  if (entryPath) {
    const resolved = await resolveExisting(row.user_id, sourceRel);
    assertWithinShare(shareRootReal, resolved);
    if (resolved.targetStat?.isFile()) {
      const result = await filesService.saveSharedPath(
        userId,
        row.user_id,
        sourceRel,
        destPath,
        undefined,
        (current) => assertWithinShare(shareRootReal, current),
      );
      return { kind: 'file' as const, result };
    }
  } else {
    const resolved = await resolveExisting(row.user_id, sourceRel);
    assertWithinShare(shareRootReal, resolved);
  }
  const task = startTask(
    userId,
    { app: 'files', type: 'copy', title: `保存分享「${liveShareTitle(row)}」` },
    async (context) =>
      filesService.saveSharedPath(userId, row.user_id, sourceRel, destPath, context, (current) =>
        assertWithinShare(shareRootReal, current),
      ),
  );
  return { kind: 'task' as const, task };
}

function playlistPayload(row: ShareRow) {
  const playlist = musicRepo.findPlaylist(row.user_id, row.target_id);
  if (!playlist) throw AppError.notFound('分享的歌单不存在');

  const tracks =
    row.allow_private_tracks === 1
      ? musicRepo.listPlaylistTracks(playlist.id, row.user_id)
      : musicRepo.listPlaylistTracks(playlist.id, '');
  return {
    playlist: {
      id: playlist.id,
      name: playlist.name,
      visibility: playlist.visibility,
      trackCount: tracks.length,
    },
    tracks: tracks.map((track) => ({
      id: track.id,
      title: track.title,
      artist: track.artist,
      album: track.album,
      duration: track.duration,
      hasLyrics: track.lyrics.length > 0,
      hasVideo: Boolean(track.video_path),
      videoSize: track.video_size,
      coverUrl: track.cover ? `/api/public/shares/${row.token}/cover/${track.id}` : '',
      streamUrl: `/api/public/shares/${row.token}/stream/${track.id}`,
      videoUrl: track.video_path
        ? `/api/public/shares/${row.token}/video/${track.id}?v=${track.video_path.slice(0, 12)}`
        : '',
    })),
  };
}

async function filePayload(row: ShareRow, page = 1, pageSize = 100) {
  if (row.kind === 'file') {
    return { share: {}, path: '', entries: [], total: 0, page, pageSize };
  }
  const resolved = await resolveExisting(row.user_id, row.target_id);
  assertShareableResolved(resolved);

  const listing = await filesService.list(row.user_id, row.target_id, { page, pageSize });
  const prefix = row.target_id === '/' ? '/' : `${row.target_id}/`;
  return {
    path: '',
    entries: listing.entries.map((entry) => ({
      name: entry.name,
      relPath: entry.path.startsWith(prefix) ? entry.path.slice(prefix.length) : entry.name,
      kind: entry.kind,
      size: entry.size,
      mtime: entry.mtime,
      mime: entry.mime,
      ext: entry.ext,
    })),
    total: listing.total,
    page: listing.page,
    pageSize: listing.pageSize,
  };
}

/** 公开分享页的分享者信息：只暴露昵称、用户名和头像 */
function publicOwner(row: ShareRow) {
  const owner = userRepo.findById(row.user_id);
  if (!owner) return null;
  return {
    displayName: owner.display_name || owner.username,
    username: owner.username,
    avatar: owner.avatar
      ? `/api/public/shares/${row.token}/owner/avatar?v=${owner.updated_at}`
      : '',
  };
}

function publicShareBase(row: ShareRow, viewerId?: string) {
  return {
    share: {
      kind: row.kind,
      title: liveShareTitle(row),
      createdAt: row.created_at,
      expiresAt: row.expires_at,
      hasPassword: Boolean(row.password_hash),
    },
    owner: publicOwner(row),
    viewerIsOwner: Boolean(viewerId && viewerId === row.user_id),
  };
}

async function buildPayload(row: ShareRow, viewerId?: string) {
  const base = publicShareBase(row, viewerId);

  if (row.kind === 'file' || row.kind === 'dir') return { ...base, ...(await filePayload(row)) };
  if (row.kind === 'note') return { ...base, ...notePayload(row) };
  if (row.kind === 'notebook') return { ...base, ...notebookPayload(row) };
  if (row.kind === 'bookmark_group') return { ...base, ...bookmarkGroupPayload(row) };
  return { ...base, ...playlistPayload(row) };
}

async function publicDirListing(
  row: ShareRow,
  relPath: string | undefined,
  page = 1,
  pageSize = 100,
  cursor?: string,
) {
  const currentRel = relPath ? normalizeRelRead(relPath).replace(/^\//, '') : '';
  const target = currentRel
    ? normalizeRelRead(`${row.target_id === '/' ? '' : row.target_id}/${currentRel}`)
    : row.target_id;
  const shareRootReal = await resolveShareDirRoot(row);
  const resolved = await resolveExisting(row.user_id, target).catch(() => null);
  if (!resolved?.targetStat?.isDirectory()) throw AppError.notFound('分享的目录不存在');
  assertWithinShare(shareRootReal, resolved);

  const listing = await filesService.list(row.user_id, target, { page, pageSize, cursor });
  const prefix = row.target_id === '/' ? '/' : `${row.target_id}/`;
  return {
    path: currentRel,
    entries: listing.entries.map((entry) => ({
      name: entry.name,
      relPath: entry.path.startsWith(prefix) ? entry.path.slice(prefix.length) : entry.name,
      kind: entry.kind,
      size: entry.size,
      mtime: entry.mtime,
      mime: entry.mime,
      ext: entry.ext,
    })),
    total: listing.total,
    page: listing.page,
    pageSize: listing.pageSize,
    nextCursor: listing.nextCursor,
  };
}

export const shareService = {
  options() {
    return { maxExpireDays: getConfig().limits.shares.maxExpireDays };
  },

  async create(userId: string, input: CreateShareInput) {
    const now = nowMs();
    let kind: ShareKind = input.kind;
    let target = input.target.trim();
    let title = '';

    if (input.kind === 'file') {
      const resolved = await resolveExisting(userId, target);
      assertShareableResolved(resolved);
      if (resolved.rel === '/') throw AppError.badRequest('不能分享根目录');
      target = resolved.rel;
      kind = resolved.targetStat?.isDirectory() ? 'dir' : 'file';
      title = baseName(resolved.rel) || '根目录';
    } else if (input.kind === 'note') {
      const note = noteRepo.findById(userId, target);
      if (!note) throw AppError.notFound('笔记不存在');
      title = note.title || '无标题笔记';
    } else if (input.kind === 'bookmark_group') {
      const group = bookmarkGroupRepo.findOwned(userId, target);
      if (!group) throw AppError.notFound('分组不存在');
      title = group.name;
    } else if (input.kind === 'playlist') {
      const playlist = musicRepo.findPlaylist(userId, target);
      if (!playlist) throw AppError.notFound('歌单不存在');
      title = playlist.name;
    } else if (input.kind === 'notebook') {
      const notebook = notebookRepo.findOwned(userId, target);
      if (!notebook) throw AppError.notFound('笔记分类不存在');
      title = notebook.name;
    } else {
      throw AppError.badRequest('分享类型不正确');
    }

    const expiresHours = input.expiresHours ?? null;
    if (expiresHours !== null) assertExpireHours(expiresHours);

    const password = (input.password ?? '').trim();
    if (password.length > 128) throw AppError.badRequest('密码过长');
    // 先完成异步哈希，再同步做月度配额检查与插入，避免并发请求同时越过上限
    const passwordHash = password ? await hashPassword(password) : '';

    const monthlyLimit = getConfig().shares.monthlyLimit;
    if (monthlyLimit > 0) {
      const used = shareRepo.countCreatedSince(userId, monthStart(now));
      if (used >= monthlyLimit) {
        throw AppError.badRequest(`本月最多创建 ${monthlyLimit} 条分享`);
      }
    }

    const row = shareRepo.insert({
      id: ulid(),
      userId,
      kind,
      targetId: target,
      token: randomToken(TOKEN_BYTES),
      title,
      passwordHash,
      allowPrivateTracks: Boolean(input.allowPrivateTracks),
      expiresAt: expiresHours === null ? null : now + expiresHours * 3600_000,
      now,
    });

    publishShares(userId);
    return view(row);
  },

  list(
    userId: string,
    kinds: ShareKind[] | undefined,
    page: number,
    pageSize: number,
    rawCursor?: string,
  ) {
    const total = shareRepo.countByUser(userId, kinds);
    const used = shareRepo.countCreatedSince(userId, monthStart());
    const limit = getConfig().shares.monthlyLimit;
    const monthly = { used, limit };
    const scope = `shares:list:${kinds?.slice().sort().join(',') ?? 'all'}`;

    if (rawCursor) {
      const values = decodeCursor(rawCursor, scope);
      if (!values || typeof values[0] !== 'number' || typeof values[1] !== 'string') {
        throw AppError.badRequest('分页游标无效', 'CURSOR_INVALID');
      }
      const cursor: ShareListCursor = { createdAt: values[0], id: values[1] };
      const pageData = toCursorPage(
        shareRepo.listAfter(userId, kinds, cursor, pageSize + 1),
        pageSize,
        (row) => encodeCursor(scope, [row.created_at, row.id]),
      );
      return {
        items: pageData.items.map(view),
        total,
        page: 1,
        pageSize,
        nextCursor: pageData.nextCursor,
        monthly,
      };
    }

    const offset = (page - 1) * pageSize;
    const rows = shareRepo.listByUser(userId, kinds, pageSize, offset);
    const last = rows[rows.length - 1];
    return {
      items: rows.map(view),
      total,
      page,
      pageSize,
      nextCursor:
        page * pageSize < total && last ? encodeCursor(scope, [last.created_at, last.id]) : null,
      monthly,
    };
  },

  async update(userId: string, id: string, input: UpdateShareInput) {
    const row = shareRepo.findOwned(userId, id);
    if (!row) throw AppError.notFound('分享不存在');

    let passwordHash = row.password_hash;
    if (input.password !== undefined) {
      const password = input.password.trim();
      if (password.length > 128) throw AppError.badRequest('密码过长');
      passwordHash = password ? await hashPassword(password) : '';
    }

    let allowPrivateTracks = row.allow_private_tracks === 1;
    if (input.allowPrivateTracks !== undefined && row.kind === 'playlist') {
      allowPrivateTracks = input.allowPrivateTracks;
    }

    let expiresAt = row.expires_at;
    if (input.expiresHours !== undefined) {
      if (input.expiresHours === null) {
        expiresAt = null;
      } else {
        assertExpireHours(input.expiresHours);
        expiresAt = nowMs() + input.expiresHours * 3600_000;
      }
    }

    const updated = shareRepo.update({
      userId,
      id,
      passwordHash,
      allowPrivateTracks,
      expiresAt,
    });
    if (!updated) throw AppError.notFound('分享不存在');
    publishShares(userId);
    return view(updated);
  },

  revoke(userId: string, id: string): void {
    if (!shareRepo.findOwned(userId, id)) throw AppError.notFound('分享不存在');
    shareRepo.remove(userId, id, nowMs());
    publishShares(userId);
  },

  revokeMany(userId: string, ids: string[]): number {
    const unique = [...new Set(ids)];
    const now = nowMs();
    const removed = transaction(() => {
      let count = 0;
      for (const id of unique) count += shareRepo.remove(userId, id, now);
      return count;
    });
    if (removed > 0) publishShares(userId);
    return removed;
  },

  async publicView(
    token: string,
    password?: string,
    relPath?: string,
    unlocked = false,
    page = 1,
    pageSize = 100,
    cursor?: string,
    viewerId?: string,
  ) {
    const row = resolveShare(token);
    await assertPassword(row, password, unlocked);

    const base = publicShareBase(row, viewerId);

    if (row.kind === 'file') {
      const resolved = await resolveExisting(row.user_id, row.target_id).catch(() => null);
      if (!resolved?.targetStat?.isFile()) throw AppError.notFound('分享的文件不存在');
      assertShareableResolved(resolved);
      shareRepo.touch(row.id, nowMs());
      return { ...base, path: '', entries: [], total: 0, page, pageSize, nextCursor: null };
    }

    if (row.kind === 'dir') {
      const listing = await publicDirListing(row, relPath, page, pageSize, cursor);
      // 目录分享只在首次打开根目录时计一次访问，翻子目录 / 加载更多不重复累加
      if (!relPath && !cursor && page === 1) shareRepo.touch(row.id, nowMs());
      return { ...base, ...listing };
    }

    const payload = await buildPayload(row, viewerId);
    shareRepo.touch(row.id, nowMs());
    return payload;
  },

  /** 公开的书签分组：游标读取分享分组子树内的书签 */
  async publicBookmarkPage(
    token: string,
    page: number,
    pageSize: number,
    password?: string,
    unlocked = false,
    cursor?: string,
  ) {
    const row = resolveShare(token);
    await assertPassword(row, password, unlocked);
    if (row.kind !== 'bookmark_group') throw AppError.notFound('分享不是书签');
    return bookmarkPagePayload(row, page, pageSize, cursor);
  },

  /** 登录用户把公开分享保存到自己的空间 */
  async saveShared(
    token: string,
    userId: string,
    input: SaveShareInput,
    password?: string,
    unlocked = false,
  ) {
    const row = resolveShare(token);
    await assertPassword(row, password, unlocked);
    if (row.user_id === userId) throw AppError.badRequest('不能保存自己的分享');

    if (row.kind === 'note') return saveSharedNote(row, userId, input.notebookId);
    if (row.kind === 'playlist') return saveSharedPlaylist(row, userId, input);
    if (row.kind === 'bookmark_group') {
      return saveSharedBookmarks(row, userId, input.bookmarkId, input.groupId);
    }
    if (row.kind === 'file' || row.kind === 'dir') {
      return saveSharedFile(row, userId, input.destPath || '/', input.entryPath);
    }
    throw AppError.notFound('分享类型不支持保存');
  },

  resolve(token: string): ShareRow {
    return resolveShare(token);
  },

  /** 公开的笔记分类：按需加载某个文件夹或笔记的直接子节点 */
  async publicNotebookChildren(
    token: string,
    parentId: string | undefined,
    cursor: string | undefined,
    password?: string,
    unlocked = false,
  ) {
    const row = resolveShare(token);
    await assertPassword(row, password, unlocked);
    if (row.kind !== 'notebook') throw AppError.notFound('分享不是笔记分类');

    const root = notebookRepo.findOwned(row.user_id, row.target_id);
    if (!root) throw AppError.notFound('分享的笔记分类不存在');

    const target = parentId || root.id;
    let parentType: 'folder' | 'note' = 'folder';

    if (parentId) {
      const folder = notebookRepo.findOwned(row.user_id, parentId);
      if (folder) {
        assertNotebookInShare(row.user_id, root.id, parentId);
      } else {
        // 展开子笔记时传进来的是笔记 ID，需要确认它在分享分类的子树内
        const note = noteRepo.findById(row.user_id, parentId);
        if (!note || !note.notebook_id) throw AppError.notFound('笔记不存在');
        if (!notebookSubtreeIds(row.user_id, root.id).has(note.notebook_id)) {
          throw AppError.notFound('笔记不存在');
        }
        parentType = 'note';
      }
    }

    return noteService.treeChildren(row.user_id, {
      parentType,
      parentId: target,
      cursor,
      limit: 50,
    });
  },

  /** 公开的笔记分类：读取分类内某篇笔记 */
  publicNotebookNote(token: string, noteId: string, unlocked = false) {
    const row = resolveShare(token);
    if (row.password_hash && !unlocked) {
      throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
    }
    if (row.kind !== 'notebook') throw AppError.notFound('分享不是笔记分类');

    const root = notebookRepo.findOwned(row.user_id, row.target_id);
    if (!root) throw AppError.notFound('分享的笔记分类不存在');

    const note = noteRepo.findById(row.user_id, noteId);
    if (!note || !note.notebook_id) throw AppError.notFound('笔记不存在');
    if (!notebookSubtreeIds(row.user_id, root.id).has(note.notebook_id)) {
      throw AppError.notFound('笔记不存在');
    }

    return {
      note: {
        id: note.id,
        title: note.title,
        content: note.content,
        tags: note.tags_text ? note.tags_text.split(' ') : [],
        updatedAt: note.updated_at,
      },
    };
  },

  async publicDownload(token: string, relPath: string | undefined, unlocked = false) {
    const row = resolveShare(token);
    await assertPassword(row, undefined, unlocked);
    if (row.kind !== 'file' && row.kind !== 'dir') throw AppError.notFound('分享不是文件');

    let target = row.target_id;
    let shareRootReal: string | null = null;
    if (row.kind === 'dir') {
      if (!relPath) throw AppError.badRequest('缺少文件路径');
      shareRootReal = await resolveShareDirRoot(row);
      target = normalizeRelRead(
        `${row.target_id === '/' ? '' : row.target_id}/${relPath.replace(/^\/+/, '')}`,
      );
    } else if (relPath) {
      throw AppError.badRequest('文件分享不需要路径');
    }
    const resolved = await resolveExisting(row.user_id, target);
    if (shareRootReal) assertWithinShare(shareRootReal, resolved);
    else assertShareableResolved(resolved);
    if (!resolved.targetStat?.isFile()) throw AppError.badRequest('不是文件');

    shareRepo.countDownload(row.id, nowMs());
    return { abs: resolved.real, name: baseName(resolved.rel), rel: resolved.rel };
  },

  publicBookmarkIcon(token: string, bookmarkId: string, unlocked = false) {
    const row = resolveShare(token);
    if (row.password_hash && !unlocked) {
      throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
    }
    if (row.kind !== 'bookmark_group') throw AppError.notFound('分享不是书签');
    const { ids } = bookmarkGroupContext(row);
    const bookmark = bookmarkRepo.findOwned(row.user_id, bookmarkId);
    if (!bookmark || !bookmark.group_id || !ids.has(bookmark.group_id)) {
      throw AppError.notFound('图标不存在');
    }
    if (!bookmark.icon) throw AppError.notFound('图标不存在');
    return bookmarkIconPath(bookmark.icon);
  },

  publicTrack(token: string, trackId: string, unlocked = false) {
    const row = resolveShare(token);
    if (row.password_hash && !unlocked) {
      throw new AppError('SHARE_PASSWORD', '需要访问密码', 401, '请输入分享密码');
    }
    if (row.kind !== 'playlist') throw AppError.notFound('分享不是歌单');
    const track = musicRepo.findPlaylistTrack(
      row.target_id,
      row.allow_private_tracks === 1 ? row.user_id : '',
      trackId,
    );
    if (!track) throw AppError.notFound('歌曲不存在');
    return track;
  },

  publicTrackLyrics(token: string, trackId: string, unlocked = false) {
    const track = shareService.publicTrack(token, trackId, unlocked);
    return { lyrics: track.lyrics };
  },

  publicAudio(token: string, trackId: string, unlocked = false) {
    const track = shareService.publicTrack(token, trackId, unlocked);
    if (!libraryService.isBlobHash(track.path)) throw AppError.notFound('音频不存在');
    const mime = libraryService.blobMime(track.path).toLowerCase();
    return {
      path: blobPath(track.path),
      mime: /^audio\/[a-z0-9.+-]+$/i.test(mime) ? mime : 'application/octet-stream',
    };
  },

  publicVideo(token: string, trackId: string, unlocked = false) {
    const track = shareService.publicTrack(token, trackId, unlocked);
    if (!track.video_path || !libraryService.isBlobHash(track.video_path)) {
      throw AppError.notFound('MV 不存在');
    }
    const mime = libraryService.blobMime(track.video_path).toLowerCase();
    return {
      path: blobPath(track.video_path),
      mime: mime === 'video/webm' ? 'video/webm' : 'video/mp4',
    };
  },

  publicCover(token: string, trackId: string, unlocked = false) {
    const track = shareService.publicTrack(token, trackId, unlocked);
    if (!track.cover || !libraryService.isBlobHash(track.cover)) {
      throw AppError.notFound('封面不存在');
    }
    return { path: blobPath(track.cover), mime: libraryService.blobMime(track.cover) };
  },

  async publicCoverThumbnail(token: string, trackId: string, unlocked = false): Promise<string> {
    const track = shareService.publicTrack(token, trackId, unlocked);
    if (!track.cover || !libraryService.isBlobHash(track.cover)) {
      throw AppError.notFound('封面不存在');
    }
    return musicCoverThumbnail(track.cover);
  },
};

export { view as shareView };
