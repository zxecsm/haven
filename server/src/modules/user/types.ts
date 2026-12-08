export type UserRole = 'superadmin' | 'admin' | 'member';
export type UserStatus = 'active' | 'disabled';

/** 数据库里的用户行 */
export interface UserRow {
  id: string;
  username: string;
  display_name: string;
  password_hash: string;
  role: 'admin' | 'member';
  is_superadmin: number;
  status: UserStatus;
  avatar: string;
  stealth: number;
  allow_remote_login: number;
  twofa_secret: string;
  twofa_enabled: number;
  forward_enabled: number;
  forward_url: string;
  forward_method: string;
  forward_headers: string;
  forward_body: string;
  forward_content_type: string;
  forward_kinds: string;
  receive_enabled: number;
  receive_token: string;
  desktop_wallpaper_id: string | null;
  mobile_wallpaper_id: string | null;
  created_at: number;
  updated_at: number;
}

/** 返回给前端的用户信息，绝不包含 password_hash / twofa_secret */
export interface PublicUser {
  id: string;
  username: string;
  displayName: string;
  role: UserRole;
  avatar: string;
  stealth: boolean;
  allowRemoteLogin: boolean;
  twoFactorEnabled: boolean;
  forwardEnabled: boolean;
  forwardUrl: string;
  createdAt: number;
  updatedAt: number;
}

/** 数据库只存文件名，对外统一走鉴权后的头像接口 */
export function avatarUrl(row: Pick<UserRow, 'id' | 'avatar' | 'updated_at'>): string {
  return row.avatar ? `/api/users/avatar/${row.id}?v=${row.updated_at}` : '';
}

export function toPublicUser(row: UserRow): PublicUser {
  return {
    id: row.id,
    username: row.username,
    displayName: row.display_name,
    role: row.is_superadmin === 1 ? 'superadmin' : row.role,
    avatar: avatarUrl(row),
    stealth: row.stealth === 1,
    allowRemoteLogin: row.allow_remote_login === 1,
    twoFactorEnabled: row.twofa_enabled === 1,
    forwardEnabled: row.forward_enabled === 1,
    forwardUrl: row.forward_url,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}
