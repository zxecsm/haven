import { acceptHMRUpdate, defineStore } from 'pinia';
import { computed, reactive, ref } from 'vue';

import { authApi, type CaptchaAnswer } from '@/api/auth';
import { ApiError } from '@/api/http';
import { userApi } from '@/api/user';
import type { RuntimeLimits, User } from '@/types/api';

/** 默认值与后端配置保持同步；接口返回后会被服务端运行时配置覆盖 */
export const DEFAULT_RUNTIME_LIMITS: RuntimeLimits = {
  bulk: 5000,
  clipboardMaxMb: 2,
  notificationsMax: 1000,
  tasksHistory: 100,
  sshHosts: 1000,
  sshGroups: 200,
  sshMaxTerminalSessionsPerUser: 20,
  sshTerminalHeartbeatIntervalSeconds: 25,
  avatarMaxBytes: 5 * 1024 * 1024,
  musicCoverMaxBytes: 5 * 1024 * 1024,
  bookmarkIconMaxBytes: 512 * 1024,
};

function positiveInt(value: unknown, fallback: number): number {
  const parsed = Math.trunc(Number(value));
  return Number.isFinite(parsed) && parsed > 0 ? parsed : fallback;
}

function normalizeRuntimeLimits(input: Partial<RuntimeLimits>): RuntimeLimits {
  const fallback = DEFAULT_RUNTIME_LIMITS;
  return {
    bulk: positiveInt(input.bulk, fallback.bulk),
    clipboardMaxMb: positiveInt(input.clipboardMaxMb, fallback.clipboardMaxMb),
    notificationsMax: positiveInt(input.notificationsMax, fallback.notificationsMax),
    tasksHistory: positiveInt(input.tasksHistory, fallback.tasksHistory),
    sshHosts: positiveInt(input.sshHosts, fallback.sshHosts),
    sshGroups: positiveInt(input.sshGroups, fallback.sshGroups),
    sshMaxTerminalSessionsPerUser: positiveInt(
      input.sshMaxTerminalSessionsPerUser,
      fallback.sshMaxTerminalSessionsPerUser,
    ),
    sshTerminalHeartbeatIntervalSeconds: positiveInt(
      input.sshTerminalHeartbeatIntervalSeconds,
      fallback.sshTerminalHeartbeatIntervalSeconds,
    ),
    avatarMaxBytes: positiveInt(input.avatarMaxBytes, fallback.avatarMaxBytes),
    musicCoverMaxBytes: positiveInt(input.musicCoverMaxBytes, fallback.musicCoverMaxBytes),
    bookmarkIconMaxBytes: positiveInt(input.bookmarkIconMaxBytes, fallback.bookmarkIconMaxBytes),
  };
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<User | null>(null);
  /** 首次会话探测是否完成，路由守卫依赖它避免闪烁 */
  const ready = ref(false);
  const busy = ref(false);
  /** 服务端运行时可调限制（批量操作、剪贴板、上传大小等），供前端提示与前置校验 */
  const runtimeLimits = reactive<RuntimeLimits>({ ...DEFAULT_RUNTIME_LIMITS });
  /** 批量操作上限的便捷读取（limits.bulk） */
  const bulkLimit = computed(() => runtimeLimits.bulk);

  async function refreshLimits(): Promise<void> {
    try {
      Object.assign(runtimeLimits, normalizeRuntimeLimits(await userApi.limits()));
    } catch {
      // 获取失败时保留当前值，后端仍会做最终校验
    }
  }

  function setRuntimeLimits(next: Partial<RuntimeLimits>): void {
    Object.assign(runtimeLimits, normalizeRuntimeLimits({ ...runtimeLimits, ...next }));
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

  async function login(
    username: string,
    password: string,
    code?: string,
    captcha?: CaptchaAnswer,
  ): Promise<void> {
    busy.value = true;
    try {
      const result = await authApi.login(username, password, code, captcha);
      user.value = result.user;
      await refreshLimits();
    } finally {
      busy.value = false;
    }
  }

  async function register(
    username: string,
    password: string,
    captcha?: CaptchaAnswer,
  ): Promise<void> {
    busy.value = true;
    try {
      const result = await authApi.register(username, password, captcha);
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
    runtimeLimits,
    bulkLimit,
    fetchUser,
    refreshLimits,
    setRuntimeLimits,
    setUser,
    login,
    register,
    logout,
  };
});

if (import.meta.hot) {
  import.meta.hot.accept(acceptHMRUpdate(useAuthStore, import.meta.hot));
}
