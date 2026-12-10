import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

import { authApi } from '@/api/auth';
import { ApiError } from '@/api/http';
import type { User } from '@/types/api';

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null);
  /** 首次会话探测是否完成，路由守卫依赖它避免闪烁 */
  const ready = ref(false);
  const busy = ref(false);

  async function fetchUser(): Promise<void> {
    try {
      user.value = await authApi.me();
    } catch (error) {
      user.value = null;
      // 401 是正常的「未登录」，其它错误交给调用方/控制台
      if (!(error instanceof ApiError) || error.status !== 401) {
        console.warn('[auth] 获取当前用户失败', error);
      }
    } finally {
      ready.value = true;
    }
  }

  function setUser(next: User | null): void {
    user.value = next;
  }

  async function login(username: string, password: string, code?: string): Promise<void> {
    busy.value = true;
    try {
      const result = await authApi.login(username, password, code);
      user.value = result.user;
    } finally {
      busy.value = false;
    }
  }

  async function register(username: string, password: string): Promise<void> {
    busy.value = true;
    try {
      const result = await authApi.register(username, password);
      user.value = result.user;
    } finally {
      busy.value = false;
    }
  }

  async function logout(): Promise<void> {
    try {
      await authApi.logout();
    } finally {
      user.value = null;
    }
  }

  return { user, ready, busy, fetchUser, setUser, login, register, logout };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useAuthStore, import.meta.hot));
}
