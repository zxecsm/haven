<script setup lang="ts">
import { NButton, NInput, NInputNumber, NSwitch, useMessage } from 'naive-ui';
import { computed, onMounted, reactive, ref } from 'vue';

import IconCopy from '~icons/lucide/copy';
import IconKey from '~icons/lucide/key-round';
import IconRefresh from '~icons/lucide/refresh-cw';

import { adminApi } from '@/api/admin';
import type { AdminConfig } from '@/types/api';
import { writeClipboardText } from '@/utils/clipboard';
import { formatLimitSize } from '@/utils/limits';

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
const bookmarkLimits = reactive({ maxPageKb: 1024, maxIconKb: 512 });
const maxPageText = computed(() => formatLimitSize(bookmarkLimits.maxPageKb * 1024));
const maxIconText = computed(() => formatLimitSize(bookmarkLimits.maxIconKb * 1024));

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
  bookmarkLimits.maxPageKb = config.bookmarks.maxPageKb;
  bookmarkLimits.maxIconKb = config.bookmarks.maxIconKb;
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
              <small
                >GET /api/public/wallpapers/random 与 /api/public/wallpapers/:id/file ·
                默认直接返回图片</small
              >
            </span>
            <NSwitch v-model:value="form.randomWallpaper" :disabled="!form.enabled" />
          </label>
          <label class="row">
            <span>
              <b>网站图标</b>
              <small>GET /api/public/favicon?url=https://example.com · 默认直接返回图片</small>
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
        <p class="tip">Key 只在生成时显示一次，之后无法再次查看。重新生成会立即让旧 Key 失效。</p>
      </section>

      <section class="block docs">
        <div class="block-head">
          <div>
            <h2>接口参数</h2>
            <p>
              三个接口都是 <b>GET</b>，不依赖登录 Cookie。图片默认直接返回文件，可直接用于
              <code>&lt;img&gt;</code>、CSS <code>background-image</code> 或下载。
            </p>
          </div>
        </div>

        <div class="auth">
          <p>
            认证方式（任选其一）：
            <code>Authorization: Bearer &lt;key&gt;</code>
            <code>X-API-Key: &lt;key&gt;</code>
            <code>?key=&lt;key&gt;</code>
          </p>
          <p>
            限流：每分钟 {{ form.rateLimitPerMinute }} 次，按 Key 或来源 IP 计算。
            <template v-if="form.allowAnonymous">当前已允许匿名访问，不传 Key 也能调用。</template>
            <template v-else>当前未允许匿名访问，必须携带 Key。</template>
          </p>
        </div>

        <article class="endpoint">
          <header class="endpoint-head">
            <code>GET /api/public/wallpapers/random</code>
            <span class="badge">默认返回图片</span>
          </header>
          <p class="endpoint-desc">从公开壁纸中随机取一张。默认直接输出图片文件，适合每次刷新换一张图。</p>
          <table class="params">
            <thead>
              <tr>
                <th>参数</th>
                <th>必填</th>
                <th>取值</th>
                <th>说明</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td><code>type</code></td>
                <td>否</td>
                <td><code>desktop</code> / <code>mobile</code></td>
                <td>壁纸类型，不传则从全部公开壁纸中随机</td>
              </tr>
              <tr>
                <td><code>format</code></td>
                <td>否</td>
                <td><code>image</code> / <code>json</code></td>
                <td>
                  默认 <code>image</code>：直接返回图片文件；<code>json</code>：返回元数据
                </td>
              </tr>
              <tr>
                <td><code>key</code></td>
                <td>否*</td>
                <td>API Key</td>
                <td>* 关闭匿名访问时必填，也可改用上面的 Header</td>
              </tr>
            </tbody>
          </table>
          <div class="responses">
            <p>
              <b>图片响应</b>：<code>Content-Type: image/*</code>，<code>Cache-Control: no-store</code>（保证每次随机）。
            </p>
            <p>
              <b>JSON 响应</b>：包含
              <code>id</code>、<code>title</code>、<code>type</code>、<code>width</code>、<code>height</code>、<code>size</code>、<code>url</code>
              共 7 个字段，其中 <code>url</code> 为图片地址；关闭匿名访问时访问该地址仍需携带 Key。
            </p>
          </div>
          <div class="examples">
            <code>{{ origin }}/api/public/wallpapers/random?key=&lt;key&gt;</code>
            <code
              >{{ origin }}/api/public/wallpapers/random?type=desktop&amp;format=json&amp;key=&lt;key&gt;</code
            >
          </div>
        </article>

        <article class="endpoint">
          <header class="endpoint-head">
            <code>GET /api/public/wallpapers/:id/file</code>
            <span class="badge">返回图片</span>
          </header>
          <p class="endpoint-desc">
            按 ID 读取某张公开壁纸的原图，适合已经拿到固定 ID 的场景；需要开启上方的「随机壁纸」开关。
          </p>
          <table class="params">
            <thead>
              <tr>
                <th>参数</th>
                <th>必填</th>
                <th>取值</th>
                <th>说明</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td><code>id</code></td>
                <td>是（路径）</td>
                <td>壁纸 ID（ULID）</td>
                <td>只允许读取 <b>公开</b> 壁纸，私有壁纸返回 404</td>
              </tr>
              <tr>
                <td><code>key</code></td>
                <td>否*</td>
                <td>API Key</td>
                <td>* 关闭匿名访问时必填</td>
              </tr>
            </tbody>
          </table>
          <div class="responses">
            <p>
              直接返回图片文件，<code
                >Cache-Control: {{ form.allowAnonymous ? 'public' : 'private' }}, max-age=300,
                stale-while-revalidate=60</code
              >（5 分钟短缓存，壁纸改为私有或删除后可重新验证）。
            </p>
          </div>
          <div class="examples">
            <code>{{ origin }}/api/public/wallpapers/&lt;id&gt;/file?key=&lt;key&gt;</code>
          </div>
        </article>

        <article class="endpoint">
          <header class="endpoint-head">
            <code>GET /api/public/favicon</code>
            <span class="badge">默认返回图片</span>
          </header>
          <p class="endpoint-desc">抓取目标网站的图标并返回。默认直接输出图片文件，适合做网站书签图标或外链占位。</p>
          <table class="params">
            <thead>
              <tr>
                <th>参数</th>
                <th>必填</th>
                <th>取值</th>
                <th>说明</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td><code>url</code></td>
                <td>是</td>
                <td>网址或域名</td>
                <td>
                  例如 <code>https://example.com</code> 或 <code>example.com</code>；最长 2048 字符，只接受
                  http / https
                </td>
              </tr>
              <tr>
                <td><code>format</code></td>
                <td>否</td>
                <td><code>image</code> / <code>json</code></td>
                <td>
                  默认 <code>image</code>：直接返回图片文件；<code>json</code>：返回
                  <code>{ mime, dataUrl }</code>
                </td>
              </tr>
              <tr>
                <td><code>key</code></td>
                <td>否*</td>
                <td>API Key</td>
                <td>* 关闭匿名访问时必填</td>
              </tr>
            </tbody>
          </table>
          <div class="responses">
            <p>
              <b>图片响应</b>：<code
                >Cache-Control: {{ form.allowAnonymous ? 'public' : 'private' }}, max-age=604800</code
              >（7 天）。 <b>JSON 响应</b>：<code>{ mime, dataUrl }</code>，<code
                >Cache-Control: {{ form.allowAnonymous ? 'public' : 'private' }}, max-age=3600</code
              >。
            </p>
            <p>
              抓取限制：页面最大 {{ maxPageText }}、图标最大 {{ maxIconText }}；图标必须是 png / jpg / gif /
              webp / avif / ico / bmp。出于安全考虑不支持 SVG 图标。找不到图标时返回 404。
            </p>
          </div>
          <div class="examples">
            <code>{{ origin }}/api/public/favicon?url=https://example.com&amp;key=&lt;key&gt;</code>
            <code>{{ origin }}/api/public/favicon?url=example.com&amp;format=json&amp;key=&lt;key&gt;</code>
          </div>
        </article>

        <p class="tip">
          公开接口响应带 <code>Access-Control-Allow-Origin: *</code> 与
          <code>Cross-Origin-Resource-Policy: cross-origin</code>，可以被其他站点直接引用。服务端日志和错误响应会对
          Key 脱敏；<code>?key=</code> 会进入浏览器历史与代理访问日志，仅建议在无法设置请求头的场景使用。
          需要 Key 时图片响应使用 <code>private</code> 缓存，开启匿名访问后使用 <code>public</code> 缓存。
        </p>
        <p class="tip">
          状态码：<code>401</code> 未提供或 Key 不正确（关闭匿名时）；<code>404</code> 功能已关闭、没有公开壁纸或找不到图标；<code>429</code>
          超过限流；<code>400</code> 参数不正确。
        </p>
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

.docs {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
}

.auth {
  display: flex;
  flex-direction: column;
  gap: 0.25rem;
  padding: 0.5rem 0.75rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.auth p {
  margin: 0;
  font-size: 0.6875rem;
  line-height: 1.7;
  color: var(--h-text-dim);
}

.auth code {
  margin: 0 0.25rem 0 0;
  padding: 0.125rem 0.3rem;
  font-size: 0.625rem;
  color: var(--h-text);
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.endpoint {
  padding: 0.75rem;
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
}

.endpoint-head {
  display: flex;
  flex-wrap: wrap;
  gap: 0.5rem;
  align-items: center;
  justify-content: space-between;
}

.endpoint-head > code {
  font-size: 0.6875rem;
  font-weight: 600;
  color: var(--h-text-strong);
}

.badge {
  padding: 0.125rem 0.4rem;
  font-size: 0.5625rem;
  color: var(--h-text-dim);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999px;
}

.endpoint-desc {
  margin: 0.375rem 0 0.5rem;
  font-size: 0.6875rem;
  line-height: 1.6;
  color: var(--h-text-dim);
}

.params {
  width: 100%;
  font-size: 0.625rem;
  border-collapse: collapse;
}

.params th,
.params td {
  padding: 0.375rem 0.5rem;
  text-align: left;
  vertical-align: top;
  border-top: 1px solid var(--h-border);
}

.params th {
  font-weight: 600;
  color: var(--h-text-dim);
}

.params td {
  line-height: 1.6;
  color: var(--h-text);
}

.params code {
  padding: 0.0625rem 0.25rem;
  font-size: 0.625rem;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.responses {
  display: flex;
  flex-direction: column;
  gap: 0.125rem;
  margin-top: 0.5rem;
}

.responses p {
  margin: 0;
  font-size: 0.625rem;
  line-height: 1.7;
  color: var(--h-text-dim);
}

.responses code {
  padding: 0.0625rem 0.25rem;
  font-size: 0.625rem;
  color: var(--h-text);
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 0.25rem;
}

.docs .examples {
  padding-top: 0.5rem;
  margin-top: 0.5rem;
}

.hint {
  margin: 0;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}
</style>
