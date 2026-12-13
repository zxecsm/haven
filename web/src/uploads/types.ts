/** 统一上传队列的任务模型 */

export type UploadTarget =
  | 'file'
  | 'chat'
  | 'music'
  | 'music-video'
  | 'wallpaper'
  | 'image'
  | 'avatar'
  | 'bookmark-icon'
  | 'sftp';

export type UploadStatus = 'queued' | 'uploading' | 'success' | 'error' | 'canceled';

export interface UploadTask {
  id: string;
  target: UploadTarget;
  file: File;
  name: string;
  size: number;
  status: UploadStatus;
  /** 0 ~ 1 */
  progress: number;
  /** 阶段文案（例如“校验”“上传中”），没有就为空 */
  phase: string;
  error: string;
  meta: Record<string, unknown>;
  createdAt: number;
}

export interface UploadContext {
  signal: AbortSignal;
  onProgress: (percent: number, phase?: string) => void;
}

export type UploadAdapter = (
  file: File,
  meta: Record<string, unknown>,
  context: UploadContext,
) => Promise<unknown>;

export interface UploadOutcome {
  ok: boolean;
  result?: unknown;
  error?: Error;
  canceled?: boolean;
}
