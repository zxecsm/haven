import { createReadStream } from 'node:fs';
import { open, stat } from 'node:fs/promises';

import { createBLAKE3 } from 'hash-wasm';

export const QUICK_SAMPLE_BYTES = 64 * 1024;
export const QUICK_VERSION = 'haven-library-quick-v1';
export const CHALLENGE_BLOCK_BYTES = 1024 * 1024;
export const CHALLENGE_BLOCK_COUNT = 4;

async function newHasher() {
  const hasher = await createBLAKE3();
  hasher.init();
  return hasher;
}

export function quickPrefix(size: number): Uint8Array {
  return new TextEncoder().encode(`${QUICK_VERSION}:${size}:`);
}

function sampleBuffer(buffer: Buffer, offset: number, length: number): Buffer {
  return buffer.subarray(offset, Math.min(buffer.length, offset + length));
}

/** Buffer 版本的简单哈希，和客户端 / 文件版本保持一致 */
export async function quickHashBuffer(buffer: Buffer): Promise<string> {
  const hasher = await newHasher();
  hasher.update(quickPrefix(buffer.length));

  if (buffer.length <= QUICK_SAMPLE_BYTES * 3) {
    hasher.update(buffer);
  } else {
    hasher.update(sampleBuffer(buffer, 0, QUICK_SAMPLE_BYTES));
    const middle = Math.max(0, Math.floor(buffer.length / 2 - QUICK_SAMPLE_BYTES / 2));
    hasher.update(sampleBuffer(buffer, middle, QUICK_SAMPLE_BYTES));
    hasher.update(sampleBuffer(buffer, buffer.length - QUICK_SAMPLE_BYTES, QUICK_SAMPLE_BYTES));
  }

  return hasher.digest('hex');
}

/** 简单哈希：大小 + 头 / 中间 / 尾各 64KB，只用于找候选 */
export async function quickHashFile(filePath: string): Promise<string> {
  const info = await stat(filePath);
  const size = Number(info.size);
  const hasher = await newHasher();
  hasher.update(quickPrefix(size));

  const handle = await open(filePath, 'r');
  try {
    if (size <= QUICK_SAMPLE_BYTES * 3) {
      const buffer = Buffer.alloc(Math.max(1, size));
      const { bytesRead } = await handle.read(buffer, 0, size, 0);
      if (bytesRead > 0) hasher.update(buffer.subarray(0, bytesRead));
    } else {
      const offsets = [
        0,
        Math.max(0, Math.floor(size / 2 - QUICK_SAMPLE_BYTES / 2)),
        Math.max(0, size - QUICK_SAMPLE_BYTES),
      ];
      for (const offset of offsets) {
        const buffer = Buffer.alloc(QUICK_SAMPLE_BYTES);
        const { bytesRead } = await handle.read(buffer, 0, QUICK_SAMPLE_BYTES, offset);
        if (bytesRead > 0) hasher.update(buffer.subarray(0, bytesRead));
      }
    }
  } finally {
    await handle.close();
  }

  return hasher.digest('hex');
}

/** 完整 BLAKE3：首次入库时由服务端计算 */
export async function fullHashBuffer(buffer: Buffer): Promise<string> {
  const hasher = await newHasher();
  hasher.update(buffer);
  return hasher.digest('hex');
}

/** 完整 BLAKE3：首次入库时由服务端计算 */
export async function fullHashFile(filePath: string): Promise<string> {
  const hasher = await newHasher();
  for await (const chunk of createReadStream(filePath)) {
    hasher.update(chunk as Buffer);
  }
  return hasher.digest('hex');
}

/** 挑战块响应：BLAKE3(block + nonce + index) */
export async function blockChallengeHash(
  filePath: string,
  index: number,
  blockSize: number,
  nonce: string,
): Promise<string> {
  const info = await stat(filePath);
  const offset = index * blockSize;
  const length = Math.min(blockSize, Math.max(0, Number(info.size) - offset));
  if (length <= 0) return '';

  const buffer = Buffer.alloc(length);
  const handle = await open(filePath, 'r');
  try {
    const { bytesRead } = await handle.read(buffer, 0, length, offset);
    if (bytesRead <= 0) return '';
  } finally {
    await handle.close();
  }

  const hasher = await newHasher();
  hasher.update(buffer);
  hasher.update(new TextEncoder().encode(nonce));
  hasher.update(new TextEncoder().encode(String(index)));
  return hasher.digest('hex');
}

export function blockCount(size: number): number {
  return Math.max(1, Math.ceil(size / CHALLENGE_BLOCK_BYTES));
}
