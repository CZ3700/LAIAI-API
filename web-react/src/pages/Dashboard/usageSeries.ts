import type { ModelTrend30dResponse } from '../../types';

export const SERIES_LIMIT = 10;
const OTHER_MODEL = '__other__';
export const SERIES_COLORS = [
  'var(--ui-accent)', '#62bfc9', '#4e78ac', '#90a591', '#7773a8',
  '#bb8960', '#a5628d', '#8eaacf', '#50957c', '#a3a267', '#8f9da1',
  '#7fb4e9', '#7390ad', '#c07990', '#a49d5e', '#6f598f',
];

export type SeriesMeta = { key: string; label: string; color: string };
export type ChartRow = { date: string; dailyTotal: number } & Record<string, string | number>;

export function usageBreakdown(row: ChartRow, series: SeriesMeta[]) {
  const total = row.dailyTotal;
  const items = series.map(item => {
    const value = Number(row[item.key] ?? 0);
    return { ...item, value, share: total > 0 ? value * 100 / total : 0 };
  }).filter(item => item.value > 0 || series.length === 1);
  return { total, items };
}

// /dashboard/models_30d 的 daily_data 可能包含所有模型，或已在服务端合并尾部。
export function buildUsageArea(
  data: ModelTrend30dResponse | null,
  dates: string[],
  otherLabel: string,
  selected?: string[],
): { rows: ChartRow[]; series: SeriesMeta[] } {
  const rows: ChartRow[] = dates.map(date => ({ date, dailyTotal: 0 }));
  const byDate = new Map(rows.map(row => [row.date, row]));
  const totals = new Map<string, number>();
  const selectedSet = selected ? new Set(selected) : null;
  selectedSet?.forEach(model => totals.set(model, 0));
  const samples: ModelTrend30dResponse['daily_data'] = [];
  for (const sample of data?.daily_data ?? []) {
    const row = byDate.get(sample.date);
    if (!row) continue;
    // 图例和详情选项只影响展示，比例始终按当天所有模型的花费计算。
    row.dailyTotal += sample.total_cost;
    if (selectedSet && !selectedSet.has(sample.model)) continue;
    samples.push(sample);
    totals.set(sample.model, (totals.get(sample.model) ?? 0) + sample.total_cost);
  }

  const models = [...totals]
    .filter(([model]) => model !== OTHER_MODEL)
    .sort((a, b) => b[1] - a[1])
    .slice(0, selected?.length ?? SERIES_LIMIT)
    .map(([model]) => model);
  if (totals.size > models.length) models.push(OTHER_MODEL);

  const series = models.map((model, index) => ({
    key: 'm' + index,
    label: model === OTHER_MODEL ? otherLabel : model,
    color: SERIES_COLORS[index],
  }));
  const keys = new Map(models.map((model, index) => [model, series[index].key]));
  const empty = Object.fromEntries(series.map(({ key }) => [key, 0]));
  for (const row of rows) Object.assign(row, empty);
  for (const { model, date, total_cost } of samples) {
    const key = keys.get(model) ?? keys.get(OTHER_MODEL);
    const row = byDate.get(date);
    if (!row || !key) continue;
    row[key] = Number(row[key]) + total_cost;
  }
  return { rows, series };
}
