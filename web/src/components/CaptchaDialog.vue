<script setup lang="ts">
import { NButton, NModal } from 'naive-ui';
import { computed, ref, watch } from 'vue';

import IconAlertCircle from '~icons/lucide/alert-circle';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconRotateCcw from '~icons/lucide/rotate-ccw';
import IconShieldCheck from '~icons/lucide/shield-check';

import { authApi, type CaptchaAnswer, type CaptchaChallenge, type CaptchaPoint } from '@/api/auth';
import { useSettingsStore } from '@/stores/settings';

const props = withDefaults(
  defineProps<{
    show: boolean;
    title?: string;
    description?: string;
    submitText?: string;
    /** 父组件提交验证答案中；为 true 时禁止关闭与重复操作 */
    loading?: boolean;
    /** 父组件返回的验证错误 */
    error?: string;
    /** 递增时重新拉取一张验证码（例如服务端判定验证码错误或过期） */
    reloadKey?: number;
    /** 自定义验证码获取函数，默认使用 /api/auth/captcha，便于后续复用到其他场景 */
    loader?: () => Promise<CaptchaChallenge>;
  }>(),
  {
    title: '安全验证',
    description: '请按缩略图的顺序，依次点击图中的文字',
    submitText: '验证',
    loading: false,
    error: '',
    reloadKey: 0,
    loader: undefined,
  },
);

const emit = defineEmits<{
  'update:show': [value: boolean];
  submit: [answer: CaptchaAnswer];
  cancel: [];
  'clear-error': [];
}>();

const settings = useSettingsStore();

const challenge = ref<CaptchaChallenge | null>(null);
const points = ref<CaptchaPoint[]>([]);
const loadingChallenge = ref(false);
const fetchError = ref('');
let requestSeq = 0;

const displayError = computed(() => fetchError.value || props.error);
const progress = computed(() => `${points.value.length}/${challenge.value?.count ?? 0}`);
const canSubmit = computed(
  () =>
    !props.loading &&
    !loadingChallenge.value &&
    !!challenge.value &&
    points.value.length === challenge.value.count,
);

async function loadChallenge(): Promise<void> {
  const seq = ++requestSeq;
  loadingChallenge.value = true;
  fetchError.value = '';
  challenge.value = null;
  points.value = [];
  try {
    const load = props.loader ?? (() => authApi.captcha(settings.isDark ? 'dark' : 'light'));
    const next = await load();
    if (seq !== requestSeq) return;
    challenge.value = next;
  } catch (error) {
    if (seq !== requestSeq) return;
    challenge.value = null;
    fetchError.value = error instanceof Error ? error.message : '验证码加载失败，请重试';
  } finally {
    if (seq === requestSeq) loadingChallenge.value = false;
  }
}

function resetState(): void {
  requestSeq += 1;
  challenge.value = null;
  points.value = [];
  loadingChallenge.value = false;
  fetchError.value = '';
}

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      void loadChallenge();
    } else {
      resetState();
    }
  },
  { immediate: true },
);

watch(
  () => props.reloadKey,
  () => {
    if (props.show) void loadChallenge();
  },
);

// 验证码图片的明暗配色由服务端绘制，弹窗打开期间切换主题时重新拉取一张。
watch(
  () => settings.isDark,
  () => {
    if (props.show && !props.loader) void loadChallenge();
  },
);

function close(): void {
  if (props.loading) return;
  emit('update:show', false);
  emit('cancel');
}

function onUpdateShow(value: boolean): void {
  if (!value) close();
}

function refreshChallenge(): void {
  if (props.loading || loadingChallenge.value) return;
  emit('clear-error');
  void loadChallenge();
}

function resetPoints(): void {
  if (props.loading || loadingChallenge.value || points.value.length === 0) return;
  emit('clear-error');
  points.value = [];
}

function onStageClick(event: MouseEvent): void {
  const current = challenge.value;
  if (!current || props.loading || loadingChallenge.value) return;
  if (points.value.length >= current.count) return;
  const stage = event.currentTarget as HTMLElement;
  const rect = stage.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return;
  const x = Math.round(((event.clientX - rect.left) / rect.width) * current.width);
  const y = Math.round(((event.clientY - rect.top) / rect.height) * current.height);
  emit('clear-error');
  points.value = [
    ...points.value,
    {
      x: Math.min(Math.max(x, 0), current.width),
      y: Math.min(Math.max(y, 0), current.height),
    },
  ];
}

