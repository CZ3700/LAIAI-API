import type { DashboardStats } from '../../types';

export type AccountUsage = {
  balance: string | number;
  available_balance?: string | number;
  held: string | number;
  total_recharged: string | number;
  total_consumed: string | number;
};

export function amount(value: unknown): number | undefined {
  if (typeof value !== 'number' && (typeof value !== 'string' || !value.trim())) return;
  const n = Number(value);
  return Number.isFinite(n) ? n : undefined;
}

// 仅有当期数据为零不能说明未使用过。缺少历史或账户信息时也保留常规看板。
export function needsSetup(stats: DashboardStats | null, wallet: AccountUsage | null) {
  return !!stats && !!wallet && amount(wallet.balance) !== undefined
    && stats.recent_logs?.length === 0 && stats.model_stats?.length === 0
    && stats.total_requests === 0 && stats.today_requests === 0 && stats.yesterday_requests === 0
    && stats.total_cost === 0 && stats.total_tokens === 0
    && stats.total_api_tokens >= 0 && stats.today_active_tokens === 0
    && [wallet.total_consumed, wallet.total_recharged, wallet.held].every(value => amount(value) === 0);
}
