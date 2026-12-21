/** 文件管理侧栏目录树：扁平化后交给虚拟列表渲染 */

export interface DirTreeNode {
  path: string;
  name: string;
  kind: 'dir' | 'file';
}

export interface FlatDirNodeRow {
  type: 'node';
  key: string;
  node: DirTreeNode;
  depth: number;
}

/** 展开后子目录还没返回时的占位行 */
export interface FlatDirLoadingRow {
  type: 'loading';
  key: string;
  path: string;
  depth: number;
}

/** 展开的空目录 */
export interface FlatDirEmptyRow {
  type: 'empty';
  key: string;
  path: string;
  depth: number;
}

/** 某个目录还有下一页时，在子项末尾插入的「加载更多」行 */
export interface FlatDirMoreRow {
  type: 'more';
  key: string;
  path: string;
  depth: number;
}

export type FlatDirRow = FlatDirNodeRow | FlatDirLoadingRow | FlatDirEmptyRow | FlatDirMoreRow;

/**
 * 把已加载的目录树按展开状态拍平成可见行。
 *
 * 行高必须一致，所以加载中、空目录、加载更多也作为普通行返回；
 * 收起的分支不会遍历，虚拟列表只渲染视口附近的行。
 */
export function flattenVisibleDirTree(
  root: DirTreeNode,
  childrenByPath: Record<string, DirTreeNode[] | undefined>,
  expanded: Record<string, boolean>,
  loadingByPath: Record<string, boolean>,
  moreByPath: Record<string, string | null> = {},
): FlatDirRow[] {
  const rows: FlatDirRow[] = [];
  rows.push({ type: 'node', key: `n:${root.path}`, node: root, depth: 0 });

  const walk = (node: DirTreeNode, depth: number): void => {
    const children = childrenByPath[node.path];
    if (children === undefined) {
      rows.push({ type: 'loading', key: `l:${node.path}`, path: node.path, depth });
      return;
    }

    for (const child of children) {
      rows.push({ type: 'node', key: `n:${child.path}`, node: child, depth });
      if (child.kind === 'dir' && (expanded[child.path] ?? false)) {
        walk(child, depth + 1);
      }
    }

    if (moreByPath[node.path]) {
      rows.push({ type: 'more', key: `m:${node.path}`, path: node.path, depth });
    } else if (children.length === 0 && !loadingByPath[node.path]) {
      rows.push({ type: 'empty', key: `e:${node.path}`, path: node.path, depth });
    }
  };

  const rootExpanded = expanded[root.path] ?? true;
  if (rootExpanded) {
    for (const child of childrenByPath[root.path] ?? []) {
      rows.push({ type: 'node', key: `n:${child.path}`, node: child, depth: 0 });
      if (child.kind === 'dir' && (expanded[child.path] ?? false)) {
        walk(child, 1);
      }
    }

    // 根目录还没加载完时，在分隔线下面放一行占位
    if (childrenByPath[root.path] === undefined) {
      rows.push({ type: 'loading', key: `l:${root.path}`, path: root.path, depth: 0 });
    } else if (moreByPath[root.path]) {
      rows.push({ type: 'more', key: `m:${root.path}`, path: root.path, depth: 0 });
    } else if (childrenByPath[root.path]?.length === 0 && !loadingByPath[root.path]) {
      rows.push({ type: 'empty', key: `e:${root.path}`, path: root.path, depth: 0 });
    }
  }

  return rows;
}
