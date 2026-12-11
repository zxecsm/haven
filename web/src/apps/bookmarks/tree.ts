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

/** 虚拟列表里的一行分组节点 */
export interface FlatGroupRow {
  type: 'node';
  key: string;
  node: GroupNode;
  depth: number;
}

/**
 * 把分组树按展开状态拍平成可见行，供虚拟列表渲染。
 *
 * 和笔记树一样，收起的分支不遍历；行高固定，所以这里不返回分隔线之类的行，
 * 特殊分组（全部 / 未分类）仍然固定显示在列表上方。
 */
export function flattenVisibleGroups(
  nodes: GroupNode[],
  expanded: Record<string, boolean>,
): FlatGroupRow[] {
  const rows: FlatGroupRow[] = [];

  const walk = (list: GroupNode[], depth: number): void => {
    for (const node of list) {
      rows.push({ type: 'node', key: `n:${node.id}`, node, depth });
      if (expanded[node.id] ?? true) walk(node.children, depth + 1);
    }
  };

  walk(nodes, 0);
  return rows;
}

export function findGroupNode(nodes: GroupNode[], id: string): GroupNode | null {
  for (const node of nodes) {
    if (node.id === id) return node;
    const found = findGroupNode(node.children, id);
    if (found) return found;
  }
  return null;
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
