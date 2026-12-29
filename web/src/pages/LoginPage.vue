<script setup lang="ts">
import { NButton, NInput, useMessage } from 'naive-ui';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

import IconKeyRound from '~icons/lucide/key-round';
import IconLock from '~icons/lucide/lock';
import IconShieldCheck from '~icons/lucide/shield-check';
import IconUser from '~icons/lucide/user-round';

import { authApi, type CaptchaAnswer } from '@/api/auth';
import { ApiError } from '@/api/http';
import leftClosed from '@/assets/images/left_close.png';
import leftOpen from '@/assets/images/left_open.png';
import rightClosed from '@/assets/images/right_close.png';
import rightOpen from '@/assets/images/right_open.png';
import CaptchaDialog from '@/components/CaptchaDialog.vue';
import CodeRain from '@/components/CodeRain.vue';
import HavenLogo from '@/components/HavenLogo.vue';
import { useAuthStore } from '@/stores/auth';
import { useRealtimeStore } from '@/stores/realtime';

const auth = useAuthStore();
const realtime = useRealtimeStore();
const router = useRouter();
const route = useRoute();
const message = useMessage();

type Mode = 'login' | 'register' | 'remote';
type CaptchaScene = 'login' | 'register' | 'passwordless';

const mode = ref<Mode>('login');
const username = ref('');
const password = ref('');
const confirmPassword = ref('');
const passwordFocused = ref(false);
let passwordBlurTimer: ReturnType<typeof setTimeout> | null = null;
const code = ref('');
const allowRegister = ref(false);
const busy = ref(false);
const codeInput = ref<InstanceType<typeof NInput>>();
const captchaOpen = ref(false);
const captchaScene = ref<CaptchaScene>('login');
const captchaSubmitting = ref(false);
const captchaError = ref('');
const captchaReloadKey = ref(0);

const captchaDescription = computed(() => {
  switch (captchaScene.value) {
    case 'register':
      return '注册需要安全验证，请按缩略图的顺序依次点击图中的文字';
    case 'passwordless':
      return '免密登录需要安全验证，请按缩略图的顺序依次点击图中的文字';
    default:
      return '该账号近期登录失败次数较多，请按缩略图的顺序依次点击图中的文字';
  }
});

const captchaSubmitText = computed(() => {
  switch (captchaScene.value) {
    case 'register':
      return '验证并注册';
    case 'passwordless':
      return '验证并发送';
    default:
      return '验证并登录';
  }
});

const LAST_USERNAME_KEY = 'haven:last-username';

function rememberUsername(name: string): void {
  try {
    localStorage.setItem(LAST_USERNAME_KEY, name);
  } catch {
    // 隐私模式下无法写入，忽略即可
  }
}

const remoteRequestId = ref('');
const remoteNumber = ref('');
let pollTimer: ReturnType<typeof setInterval> | null = null;

onMounted(async () => {
  try {
    const saved = localStorage.getItem(LAST_USERNAME_KEY);
    if (saved && !username.value) username.value = saved;
  } catch {
    // 隐私模式下无法读取
  }

  try {
    const boot = await authApi.bootstrap();
    allowRegister.value = boot.allowRegister;
  } catch {
    // 后端不可达时保持默认，提交时会给出明确错误
  }
});

onBeforeUnmount(() => {
  stopPolling();
  if (passwordBlurTimer) clearTimeout(passwordBlurTimer);
});

function redirect(): void {
  const target = typeof route.query.redirect === 'string' ? route.query.redirect : '/';
  void router.replace(target);
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : '操作失败，请重试';
}

function finishLogin(): void {
  rememberUsername(username.value.trim());
  realtime.connect();
  redirect();
}

function openCaptcha(scene: CaptchaScene): void {
  captchaScene.value = scene;
  captchaError.value = '';
  if (captchaOpen.value) captchaReloadKey.value += 1;
  captchaOpen.value = true;
}

