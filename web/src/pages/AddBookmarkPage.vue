<script setup lang="ts">
import { useMessage } from 'naive-ui';
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';

import { bookmarksApi } from '@/api/bookmarks';
import BookmarkDialog from '@/apps/bookmarks/BookmarkDialog.vue';
import { buildGroupTree, flattenGroups } from '@/apps/bookmarks/tree';
import type { BookmarkGroup } from '@/types/api';

/**
 * 浏览器扩展（expand）的快速添加页。
 * 支持 /addbmk#<encodeURIComponent(url)>（扩展默认写法）和 /addbmk?url=<url>。
 */
const route = useRoute();
const router = useRouter();
const message = useMessage();

const groups = ref<BookmarkGroup[]>([]);
const show = ref(false);
let finished = false;

const flatGroups = computed(() => flattenGroups(buildGroupTree(groups.value)));

function firstQuery(value: unknown): string {
  if (Array.isArray(value)) return typeof value[0] === 'string' ? value[0] : '';
  return typeof value === 'string' ? value : '';
}

function toHttpUrl(value: string): string {
  try {
    const url = new URL(value.trim());
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : '';
  } catch {
    return '';
  }
}

/** vue-router 已经对 hash / query 做过解码，这里只剥离 # 并校验协议 */
function parseTarget(): string {
  const fromQuery = firstQuery(route.query.url);
  if (fromQuery) return toHttpUrl(fromQuery);
  return toHttpUrl(route.hash.replace(/^#/, '').trim());
}

const targetUrl = parseTarget();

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

onMounted(() => {
  if (!targetUrl) {
    message.warning('没有找到要保存的网址');
    closePage();
    return;
  }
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
      :groups="flatGroups"
      :default-group-id="null"
      :initial-url="targetUrl"
      @update:show="(value) => !value && closePage()"
    />
  </div>
</template>

<style scoped>
.quick-add {
  min-height: 100vh;
  background: var(--h-surface);
}
</style>
