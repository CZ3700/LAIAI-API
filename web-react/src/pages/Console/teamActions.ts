import { compare, decimal } from './moneyDecimal.ts';
import { normalizeUnifiedRole } from '../../utils/roles.ts';

export function canManageOrganization(role?: string, permission?: boolean) {
  const normalized = normalizeUnifiedRole(role);
  return permission !== false && (normalized === 'superadmin' || normalized === 'admin');
}

// A per-page guard closes the gap between an event and the next render.
// Different invitations or forms may still be handled independently.
export function teamActions(onChange: (keys: Set<string>) => void, onError: (cause: unknown) => void) {
  const pending = new Set<string>();
  return async (key: string, operation: () => Promise<void>) => {
    if (pending.has(key)) return;
    pending.add(key);
    onChange(new Set(pending));
    try {
      await operation();
    } catch (cause) {
      onError(cause);
    } finally {
      pending.delete(key);
      onChange(new Set(pending));
    }
  };
}

export interface JoinSettings {
  allow_join?: boolean;
  join_public?: boolean;
  join_default_role?: string;
}

export function joinSettingsPayload(values: JoinSettings, regenerateCode = false) {
  return {
    allow_join: Boolean(values.allow_join),
    join_public: Boolean(values.allow_join && values.join_public),
    join_default_role: values.join_default_role || 'user',
    regenerate_code: regenerateCode,
  };
}

export function balanceAlertPayload(amount?: string | number | null) {
  return { low_balance_alert_usd: String(amount ?? '0') };
}

export function balanceAlertChanged(saved: string | undefined, next?: string | number | null) {
  const current = saved == null ? null : decimal(saved);
  const proposed = decimal(balanceAlertPayload(next).low_balance_alert_usd);
  return Boolean(current && proposed && compare(current, proposed) !== 0);
}
