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

export type TreeNode = FolderTreeNode | NoteTreeNode;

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
