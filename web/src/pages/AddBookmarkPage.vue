<script setup lang="ts">
import { NButton, useMessage } from 'naive-ui';
import { onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

import { bookmarksApi } from '@/api/bookmarks';
import BookmarkDialog from '@/apps/bookmarks/BookmarkDialog.vue';
import CatEmpty from '@/components/CatEmpty.vue';
import type { BookmarkGroup } from '@/types/api';

/**
 * 浏览器扩展（expand）的快速添加页。
 * 支持 /addbmk#<encodeURIComponent(url)>（扩展默认写法）和 /addbmk?url=<url>。
 */
const route = useRoute();
const router = useRouter();
const message = useMessage();

type TargetError = 'missing' | 'malformed' | 'protocol';

interface TargetResult {
  url: string;
  raw: string;
  error: TargetError | null;
}

const ERROR_COPY: Record<TargetError, { text: string; hint: string }> = {
  missing: {
    text: '猫没看到要保存的网址',
    hint: '请从浏览器扩展重新点击「保存当前页面」',
  },
  malformed: {
    text: '这个网址猫看不懂',
    hint: '只支持 http:// 或 https:// 开头的完整网址',
  },
  protocol: {
    text: '猫只保存网页地址',
    hint: '目前只支持 http:// 和 https:// 链接',
  },
};

const groups = ref<BookmarkGroup[]>([]);
const show = ref(false);
let finished = false;

function firstQuery(value: unknown): string {
  if (Array.isArray(value)) return typeof value[0] === 'string' ? value[0] : '';
  return typeof value === 'string' ? value : '';
}

/** 路由里的异常编码不能让整页崩掉，解码失败时保留原值 */
function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function validateTarget(value: string): { url: string; error: TargetError | null } {
  const trimmed = value.trim();
  if (!trimmed) return { url: '', error: 'malformed' };

  let url: URL;
  try {
    url = new URL(trimmed);
  } catch {
    return { url: '', error: 'malformed' };
  }

  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    return { url: '', error: 'protocol' };
  }
  if (!url.hostname) return { url: '', error: 'malformed' };

  return { url: url.href, error: null };
}

function resolveTarget(value: string): TargetResult {
  const raw = value.trim();
  const direct = validateTarget(raw);
  if (!direct.error) return { ...direct, raw };

  const decoded = safeDecode(raw);
  if (decoded !== raw) return { ...validateTarget(decoded), raw: decoded };
  return { ...direct, raw };
}

/**
 * vue-router 通常已经对 hash / query 做过解码，但不同来源可能保留编码。
 * 先按原值校验，失败后再尝试安全解码，避免把地址里合法的 % 转义二次解码。
 */
function parseTarget(): TargetResult {
  const fromQuery = firstQuery(route.query.url).trim();
  if (fromQuery) return resolveTarget(fromQuery);

  const hash = route.hash.replace(/^#/, '').trim();
  if (!hash) return { url: '', raw: '', error: 'missing' };
  return resolveTarget(hash);
}

const target = parseTarget();
const targetUrl = target.url;
const errorCopy = target.error ? ERROR_COPY[target.error] : null;

async function loadGroups(): Promise<void> {
  try {
    const tree = await bookmarksApi.tree();
    groups.value = tree.groups;
  } catch (error) {
    message.error((error as Error).message);
  }
}

/** 保存或取消后关闭扩展弹出的窗口；普通标签页则回到桌面 */
function closePage(): void {
  if (finished) return;
  finished = true;
  show.value = false;
  window.close();
  void router.replace({ name: 'home' });
}

/** 错误页关窗：浏览器不允许关闭时回退到桌面 */
function closeWindow(): void {
  window.close();
  void router.replace({ name: 'home' });
}

function goHome(): void {
  void router.replace({ name: 'home' });
}

onMounted(() => {
  if (!targetUrl) return;
  show.value = true;
  void loadGroups();
});
</script>

<template>
  <div class="quick-add">
    <BookmarkDialog
      v-if="targetUrl"
      :show="show"
      :bookmark="null"
      :groups="groups"
      :default-group-id="null"
      :initial-url="targetUrl"
      @update:show="(value) => !value && closePage()"
    />

    <div v-else class="quick-add-error">
      <CatEmpty :text="errorCopy?.text" :hint="errorCopy?.hint">
        <NButton type="primary" secondary @click="closeWindow">关闭窗口</NButton>
        <NButton secondary @click="goHome">回到桌面</NButton>
      </CatEmpty>
      <p v-if="target.raw" class="raw-target" :title="target.raw">{{ target.raw }}</p>
    </div>
  </div>
</template>

<style scoped>
.quick-add {
  display: flex;
  flex-direction: column;
  min-height: 100dvh;
  background: var(--h-surface);
}

.quick-add-error {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: 0.75rem;
  align-items: center;
  justify-content: center;
  padding: 1.5rem;
}

.raw-target {
  max-width: min(30rem, 100%);
  margin: 0;
  padding: 0.375rem 0.625rem;
  overflow: hidden;
  font-family: var(--h-font-mono);
  font-size: 0.6875rem;
  line-height: 1.5;
  color: var(--h-text-dim);
  text-overflow: ellipsis;
  word-break: break-all;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
}
</style>
