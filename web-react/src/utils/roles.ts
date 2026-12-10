import type { User } from '../types';

export type UnifiedRole = 'superadmin' | 'admin' | 'support' | 'user';

export function normalizeUnifiedRole(role?: string | null): UnifiedRole {
  switch (String(role || '').trim().toLowerCase()) {
    case 'superadmin':
    case 'owner':
      return 'superadmin';
    case 'admin':
      return 'admin';
    case 'support':
      return 'support';
    default:
      return 'user';
  }
}

export function resolvePlatformRole(user?: Partial<User> | null): UnifiedRole {
  if (!user) return 'user';
  if (user.plat_role) return normalizeUnifiedRole(user.plat_role);
  return normalizeUnifiedRole(String(user.role || ''));
}

export function isSuperAdminUser(user?: Partial<User> | null): boolean {
  return resolvePlatformRole(user) === 'superadmin';
}

export function isFullAdminUser(user?: Partial<User> | null): boolean {
  const r = resolvePlatformRole(user);
  return r === 'superadmin' || r === 'admin' || (!user?.plat_role && user?.role === 'admin');
}

export function isSupportOnlyUser(user?: Partial<User> | null): boolean {
  return !isFullAdminUser(user) && resolvePlatformRole(user) === 'support';
}

export function canAccessAdminConsole(user?: Partial<User> | null): boolean {
  return isFullAdminUser(user) || isSupportOnlyUser(user);
}

export function defaultAdminEntryPath(adminPath: string, user?: Partial<User> | null): string {
  const base = `/${adminPath || 'admin'}`;
  return isSupportOnlyUser(user) ? `${base}/tickets` : `${base}/dashboard`;
}

export const UNIFIED_ROLE_META: Record<
  UnifiedRole,
  { color: string; label: string; orgLabel: string }
> = {
  superadmin: { color: 'purple', label: '超级管理员', orgLabel: '组织拥有者 (superadmin)' },
  admin: { color: 'blue', label: '管理员', orgLabel: '团队管理员 (admin)' },
  support: { color: 'cyan', label: '客服支持', orgLabel: '客服支持 (support)' },
  user: { color: 'default', label: '普通用户', orgLabel: '普通成员 (user)' },
};
