import type { NoteTreeResponse } from '@/types/api';

export interface FolderTreeNode {
  kind: 'folder';
  id: string;
  name: string;
  parentId: string | null;
  sortOrder: number;
  children: TreeNode[];
  hasChildren: boolean;
}

export interface NoteTreeNode {
  kind: 'note';
  id: string;
  title: string;
  sortOrder: number;
  updatedAt: number;
  notebookId: string | null;
  parentNoteId: string | null;
  children: TreeNode[];
  hasChildren: boolean;
}

/**
 * 根目录「未分类」分组行：本身不是真实分类，只在拍平树时合成，
 * 作为侧栏最上面的根目录，包含所有顶层分类和笔记，支持整体收起 / 展开。
 */
export interface GroupTreeNode {
  kind: 'group';
  id: string;
  name: string;
  children: TreeNode[];
  hasChildren: boolean;
}

export type TreeNode = FolderTreeNode | NoteTreeNode | GroupTreeNode;

/** 「未分类」分组行的固定 id，展开状态和其它节点一样持久化 */
export const UNCATEGORIZED_GROUP_ID = '__uncategorized__';

/**
 * 侧栏的操作目标：新建、导入等动作的落点。
 * - root：根目录（「未分类」行）
 * - folder：某个具体分类
 * - note：当前操作围绕某篇笔记展开（新建同级笔记放到它所在分类）
 */
export type NoteTreeTarget =
  { kind: 'root' } | { kind: 'folder'; id: string } | { kind: 'note'; id: string };

function sortNodes(nodes: TreeNode[]): void {
  nodes.sort((a, b) => {
    // 文件夹永远排在笔记前面
    if (a.kind !== b.kind) return a.kind === 'folder' ? -1 : 1;
    if (a.kind === 'folder' && b.kind === 'folder') {
      if (a.sortOrder !== b.sortOrder) return a.sortOrder - b.sortOrder;
      return a.name.localeCompare(b.name, 'zh-CN');
    }

    const noteA = a as NoteTreeNode;
    const noteB = b as NoteTreeNode;
    if (noteA.sortOrder !== noteB.sortOrder) return noteB.sortOrder - noteA.sortOrder;
    return noteB.updatedAt - noteA.updatedAt;
  });

  for (const node of nodes) sortNodes(node.children);
}

/**
 * 把后端的扁平数据组装成树：
 * - 文件夹之间按 parentId 嵌套
 * - 顶层笔记（parentNoteId 为空）挂到所属文件夹
 * - 子笔记挂到父笔记下面，形成无限层级
 * - 没有文件夹的笔记放到根节点（未分类）
 */
export function buildNoteTree(data: NoteTreeResponse): TreeNode[] {
  const folders = new Map<string, FolderTreeNode>();
  const notes = new Map<string, NoteTreeNode>();
  const roots: TreeNode[] = [];

  for (const folder of data.folders) {
    folders.set(folder.id, {
      kind: 'folder',
      id: folder.id,
      name: folder.name,
      parentId: folder.parentId,
      sortOrder: folder.sortOrder,
      children: [],
      hasChildren: Boolean(folder.hasChildren),
    });
  }

  for (const note of data.notes) {
    notes.set(note.id, {
      kind: 'note',
      id: note.id,
      title: note.title,
      sortOrder: note.sortOrder,
      updatedAt: note.updatedAt,
      notebookId: note.notebookId,
      parentNoteId: note.parentNoteId,
      children: [],
      hasChildren: Boolean(note.hasChildren),
    });
  }

  // 子笔记挂到父笔记
  for (const note of data.notes) {
    if (!note.parentNoteId) continue;
    const parent = notes.get(note.parentNoteId);
    const node = notes.get(note.id);
    if (parent && node) parent.children.push(node);
  }

  // 顶层笔记挂到文件夹，找不到文件夹就留在根
  for (const note of data.notes) {
    if (note.parentNoteId) continue;
    const node = notes.get(note.id);
    if (!node) continue;

    const folder = note.notebookId ? folders.get(note.notebookId) : undefined;
    if (folder) folder.children.push(node);
    else roots.push(node);
  }

  // 文件夹嵌套
  for (const folder of data.folders) {
    const node = folders.get(folder.id);
    if (!node) continue;

    const parent = folder.parentId ? folders.get(folder.parentId) : undefined;
    if (parent) parent.children.push(node);
    else roots.push(node);
  }

  sortNodes(roots);
  return roots;
}

