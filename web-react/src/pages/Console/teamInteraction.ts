import { normalizeUnifiedRole } from '../../utils/roles.ts';
import type { ByokValues } from './byok.ts';
import { canManageOrganization, joinSettingsPayload, type JoinSettings } from './teamActions.ts';

interface TeamUser { id?: string | number; org_id?: number }

export function teamScope(user?: TeamUser | null) {
  return JSON.stringify([String(user?.id ?? ''), user?.org_id ?? null]);
}

export function switchConfirmed(user: TeamUser | null, target: number, next: TeamUser) {
  return Boolean(user?.id && String(user.id) === String(next.id) && target > 0 && Number(next.org_id) === target);
}

export function currentTeamMatches(orgId?: number, current?: number, settings?: number) {
  const active = Number(orgId);
  return active > 0 && active === Number(current) && active === Number(settings);
}

export interface TeamJoinSettings extends JoinSettings {
  org_id: number;
  can_manage: boolean;
  join_code?: string;
}

// The API replaces all settings on code rotation. Only send saved values for
// this action, so editing the default role or public visibility stays separate.
export function joinSettingsRequest(saved: TeamJoinSettings, draft: JoinSettings, regenerate: boolean) {
  return joinSettingsPayload(regenerate ? saved : draft, regenerate);
}

export function joinChangeConfirmed(
  saved: TeamJoinSettings, request: ReturnType<typeof joinSettingsPayload>, updated: TeamJoinSettings,
) {
  return updated?.can_manage === true && updated.org_id === saved.org_id
    && updated.allow_join === request.allow_join && updated.join_public === request.join_public
    && updated.join_default_role === request.join_default_role
    && (!request.allow_join || Boolean(updated.join_code))
    && (!request.regenerate_code || updated.join_code !== saved.join_code);
}

export function webhookFieldChange(draft: { webhook_url: string; webhook_secret?: string }, next: string) {
  return {
    webhook_url: next,
    webhook_secret: next.trim() && next.trim() === draft.webhook_url.trim() ? draft.webhook_secret : '',
  };
}

export function managementDenied(reason: string) {
  return reason === 'superadmin or admin role required'
    || reason === 'requires superadmin or admin role'
    || reason === 'not a member of this organization';
}

export function canInviteRole(actor?: string, role?: string) {
  if (!canManageOrganization(actor)) return false;
  return role === 'admin' ? normalizeUnifiedRole(actor) === 'superadmin' : role === 'user' || role === 'support';
}

export function canRemoveMember(actor?: string, target?: string) {
  return canInviteRole(actor, target) || (target === 'member' && canManageOrganization(actor));
}

export function byokFieldsToClear(changed: Partial<ByokValues>): (keyof ByokValues)[] {
  return 'provider' in changed ? ['name', 'api_key', 'base_url', 'models'] : [];
}

// Only application errors handled by the team forms bypass the generic HTTP toast.
// Authentication, throttling and network failures use the shared Axios interceptor.
export function acceptTeamStatus(status: number) {
  return (status >= 200 && status < 300) || [400, 403, 404, 409].includes(status);
}

export function readTeamResult<T>(value: T, signal: AbortSignal): T {
  signal.throwIfAborted();
  if (value && typeof value === 'object' && 'error' in value) {
    throw new Error(typeof value.error === 'string' ? value.error : 'Unexpected response');
  }
  return value;
}

const removalKeys = { members: 'removed', invitations: 'revoked', 'byok-channels': 'deleted' } as const;

export function removalConfirmed(type: keyof typeof removalKeys, id: number, value: Record<string, unknown>) {
  return id > 0 && value?.[removalKeys[type]] === id;
}

export function channelChangeConfirmed(id: number, enabled: boolean, value: { id: number; status: number }) {
  return id > 0 && value?.id === id && value.status === (enabled ? 1 : 0);
}