function submit(): void {
  const current = challenge.value;
  if (!current || !canSubmit.value) return;
  emit('submit', { captchaId: current.captchaId, captchaPoints: points.value });
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    :title="title"
    :bordered="false"
    :closable="false"
    :mask-closable="!loading"
    :close-on-esc="!loading"
    class="captcha-dialog"
    :style="{ width: 'min(92vw, 23.5rem)' }"
    @update:show="onUpdateShow"
  >
    <div class="captcha-body">
      <p class="captcha-tip">
        <IconShieldCheck class="captcha-tip-icon" />
        <span>{{ description }}</span>
      </p>

      <div class="captcha-prompt">
        <div class="captcha-prompt-label">
          <span class="captcha-prompt-title">按顺序点击</span>
          <span v-if="challenge" class="captcha-progress">{{ progress }}</span>
        </div>
        <div class="captcha-prompt-view">
          <img
            v-if="challenge"
            class="captcha-thumb"
            :src="challenge.thumbImage"
            alt="需要依次点击的文字"
            draggable="false"
          />
          <span v-else class="captcha-prompt-empty">
            {{ loadingChallenge ? '加载中…' : '暂无验证码' }}
          </span>
        </div>
      </div>

      <div
        v-if="challenge"
        class="captcha-stage"
        :style="{ aspectRatio: `${challenge.width} / ${challenge.height}` }"
        @click="onStageClick"
      >
        <img
          class="captcha-master"
          :src="challenge.masterImage"
          alt="点选文字验证码"
          draggable="false"
        />
        <span
          v-for="(point, index) in points"
          :key="`${index}-${point.x}-${point.y}`"
          class="captcha-mark"
          :style="{
            left: `${(point.x / challenge.width) * 100}%`,
            top: `${(point.y / challenge.height) * 100}%`,
          }"
        >
          {{ index + 1 }}
        </span>
      </div>
      <div v-else class="captcha-stage captcha-stage--placeholder" aria-busy="true">
        <span v-if="loadingChallenge" class="captcha-spinner" aria-hidden="true" />
        <span>{{ loadingChallenge ? '正在加载验证码…' : '验证码暂不可用' }}</span>
      </div>

      <div class="captcha-toolbar">
        <button
          type="button"
          class="captcha-action"
          :disabled="loading || loadingChallenge || points.length === 0"
          @click="resetPoints"
        >
          <IconRotateCcw />
          <span>重选</span>
        </button>
        <button
          type="button"
          class="captcha-action"
          :disabled="loading || loadingChallenge"
          @click="refreshChallenge"
        >
          <IconRefreshCw />
          <span>换一张</span>
        </button>
      </div>

      <div v-if="displayError" class="captcha-error" role="alert">
        <IconAlertCircle class="captcha-error-icon" />
        <span>{{ displayError }}</span>
      </div>
    </div>

    <template #footer>
      <div class="captcha-footer">
        <NButton size="small" :disabled="loading" @click="close">取消</NButton>
        <NButton
          type="primary"
          size="small"
          :loading="loading"
          :disabled="!canSubmit"
          @click="submit"
        >
          {{ submitText }}
        </NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.captcha-body {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.captcha-tip {
  display: flex;
  gap: 0.4rem;
  align-items: flex-start;
  margin: 0;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-text-dim);
}

.captcha-tip-icon {
  flex-shrink: 0;
  margin-top: 0.125rem;
  font-size: 0.875rem;
  color: var(--h-primary);
}

.captcha-prompt {
  display: flex;
  gap: 0.75rem;
  align-items: center;
  justify-content: space-between;
  min-height: 3.5rem;
  padding: 0.5rem 0.75rem;
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.625rem;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.12);
}

.captcha-prompt-label {
  display: flex;
  flex: 0 0 auto;
  flex-direction: column;
  gap: 0.125rem;
}

.captcha-prompt-title {
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.captcha-progress {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text-strong);
  font-variant-numeric: tabular-nums;
}

.captcha-prompt-view {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: flex-end;
  min-width: 0;
}

.captcha-thumb {
  display: block;
  width: auto;
  max-width: 100%;
  height: 2.5rem;
  user-select: none;
  -webkit-user-drag: none;
}

.captcha-prompt-empty {
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.captcha-stage {
  position: relative;
  width: 100%;
  overflow: hidden;
  cursor: crosshair;
  user-select: none;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.16);
  touch-action: manipulation;
  -webkit-tap-highlight-color: transparent;
}

.captcha-stage--placeholder {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  align-items: center;
  justify-content: center;
  aspect-ratio: 300 / 220;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: default;
}

.captcha-spinner {
  width: 1.5rem;
  height: 1.5rem;
  border: 2px solid var(--h-border-strong);
  border-top-color: var(--h-primary);
  border-radius: 50%;
  animation: captcha-spin 0.8s linear infinite;
}

@keyframes captcha-spin {
  to {
    transform: rotate(360deg);
  }
}

.captcha-master {
  display: block;
  width: 100%;
  height: auto;
  pointer-events: none;
  user-select: none;
  -webkit-user-drag: none;
}

.captcha-mark {
  position: absolute;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  margin: -0.75rem 0 0 -0.75rem;
  font-size: 0.75rem;
  font-weight: 700;
  color: #fff;
  pointer-events: none;
  background: var(--h-primary);
  border: 2px solid #fff;
  border-radius: 50%;
  box-shadow: 0 2px 8px rgba(15, 23, 42, 0.3);
}

.captcha-toolbar {
  display: flex;
  gap: 0.375rem;
  justify-content: flex-end;
}

.captcha-action {
  display: inline-flex;
  gap: 0.25rem;
  align-items: center;
  padding: 0.25rem 0.5rem;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.375rem;
  transition:
    color 0.15s ease,
    background-color 0.15s ease;
}

.captcha-action svg {
  font-size: 0.8125rem;
}

.captcha-action:hover:not(:disabled) {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.captcha-action:disabled {
  cursor: default;
  opacity: 0.45;
}

.captcha-error {
  display: flex;
  gap: 0.375rem;
  align-items: flex-start;
  padding: 0.5rem 0.625rem;
  font-size: 0.75rem;
  line-height: 1.5;
  color: var(--h-danger);
  background: var(--h-danger-soft);
  border: 1px solid var(--h-danger-border);
  border-radius: 0.5rem;
}

.captcha-error-icon {
  flex-shrink: 0;
  margin-top: 0.125rem;
  font-size: 0.875rem;
}

.captcha-footer {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}
</style>
