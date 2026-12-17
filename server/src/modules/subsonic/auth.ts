import { createHash, timingSafeEqual } from 'node:crypto';

import { subsonicRepo } from '../../db/repos/subsonic.repo.js';
import { userRepo } from '../../db/repos/user.repo.js';
import { decryptSecret } from '../../utils/security/secret.js';
import type { UserRow } from '../user/types.js';
import { isSuperadmin } from '../user/roles.js';
import { SUBSONIC_ERROR, SubsonicError } from './envelope.js';
import type { SubsonicParams } from './params.js';

export interface SubsonicSession {
  row: UserRow;
  userId: string;
  username: string;
  displayName: string;
  includeAll: boolean;
}

interface AuthFailureBucket {
  count: number;
  resetAt: number;
}

const failures = new Map<string, AuthFailureBucket>();
const FAILURE_WINDOW = 10 * 60 * 1000;
const FAILURE_LIMIT = 20;

/** 防止同一个 md5(secret+salt) token 被重复重放 */
const usedTokens = new Map<string, number>();
const USED_TOKEN_TTL = 24 * 60 * 60 * 1000;
const MAX_USED_TOKENS = 50_000;
let lastTokenPrune = 0;

function pruneUsedTokens(now: number): void {
  if (now - lastTokenPrune < 60_000 && usedTokens.size < MAX_USED_TOKENS) return;
  lastTokenPrune = now;
  for (const [key, expiresAt] of usedTokens) {
    if (expiresAt <= now) usedTokens.delete(key);
  }
  while (usedTokens.size >= MAX_USED_TOKENS) {
    const oldest = usedTokens.keys().next().value;
    if (oldest === undefined) break;
    usedTokens.delete(oldest);
  }
}

function checkFailureLimit(key: string): void {
  const bucket = failures.get(key);
  if (!bucket || bucket.resetAt <= Date.now()) {
    failures.delete(key);
    return;
  }
  if (bucket.count >= FAILURE_LIMIT) {
    throw new SubsonicError(SUBSONIC_ERROR.wrongCredentials, 'Wrong username or password');
  }
}

function recordFailure(key: string): void {
  const now = Date.now();
  const bucket = failures.get(key);
  if (!bucket || bucket.resetAt <= now) {
    failures.set(key, { count: 1, resetAt: now + FAILURE_WINDOW });
    return;
  }
  bucket.count += 1;
}

function clearFailure(key: string): void {
  failures.delete(key);
}

function sameSecret(given: string, expected: string): boolean {
  return timingSafeEqual(
    createHash('sha256').update(given).digest(),
    createHash('sha256').update(expected).digest(),
  );
}

function decodeHex(value: string): string | null {
  if (value.length % 2 !== 0 || !/^[0-9a-f]*$/i.test(value)) return null;
  try {
    return Buffer.from(value, 'hex').toString('utf8');
  } catch {
    return null;
  }
}

function wrongCredentials(): SubsonicError {
  return new SubsonicError(SUBSONIC_ERROR.wrongCredentials, 'Wrong username or password');
}

function missing(name: string): SubsonicError {
  return new SubsonicError(
    SUBSONIC_ERROR.missingParameter,
    `Required parameter is missing: ${name}`,
  );
}

/**
 * 校验 Subsonic 的三种凭据形式：
 * - `p` 明文
 * - `p=enc:<hex>`（密码的 UTF-8 十六进制）
 * - `t=md5(密码 + s)` + `s`
 *
 * Haven 的登录密码是 Argon2id 单向哈希，无法参与 token 计算，所以这里用的是
 * 用户单独生成的 Subsonic 密码。密码用 secretKeys 加密存储，进程内解密后校验。
 */
export function authenticate(params: SubsonicParams, ip = ''): SubsonicSession {
  const username = params.get('u');
  if (!username) throw missing('u');

  const password = params.get('p');
  const token = params.get('t');
  const salt = params.get('s');
  const authKey = `${username.toLowerCase()}:${ip}`;

  checkFailureLimit(authKey);

  const offered = [password !== null, token !== null || salt !== null].filter(Boolean).length;
  if (offered > 1) {
    throw new SubsonicError(
      SUBSONIC_ERROR.conflictingAuthMechanisms,
      'Send one of p, or t with s — not both',
    );
  }
  if (offered === 0) throw missing('p, t with s');

  const row = userRepo.findByUsername(username);
  if (!row || row.status !== 'active') {
    recordFailure(authKey);
    throw wrongCredentials();
  }

  const account = subsonicRepo.findAccount(row.id);
  if (!account || account.enabled !== 1) {
    recordFailure(authKey);
    throw wrongCredentials();
  }

  let secret = '';
  try {
    secret = (decryptSecret<{ password?: string }>(account.password_enc).password ?? '').trim();
  } catch {
    secret = '';
  }

  if (!secret) {
    recordFailure(authKey);
    throw wrongCredentials();
  }

  let matched = false;
  if (password !== null) {
    const given = password.startsWith('enc:') ? decodeHex(password.slice(4)) : password;
    matched = given !== null && sameSecret(given, secret);
  } else {
    if (token === null) throw missing('t');
    if (salt === null) throw missing('s');
    if (!salt || salt.length > 128) {
      recordFailure(authKey);
      throw wrongCredentials();
    }
    const expected = createHash('md5').update(`${secret}${salt}`).digest('hex');
    matched = sameSecret(token.toLowerCase(), expected);
  }

  if (!matched) {
    recordFailure(authKey);
    throw wrongCredentials();
  }

  // 校验通过后，token 模式的 salt 在有效期内不允许重复使用，防止抓包重放
  if (token !== null && salt !== null) {
    const now = Date.now();
    pruneUsedTokens(now);
    const replayKey = `${row.id}:${salt}`;
    const usedUntil = usedTokens.get(replayKey);
    if (usedUntil !== undefined && usedUntil > now) {
      recordFailure(authKey);
      throw wrongCredentials();
    }
    usedTokens.set(replayKey, now + USED_TOKEN_TTL);
  }

  clearFailure(authKey);

  return {
    row,
    userId: row.id,
    username: row.username,
    displayName: row.display_name || row.username,
    includeAll: isSuperadmin(row),
  };
}
