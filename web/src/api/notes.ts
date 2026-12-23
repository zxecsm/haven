import { del, get, patch as httpPatch, post, rawClient } from './http';
import type {
  CursorPage,
  NoteDetail,
  NoteRevision,
  NoteRevisionDetail,
  NoteStats,
  NoteSummary,
  NoteTreeChildrenResponse,
  NoteTreePathResponse,
  NoteTreeResponse,
  Notebook,
} from '@/types/api';

export interface NoteListParams {
  q?: string;
  notebookId?: string;
  tag?: string;
  cursor?: string;
  limit?: number;
}

export interface NoteInput {
  title: string;
  content?: string;
  notebookId?: string | null;
  /** 父笔记：用于树形层级 */
  parentNoteId?: string | null;
  tags?: string[];
}

export interface NoteTrashItem {
  kind: 'note' | 'folder';
  id: string;
  title: string;
  excerpt: string;
  deletedAt: number | null;
  childCount: number;
}

/**
 * 笔记接口封装。
 * 搜索和列表是同一个端点：带 q 走 FTS5，不带 q 走游标分页。
 */
export const notesApi = {
  list(params: NoteListParams = {}): Promise<CursorPage<NoteSummary>> {
    return get<CursorPage<NoteSummary>>('/notes', {
      q: params.q,
      notebookId: params.notebookId,
      tag: params.tag,
      cursor: params.cursor,
      limit: params.limit,
    });
  },

  /** 侧边栏树：一次取回文件夹和全部笔记的层级信息 */
  tree(): Promise<NoteTreeResponse> {
    return get<NoteTreeResponse>('/notes/tree');
  },

  /** 按需加载树：取某个节点的直接子分类 / 子笔记 */
  treeChildren(params: {
    parentType: 'root' | 'folder' | 'note';
    parentId?: string;
    cursor?: string;
    limit?: number;
  }): Promise<NoteTreeChildrenResponse> {
    return get<NoteTreeChildrenResponse>('/notes/tree/children', {
      parentType: params.parentType,
      parentId: params.parentId,
      cursor: params.cursor,
      limit: params.limit ?? 50,
    });
  },

  /** 当前笔记的祖先路径，用于懒加载后自动展开 */
  treePath(noteId: string): Promise<NoteTreePathResponse> {
    return get<NoteTreePathResponse>(`/notes/tree/path/${noteId}`);
  },

  /** 侧边栏总数统计：笔记、分类、回收站数量 */
  stats(): Promise<NoteStats> {
    return get<NoteStats>('/notes/stats');
  },

  get(id: string): Promise<NoteDetail> {
    return get<NoteDetail>(`/notes/${id}`);
  },

  create(input: NoteInput): Promise<NoteDetail> {
    return post<NoteDetail>('/notes', {
      title: input.title,
      content: input.content ?? '',
      notebookId: input.notebookId ?? null,
      parentNoteId: input.parentNoteId ?? null,
      tags: input.tags ?? [],
    });
  },

  update(id: string, input: Partial<NoteInput> & { baseUpdatedAt?: number }): Promise<NoteDetail> {
    return httpPatch<NoteDetail>(`/notes/${id}`, input as Record<string, unknown>);
  },

  position(
    id: string,
    input: {
      notebookId?: string | null;
      parentNoteId?: string | null;
      beforeId?: string | null;
      afterId?: string | null;
    },
  ): Promise<NoteSummary> {
    return httpPatch<NoteSummary>(`/notes/${id}/position`, {
      notebookId: input.notebookId ?? null,
      parentNoteId: input.parentNoteId ?? null,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  remove(id: string): Promise<void> {
    return del(`/notes/${id}`);
  },

  /** 批量移入回收站（单次上限由 limits.bulk 动态控制） */
  removeMany(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/notes/batch/delete', { ids });
  },

  /** 批量移动到文件夹（null = 未分类/根目录）；返回移动后的笔记摘要用于本地落位 */
  moveMany(
    ids: string[],
    notebookId: string | null,
  ): Promise<{ moved: number; notes: NoteSummary[] }> {
    return post<{ moved: number; notes: NoteSummary[] }>('/notes/batch/move', { ids, notebookId });
  },

  /** 笔记回收站：笔记删除根 + 已删除的分类，按删除时间倒序分页 */
  trash(params: { cursor?: string; limit?: number } = {}): Promise<{
    items: NoteTrashItem[];
    total: number;
    nextCursor: string | null;
  }> {
    return get<{ items: NoteTrashItem[]; total: number; nextCursor: string | null }>(
      '/notes/trash',
      { cursor: params.cursor, limit: params.limit },
    );
  },

  restore(id: string): Promise<{ restored: number }> {
    return post<{ restored: number }>('/notes/trash/restore', { id });
  },

  restoreMany(ids: string[]): Promise<{ restored: number; skipped: number }> {
    return post<{ restored: number; skipped: number }>('/notes/trash/restore-batch', { ids });
  },

  purge(id: string): Promise<void> {
    return del(`/notes/trash/${id}`);
  },

  purgeMany(ids: string[]): Promise<{ purged: number; skipped: number }> {
    return post<{ purged: number; skipped: number }>('/notes/trash/purge', { ids });
  },

  /** 恢复/彻底删除已删除的分类（整棵分类） */
  restoreFolders(ids: string[]): Promise<{ restored: number }> {
    return post<{ restored: number }>('/notebooks/restore-batch', { ids });
  },

  purgeFolders(ids: string[]): Promise<{ folders: number; notes: number }> {
    return post<{ folders: number; notes: number }>('/notebooks/purge', { ids });
  },

  emptyTrash(): Promise<{ removed: number }> {
    return rawClient<{ removed: number }>('/notes/trash', { method: 'DELETE' });
  },

  /** 导出为 ZIP，里面是一篇篇 Markdown */
  exportUrl(): string {
    return '/api/notes/export';
  },

  /** 选中笔记批量下载 ZIP */
  async exportSelected(ids: string[]): Promise<Blob> {
    const response = await fetch('/api/notes/export', {
      method: 'POST',
      credentials: 'include',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ ids }),
    });
    if (!response.ok) {
      const problem = (await response.json().catch(() => null)) as { detail?: string } | null;
      throw new Error(problem?.detail || '下载失败');
    }
    return response.blob();
  },

  import(
    files: Array<{ name: string; content: string }>,
    notebookId?: string | null,
  ): Promise<{ imported: number; failed: Array<{ name: string; error: string }> }> {
    return post<{ imported: number; failed: Array<{ name: string; error: string }> }>(
      '/notes/import',
      { files, notebookId: notebookId ?? null },
    );
  },

  revisions(noteId: string): Promise<NoteRevision[]> {
    return get<{ items: NoteRevision[] }>(`/notes/${noteId}/revisions`).then(
      (result) => result.items,
    );
  },

  revision(id: string): Promise<NoteRevisionDetail> {
    return get<NoteRevisionDetail>(`/notes/revisions/${id}`);
  },

  clearRevisions(noteId: string): Promise<{ removed: number }> {
    return rawClient<{ removed: number }>(`/notes/${noteId}/revisions`, {
      method: 'DELETE',
    });
  },

  draft(noteId: string): Promise<{
    title: string;
    content: string;
    tags: string[];
    baseUpdatedAt: number | null;
    updatedAt: number;
  } | null> {
    return get<{
      title: string;
      content: string;
      tags: string[];
      baseUpdatedAt: number | null;
      updatedAt: number;
    } | null>(`/notes/${noteId}/draft`, undefined, { silent: true });
  },

  saveDraft(
    noteId: string,
    input: { title: string; content: string; tags: string[]; baseUpdatedAt?: number | null },
    options: { keepalive?: boolean; signal?: AbortSignal } = {},
  ): Promise<{ savedAt: number }> {
    return rawClient<{ savedAt: number }>(
      `/notes/${noteId}/draft`,
      {
        method: 'PUT',
        body: input,
        ...(options.keepalive ? { keepalive: true } : {}),
        ...(options.signal ? { signal: options.signal } : {}),
      },
      { silent: true },
    );
  },

  removeDraft(noteId: string): Promise<void> {
    return rawClient<void>(`/notes/${noteId}/draft`, { method: 'DELETE' }, { silent: true });
  },

  notebooks(): Promise<Notebook[]> {
    return get<Notebook[]>('/notebooks');
  },

  /** 分类数量：下拉选择器据此决定本地全量过滤还是远程搜索 */
  notebooksCount(): Promise<{ total: number }> {
    return get<{ total: number }>('/notebooks/count');
  },

  /** 搜索分类，服务端会同时返回命中节点的祖先，方便前端拼路径 */
  searchNotebooks(q: string, limit = 200): Promise<Notebook[]> {
    return get<Notebook[]>('/notebooks', { q, limit });
  },

  createNotebook(name: string, parentId?: string | null): Promise<Notebook> {
    return post<Notebook>('/notebooks', { name, parentId: parentId ?? null });
  },

  updateNotebook(
    id: string,
    input: { name?: string; parentId?: string | null },
  ): Promise<Notebook> {
    return httpPatch<Notebook>(`/notebooks/${id}`, input);
  },

  /** 拖拽定位分类：放进目标父级，并按锚点调整同级顺序 */
  positionNotebook(
    id: string,
    input: {
      parentId?: string | null;
      beforeId?: string | null;
      afterId?: string | null;
    },
  ): Promise<{ folder: Notebook; siblings: Array<{ id: string; sortOrder: number }> }> {
    return httpPatch<{ folder: Notebook; siblings: Array<{ id: string; sortOrder: number }> }>(
      `/notebooks/${id}/position`,
      {
        parentId: input.parentId ?? null,
        beforeId: input.beforeId ?? null,
        afterId: input.afterId ?? null,
      },
    );
  },

  removeNotebook(id: string): Promise<void> {
    return del(`/notebooks/${id}`);
  },
};
