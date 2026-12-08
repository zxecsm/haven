import { createCipheriv, createDecipheriv, createHash, randomBytes } from 'node:crypto';

import { getConfig } from '../../config/index.js';

/**
 * 敏感字段加密（SSH 密码 / 私钥）。
 *
 * 格式：v2.keyId.iv.tag.ciphertext（支持密钥轮换）
 */
const V2 = 'v2';

function deriveKey(secret: string): Buffer {
  return createHash('sha256').update(secret).digest();
}

function currentKey(): { id: string; key: Buffer } {
  const { current, keys } = getConfig().secretKeys;
  const secret = keys[current];
  if (!secret) throw new Error('当前加密密钥不存在');
  return { id: current, key: deriveKey(secret) };
}

function keyById(id: string): Buffer {
  const { keys } = getConfig().secretKeys;
  const secret = keys[id];
  if (!secret) throw new Error('加密密钥不存在');
  return deriveKey(secret);
}

function encryptWith(value: unknown, keyId: string, key: Buffer): string {
  const iv = randomBytes(12);
  const cipher = createCipheriv('aes-256-gcm', key, iv);
  const data = Buffer.concat([cipher.update(JSON.stringify(value), 'utf8'), cipher.final()]);
  const tag = cipher.getAuthTag();

  return [
    V2,
    keyId,
    iv.toString('base64url'),
    tag.toString('base64url'),
    data.toString('base64url'),
  ].join('.');
}

export function encryptSecret(value: unknown): string {
  const key = currentKey();
  return encryptWith(value, key.id, key.key);
}

export function encryptSecretWithKey(value: unknown, keyId: string, secret: string): string {
  return encryptWith(value, keyId, deriveKey(secret));
}

export function decryptSecret<T>(payload: string): T {
  const parts = payload.split('.');
  if (parts[0] !== V2) throw new Error('加密数据格式错误');

  const [, keyId, ivPart, tagPart, dataPart] = parts;
  if (!keyId || !ivPart || !tagPart || !dataPart) throw new Error('加密数据格式错误');
  return decryptWith<T>(keyById(keyId), ivPart, tagPart, dataPart);
}

function decryptWith<T>(key: Buffer, ivPart: string, tagPart: string, dataPart: string): T {
  const decipher = createDecipheriv('aes-256-gcm', key, Buffer.from(ivPart, 'base64url'));
  decipher.setAuthTag(Buffer.from(tagPart, 'base64url'));

  const data = Buffer.concat([
    decipher.update(Buffer.from(dataPart, 'base64url')),
    decipher.final(),
  ]);

  return JSON.parse(data.toString('utf8')) as T;
}
