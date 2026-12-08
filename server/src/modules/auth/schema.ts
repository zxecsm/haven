import { z } from 'zod';

import { USERNAME_PATTERN, USERNAME_RULE } from '../../utils/username.js';

export const LoginInput = z.object({
  username: z.string().trim().min(1, '请输入用户名').max(32, '用户名过长'),
  password: z.string().max(128, '密码过长').default(''),
  /** 开启两步验证后必填；没开启可以留空 */
  code: z.string().trim().max(6).optional(),
});
export type LoginInput = z.infer<typeof LoginInput>;

export const RegisterInput = z.object({
  username: z
    .string()
    .trim()
    .min(2, '用户名至少 2 个字符')
    .max(32, '用户名过长')
    .regex(USERNAME_PATTERN, USERNAME_RULE),
  password: z.string().min(6, '密码至少 6 位').max(128, '密码过长'),
});
export type RegisterInput = z.infer<typeof RegisterInput>;
