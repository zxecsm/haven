import { readFile } from 'node:fs/promises';

import { getConfig } from '../../config/index.js';
import { bookmarkRepo } from '../../db/repos/bookmark.repo.js';
import {
  bookmarkHistoryRepo,
  searchEngineRepo,
  searchHistoryRepo,
  searchPreferenceRepo,
  type SearchEngineRow,
} from '../../db/repos/search.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { publishToUser } from '../../realtime/hub.js';
import { AppError } from '../../utils/errors.js';
import { ulid } from '../../utils/id.js';
import { parseHttpUrl } from '../../utils/net/ssrf.js';
import { nowMs } from '../../utils/time.js';
import { fetchHostIcon } from '../bookmarks/icons.js';
import { saveIconBuffer, MAX_ICON_BYTES } from '../bookmarks/metadata.js';
import { blobPath, libraryService } from '../library/service.js';
import { isSuperadmin } from '../user/roles.js';

const ICON_HASH = /^[a-f0-9]{64}$/;
const DEFAULT_ENGINE = {
  name: 'Bing',
  letter: 'B',
  color: '#0aa1e0',
  url: 'https://www.bing.com/search?q={query}',
};

export interface PublicSearchEngine {
  id: string;
  name: string;
  letter: string;
  color: string;
  url: string;
  icon: string;
  sortOrder: number;
}

export interface PublicSearchHistory {
  id: string;
  query: string;
  engineId: string | null;
  engineName: string;
  kind: 'search' | 'url';
  time: number;
}

export interface PublicBookmarkHistory {
  bookmarkId: string;
  title: string;
  url: string;
  icon: string;
  openedAt: number;
}

function toEngine(row: SearchEngineRow): PublicSearchEngine {
  return {
    id: row.id,
    name: row.name,
    letter: row.letter,
    color: row.color,
    url: row.url,
    icon: row.icon,
    sortOrder: row.sort_order,
  };
}

function toHistory(row: {
  id: string;
  query: string;
  engine_id: string | null;
  engine_name: string;
  kind: 'search' | 'url';
  searched_at: number;
}): PublicSearchHistory {
  return {
    id: row.id,
    query: row.query,
    engineId: row.engine_id,
    engineName: row.engine_name,
    kind: row.kind,
    time: row.searched_at,
  };
}

function sampleUrl(template: string): URL {
  const sample = template.replaceAll('{query}', 'haven').replaceAll('%s', 'haven');
  return parseHttpUrl(sample, false);
}

function normalizeUrl(template: string): string {
  sampleUrl(template);
  return template.trim();
}

function normalizeLetter(name: string, letter: string | undefined): string {
  const value = (letter ?? '').trim() || name.trim()[0] || '?';
  return value.slice(0, 3);
}

function normalizeColor(color: string | undefined): string {
  return color && /^#[0-9a-f]{6}$/i.test(color) ? color : '#0aa1e0';
}

function normalizeIcon(userId: string, icon: string | undefined): string {
  if (!icon) return '';
  if (!ICON_HASH.test(icon)) throw AppError.badRequest('图标格式不正确');
  if (!libraryService.blobMime(icon).toLowerCase().startsWith('image/')) {
    throw AppError.badRequest('图标必须是图片');
  }
  if (
    !searchEngineRepo.existsIconForUser(userId, icon) &&
    !libraryService.hasBookmarkIconPreview(userId, icon)
  ) {
    throw AppError.badRequest('图标不存在或无权使用');
  }
  return icon;
}

function hostOfTemplate(template: string): string {
  return sampleUrl(template).hostname.toLowerCase();
}

/** 多端同步：搜索窗口的引擎列表、当前引擎、历史记录都走同一个 topic */
function emit(userId: string, data: Record<string, unknown>): void {
  publishToUser(userId, 'search', data);
}

function enginesView(userId: string): {
  items: PublicSearchEngine[];
  currentEngineId: string | null;
} {
  if (searchEngineRepo.countByUser(userId) === 0) {
    const now = nowMs();
    const row = searchEngineRepo.create({
      id: ulid(),
      userId,
      ...DEFAULT_ENGINE,
      icon: '',
      sortOrder: now,
      now,
    });
    searchPreferenceRepo.set(userId, row.id);
  }

  const items = searchEngineRepo.listByUser(userId).map(toEngine);
  let currentEngineId = searchPreferenceRepo.get(userId);
  if (!currentEngineId || !items.some((item) => item.id === currentEngineId)) {
    currentEngineId = items[0]?.id ?? null;
    if (currentEngineId) searchPreferenceRepo.set(userId, currentEngineId);
  }

  return { items, currentEngineId };
}