async function submitLogin(captcha?: CaptchaAnswer): Promise<void> {
  const captchaAttempt = captcha !== undefined;
  if (captchaAttempt) {
    captchaSubmitting.value = true;
    captchaError.value = '';
  } else {
    busy.value = true;
  }
  try {
    await auth.login(username.value.trim(), password.value, code.value || undefined, captcha);
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    message.success('登录成功');
    finishLogin();
  } catch (error) {
    const errorCode = error instanceof ApiError ? error.code : '';
    if (!captchaAttempt && errorCode === 'AUTH_CAPTCHA_REQUIRED') {
      // 登录提交被风控拦截：单独弹出验证码窗口，不占用登录表单布局。
      openCaptcha('login');
      return;
    }
    if (captchaAttempt && errorCode === 'AUTH_CAPTCHA_INVALID') {
      captchaError.value = errorText(error);
      captchaReloadKey.value += 1;
      return;
    }
    if (captchaAttempt) {
      // 验证码已通过，后续步骤失败（密码错误、需要两步验证等）时关闭验证弹窗并正常提示。
      captchaError.value = '';
      captchaOpen.value = false;
    }
    const text = errorText(error);
    message.error(text);
    if (text.includes('两步验证') || errorCode === 'AUTH_2FA_INVALID') {
      codeInput.value?.focus();
    }
  } finally {
    if (captchaAttempt) {
      captchaSubmitting.value = false;
    } else {
      busy.value = false;
    }
  }
}

async function submitRegister(captcha?: CaptchaAnswer): Promise<void> {
  const captchaAttempt = captcha !== undefined;
  if (captchaAttempt) {
    captchaSubmitting.value = true;
    captchaError.value = '';
  } else {
    busy.value = true;
  }
  try {
    await auth.register(username.value.trim(), password.value, captcha);
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    message.success('注册成功，已自动登录');
    finishLogin();
  } catch (error) {
    const errorCode = error instanceof ApiError ? error.code : '';
    if (!captchaAttempt && errorCode === 'AUTH_CAPTCHA_REQUIRED') {
      openCaptcha('register');
      return;
    }
    if (captchaAttempt && errorCode === 'AUTH_CAPTCHA_INVALID') {
      captchaError.value = errorText(error);
      captchaReloadKey.value += 1;
      return;
    }
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    message.error(errorText(error));
  } finally {
    if (captchaAttempt) {
      captchaSubmitting.value = false;
    } else {
      busy.value = false;
    }
  }
}

async function submit(): Promise<void> {
  if (busy.value || captchaSubmitting.value) return;
  if (!username.value.trim()) {
    message.warning('请输入用户名');
    return;
  }
  if (mode.value === 'register' && !/^[A-Za-z0-9_]{2,32}$/.test(username.value.trim())) {
    message.warning('用户名只能包含字母、数字和下划线，长度 2-32');
    return;
  }
  if (!password.value) {
    message.warning('请输入密码');
    return;
  }
  if (password.value.length > 128) {
    message.warning('密码不能超过 128 位');
    return;
  }
  if (mode.value === 'register' && password.value.length < 6) {
    message.warning('密码至少 6 位');
    return;
  }
  if (mode.value === 'register' && password.value !== confirmPassword.value) {
    message.warning('两次输入的密码不一致');
    return;
  }

  if (mode.value === 'login') {
    await submitLogin();
    return;
  }

  await submitRegister();
}

function onCaptchaSubmit(answer: CaptchaAnswer): void {
  if (captchaSubmitting.value) return;
  if (captchaScene.value === 'register') {
    void submitRegister(answer);
  } else if (captchaScene.value === 'passwordless') {
    void startRemote(answer);
  } else {
    void submitLogin(answer);
  }
}

function onCaptchaCancel(): void {
  captchaError.value = '';
}

/* ------------------------------ 免密登录 ------------------------------ */

function stopPolling(): void {
  if (pollTimer) clearInterval(pollTimer);
  pollTimer = null;
}

