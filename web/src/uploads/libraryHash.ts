import { createBLAKE3 } from 'hash-wasm';

import { abortError } from './xhr';

/**
 * 和文件库一致的内容哈希：
 * - 快速哈希：大小前缀 + 全文（≤192KB）或头/中/尾各 64KB
 * - 挑战哈希：BLAKE3(块 + nonce + index)
 * - 完整哈希：BLAKE3(全文)
 */
const QUICK_SAMPLE_BYTES = 64 * 1024;
const QUICK_VERSION = 'haven-library-quick-v1';
const FULL_HASH_CHUNK = 4 * 1024 * 1024;

function throwIfAborted(signal?: AbortSignal): void {
  if (signal?.aborted) throw abortError();
}

async function newHasher() {
  const hasher = await createBLAKE3();
  hasher.init();
  return hasher;
}

export async function quickHashFile(file: File, signal?: AbortSignal): Promise<string> {
  const hasher = await newHasher();
  hasher.update(new TextEncoder().encode(`${QUICK_VERSION}:${file.size}:`));

  const readSlice = async (start: number, end: number) => {
    if (end <= start) return;
    throwIfAborted(signal);
    hasher.update(new Uint8Array(await file.slice(start, end).arrayBuffer()));
  };

  if (file.size <= QUICK_SAMPLE_BYTES * 3) {
    await readSlice(0, file.size);
  } else {
    const middle = Math.max(0, Math.floor(file.size / 2 - QUICK_SAMPLE_BYTES / 2));
    await readSlice(0, QUICK_SAMPLE_BYTES);
    await readSlice(middle, middle + QUICK_SAMPLE_BYTES);
    await readSlice(file.size - QUICK_SAMPLE_BYTES, file.size);
  }

  return hasher.digest('hex');
}

export async function fullHashFile(
  file: File,
  onProgress?: (loaded: number) => void,
  signal?: AbortSignal,
): Promise<string> {
  const hasher = await newHasher();
  let offset = 0;

  while (offset < file.size) {
    throwIfAborted(signal);
    const end = Math.min(offset + FULL_HASH_CHUNK, file.size);
    hasher.update(new Uint8Array(await file.slice(offset, end).arrayBuffer()));
    offset = end;
    onProgress?.(offset);
  }

  return hasher.digest('hex');
}

export async function challengeBlockHash(
  file: File,
  index: number,
  blockSize: number,
  nonce: string,
  signal?: AbortSignal,
): Promise<string> {
  throwIfAborted(signal);
  const start = index * blockSize;
  const end = Math.min(start + blockSize, file.size);
  const hasher = await newHasher();
  hasher.update(new Uint8Array(await file.slice(start, end).arrayBuffer()));
  hasher.update(new TextEncoder().encode(nonce));
  hasher.update(new TextEncoder().encode(String(index)));
  return hasher.digest('hex');
}
