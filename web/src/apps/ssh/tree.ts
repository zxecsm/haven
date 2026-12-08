import type { SshGroup, SshHost } from '@/types/api';

export interface SshGroupNode extends SshGroup {
  children: SshGroupNode[];
  hosts: SshHost[];
}

export function buildSshTree(groups: SshGroup[], hosts: SshHost[]): SshGroupNode[] {
  const nodes = new Map<string, SshGroupNode>();
  const roots: SshGroupNode[] = [];

  for (const group of groups) {
    nodes.set(group.id, { ...group, children: [], hosts: [] });
  }

  for (const host of hosts) {
    const node = host.groupId ? nodes.get(host.groupId) : undefined;
    if (node) node.hosts.push(host);
  }

  for (const group of groups) {
    const node = nodes.get(group.id);
    if (!node) continue;
    const parent = group.parentId ? nodes.get(group.parentId) : undefined;
    if (parent) parent.children.push(node);
    else roots.push(node);
  }

  const sort = (list: SshGroupNode[]) => {
    list.sort((a, b) => a.sortOrder - b.sortOrder || a.name.localeCompare(b.name, 'zh-CN'));
    for (const node of list) {
      sort(node.children);
    }
  };
  sort(roots);
  return roots;
}

/** 没有分组的机器，保持服务端返回的排序 */
export function ungroupedHosts(hosts: SshHost[]): SshHost[] {
  return hosts.filter((host) => !host.groupId);
}

export interface FlatGroup {
  id: string;
  name: string;
  depth: number;
}

export function flattenSshGroups(nodes: SshGroupNode[], depth = 0): FlatGroup[] {
  const result: FlatGroup[] = [];
  for (const node of nodes) {
    result.push({ id: node.id, name: node.name, depth });
    result.push(...flattenSshGroups(node.children, depth + 1));
  }
  return result;
}