/** 找到某个节点，用于保存后局部更新标题 */
export function findNoteNode(nodes: TreeNode[], id: string): NoteTreeNode | null {
  for (const node of nodes) {
    if (node.kind === 'note' && node.id === id) return node;
    const found = findNoteNode(node.children, id);
    if (found) return found;
  }
  return null;
}

export function findTreeNode(nodes: TreeNode[], id: string): TreeNode | null {
  for (const node of nodes) {
    if (node.id === id) return node;
    const found = findTreeNode(node.children, id);
    if (found) return found;
  }
  return null;
}

/* ============================== 虚拟列表 ============================== */

/** 虚拟列表里的一行：普通节点、自动加载哨兵、加载中 */
export interface FlatNoteNodeRow {
  type: 'node';
  key: string;
  node: TreeNode;
  depth: number;
}

export interface FlatNoteMoreRow {
  type: 'more';
  key: string;
  /** 父节点的 `kind:id`，根节点为 'root' */
  parentKey: string;
  /** 传给 loadMoreTree 的父 id，根节点为 null */
  parentId: string | null;
  depth: number;
}

export interface FlatNoteLoadingRow {
  type: 'loading';
  key: string;
  parentKey: string;
  depth: number;
}

export type FlatNoteRow = FlatNoteNodeRow | FlatNoteMoreRow | FlatNoteLoadingRow;

export function treeNodeKey(node: TreeNode): string {
  return `${node.kind}:${node.id}`;
}

/**
 * 把树按展开状态拍平成可见行，供虚拟列表渲染。
 *
 * 行高必须保持一致，所以“自动加载哨兵 / 加载中”也作为普通行返回；
 * 展开但子节点还没回来的分支靠 loading 行占位。
 *
 * `groupRootNotes` 为 true 时，所有顶层节点会收进合成的最顶层「未分类」根项，
 * 根项可以整体收起 / 展开；公开分享页保持原来的平铺结构。
 */
export function flattenVisibleNoteTree(
  nodes: TreeNode[],
  expanded: Record<string, boolean>,
  moreByParent: Record<string, string | null>,
  loadingByParent: Record<string, boolean>,
  rootKey: string,
  options: { groupRootNotes?: boolean } = {},
): FlatNoteRow[] {
  const rows: FlatNoteRow[] = [];

  const walk = (list: TreeNode[], depth: number): void => {
    for (const node of list) {
      const key = treeNodeKey(node);
      rows.push({ type: 'node', key: `n:${key}`, node, depth });

      if (!(expanded[node.id] ?? false)) continue;

      walk(node.children, depth + 1);

      // 已经有游标时保留“更多”行，让自动加载的哨兵行保持挂载；
      // 初次加载还没有游标，才用独立的加载中行占位。
      if (loadingByParent[key] && !moreByParent[key]) {
        rows.push({ type: 'loading', key: `l:${key}`, parentKey: key, depth: depth + 1 });
      } else if (moreByParent[key]) {
        rows.push({
          type: 'more',
          key: `m:${key}`,
          parentKey: key,
          parentId: node.id,
          depth: depth + 1,
        });
      }
    }
  };

  const groupExpanded = expanded[UNCATEGORIZED_GROUP_ID] ?? true;

  if (options.groupRootNotes) {
    // 根目录行始终存在（空树也显示），这样默认选中、新建和拖入根目录都有落点
    const group: GroupTreeNode = {
      kind: 'group',
      id: UNCATEGORIZED_GROUP_ID,
      name: '未分类',
      children: nodes,
      hasChildren: nodes.length > 0 || Boolean(moreByParent[rootKey]),
    };
    rows.push({ type: 'node', key: `n:${treeNodeKey(group)}`, node: group, depth: 0 });
    // 「未分类」是根目录：默认展开，和顶层分类 / 笔记平级显示，收起后隐藏下面所有项
    if (groupExpanded) walk(nodes, 0);
  } else {
    walk(nodes, 0);
  }

  // 根层级的自动加载哨兵（加载中由顶部的 TopProgress 表示）
  if (moreByParent[rootKey] && (!options.groupRootNotes || groupExpanded)) {
    rows.push({
      type: 'more',
      key: `m:${rootKey}`,
      parentKey: rootKey,
      parentId: null,
      depth: 0,
    });
  }

  return rows;
}
