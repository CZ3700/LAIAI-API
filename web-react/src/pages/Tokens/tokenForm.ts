import type { ApiToken } from '../../types';

// “price” currently follows the default path. Adaptive policies require independent
// server configuration. Preserve existing values without offering them on new keys.
export const routePolicies = ['order', 'latency', 'throughput'] as const;

export interface TokenValues {
  name: string;
  is_active?: boolean;
  quota_limit?: number | null;
  daily_quota_limit?: number | null;
  weekly_quota_limit?: number | null;
  monthly_quota_limit?: number | null;
  rps_limit?: number | null;
  rpm_limit?: number | null;
  tpm_limit?: number | null;
  group_name?: string;
  allowed_ips?: string;
  allowed_models?: string[];
  high_availability?: boolean;
  route_policy?: string;
  expires_at?: string | null;
}

function modelList(raw: string[] | string): string[] {
  if (Array.isArray(raw)) return raw;
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((item) => typeof item === 'string') : [];
  } catch {
    return raw.split(',').map(item => item.trim()).filter(Boolean);
  }
}

export function tokenEditValues(record: ApiToken): TokenValues {
  return {
    name: record.name,
    is_active: record.is_active === 1 || record.is_active === true,
    quota_limit: record.quota_limit === -1 ? undefined : record.quota_limit,
    daily_quota_limit: record.daily_quota_limit === -1 ? undefined : record.daily_quota_limit,
    weekly_quota_limit: record.weekly_quota_limit === -1 ? undefined : record.weekly_quota_limit,
    monthly_quota_limit: record.monthly_quota_limit === -1 ? undefined : record.monthly_quota_limit,
    rps_limit: record.rps_limit || undefined,
    rpm_limit: record.rpm_limit || undefined,
    tpm_limit: record.tpm_limit || undefined,
    group_name: record.group_name ?? '',
    allowed_ips: record.allowed_ips ?? '',
    allowed_models: modelList(record.allowed_models),
    high_availability: record.high_availability === 1 || record.high_availability === true,
    route_policy: record.route_policy || record.billing_rule || 'order',
    expires_at: record.expires_at ?? '',
  };
}

interface TokenOptions {
  editing: boolean;
  modelFilter: boolean;
  ipFilter: boolean;
}

export function tokenPayload(values: TokenValues, { editing, modelFilter, ipFilter }: TokenOptions) {
  return {
    name: values.name.trim(),
    ...(editing && values.is_active !== undefined ? { is_active: values.is_active ? 1 : 0 } : {}),
    quota_limit: values.quota_limit ?? -1,
    daily_quota_limit: values.daily_quota_limit ?? -1,
    weekly_quota_limit: values.weekly_quota_limit ?? -1,
    monthly_quota_limit: values.monthly_quota_limit ?? -1,
    rps_limit: values.rps_limit ?? 0,
    rpm_limit: values.rpm_limit ?? 0,
    tpm_limit: values.tpm_limit ?? 0,
    group_name: values.group_name?.trim() ?? '',
    allowed_ips: ipFilter ? values.allowed_ips?.trim() ?? '' : '',
    allowed_models: modelFilter ? (values.allowed_models ?? []).map(m => m.trim()).filter(Boolean) : [],
    ...(values.high_availability !== undefined ? { high_availability: values.high_availability ? 1 : 0 } : {}),
    route_policy: values.route_policy || 'order',
    // The update handler treats null as “leave unchanged” and "" as “clear”.
    expires_at: values.expires_at ?? '',
  };
}

export function expirationAllowed(value?: string | null, prior?: string | null, now = Date.now()) {
  return !value || value === prior || Date.parse(value) > now;
}
