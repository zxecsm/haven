import type { UserRole } from './types.js';

type RoleLike = {
  role?: UserRole;
  is_superadmin?: number;
};

export function isSuperadmin(user: RoleLike | null | undefined): boolean {
  if (!user) return false;
  return user.role === 'superadmin' || user.is_superadmin === 1;
}

export function isAdmin(user: RoleLike | null | undefined): boolean {
  if (!user) return false;
  return isSuperadmin(user) || user.role === 'admin';
}
