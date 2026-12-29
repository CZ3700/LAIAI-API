import type { User } from '../../types';
import { canAccessAdminConsole } from '../../utils/roles.ts';

export interface RegistrationValues {
  email: string;
  password: string;
  display_name?: string;
  code?: string;
  inviter_code?: string;
  team_join_code?: string;
  team_org_id?: number;
}

export function registrationPrefill(search: string) {
  const params = new URLSearchParams(search);
  return {
    inviter_code: params.get('ref')?.trim() || '',
    team_join_code: params.get('team_code')?.trim() || '',
  };
}

export function referralDetails(data: { aff_code: string; invited: number }) {
  if (typeof data?.aff_code !== 'string' || !Number.isSafeInteger(data.invited) || data.invited < 0) {
    throw new Error('Invalid invitation data');
  }
  const code = data.aff_code.trim();
  return { code, invited: data.invited, path: code ? `/register?ref=${encodeURIComponent(code)}` : '' };
}

export function registrationPayload(values: RegistrationValues) {
  const joinCode = values.team_join_code?.trim() || undefined;
  return {
    email: values.email.trim(),
    password: values.password,
    display_name: values.display_name?.trim(),
    verification_code: values.code?.trim() || undefined,
    inviter_code: values.inviter_code?.trim() || undefined,
    team_join_code: joinCode,
    team_org_id: !joinCode && values.team_org_id ? Number(values.team_org_id) : undefined,
  };
}

export function passwordPayload(values: { old_password: string; new_password: string }) {
  return { old_password: values.old_password, new_password: values.new_password };
}

export interface LoginResponse {
  requires_2fa?: boolean;
  token?: string;
  access_token?: string;
  user?: User;
  org_id?: number;
}

type LoginStep =
  | { kind: 'challenge'; token: string }
  | { kind: 'denied' }
  | { kind: 'session'; token: string; user: User };

// The first factor can return an intermediate ticket. Only a complete session
// can load the console identity or replace the current account.
export async function loginStep(
  result: LoginResponse,
  bootstrap: (token: string) => Promise<User | undefined>,
  admin = false,
): Promise<LoginStep> {
  const token = result?.token || result?.access_token;
  if (typeof token !== 'string' || !token.trim()) throw new Error('Missing login token');
  if (result.requires_2fa) return { kind: 'challenge', token };
  const user = result.user ?? await bootstrap(token);
  if (!user?.id || !user.org_id || (result.org_id && Number(user.org_id) !== result.org_id)) {
    throw new Error('Invalid console identity');
  }
  if (admin && !canAccessAdminConsole(user)) return { kind: 'denied' };
  return { kind: 'session', token, user };
}

export const providerLabels = { github: 'GitHub', google: 'Google', discord: 'Discord', oidc: 'OpenID Connect' };
export type OAuthProvider = keyof typeof providerLabels;

export function oauthProviders(data: { providers?: unknown }): OAuthProvider[] {
  if (!Array.isArray(data?.providers)) return [];
  const configured = data.providers.filter((name): name is OAuthProvider =>
    typeof name === 'string' && Object.hasOwn(providerLabels, name));
  return [...new Set(configured)];
}

export function oauthReturn(raw: string | null) {
  const fallback = { target: '/dashboard', sessionOnly: true };
  if (!raw) return fallback;
  try {
    const { from, remember } = JSON.parse(raw);
    if (typeof from !== 'string' || !from.startsWith('/') || from.startsWith('//') || from.includes('\\')) return fallback;
    return { target: from, sessionOnly: remember !== true };
  } catch {
    return fallback;
  }
}

export function accountError(error: unknown, fallback: string) {
  const data = (error as { response?: { data?: { error?: string | { message?: string }; message?: string } } })?.response?.data;
  const reason = typeof data?.error === 'string' ? data.error : data?.error?.message || data?.message;
  return typeof reason === 'string' && reason.trim() ? reason : fallback;
}

// Keep errors tied to the address and action that failed. A rejected team
// invitation can occur after the API has consumed a valid verification code.
export function registrationIssue(error: unknown, phase: 'send' | 'register') {
  const status = (error as { response?: { status?: number } })?.response?.status;
  const reason = accountError(error, '');
  if (!status) return 'common.network_error';
  if (status === 429) return 'auth.wait_to_retry';
  if (reason === 'registration is currently disabled') return 'auth.registration_disabled';
  if (reason === 'invalid email') return 'auth.email_invalid';
  if (reason === 'email already registered') return 'auth.email_taken';
  if (reason === 'invalid or expired verification code') return 'auth.code_expired';
  if (/email (domain|aliases)/.test(reason)) return 'auth.email_blocked';
  if (reason.includes('team')) return 'auth.team_rejected';
  return phase === 'send' ? 'auth.delivery_failed' : 'common.action_failed';
}
