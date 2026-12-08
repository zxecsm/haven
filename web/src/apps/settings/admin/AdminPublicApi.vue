<script setup lang="ts">
import { NButton, NInput, NInputNumber, NSwitch, useMessage } from 'naive-ui';
import { onMounted, reactive, ref } from 'vue';

import IconCopy from '~icons/lucide/copy';
import IconKey from '~icons/lucide/key-round';
import IconRefresh from '~icons/lucide/refresh-cw';

import { adminApi } from '@/api/admin';
import type { AdminConfig } from '@/types/api';
import { writeClipboardText } from '@/utils/clipboard';

const message = useMessage();
const loading = ref(true);
const saving = ref(false);
const rotating = ref(false);
const tokenPrefix = ref('');
const hasToken = ref(false);
const newToken = ref('');

const form = reactive({
  enabled: false,
  allowAnonymous: false,
  rateLimitPerMinute: 60,
  randomWallpaper: true,
  favicon: true,
});

const origin = location.origin;

async function load(): Promise<void> {
  loading.value = true;
  try {
    const config = await adminApi.config();
    apply(config);
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    loading.value = false;
  }
}

function apply(config: AdminConfig): void {
  tokenPrefix.value = config.publicApi.tokenPrefix;
  hasToken.value = config.publicApi.hasToken;
  form.enabled = config.publicApi.enabled;
  form.allowAnonymous = config.publicApi.allowAnonymous;
  form.rateLimitPerMinute = config.publicApi.rateLimitPerMinute;
  form.randomWallpaper = config.publicApi.randomWallpaper;
  form.favicon = config.publicApi.favicon;
}

async function save(): Promise<void> {
  saving.value = true;
  try {
    const config = await adminApi.updateConfig({ publicApi: { ...form } });
    apply(config);
    message.success('公开接口设置已保存');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    saving.value = false;
  }
}

async function rotate(): Promise<void> {
  rotating.value = true;
  try {
    const result = await adminApi.rotatePublicApiToken();
    newToken.value = result.token;
    tokenPrefix.value = result.prefix;
    hasToken.value = true;
    message.success('新的 API Key 已生成，只显示这一次');
  } catch (error) {
    message.error((error as Error).message);
  } finally {
    rotating.value = false;
  }
}

async function copyToken(): Promise<void> {
  if (!newToken.value) return;
  await writeClipboardText(newToken.value);
  message.success('API Key 已复制');
}

onMounted(() => void load());
</script>

<template>
  <div class="public-api">
    <p v-if="loading" class="hint">加载中…</p>
    <template v-else>
      <section class="block">
        <div class="block-head">
          <div>
            <h2>公开接口</h2>
            <p>给外部页面或脚本读取公开内容，不涉及登录态。</p>
          </div>
          <NSwitch v-model:value="form.enabled" />
        </div>

        <div class="rows">
          <label class="row">
            <span>
              <b>随机壁纸</b>
              <small>GET /api/public/wallpapers/random?type=desktop</small>
            </span>
            <NSwitch v-model:value="form.randomWallpaper" :disabled="!form.enabled" />
          </label>
          <label class="row">
            <span>
              <b>网站图标</b>
              <small>GET /api/public/favicon?url=https://example.com</small>
            </span>
            <NSwitch v-model:value="form.favicon" :disabled="!form.enabled" />
          </label>
          <label class="row">
            <span>
              <b>允许匿名访问</b>
              <small>关闭后请求必须带 API Key</small>
            </span>
            <NSwitch v-model:value="form.allowAnonymous" :disabled="!form.enabled" />
          </label>
          <label class="row">
            <span>
              <b>每分钟限流</b>
              <small>按 Key 或 IP 计算</small>
            </span>
            <NInputNumber
              v-model:value="form.rateLimitPerMinute"
              size="small"
              :min="1"
              :max="6000"
              :disabled="!form.enabled"
              style="width: 7rem"
            />
          </label>
        </div>

        <div class="actions">
          <NButton size="small" type="primary" :loading="saving" @click="save">保存设置</NButton>
        </div>
      </section>

      <section class="block">
        <div class="block-head">
          <div>
            <h2>API Key</h2>
            <p>
              <template v-if="hasToken">当前 Key：{{ tokenPrefix }}…</template>
              <template v-else>还没有生成 Key，匿名访问关闭时接口不可用。</template>
            </p>
          </div>
          <NButton size="small" :loading="rotating" @click="rotate">
            <template #icon><IconKey /></template>
            {{ hasToken ? '重新生成' : '生成 Key' }}
          </NButton>
        </div>

        <div v-if="newToken" class="token">
          <NInput :value="newToken" readonly size="small" />
          <NButton size="small" @click="copyToken">
            <template #icon><IconCopy /></template>
            复制
          </NButton>
          <NButton size="small" quaternary @click="newToken = ''">
            <template #icon><IconRefresh /></template>
            已保存
          </NButton>
        </div>
        <p class="tip">Key 只在生成时显示一次，服务端只保存哈希。重新生成会立即让旧 Key 失效。</p>

        <div class="examples">
          <p>调用示例：</p>
          <code
            >curl -H "Authorization: Bearer &lt;key&gt;"
            {{ origin }}/api/public/wallpapers/random</code
          >
          <code>{{ origin }}/api/public/favicon?url=https://example.com&key=&lt;key&gt;</code>
          <p class="tip">
            图片嵌入场景可以用 <code>?key=</code>；跨域 GET 已开放，不需要
            Cookie。服务端日志和错误响应会对 Key 脱敏。
          </p>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.public-api {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.block {
  padding: 1rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.75rem;
}

.block-head {
  display: flex;
  gap: 1rem;
  align-items: flex-start;
  justify-content: space-between;
}

.block-head h2 {
  margin: 0 0 0.25rem;
  font-size: 0.875rem;
  color: var(--h-text-strong);
}

.block-head p {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.rows {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
  margin-top: 0.75rem;
}

.row {
  display: flex;
  gap: 1rem;
  align-items: center;
  justify-content: space-between;
  padding: 0.5rem 0;
  border-top: 1px solid var(--h-border);
}

.row span {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
}

.row b {
  font-size: 0.75rem;
  font-weight: 600;
  color: var(--h-text);
}

.row small {
  font-size: 0.625rem;
  color: var(--h-text-dim);
}

.actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 0.75rem;
}

.token {
  display: flex;
  gap: 0.5rem;
  align-items: center;
  margin-top: 0.75rem;
}

.tip {
  margin: 0.5rem 0 0;
  font-size: 0.625rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.examples {
  display: flex;
  flex-direction: column;
  gap: 0.375rem;
  padding-top: 0.75rem;
  margin-top: 0.75rem;
  border-top: 1px solid var(--h-border);
}

.examples p {
  margin: 0;
  font-size: 0.6875rem;
  color: var(--h-text-dim);
}

.examples code {
  padding: 0.375rem 0.5rem;
  overflow: auto;
  font-size: 0.625rem;
  color: var(--h-text);
  white-space: nowrap;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.375rem;
}

.hint {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}
</style>
