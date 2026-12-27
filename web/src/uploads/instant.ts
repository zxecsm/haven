import { challengeBlockHash, fullHashFile, quickHashFile } from './libraryHash';
import type { UploadTarget } from './types';

interface ProbeChallenge {
  id: string;
  nonce: string;
  blockSize: number;
  indices: number[];
}

interface ProbeResult {
  match: boolean;
  challenge?: ProbeChallenge;
}

interface InstantResponse {
  matched: boolean;
  result?: unknown;
}

const PURPOSE: Partial<Record<UploadTarget, string>> = {
  file: 'file',
  chat: 'chat',
  music: 'music',
  'music-video': 'music-video',
  wallpaper: 'wallpaper',
  image: 'image',
  avatar: 'avatar',
  'bookmark-icon': 'bookmark-icon',
};

async function postJson<T>(path: string, body: unknown, signal: AbortSignal): Promise<T> {
  const response = await fetch(path, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    credentials: 'include',
    body: JSON.stringify(body),
    signal,
  });

  if (!response.ok) {
    const payload = (await response.json().catch(() => null)) as {
      detail?: string;
      title?: string;
    } | null;
    throw new Error(payload?.detail || payload?.title || `请求失败（${response.status}）`);
  }

  return (await response.json()) as T;
}

/**
 * 上传前先问文件库：命中并完成挑战后，让服务端直接从 blob 创建目标记录，跳过文件传输。
 * 返回 null 表示未命中/挑战失败，调用方应回退到正常上传。
 */
export async function tryInstant(
  file: File,
  target: UploadTarget,
  meta: Record<string, unknown>,
  signal: AbortSignal,
  onProgress: (percent: number, phase?: string) => void,
): Promise<unknown | null> {
  const purpose = PURPOSE[target];
  if (!purpose || file.size <= 0) return null;

  onProgress(0, '快速校验');
  const quickHash = await quickHashFile(file, signal);

  const probe = await postJson<ProbeResult>(
    '/api/library/probe',
    { size: file.size, quickHash },
    signal,
  );
  if (!probe.match || !probe.challenge) return null;

  const challenge = probe.challenge;
  onProgress(0, '秒传校验');

  const responses: Array<{ index: number; hash: string }> = [];
  for (const index of challenge.indices) {
    responses.push({
      index,
      hash: await challengeBlockHash(file, index, challenge.blockSize, challenge.nonce, signal),
    });
  }

  const verified = await postJson<{ passed: boolean }>(
    '/api/library/challenge/verify',
    { challengeId: challenge.id, responses },
    signal,
  );
  if (!verified.passed) return null;

  onProgress(0, '计算完整哈希');
  const fullHash = await fullHashFile(
    file,
    (loaded) => onProgress(file.size > 0 ? loaded / file.size : 1, '计算完整哈希'),
    signal,
  );

  onProgress(1, '秒传');
  const instant = await postJson<InstantResponse>(
    '/api/library/instant-upload',
    { challengeId: challenge.id, fullHash, purpose, meta },
    signal,
  );

  return instant.matched ? instant.result : null;
}