async function startRemote(captcha?: CaptchaAnswer): Promise<void> {
  if (!username.value.trim()) {
    message.warning('请输入用户名');
    return;
  }
  if (busy.value || captchaSubmitting.value) return;

  const captchaAttempt = captcha !== undefined;
  if (captchaAttempt) {
    captchaSubmitting.value = true;
    captchaError.value = '';
  } else {
    busy.value = true;
  }
  try {
    const result = await authApi.requestPasswordless(username.value.trim(), captcha);
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    remoteRequestId.value = result.requestId;
    remoteNumber.value = result.number;
    mode.value = 'remote';
    startPolling();
  } catch (error) {
    const errorCode = error instanceof ApiError ? error.code : '';
    if (!captchaAttempt && errorCode === 'AUTH_CAPTCHA_REQUIRED') {
      openCaptcha('passwordless');
      return;
    }
    if (captchaAttempt && errorCode === 'AUTH_CAPTCHA_INVALID') {
      captchaError.value = errorText(error);
      captchaReloadKey.value += 1;
      return;
    }
    if (captchaAttempt) {
      captchaError.value = '';
      captchaOpen.value = false;
    }
    message.error(errorText(error));
  } finally {
    if (captchaAttempt) {
      captchaSubmitting.value = false;
    } else {
      busy.value = false;
    }
  }
}

function startPolling(): void {
  stopPolling();
  pollTimer = setInterval(async () => {
    try {
      const result = await authApi.passwordlessStatus(username.value.trim(), remoteRequestId.value);
      if (result.status !== 'approved') return;

      stopPolling();
      auth.setUser(result.user);
      void auth.refreshLimits();
      rememberUsername(username.value.trim());
      realtime.connect();
      message.success('登录成功');
      redirect();
    } catch (error) {
      stopPolling();
      message.error(errorText(error));
    }
  }, 2000);
}

function cancelRemote(): void {
  stopPolling();
  remoteRequestId.value = '';
  remoteNumber.value = '';
  passwordFocused.value = false;
  mode.value = 'login';
}

function onPasswordFocus(): void {
  if (passwordBlurTimer) {
    clearTimeout(passwordBlurTimer);
    passwordBlurTimer = null;
  }
  passwordFocused.value = true;
}

function onPasswordBlur(): void {
  if (passwordBlurTimer) clearTimeout(passwordBlurTimer);
  passwordBlurTimer = setTimeout(() => {
    passwordBlurTimer = null;
    passwordFocused.value = false;
  }, 120);
}

function switchMode(next: 'login' | 'register'): void {
  mode.value = next;
  password.value = '';
  confirmPassword.value = '';
  passwordFocused.value = false;
  code.value = '';
  captchaOpen.value = false;
  captchaError.value = '';
}
</script>

