<script setup lang="ts">
import { NSelect, type SelectOption } from 'naive-ui';
import { computed, ref, watch } from 'vue';

/**
 * 分层文件夹/分组下拉框。
 *
 * - 输入扁平节点，内部按 parentId 建树后 DFS 拍平，label 使用「A / B / C」路径，
 *   同名分组不会混淆，搜索时也能按整条路径匹配。
 * - 默认开启 Naive UI 虚拟滚动，几千条选项也只渲染视口附近的行。
 * - 本地模式直接根据 nodes 过滤；remote 模式把输入交给父级搜索，
 *   父级返回的搜索结果只需包含命中节点和它们的祖先。
 */
export interface FolderSelectNode {
  id: string;
  name: string;
  parentId: string | null;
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
  }>(),
  {
    rootLabel: '',
    rootValue: '__root__',
    excludeIds: () => [],
    remote: false,
    loading: false,
    filterable: true,
    separator: ' / ',
  },
);

const model = defineModel<string>({ default: '' });

const emits = defineEmits<{
  search: [query: string];
}>();

const rows = computed(() => {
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

  const result: Array<{ node: FolderSelectNode; path: string }> = [];
  const visited = new Set<string>();

  const walk = (parentKey: string, prefix: string): void => {
    for (const node of children.get(parentKey) ?? []) {
      if (visited.has(node.id) || excluded.has(node.id)) continue;
      visited.add(node.id);
      const path = prefix ? `${prefix}${props.separator}${node.name}` : node.name;
      result.push({ node, path });
      walk(node.id, path);
    }
  };

  walk('', '');
  return result;
});

const baseOptions = computed<SelectOption[]>(() => [
  ...(props.rootLabel ? [{ label: props.rootLabel, value: props.rootValue }] : []),
  ...rows.value.map(({ node, path }) => ({ label: path, value: node.id })),
]);

/** 远程搜索替换选项后，保留当前已选项的 label，避免下拉框显示原始 id */
const selectedOption = ref<SelectOption | null>(null);

watch(
  [() => model.value, baseOptions],
  () => {
    const found = baseOptions.value.find((option) => option.value === model.value);
    if (found) selectedOption.value = found;
  },
  { immediate: true },
);

const options = computed<SelectOption[]>(() => {
  const list = baseOptions.value;
  if (!model.value || list.some((option) => option.value === model.value)) return list;
  const cached = selectedOption.value;
  return cached && cached.value === model.value ? [cached, ...list] : list;
});

/** 本地过滤按整条路径匹配，输入父级名称也能筛出后代 */
function filterOption(pattern: string, option: SelectOption): boolean {
  const needle = pattern.trim().toLowerCase();
  if (!needle) return true;
  return String(option.label ?? '')
    .toLowerCase()
    .includes(needle);
}

function onUpdate(value: string | null): void {
  model.value = value ?? '';
}

function onSearch(query: string): void {
  emits('search', query);
}
</script>

<template>
  <NSelect
    :value="model"
    :options="options"
    :filterable="filterable"
    :remote="remote"
    :loading="loading"
    :virtual-scroll="true"
    :filter="filterOption"
    @update:value="onUpdate"
    @search="onSearch"
  />
</template>
