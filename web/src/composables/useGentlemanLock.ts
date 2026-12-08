import { ref } from 'vue';

/**
 * 君子锁：纯前端页面锁，防君子不防小人。
 * - 密码哈希存在 localStorage（按用户隔离）
 * - 本次会话解锁状态放 sessionStorage
 * 定位和旧版一致，不参与服务端认证；清浏览器数据即可绕过。
 */
const locked = ref(false);
const configured = ref(false);
let currentUser = '';

function lockKey(userId: string): string {
  return `haven:lock:${userId}`;
}

function unlockKey(userId: string): string {
  return `haven:lock:unlocked:${userId}`;
}

function fallbackEncode(value: string): string {
  const bytes = new TextEncoder().encode(value);
  let binary = '';
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return `b:${btoa(binary)}`;
}

async function hashPassword(value: string): Promise<string> {
  if (globalThis.crypto?.subtle) {
    const data = new TextEncoder().encode(`haven-lock:${value}`);
    const digest = await crypto.subtle.digest('SHA-256', data);
    return `s:${Array.from(new Uint8Array(digest))
      .map((byte) => byte.toString(16).padStart(2, '0'))
      .join('')}`;
  }
  return fallbackEncode(value);
}

export function useGentlemanLock() {
  function hasLock(userId = currentUser): boolean {
    return !!userId && !!localStorage.getItem(lockKey(userId));
  }

  function init(userId: string): void {
    currentUser = userId;
    const stored = localStorage.getItem(lockKey(userId));
    const unlocked = sessionStorage.getItem(unlockKey(userId)) === '1';
    configured.value = !!stored;
    locked.value = !!stored && !unlocked;
  }

  async function configure(userId: string, password: string): Promise<void> {
    currentUser = userId;
    if (!password) {
      localStorage.removeItem(lockKey(userId));
      sessionStorage.removeItem(unlockKey(userId));
      configured.value = false;
      locked.value = false;
      return;
    }

    localStorage.setItem(lockKey(userId), await hashPassword(password));
    sessionStorage.setItem(unlockKey(userId), '1');
    configured.value = true;
    locked.value = false;
  }

  function lock(userId = currentUser): void {
    if (!hasLock(userId)) return;
    currentUser = userId;
    sessionStorage.removeItem(unlockKey(userId));
    locked.value = true;
  }

  async function unlock(password: string): Promise<boolean> {
    if (!currentUser) return false;
    const stored = localStorage.getItem(lockKey(currentUser));
    if (!stored) {
      locked.value = false;
      return true;
    }

    if ((await hashPassword(password)) !== stored) return false;
    sessionStorage.setItem(unlockKey(currentUser), '1');
    locked.value = false;
    return true;
  }

  function clear(): void {
    if (!currentUser) return;
    localStorage.removeItem(lockKey(currentUser));
    sessionStorage.removeItem(unlockKey(currentUser));
    configured.value = false;
    locked.value = false;
  }

  return { locked, configured, hasLock, init, configure, lock, unlock, clear };
}