<template>
  <div class="login">
    <CodeRain />
    <div class="veil" />

    <section class="card" :class="{ 'has-mascots': mode !== 'remote' }">
      <div v-if="mode !== 'remote'" class="login-mascots" aria-hidden="true">
        <img
          v-image-fallback.hide
          class="login-mascot login-mascot--left"
          :class="{ 'is-visible': !passwordFocused }"
          :src="leftOpen"
          alt=""
          draggable="false"
        />
        <img
          v-image-fallback.hide
          class="login-mascot login-mascot--left"
          :class="{ 'is-visible': passwordFocused }"
          :src="leftClosed"
          alt=""
          draggable="false"
        />
        <img
          v-image-fallback.hide
          class="login-mascot login-mascot--right"
          :class="{ 'is-visible': !passwordFocused }"
          :src="rightOpen"
          alt=""
          draggable="false"
        />
        <img
          v-image-fallback.hide
          class="login-mascot login-mascot--right"
          :class="{ 'is-visible': passwordFocused }"
          :src="rightClosed"
          alt=""
          draggable="false"
        />
      </div>

      <header class="brand">
        <HavenLogo class="brand-art" label="Haven" />
        <p>个人门户 · 你的数字猫窝</p>
      </header>

      <div v-if="mode !== 'remote' && allowRegister" class="tabs">
        <button :class="{ active: mode === 'login' }" @click="switchMode('login')">登录</button>
        <button :class="{ active: mode === 'register' }" @click="switchMode('register')">
          注册
        </button>
      </div>

      <form v-if="mode === 'login'" class="form" @submit.prevent="submit">
        <label class="field">
          <span>用户名</span>
          <NInput
            v-model:value="username"
            placeholder="用户名"
            size="large"
            :input-props="{ autocomplete: 'username' }"
          >
            <template #prefix><IconUser class="field-icon" /></template>
          </NInput>
        </label>

        <label class="field">
          <span>密码</span>
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            placeholder="密码"
            size="large"
            :maxlength="128"
            :input-props="{ autocomplete: 'current-password' }"
            @focus="onPasswordFocus"
            @blur="onPasswordBlur"
          >
            <template #prefix><IconLock class="field-icon" /></template>
          </NInput>
        </label>

        <label class="field">
          <span>两步验证码（未开启可留空）</span>
          <NInput
            ref="codeInput"
            v-model:value="code"
            placeholder="6 位动态验证码"
            size="large"
            maxlength="6"
            :input-props="{ autocomplete: 'one-time-code', inputmode: 'numeric' }"
            @focus="onPasswordFocus"
            @blur="onPasswordBlur"
          >
            <template #prefix><IconShieldCheck class="field-icon" /></template>
          </NInput>
        </label>

        <NButton type="primary" size="large" block :loading="busy" attr-type="submit">
          进入桌面
        </NButton>

        <div class="extra">
          <button type="button" class="link" @click="startRemote()">
            <IconKeyRound /> 免密登录
          </button>
        </div>
      </form>

      <form v-else-if="mode === 'register'" class="form" @submit.prevent="submit">
        <label class="field">
          <span>用户名</span>
          <NInput
            v-model:value="username"
            placeholder="字母、数字、下划线，2-32 位"
            size="large"
            :input-props="{ autocomplete: 'username' }"
          >
            <template #prefix><IconUser class="field-icon" /></template>
          </NInput>
        </label>

        <label class="field">
          <span>密码</span>
          <NInput
            v-model:value="password"
            type="password"
            show-password-on="click"
            placeholder="6-128 位"
            size="large"
            :maxlength="128"
            :input-props="{ autocomplete: 'new-password' }"
            @focus="onPasswordFocus"
            @blur="onPasswordBlur"
          >
            <template #prefix><IconLock class="field-icon" /></template>
          </NInput>
        </label>

        <label class="field">
          <span>确认密码</span>
          <NInput
            v-model:value="confirmPassword"
            type="password"
            show-password-on="click"
            placeholder="再输入一次"
            size="large"
            :maxlength="128"
            :input-props="{ autocomplete: 'new-password' }"
            @focus="onPasswordFocus"
            @blur="onPasswordBlur"
          >
            <template #prefix><IconLock class="field-icon" /></template>
          </NInput>
        </label>

        <NButton type="primary" size="large" block :loading="busy" attr-type="submit">
          注册并登录
        </NButton>
      </form>

      <div v-else class="remote">
        <p class="remote-user">账号：{{ username.trim() }}</p>
        <p class="remote-number">{{ remoteNumber }}</p>
        <p class="remote-tip">
          请在已登录的设备上选择与此相同的数字以批准登录；仅可尝试一次，2 分钟内有效。
        </p>
        <div class="remote-actions">
          <NButton size="small" @click="cancelRemote">取消</NButton>
          <NButton size="small" type="primary" @click="startRemote()">重新发送</NButton>
        </div>
      </div>

      <footer v-if="mode !== 'remote'" class="footer">
        <button
          v-if="mode === 'login' && allowRegister"
          type="button"
          class="link"
          @click="switchMode('register')"
        >
          还没有账号？注册
        </button>
        <button
          v-else-if="mode === 'register'"
          type="button"
          class="link"
          @click="switchMode('login')"
        >
          已有账号？登录
        </button>
      </footer>
    </section>

    <CaptchaDialog
      v-model:show="captchaOpen"
      :description="captchaDescription"
      :submit-text="captchaSubmitText"
      :loading="captchaSubmitting"
      :error="captchaError"
      :reload-key="captchaReloadKey"
      @submit="onCaptchaSubmit"
      @cancel="onCaptchaCancel"
      @clear-error="captchaError = ''"
    />
  </div>
