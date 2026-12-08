import type { BookmarkGroup } from '@/types/api';

export interface GroupNode extends BookmarkGroup {
  children: GroupNode[];
}

export function buildGroupTree(groups: BookmarkGroup[]): GroupNode[] {
  const nodes = new Map<string, GroupNode>();
  const roots: GroupNode[] = [];

  for (const group of groups) {
    nodes.set(group.id, { ...group, children: [] });
  }

  for (const group of groups) {
    const node = nodes.get(group.id);
    if (!node) continue;

    const parent = group.parentId ? nodes.get(group.parentId) : undefined;
    if (parent) parent.children.push(node);
    else roots.push(node);
  }

  const sort = (list: GroupNode[]) => {
    list.sort((a, b) => a.sortOrder - b.sortOrder || a.name.localeCompare(b.name, 'zh-CN'));
    for (const node of list) sort(node.children);
  };

  sort(roots);
  return roots;
}

/** 扁平化分组，depth 用于下拉框缩进 */
export function flattenGroups(
  nodes: GroupNode[],
  depth = 0,
): Array<{ id: string; name: string; depth: number }> {
  const result: Array<{ id: string; name: string; depth: number }> = [];

  for (const node of nodes) {
    result.push({ id: node.id, name: node.name, depth });
    result.push(...flattenGroups(node.children, depth + 1));
  }

  return result;
}

export function countByGroup(
  groups: Array<{ id: string; groupId: string | null }>,
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const item of groups) {
    if (!item.groupId) continue;
    counts.set(item.groupId, (counts.get(item.groupId) ?? 0) + 1);
  }
  return counts;
}
