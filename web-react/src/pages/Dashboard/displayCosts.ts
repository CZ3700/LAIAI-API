import type { DashboardStats, ModelTrend30dResponse } from '../../types';
import type { currencyFormatter } from '../Console/displayCurrency';

type DisplayMoney = ReturnType<typeof currencyFormatter>;

// Keep API snapshots in USD. Switching preference must never rescale a previously
// converted series, even if the totals were loaded before the profile.
function convertCost(money: DisplayMoney, value: number) {
  if (value == null) return value;
  const converted = money.convert(value);
  return converted === null ? NaN : Number(converted);
}

export function displayStats(data: DashboardStats | null, money: DisplayMoney): DashboardStats | null {
  if (!data || money.symbol === '$') return data;
  const convert = (value: number) => convertCost(money, value);
  return {
    ...data,
    total_cost: convert(data.total_cost),
    today_cost: convert(data.today_cost),
    yesterday_cost: convert(data.yesterday_cost),
    recent_logs: (data.recent_logs ?? []).map(log => ({ ...log, cost: convert(log.cost) })),
    daily_trends: data.daily_trends?.map(day => ({ ...day, cost: convert(day.cost) })),
    model_stats: (data.model_stats ?? []).map(model => ({
      ...model,
      total_cost: convert(model.total_cost),
      last_three_days: model.last_three_days?.map(day => ({ ...day, total_cost: convert(day.total_cost) })),
    })),
  };
}

export function displayTrend(data: ModelTrend30dResponse | null, money: DisplayMoney): ModelTrend30dResponse | null {
  if (!data || money.symbol === '$') return data;
  const project = <T extends { total_cost: number }>(row: T) => ({
    ...row, total_cost: convertCost(money, row.total_cost),
  });
  return {
    ...data,
    top_models: (data.top_models ?? []).map(project),
    daily_data: (data.daily_data ?? []).map(project),
  };
}
