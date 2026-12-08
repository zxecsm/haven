import type { DropdownOption } from 'naive-ui';

/** 下拉菜单中的危险操作：使用警告色，通常放在分隔线之后 */
export function dangerOption(label: string, key: string | number): DropdownOption {
  return {
    label,
    key,
    props: { style: 'color: var(--h-danger)' },
  };
}

/** 下拉菜单中的操作分组分隔线；同一个菜单里 key 需要唯一 */
export function dividerOption(key: string): DropdownOption {
  return { type: 'divider', key };
}
