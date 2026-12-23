import { acceptHMRUpdate, defineStore } from 'pinia';
import { ref } from 'vue';

import { authApi } from '@/api/auth';
import { ApiError } from '@/api/http';
import { userApi } from '@/api/user';
import type { User } from '@/types/api';

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null);
  /** 首次会话探测是否完成，路由守卫依赖它避免闪烁 */
  const ready = ref(false);
  const busy = ref(false);
  /** 服务端运行时批量操作上限（limits.bulk），默认值与后端保持一致 */
  const bulkLimit = ref(5000);

  async function refreshLimits(): Promise<void> {
    try {
      const result = await userApi.limits();
      bulkLimit.value = Math.max(1, Math.trunc(result.bulk) || 5000);
    } catch {
      // 获取失败时保留当前值，后端仍会做最终校验
    }
  }

  function setBulkLimit(value: number): void {
    bulkLimit.value = Math.max(1, Math.trunc(value) || 5000);
  }

  async function fetchUser(): Promise<void> {
    try {
      user.value = await authApi.me();
      void refreshLimits();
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
      await refreshLimits();
    } finally {
      busy.value = false;
    }
  }

  async function register(username: string, password: string): Promise<void> {
    busy.value = true;
    try {
      const result = await authApi.register(username, password);
      user.value = result.user;
      await refreshLimits();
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

  return {
    user,
    ready,
    busy,
    bulkLimit,
    fetchUser,
    refreshLimits,
    setBulkLimit,
    setUser,
    login,
    register,
    logout,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useAuthStore, import.meta.hot));
}
