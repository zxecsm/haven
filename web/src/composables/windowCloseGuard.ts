import type { InjectionKey } from 'vue';

export type WindowCloseGuard = () => boolean | Promise<boolean>;

/** 窗口内容可通过该注入注册关闭/刷新窗口前的确认逻辑。 */
export const windowCloseGuardKey: InjectionKey<(guard: WindowCloseGuard | null) => void> =
  Symbol('windowCloseGuard');