</template>

<style scoped>
.login {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100dvh;
  padding: 1rem;
  overflow: hidden;
  background: var(--h-bg);
}

.veil {
  position: fixed;
  inset: 0;
  z-index: 0;
  background: radial-gradient(
    circle at 50% 40%,
    color-mix(in oklab, var(--h-bg) 10%, transparent),
    color-mix(in oklab, var(--h-bg) 72%, transparent) 70%
  );
  pointer-events: none;
}

.card {
  position: relative;
  z-index: 1;
  width: min(94vw, 25rem);
  max-height: calc(100dvh - 2rem);
  padding: 1.5rem 1.5rem 1.25rem;
  overflow-y: auto;
  background: var(--h-panel);
  border: 1px solid var(--h-border);
  border-radius: var(--h-radius-lg);
  box-shadow: var(--h-shadow);
  transition: background-color 0.2s ease;
  animation: card-in 0.35s ease both;
}

@media (hover: hover) {
  .card:hover {
    background: var(--h-surface);
  }
}

.card.has-mascots {
  padding-bottom: 3rem;
}

.card > :not(.login-mascots) {
  position: relative;
  z-index: 1;
}

.login-mascots {
  position: absolute;
  inset: 0;
  z-index: 0;
  pointer-events: none;
}

.login-mascot {
  position: absolute;
  bottom: 0;
  width: 4rem;
  height: auto;
  opacity: 0;
  pointer-events: none;
  user-select: none;
  transition: opacity 0.18s ease;
  -webkit-user-drag: none;
}

.login-mascot--left {
  left: 0;
}

.login-mascot--right {
  right: 0;
}

.login-mascot.is-visible {
  opacity: 0.94;
}

@keyframes card-in {
  from {
    opacity: 0;
    transform: translateY(0.75rem);
  }
}

.brand {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
}

.brand-art {
  width: 7.5rem;
  height: auto;
  user-select: none;
  -webkit-user-drag: none;
}

.brand p {
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.tabs {
  display: flex;
  gap: 0.1875rem;
  padding: 0.1875rem;
  margin: 1.25rem 0 0.75rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.tabs button {
  flex: 1;
  height: 1.875rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
}

.tabs button.active {
  color: var(--h-text-strong);
  background: var(--h-primary-soft);
}

.form,
.remote {
  margin-top: 1rem;
}

.tabs + .form {
  margin-top: 0;
}

.form {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 0.3125rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.field-icon {
  color: var(--h-text-dim);
}

.extra {
  display: flex;
  justify-content: flex-end;
}

.link {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  padding: 0;
  font-size: 0.6875rem;
  color: var(--h-primary);
  cursor: pointer;
  background: transparent;
  border: 0;
}

.link svg {
  font-size: 0.8125rem;
}

.footer {
  margin-top: 0.875rem;
  text-align: center;
}

.remote {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  padding: 0.5rem 0;
  text-align: center;
}

.remote-user {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.remote-number {
  margin: 0.25rem 0;
  font-size: 3rem;
  font-weight: 600;
  letter-spacing: 0.15em;
  color: var(--h-primary);
  font-variant-numeric: tabular-nums;
}

.remote-tip {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.remote-actions {
  display: flex;
  gap: 0.5rem;
  margin-top: 0.25rem;
}

@media (max-width: 767px) {
  .card {
    width: 100%;
    max-width: 25rem;
    padding: 1.25rem 1.125rem 1rem;
  }

  .card.has-mascots {
    padding-bottom: 4.75rem;
  }

  .login-mascot {
    width: 5rem;
  }

  .brand-art {
    width: 6.5rem;
  }
}

@media (max-height: 640px) {
  .card.has-mascots {
    padding-bottom: 1rem;
  }

  .login-mascots {
    display: none;
  }
}
</style>
