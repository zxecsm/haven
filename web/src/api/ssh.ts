import { del, get, patch as httpPatch, post } from './http';
import type { components } from './generated/schema';
import { xhrUpload } from '@/uploads/xhr';
import type {
  SshExportConfig,
  SshGroup,
  SshHost,
  SshHostDetail,
  SshImportResult,
  SshQuickCommand,
  SshQuickGroup,
  SshRemoteItem,
  SshSftpSession,
  SshTree,
  TaskView,
} from '@/types/api';

type Schemas = components['schemas'];

export type SshHostInput = Schemas['SshHostInput'];
export type SshGroupInput = Schemas['SshGroupInput'];
export type SshQuickGroupInput = Schemas['SshQuickGroupInput'];
export type SshQuickCommandInput = Schemas['SshQuickCommandInput'];
export type SshQuickCommandPatchInput = Schemas['SshQuickCommandPatchRequest'];

export const sshApi = {
  tree(): Promise<SshTree> {
    return get<SshTree>('/ssh/tree');
  },

  exportConfig(
    scope: 'hosts' | 'quick' | 'all' = 'all',
    includeSecrets = false,
  ): Promise<SshExportConfig> {
    return get<SshExportConfig>('/ssh/export', {
      scope,
      includeSecrets: includeSecrets ? 'true' : 'false',
    });
  },

  importConfig(input: SshExportConfig): Promise<SshImportResult> {
    return post<SshImportResult>('/ssh/import', input as unknown as Record<string, unknown>);
  },

  getHost(id: string): Promise<SshHostDetail> {
    return get<SshHostDetail>(`/ssh/hosts/${id}`);
  },

  createHost(input: SshHostInput): Promise<SshHost> {
    return post<SshHost>('/ssh/hosts', input as unknown as Record<string, unknown>);
  },

  updateHost(id: string, input: Partial<SshHostInput>): Promise<SshHost> {
    return httpPatch<SshHost>(`/ssh/hosts/${id}`, input as Record<string, unknown>);
  },

  removeHost(id: string): Promise<void> {
    return del(`/ssh/hosts/${id}`);
  },

  resetHostKey(id: string): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>(`/ssh/hosts/${id}/known-host/reset`);
  },

  removeHosts(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/ssh/hosts/batch/delete', { ids });
  },

  positionHosts(
    ids: string[],
    groupId: string | null,
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/ssh/hosts/batch/position', {
      ids,
      groupId,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  testHost(id: string): Promise<{ message: string }> {
    return post<{ message: string }>(`/ssh/hosts/${id}/test`);
  },

  testInput(input: SshHostInput): Promise<{ message: string }> {
    return post<{ message: string }>('/ssh/test', input as unknown as Record<string, unknown>);
  },

  createGroup(name: string, parentId?: string | null): Promise<SshGroup> {
    return post<SshGroup>('/ssh/groups', { name, parentId: parentId ?? null });
  },

  updateGroup(id: string, patch: SshGroupInput): Promise<SshGroup> {
    return httpPatch<SshGroup>(`/ssh/groups/${id}`, patch);
  },

  removeGroup(id: string): Promise<void> {
    return del(`/ssh/groups/${id}`);
  },

  removeGroups(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/ssh/groups/batch/delete', { ids });
  },

  positionGroups(
    ids: string[],
    parentId: string | null,
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/ssh/groups/batch/position', {
      ids,
      parentId,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  /* ------------------------------ 快捷命令 ------------------------------ */

  quick(): Promise<SshQuickGroup[]> {
    return get<{ groups: SshQuickGroup[] }>('/ssh/quick').then((result) => result.groups);
  },

  createQuickGroup(title: string): Promise<SshQuickGroup> {
    return post<SshQuickGroup>('/ssh/quick/groups', { title });
  },

  updateQuickGroup(id: string, title: string): Promise<SshQuickGroup> {
    return httpPatch<SshQuickGroup>(`/ssh/quick/groups/${id}`, { title });
  },

  removeQuickGroup(id: string): Promise<void> {
    return del(`/ssh/quick/groups/${id}`);
  },

  reorderQuickGroups(id: string, toId: string): Promise<void> {
    return post(`/ssh/quick/groups/${id}/reorder`, { toId });
  },

  removeQuickGroups(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/ssh/quick/groups/batch/delete', { ids });
  },

  positionQuickGroups(
    ids: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/ssh/quick/groups/batch/position', {
      ids,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  createQuickCommand(input: SshQuickCommandInput): Promise<SshQuickCommand> {
    return post<SshQuickCommand>('/ssh/quick/commands', input);
  },

  updateQuickCommand(id: string, input: SshQuickCommandPatchInput): Promise<SshQuickCommand> {
    return httpPatch<SshQuickCommand>(`/ssh/quick/commands/${id}`, input);
  },

  removeQuickCommand(id: string): Promise<void> {
    return del(`/ssh/quick/commands/${id}`);
  },

  reorderQuickCommands(id: string, groupId: string, toId: string): Promise<void> {
    return post(`/ssh/quick/commands/${id}/reorder`, { groupId, toId });
  },

  moveQuickCommand(id: string, groupId: string): Promise<SshQuickCommand> {
    return post<SshQuickCommand>(`/ssh/quick/commands/${id}/move`, { groupId });
  },

  removeQuickCommands(ids: string[]): Promise<{ removed: number }> {
    return post<{ removed: number }>('/ssh/quick/commands/batch/delete', { ids });
  },

  moveQuickCommands(ids: string[], groupId: string): Promise<{ moved: number; groupId: string }> {
    return post<{ moved: number; groupId: string }>('/ssh/quick/commands/batch/move', {
      ids,
      groupId,
    });
  },

  positionQuickCommands(
    groupId: string,
    ids: string[],
    input: { beforeId?: string | null; afterId?: string | null },
  ): Promise<{ ok: boolean }> {
    return post<{ ok: boolean }>('/ssh/quick/commands/batch/position', {
      groupId,
      ids,
      beforeId: input.beforeId ?? null,
      afterId: input.afterId ?? null,
    });
  },

  /* -------------------------------- 历史 -------------------------------- */

  history(): Promise<string[]> {
    return get<{ items: string[] }>('/ssh/history').then((result) => result.items);
  },

  addHistory(command: string): Promise<string[]> {
    return post<{ items: string[] }>('/ssh/history', { command }).then((result) => result.items);
  },

  /* -------------------------------- SFTP -------------------------------- */

  createSftpSession(hostId: string): Promise<SshSftpSession> {
    return post<SshSftpSession>('/ssh/sftp/sessions', { hostId });
  },

  closeSftpSession(id: string): Promise<void> {
    return del(`/ssh/sftp/sessions/${id}`, undefined, { silent: true });
  },

  /** 页面关闭/刷新时通过 keepalive 请求尽快释放 SFTP 会话 */
  closeSftpSessionOnUnload(id: string): void {
    if (!id) return;
    try {
      void fetch(`/api/ssh/sftp/sessions/${encodeURIComponent(id)}`, {
        method: 'DELETE',
        credentials: 'include',
        keepalive: true,
      });
    } catch {
      // 忽略
    }
  },

  sftpList(sessionId: string, path: string): Promise<{ path: string; items: SshRemoteItem[] }> {
    return get('/ssh/sftp/list', { sessionId, path });
  },

  sftpMkdir(sessionId: string, path: string, name: string): Promise<void> {
    return post(`/ssh/sftp/mkdir`, { sessionId, path, name });
  },

  sftpCreate(sessionId: string, path: string, name: string): Promise<void> {
    return post(`/ssh/sftp/create`, { sessionId, path, name });
  },

  sftpRead(
    sessionId: string,
    path: string,
  ): Promise<{ type: 'text'; data: string; mtime?: number } | { type: 'other' }> {
    return get('/ssh/sftp/read', { sessionId, path });
  },

  sftpWrite(
    sessionId: string,
    path: string,
    content: string,
    expectedMtime?: number,
  ): Promise<{ ok: boolean; mtime?: number }> {
    const body: Record<string, unknown> = { sessionId, path, content };
    if (expectedMtime !== undefined) body.expectedMtime = expectedMtime;
    return post('/ssh/sftp/write', body);
  },

  sftpRename(sessionId: string, path: string, name: string): Promise<void> {
    return post(`/ssh/sftp/rename`, { sessionId, path, name });
  },

  sftpMove(
    sessionId: string,
    paths: string[],
    targetDir: string,
    conflict: 'error' | 'overwrite' | 'rename' = 'error',
  ): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/move`, { sessionId, paths, targetDir, conflict });
  },

  sftpCopy(
    sessionId: string,
    paths: string[],
    targetDir: string,
    conflict: 'error' | 'overwrite' | 'rename' = 'error',
  ): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/copy`, { sessionId, paths, targetDir, conflict });
  },

  sftpSetMode(
    sessionId: string,
    paths: string[],
    mode: string,
    recursive = false,
  ): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/mode`, { sessionId, paths, mode, recursive });
  },

  sftpSetOwner(
    sessionId: string,
    paths: string[],
    uid: number,
    gid: number,
    recursive = false,
  ): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/chown`, { sessionId, paths, uid, gid, recursive });
  },

  sftpExists(sessionId: string, path: string, names: string[]): Promise<string[]> {
    return post<{ existing: string[] }>('/ssh/sftp/exists', { sessionId, path, names }).then(
      (result) => result.existing,
    );
  },

  sftpDelete(sessionId: string, paths: string[]): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/delete`, { sessionId, paths });
  },

  sftpZip(
    sessionId: string,
    paths: string[],
    dest: string,
    name: string,
  ): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/zip`, { sessionId, paths, dest, name });
  },

  sftpUnzip(sessionId: string, path: string): Promise<{ task: TaskView }> {
    return post(`/ssh/sftp/unzip`, { sessionId, path });
  },

  sftpUpload(
    sessionId: string,
    path: string,
    file: File,
    options: { name?: string; conflict?: string } = {},
    onProgress?: (percent: number) => void,
    signal?: AbortSignal,
  ): Promise<{ ok: boolean; name?: string; skipped?: boolean }> {
    const form = new FormData();
    const name = options.name || file.name;
    form.append('file', file, name);
    const params = new URLSearchParams({ sessionId, path, name });
    if (options.conflict) params.set('conflict', options.conflict);
    return xhrUpload<{ ok: boolean; name?: string; skipped?: boolean }>(
      `/api/ssh/sftp/upload?${params.toString()}`,
      form,
      { signal, onProgress },
    );
  },

  sftpDownloadUrl(sessionId: string, path: string): string {
    return `/api/ssh/sftp/download?sessionId=${encodeURIComponent(sessionId)}&path=${encodeURIComponent(path)}`;
  },
};
