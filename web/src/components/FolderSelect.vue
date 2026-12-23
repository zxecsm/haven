<script setup lang="ts">
import { computed, ref } from 'vue';

import Select from '@/components/ui/Select.vue';

/**
 * 分层文件夹/分组下拉框。
 *
 * - 输入扁平节点，内部按 parentId 建树后 DFS 拍平，label 使用「A / B / C」路径
 * - 本地模式直接过滤 nodes；remote 模式把输入交给父级搜索
 * - 外观、搜索、键盘操作和虚拟滚动统一复用 Select
 * - 搜索仍保持「点击搜索按钮或回车后才应用关键词」，避免远程搜索被输入频繁触发
 */
export interface FolderSelectNode {
  id: string;
  name: string;
  parentId?: string | null;
  sortOrder?: number;
}

const props = withDefaults(
  defineProps<{
    nodes: FolderSelectNode[];
    /** 传空字符串表示不显示根选项 */
    rootLabel?: string;
    rootValue?: string;
    /** 隐藏这些节点及其整棵子树（例如不能把分组移到自己或后代下） */
    excludeIds?: string[] | Set<string>;
    /** 由父级提供搜索结果时设为 true，输入会通过 search 事件抛出 */
    remote?: boolean;
    loading?: boolean;
    filterable?: boolean;
    /** 路径分隔符 */
    separator?: string;
    size?: 'tiny' | 'small' | 'medium';
    placeholder?: string;
    /** 搜索框占位文案（非远程模式） */
    searchPlaceholder?: string;
    /** 没有匹配项时的提示 */
    emptyText?: string;
    disabled?: boolean;
  }>(),
  {
    rootLabel: '',
    rootValue: '__root__',
    excludeIds: () => [],
    remote: false,
    loading: false,
    filterable: true,
    separator: ' / ',
    size: 'small',
    placeholder: '请选择',
    searchPlaceholder: '搜索分组…',
    emptyText: '没有匹配的分组',
    disabled: false,
  },
);

const model = defineModel<string>({ default: '' });

const emits = defineEmits<{
  search: [query: string];
}>();

const remoteQuery = ref('');

const options = computed(() => {
  const byId = new Map(props.nodes.map((node) => [node.id, node]));
  const excluded = new Set(props.excludeIds);
  const children = new Map<string, FolderSelectNode[]>();

  for (const node of props.nodes) {
    // 孤立节点（父级不在结果里）按根节点处理，避免整棵分支消失
    const key = node.parentId && byId.has(node.parentId) ? node.parentId : '';
    const list = children.get(key);
    if (list) list.push(node);
    else children.set(key, [node]);
  }

  for (const list of children.values()) {
    list.sort(
      (a, b) =>
        (a.sortOrder ?? 0) - (b.sortOrder ?? 0) ||
        a.name.localeCompare(b.name, 'zh-CN') ||
        a.id.localeCompare(b.id),
    );
  }

  const result: Array<{ label: string; value: string }> = [];
  if (props.rootLabel) {
    result.push({ label: props.rootLabel, value: props.rootValue });
  }

  const visited = new Set<string>();
  const walk = (parentKey: string, prefix: string): void => {
    for (const node of children.get(parentKey) ?? []) {
      if (visited.has(node.id) || excluded.has(node.id)) continue;
      visited.add(node.id);
      const path = prefix ? `${prefix}${props.separator}${node.name}` : node.name;
      result.push({ label: path, value: node.id });
      walk(node.id, path);
    }
  };
  walk('', '');

  return result;
});

const displayEmptyText = computed(() =>
  props.remote && !remoteQuery.value.trim() ? '输入名称并搜索分组…' : props.emptyText,
);

function onValueChange(value: string | number | null): void {
  model.value = value == null ? '' : String(value);
}

function onSearch(query: string): void {
  remoteQuery.value = query;
  emits('search', query);
}
</script>

<template>
  <Select
    class="folder-select"
    :value="model"
    :options="options"
    :size="size"
    :placeholder="placeholder"
    :disabled="disabled"
    :loading="loading"
    :remote="remote"
    :searchable="filterable"
    search-mode="submit"
    :search-placeholder="searchPlaceholder"
    :empty-text="displayEmptyText"
    :min-panel-width="15"
    :max-panel-width="24"
    @update:value="onValueChange"
    @search="onSearch"
  />
</template>

<style scoped>
.folder-select {
  min-width: min(8rem, 100%);
  max-width: 100%;
}
</style>