export const searchService = {
  engines(userId: string): {
    items: PublicSearchEngine[];
    currentEngineId: string | null;
    limits: { engines: number; history: number };
  } {
    const limits = getConfig().limits.search;
    return { ...enginesView(userId), limits: { engines: limits.engines, history: limits.history } };
  },

  async createEngine(
    userId: string,
    input: {
      name: string;
      letter?: string;
      color?: string;
      url: string;
      icon?: string;
    },
  ): Promise<PublicSearchEngine> {
    if (searchEngineRepo.countByUser(userId) >= getConfig().limits.search.engines) {
      throw AppError.badRequest(`最多只能保存 ${getConfig().limits.search.engines} 个搜索引擎`);
    }

    const name = input.name.trim().slice(0, 40);
    if (!name) throw AppError.badRequest('请输入名称');
    const url = normalizeUrl(input.url);
    const icon = normalizeIcon(userId, input.icon);
    const now = nowMs();
    const row = searchEngineRepo.create({
      id: ulid(),
      userId,
      name,
      letter: normalizeLetter(name, input.letter),
      color: normalizeColor(input.color),
      url,
      icon,
      sortOrder: searchEngineRepo.maxSortOrder(userId) + 1024,
      now,
    });

    if (icon) await libraryService.setRef('search_engine_icon', row.id, userId, icon);
    if (!searchPreferenceRepo.get(userId)) searchPreferenceRepo.set(userId, row.id);
    emit(userId, { kind: 'engines', ...enginesView(userId) });
    return toEngine(row);
  },

  async updateEngine(
    userId: string,
    id: string,
    input: {
      name?: string;
      letter?: string;
      color?: string;
      url?: string;
      icon?: string;
    },
  ): Promise<PublicSearchEngine> {
    const existing = searchEngineRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('搜索引擎不存在');

    const name = input.name !== undefined ? input.name.trim().slice(0, 40) : undefined;
    if (name !== undefined && !name) throw AppError.badRequest('请输入名称');
    const url = input.url !== undefined ? normalizeUrl(input.url) : undefined;
    const icon = input.icon !== undefined ? normalizeIcon(userId, input.icon) : undefined;

    const row = searchEngineRepo.update(
      userId,
      id,
      {
        ...(name !== undefined ? { name } : {}),
        ...(input.letter !== undefined || name !== undefined
          ? { letter: normalizeLetter(name ?? existing.name, input.letter ?? existing.letter) }
          : {}),
        ...(input.color !== undefined ? { color: normalizeColor(input.color) } : {}),
        ...(url !== undefined ? { url } : {}),
        ...(icon !== undefined ? { icon } : {}),
      },
      nowMs(),
    );

    if (icon !== undefined && icon !== existing.icon) {
      if (existing.icon) await libraryService.removeRef('search_engine_icon', id);
      if (icon) await libraryService.setRef('search_engine_icon', id, userId, icon);
    }
    emit(userId, { kind: 'engines', ...enginesView(userId) });
    return toEngine(row);
  },

  async deleteEngine(userId: string, id: string): Promise<void> {
    if (searchEngineRepo.countByUser(userId) <= 1) {
      throw AppError.badRequest('至少保留一个搜索引擎');
    }
    const existing = searchEngineRepo.findOwned(userId, id);
    if (!existing) throw AppError.notFound('搜索引擎不存在');

    searchEngineRepo.remove(userId, id);
    if (existing.icon) await libraryService.removeRef('search_engine_icon', id);

    const remaining = searchEngineRepo.listByUser(userId);
    const current = searchPreferenceRepo.get(userId);
    if (!current || current === id) {
      searchPreferenceRepo.set(userId, remaining[0]?.id ?? null);
    }
    emit(userId, { kind: 'engines', ...enginesView(userId) });
  },

  setCurrentEngine(userId: string, engineId: string): void {
    if (!searchEngineRepo.findOwned(userId, engineId)) {
      throw AppError.notFound('搜索引擎不存在');
    }
    searchPreferenceRepo.set(userId, engineId);
    emit(userId, { kind: 'current-engine', engineId });
  },

  async uploadIcon(userId: string, buffer: Buffer, mime: string): Promise<string> {
    if (buffer.length === 0) throw AppError.badRequest('图标数据为空');
    if (buffer.length > MAX_ICON_BYTES) throw AppError.badRequest('图标不能超过 512KB');
    const file = await saveIconBuffer(buffer, mime);
    await libraryService.claimBookmarkIconPreview(userId, file);
    return file;
  },

  async fetchIcon(userId: string, url: string): Promise<{ file: string; preview: string }> {
    const host = hostOfTemplate(url);
    const file = await fetchHostIcon(host, isSuperadmin(userRepo.findById(userId)));
    if (!file) throw AppError.notFound('没有获取到网站图标，可以手动上传');
    await libraryService.claimBookmarkIconPreview(userId, file);

    // 草稿状态下的图标还没有被任何搜索引擎引用，图标读取接口会拒绝访问；
    // 这里直接返回一份 data URL 供表单预览。
    let preview = '';
    try {
      const buffer = await readFile(blobPath(file));
      const mime = libraryService.blobMime(file) || 'image/png';
      preview = `data:${mime};base64,${buffer.toString('base64')}`;
    } catch {
      // 预览失败不影响主流程
    }
    return { file, preview };
  },

  history(userId: string, limit: number): PublicSearchHistory[] {
    return searchHistoryRepo
      .list(userId, Math.min(getConfig().limits.search.history, Math.max(1, Math.trunc(limit))))
      .map(toHistory);
  },

  recordHistory(
    userId: string,
    input: { query: string; engineId?: string | null; kind?: 'search' | 'url' },
  ): PublicSearchHistory | null {
    const kind: 'search' | 'url' = input.kind === 'url' ? 'url' : 'search';
    const retention = getConfig().limits.search.history;

    // 直接打开的网址不关联搜索引擎：历史里显示「直接访问」，换引擎也不影响它
    if (kind === 'url') {
      const query = parseHttpUrl(input.query, false).href;
      const row = searchHistoryRepo.upsert({
        id: ulid(),
        userId,
        query,
        engineId: null,
        engineName: '',
        kind,
        now: nowMs(),
        retention,
      });
      const item = toHistory(row);
      emit(userId, { kind: 'history', item });
      return item;
    }

    const query = input.query.trim().slice(0, 200);
    if (!query) throw AppError.badRequest('请输入关键词');

    let engine = input.engineId ? searchEngineRepo.findOwned(userId, input.engineId) : null;
    if (!engine) {
      const current = searchPreferenceRepo.get(userId);
      engine = current ? searchEngineRepo.findOwned(userId, current) : null;
    }
    if (!engine) return null;

    const row = searchHistoryRepo.upsert({
      id: ulid(),
      userId,
      query,
      engineId: engine.id,
      engineName: engine.name,
      kind,
      now: nowMs(),
      retention,
    });

    const item = toHistory(row);
    emit(userId, { kind: 'history', item });
    return item;
  },

  clearHistory(userId: string): void {
    searchHistoryRepo.clear(userId);
    emit(userId, { kind: 'history-cleared' });
  },

  bookmarkHistory(userId: string, limit: number): PublicBookmarkHistory[] {
    return bookmarkHistoryRepo
      .list(userId, Math.min(getConfig().limits.search.history, Math.max(1, Math.trunc(limit))))
      .map((row) => ({
        bookmarkId: row.bookmark_id,
        title: row.title,
        url: row.url,
        icon: row.icon,
        openedAt: row.opened_at,
      }));
  },

  recordBookmarkOpen(userId: string, bookmarkId: string): void {
    const bookmark = bookmarkRepo.findOwned(userId, bookmarkId);
    if (!bookmark) {
      throw AppError.notFound('书签不存在');
    }
    const now = nowMs();
    bookmarkHistoryRepo.upsert({
      userId,
      bookmarkId,
      now,
      retention: getConfig().limits.search.history,
    });
    emit(userId, {
      kind: 'bookmark-history',
      item: {
        bookmarkId: bookmark.id,
        title: bookmark.title,
        url: bookmark.url,
        icon: bookmark.icon,
        openedAt: now,
      },
    });
  },

  clearBookmarkHistory(userId: string): void {
    bookmarkHistoryRepo.clear(userId);
    emit(userId, { kind: 'bookmark-history-cleared' });
  },
};
