import { del, get, patch, post } from './http';
import type { components } from './generated/schema';
import type { CaptchaAnswer } from './auth';
import type {
  NoteTreeChildrenResponse,
  PublicBookmarkPage,
  PublicNoteShare,
  PublicShareInfo,
  ShareItem,
  ShareKind,
  ShareListResponse,
} from '@/types/api';

type Schemas = components['schemas'];

export type CreateShareOptions = Schemas['ShareCreateRequest'];

export interface ListShareOptions {
  kind?: ShareKind;
  /** 多选过滤，例如笔记包含 note 和 notebook */
  kinds?: ShareKind[];
  page?: number;
  pageSize?: number;
  cursor?: string;
}

export type UpdateShareOptions = Schemas['ShareUpdateRequest'];

export interface ShareOptions {
  maxExpireDays: number;
  monthlyUsed?: number;
  monthlyLimit?: number;
  passwordMinLength?: number;
}

export const sharesApi = {
  options(): Promise<ShareOptions> {
    return get<ShareOptions>('/shares/limits');
  },

  list(options: ListShareOptions = {}): Promise<ShareListResponse> {
    return get<ShareListResponse>('/shares', {
      kind: options.kind,
      kinds: options.kinds?.join(','),
      page: options.page,
      pageSize: options.pageSize,
      cursor: options.cursor,
    });
  },

  create(options: CreateShareOptions): Promise<ShareItem> {
    return post<ShareItem>('/shares', { ...options });
  },

  update(id: string, options: UpdateShareOptions): Promise<ShareItem> {
    return patch<ShareItem>(`/shares/${id}`, { ...options });
  },

  revoke(id: string): Promise<void> {
    return del(`/shares/${id}`);
  },

  revokeMany(ids: string[]): Promise<{ revoked: number }> {
    return del<{ revoked: number }>('/shares/batch', { ids });
  },
};

export const publicShareApi = {
  info(
    token: string,
    relPath?: string,
    page?: number,
    pageSize?: number,
    cursor?: string,
    showHidden?: boolean,
  ): Promise<PublicShareInfo> {
    return get<PublicShareInfo>(`/public/shares/${token}`, {
      path: relPath || undefined,
      page,
      pageSize,
      cursor,
      showHidden: showHidden ? 1 : undefined,
    });
  },

  unlock(token: string, password: string, captcha?: CaptchaAnswer): Promise<PublicShareInfo> {
    return post<PublicShareInfo>(`/public/shares/${token}/unlock`, {
      password,
      ...(captcha ? { captchaId: captcha.captchaId, captchaPoints: captcha.captchaPoints } : {}),
    });
  },

  downloadUrl(token: string, relPath?: string, inline = false): string {
    const query = new URLSearchParams();
    if (relPath) query.set('path', relPath);
    if (inline) query.set('inline', '1');
    const suffix = query.toString();
    return `/api/public/shares/${token}/download${suffix ? `?${suffix}` : ''}`;
  },

  notebookChildren(
    token: string,
    folderId?: string,
    cursor?: string,
  ): Promise<NoteTreeChildrenResponse> {
    return get<NoteTreeChildrenResponse>(`/public/shares/${token}/notebook/children`, {
      folderId,
      cursor,
    });
  },

  bookmarkPage(
    token: string,
    page: number,
    pageSize: number,
    cursor?: string,
  ): Promise<PublicBookmarkPage> {
    return get<PublicBookmarkPage>(`/public/shares/${token}/bookmarks`, {
      page,
      pageSize,
      cursor,
    });
  },

  save(
    token: string,
    input: {
      name?: string;
      bookmarkId?: string;
      groupId?: string;
      notebookId?: string;
      trackId?: string;
      playlistId?: string;
      entryPath?: string;
      destPath?: string;
    },
  ): Promise<Record<string, unknown>> {
    return post<Record<string, unknown>>(`/public/shares/${token}/save`, input);
  },

  trackLyrics(token: string, trackId: string): Promise<{ lyrics: string }> {
    return get<{ lyrics: string }>(`/public/shares/${token}/lyrics/${trackId}`);
  },

  notebookNote(token: string, noteId: string): Promise<{ note: PublicNoteShare['note'] }> {
    return get<{ note: PublicNoteShare['note'] }>(
      `/public/shares/${token}/notebook/notes/${noteId}`,
    );
  },
};
