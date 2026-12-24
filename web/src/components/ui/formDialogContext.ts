import type { InjectionKey } from 'vue';

/** 弹窗表单的默认提交动作（由 FormActions 注册） */
export interface FormDialogSubmitter {
  submit: () => void;
  isDisabled: () => boolean;
}

export interface FormDialogContext {
  registerSubmitter: (submitter: FormDialogSubmitter) => () => void;
}

export const formDialogContextKey: InjectionKey<FormDialogContext> = Symbol('formDialog');
