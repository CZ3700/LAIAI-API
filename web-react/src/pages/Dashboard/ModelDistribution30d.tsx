import { dashboardScope } from './dashboardScope';
import React, { useEffect, useMemo, useState } from 'react';
import { Button, InputNumber, Spin, Typography } from 'antd';
import { ArrowLeftOutlined } from '@ant-design/icons';
import { Check, TrendingDown, TrendingUp, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import {
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { daysEndingToday, UsagePlot } from './UsageAreaChart';
import { consoleFormat } from '../../layouts/consoleFormat';
import { buildUsageArea, SERIES_COLORS } from './usageSeries';
import './dashboard.css';
import request from '../../utils/request';
import type { ModelTrend30dResponse } from '../../types';

const { Title, Text } = Typography;

type DayPoint = { date: string; cost: number };
type OverviewPoint = { date: string; requests: number; cost: number };
type OverviewKey = 'requests' | 'cost';

function emptyDayMap(): Map<string, { requests: number; cost: number }> {
  const dataMap = new Map<string, { requests: number; cost: number }>();
  for (const date of daysEndingToday(30)) {
    dataMap.set(date, { requests: 0, cost: 0 });
  }
  return dataMap;
}

function buildOverviewSeries(data: ModelTrend30dResponse | null): OverviewPoint[] {
  const dataMap = emptyDayMap();
  if (data?.daily_data && Array.isArray(data.daily_data)) {
    data.daily_data.forEach((item) => {
      const prev = dataMap.get(item.date) || { requests: 0, cost: 0 };
      prev.requests += item.count || 0;
      prev.cost += item.total_cost || 0;
      dataMap.set(item.date, prev);
    });
  }
  return Array.from(dataMap.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([date, v]) => ({
      date,
      requests: v.requests,
      cost: parseFloat(v.cost.toFixed(6)),
    }));
}

function buildDailySeries(data: ModelTrend30dResponse | null, model: string): DayPoint[] {
  const dataMap = new Map<string, number>();
  for (const date of daysEndingToday(30)) {
    dataMap.set(date, 0);
  }
  if (data?.daily_data && Array.isArray(data.daily_data)) {
    data.daily_data.forEach((item) => {
      if (item.model !== model) return;
      dataMap.set(item.date, parseFloat(item.total_cost.toFixed(6)));
    });
  }
  return Array.from(dataMap.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([date, cost]) => ({ date, cost }));
}

function weekTrendPercent(series: DayPoint[]): number | null {
  if (series.length < 14) return null;
  const last = series.slice(-7).reduce((sum, d) => sum + d.cost, 0);
  const prev = series.slice(-14, -7).reduce((sum, d) => sum + d.cost, 0);
  if (prev === 0) return null;
  return ((last - prev) / prev) * 100;
}

function axisDigits(max: number): number {
  if (max >= 100) return 0;
  if (max >= 1) return 2;
  if (max >= 0.01) return 4;
  return 6;
}

function axisTickCeiling(max: number): number {
  if (max <= 0) return 0;
  const exp = 10 ** Math.floor(Math.log10(max));
  const n = max / exp;
  const nice = n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10;
  return nice * exp;
}

function measureAxisWidth(max: number, format: (value: number) => string): number {
  const ceil = axisTickCeiling(max);
  const candidates = [
    0,
    max,
    ceil,
    max * 0.25,
    max * 0.5,
    max * 0.75,
    ceil * 0.25,
    ceil * 0.5,
    ceil * 0.75,
  ];
  const maxLen = candidates.reduce((len, v) => Math.max(len, format(v).length), 0);
  return Math.max(40, Math.ceil(maxLen * 7.5) + 14);
}

function ChartTooltipBox({
  active,
  payload,
  label,
  valueLabel,
  formatValue,
}: {
  active?: boolean;
  payload?: Array<{ value?: number; color?: string; fill?: string }>;
  label?: string;
  valueLabel: string;
  formatValue: (value: number) => string;
}) {
  if (!active || !payload?.length) return null;
  const item = payload[0];
  const value = Number(item.value ?? 0);
  return (
    <div className="grid min-w-[9rem] gap-1.5 rounded-lg border border-border bg-[var(--ui-panel)] px-2.5 py-1.5 text-xs shadow-sm">
      <div className="font-medium text-foreground">{label}</div>
      <div className="flex items-center gap-2">
        <span
          className="h-2.5 w-2.5 shrink-0 rounded-[2px]"
          style={{ backgroundColor: item.fill || item.color }}
        />
        <span className="text-muted-foreground">{valueLabel}</span>
        <span className="ml-auto font-medium tabular-nums text-foreground">
          {formatValue(value)}
        </span>
      </div>
    </div>
  );
}

const ModelDistribution30d: React.FC<{
  basePath: string;
  data: ModelTrend30dResponse | null;
  loading: boolean;
  currencySymbol: string;
  onBack: () => void;
  onRetry: () => void;
}> = ({ basePath, data, loading, currencySymbol, onBack, onRetry }) => {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  const costLabel = t('dashboard.estimated_cost');
  const requestsLabel = t('dashboard.total_requests');
  const models = useMemo(
    () => data?.top_models?.filter((m) => m.count > 0).slice(0, 16),
    [data?.top_models],
  );
  const [activeOverview, setActiveOverview] = useState<OverviewKey>('requests');
  const [selectedModels, setSelectedModels] = useState<string[]>([]);
  const [rangeDays, setRangeDays] = useState<number>(30);
  const [data90d, setData90d] = useState<ModelTrend30dResponse | null>(null);
  const [retry90d, setRetry90d] = useState(0);
  const [failed90d, setFailed90d] = useState(false);
  const needsHistory = rangeDays > 30 && selectedModels.length > 0 && !data90d;

  useEffect(() => {
    if (selectedModels.length === 0) {
      setRangeDays(30);
    }
  }, [selectedModels.length]);

  useEffect(() => {
    if (!needsHistory) return;
    let cancelled = false;
    setFailed90d(false);
    request
      .get<ModelTrend30dResponse, ModelTrend30dResponse>('/dashboard/models_30d', {
        params: { ...dashboardScope(basePath), days: 90, limit: 16 },
      })
      .then(res => {
        if (!cancelled) setData90d(res);
      })
      .catch(() => {
        if (!cancelled) setFailed90d(true);
      });
    return () => {
      cancelled = true;
    };
  }, [basePath, needsHistory, retry90d]);

  const toggleModel = (model: string) => {
    setSelectedModels((prev) =>
      prev.includes(model) ? prev.filter((item) => item !== model) : [...prev, model],
    );
  };

  const rangeLabel =
    rangeDays === 7
      ? t('dashboard.usage_area_range_7d', '最近 7 天')
      : rangeDays === 30
        ? t('dashboard.usage_area_range_30d', '最近 30 天')
        : rangeDays === 90
          ? t('dashboard.usage_area_range_90d', '最近 3 个月')
          : t('dashboard.usage_area_range_custom', {
              days: rangeDays,
              defaultValue: `最近 ${rangeDays} 天`,
            });

  const areaSourceData = rangeDays > 30 ? data90d : data;
  const otherLabel = t('dashboard.usage_area_other');
  const { rows: areaRows, series: areaSeries } = useMemo(
    () => buildUsageArea(areaSourceData, daysEndingToday(rangeDays), otherLabel, selectedModels),
    [areaSourceData, rangeDays, otherLabel, selectedModels],
  );
  const areaTotalCost = useMemo(
    () =>
      areaRows.reduce(
        (sum, row) =>
          sum + areaSeries.reduce((rowSum, item) => rowSum + Number(row[item.key] || 0), 0),
        0,
      ),
    [areaRows, areaSeries],
  );

  const overviewSeries = useMemo(
    () => buildOverviewSeries(data).map(row => ({ ...row, date: format.date(row.date) })),
    [data, format],
  );
  const overviewTotals = useMemo(() => ({
    requests: overviewSeries.reduce((sum, d) => sum + d.requests, 0),
    cost: overviewSeries.reduce((sum, d) => sum + d.cost, 0),
  }), [overviewSeries]);

  const overviewCostMax = useMemo(
    () => overviewSeries.reduce((max, d) => Math.max(max, d.cost), 0),
    [overviewSeries],
  );
  const overviewRequestsMax = useMemo(
    () => overviewSeries.reduce((max, d) => Math.max(max, d.requests), 0),
    [overviewSeries],
  );
  const overviewCostDigits = axisDigits(overviewCostMax);
  const overviewAxisWidth = activeOverview === 'cost'
    ? measureAxisWidth(overviewCostMax, (v) =>
        format.axis(v, currencySymbol, overviewCostDigits),
      )
    : measureAxisWidth(overviewRequestsMax, format.axis);

  const seriesByModel = useMemo(() => {
    if (!models?.length) return {};
    const map: Record<string, DayPoint[]> = {};
    models.forEach((m) => {
      map[m.model] = buildDailySeries(data, m.model).map(row => ({ ...row, date: format.date(row.date) }));
    });
    return map;
  }, [data, models, format]);

  return (
    <div className="db-distribution">
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, marginBottom: 24 }}>
        <Button icon={<ArrowLeftOutlined />} onClick={onBack}>{t('common.back', '返回')}</Button>
        <h1>
          {t('dashboard.model_distribution_30d', '模型分布 (按成本) - 最近 30 天趋势')}
        </h1>
      </div>

      {models && Array.isArray(models) && models.length > 0 ? (
        <>
        {selectedModels.length > 0 ? (
          <div className="mb-4 flex flex-col rounded-lg border border-[var(--ui-line)] bg-[var(--ui-panel)] text-[var(--ui-ink)]">
            <div className="flex flex-col gap-3 border-b border-border px-4 py-4 xl:flex-row xl:items-center sm:px-6 sm:py-5">
              <div className="grid min-w-0 flex-1 gap-1">
                <Title level={5} style={{ margin: 0, fontWeight: 500 }}>
                  {t('dashboard.usage_area_title', '用量趋势')}
                </Title>
                <Text type="secondary" style={{ fontSize: 13 }}>
                  {t('dashboard.usage_area_desc', { range: rangeLabel, defaultValue: `展示${rangeLabel}各模型消费金额` })}
                  {!needsHistory && <strong className="ml-2 tabular-nums text-foreground">{currencySymbol}{format.fixed(areaTotalCost, 6)}</strong>}
                </Text>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {([
                  { days: 7, label: t('dashboard.usage_area_range_7d', '最近 7 天') },
                  { days: 30, label: t('dashboard.usage_area_range_30d', '最近 30 天') },
                  { days: 90, label: t('dashboard.usage_area_range_90d', '最近 3 个月') },
                ] as const).map((item) => (
                  <Button
                    key={item.days}
                    type={rangeDays === item.days ? 'primary' : 'default'}
                    onClick={() => setRangeDays(item.days)}
                  >
                    {item.label}
                  </Button>
                ))}
                <InputNumber
                  min={1}
                  max={90}
                  precision={0}
                  value={rangeDays}
                  aria-label={t('dashboard.usage_area_title', '用量趋势')}
                  suffix={t('common.days', '天')}
                  onChange={(value) => {
                    if (value === null || value === undefined) {
                      setRangeDays(30);
                      return;
                    }
                    const num = Number(value);
                    if (Number.isFinite(num) && num >= 1) {
                      setRangeDays(Math.min(90, Math.max(1, Math.round(num))));
                    }
                  }}
                  style={{ width: 110 }}
                />
              </div>
            </div>
            <div className="px-2 pt-4 pb-4 sm:px-6 sm:pt-6">
              {needsHistory ? (
                <div className="db-empty">
                  {failed90d ? (
                    <>
                      {t('common.fetch_failed')}
                      <Button onClick={() => setRetry90d(value => value + 1)}>{t('common.refresh')}</Button>
                    </>
                  ) : <Spin />}
                </div>
              ) : (
                <UsagePlot rows={areaRows} series={areaSeries} currencySymbol={currencySymbol} />
              )}
              <div className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1.5 pt-2 text-[11px] leading-none">
                {areaSeries.map((item) => (
                  <span key={item.key} className="inline-flex max-w-full items-center gap-1 text-muted-foreground">
                    <span className="h-1.5 w-1.5 shrink-0 rounded-[2px]" style={{ backgroundColor: item.color }} />
                    <span className="truncate">{item.label}</span>
                    <button
                      type="button"
                      aria-label={`${t('assets.cancel_selection')} ${item.label}`}
                      onClick={() => toggleModel(item.label)}
                      className="inline-flex shrink-0 cursor-pointer items-center rounded p-1.5 text-muted-foreground/70 transition-colors hover:bg-muted hover:text-foreground"
                    >
                      <X className="size-3" />
                    </button>
                  </span>
                ))}
                <button
                  type="button"
                  onClick={() => setSelectedModels(models.map((m) => m.model))}
                  className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded border border-border/70 px-2 py-2 text-xs leading-none text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                >
                  <Check className="size-3" />
                  <span>{t('common.select_all', '全选')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setSelectedModels([])}
                  className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded border border-border/70 px-2 py-2 text-xs leading-none text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                >
                  <X className="size-3" />
                  <span>{t('models.clear_selection')}</span>
                </button>
              </div>
            </div>
          </div>
        ) : (
        <div className="mb-4 flex flex-col rounded-lg border border-[var(--ui-line)] bg-[var(--ui-panel)] text-[var(--ui-ink)]">
          <div className="flex flex-col items-stretch border-b border-border sm:flex-row">
            <div className="flex flex-1 flex-col justify-center gap-1 px-6 py-5">
              <div className="text-base font-semibold leading-none tracking-tight">
                {t('dashboard.trend_30d_title', '最近 30 天数据趋势')}
              </div>
              <p className="m-0 text-sm text-muted-foreground">
                {t('dashboard.trend_30d_desc', '按请求次数与预估成本查看最近 30 天消耗')}
              </p>
            </div>
            <div className="flex">
              {([
                { key: 'requests' as const, label: requestsLabel, value: format.number(overviewTotals.requests) },
                { key: 'cost' as const, label: costLabel, value: `${currencySymbol}${format.fixed(overviewTotals.cost, 3)}` },
              ]).map((item) => (
                <button
                  key={item.key}
                  type="button"
                  data-active={activeOverview === item.key}
                  aria-pressed={activeOverview === item.key}
                  className="min-w-0 cursor-pointer flex flex-1 flex-col justify-center gap-1 border-t border-border px-3 py-4 text-left even:border-l sm:border-t-0 sm:px-6 sm:py-6 data-[active=true]:bg-[var(--ui-tint)]"
                  onClick={() => setActiveOverview(item.key)}
                >
                  <span className="text-xs text-muted-foreground">{item.label}</span>
                  <span className="text-lg font-semibold leading-tight [overflow-wrap:anywhere] md:text-2xl">{item.value}</span>
                </button>
              ))}
            </div>
          </div>
          <div className="px-2 pt-4 pb-4 sm:p-6">
            <div className="h-[250px] w-full [&_.recharts-responsive-container]:outline-none [&_.recharts-surface]:outline-none [&_.recharts-wrapper]:outline-none [&_.recharts-wrapper:focus]:outline-none [&_.recharts-wrapper:focus-visible]:outline-none">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart accessibilityLayer={false} data={overviewSeries} margin={{ left: 8, right: 12, top: 8 }} style={{ outline: 'none' }}>
                  <CartesianGrid vertical={false} stroke="var(--border-custom)" />
                  <YAxis
                    domain={[0, 'auto']}
                    allowDataOverflow={false}
                    allowDecimals={activeOverview === 'cost'}
                    tickLine={false}
                    axisLine={false}
                    tickMargin={8}
                    width={overviewAxisWidth}
                    tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
                    tickFormatter={(value: number) =>
                      activeOverview === 'cost'
                        ? format.axis(value, currencySymbol, overviewCostDigits)
                        : format.axis(value)
                    }
                  />
                  <XAxis
                    dataKey="date"
                    tickLine={false}
                    axisLine={false}
                    tickMargin={8}
                    minTickGap={24}
                    tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
                  />
                  <Tooltip
                    isAnimationActive={false}
                    wrapperStyle={{ zIndex: 4 }}
                    cursor={false}
                    content={(props) => (
                      <ChartTooltipBox
                        active={props.active}
                        payload={props.payload as unknown as Array<{ value?: number; color?: string; fill?: string }>}
                        label={props.label as string | undefined}
                        valueLabel={activeOverview === 'cost' ? costLabel : requestsLabel}
                        formatValue={(v) =>
                          activeOverview === 'cost'
                            ? `${currencySymbol}${format.number(v)}`
                            : format.number(Math.round(v))
                        }
                      />
                    )}
                  />
                  <Bar
                    dataKey={activeOverview}
                    fill="var(--ui-accent)"
                    isAnimationActive={false}
                    radius={4}
                  />
                </BarChart>
              </ResponsiveContainer>
            </div>
          </div>
        </div>
        )}

        <div className="db-model-picker">
          {models.map((m, index) => {
            const fill = SERIES_COLORS[index % SERIES_COLORS.length];
            const series = seriesByModel[m.model] || [];
            const trend = weekTrendPercent(series);
            const up = trend != null && trend >= 0;
            const modelMax = series.reduce((max, d) => Math.max(max, d.cost), 0);
            const modelDigits = axisDigits(modelMax);
            const modelAxisWidth = measureAxisWidth(modelMax, (v) =>
              format.axis(v, currencySymbol, modelDigits),
            );
            const isSelected = selectedModels.includes(m.model);
            return (
              <div
                key={m.model}
                role="button"
                tabIndex={0}
                aria-pressed={isSelected}
                data-selected={isSelected}
                onClick={() => toggleModel(m.model)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    toggleModel(m.model);
                  }
                }}
              >
                <div className="flex flex-col px-6 pt-4">
                  <div className="truncate text-sm font-semibold leading-none tracking-tight">
                    {m.model}
                  </div>
                </div>
                <div className="px-3 pt-2 pb-0">
                  <div className="h-[180px] w-full [&_.recharts-responsive-container]:outline-none [&_.recharts-surface]:outline-none [&_.recharts-wrapper]:outline-none [&_.recharts-wrapper:focus]:outline-none [&_.recharts-wrapper:focus-visible]:outline-none">
                    <ResponsiveContainer width="100%" height="100%">
                      <BarChart accessibilityLayer={false} data={series} margin={{ top: 8, left: 4, right: 12, bottom: 0 }} style={{ outline: 'none' }}>
                        <CartesianGrid vertical={false} stroke="var(--border-custom)" />
                        <YAxis
                          domain={[0, 'auto']}
                          allowDataOverflow={false}
                          interval={0}
                          tickLine={false}
                          axisLine={false}
                          tickSize={0}
                          tickMargin={6}
                          width={modelAxisWidth}
                          tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                          tickFormatter={(value: number) => format.axis(value, currencySymbol, modelDigits)}
                        />
                        <XAxis
                          dataKey="date"
                          tickLine={false}
                          axisLine={false}
                          tickMargin={8}
                          minTickGap={16}
                          tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
                        />
                        <Tooltip
                          isAnimationActive={false}
                          wrapperStyle={{ zIndex: 4 }}
                          cursor={false}
                          content={(props) => (
                            <ChartTooltipBox
                              active={props.active}
                              payload={props.payload as unknown as Array<{ value?: number; color?: string; fill?: string }>}
                              label={props.label as string | undefined}
                              valueLabel={costLabel}
                              formatValue={(v) => `${currencySymbol}${format.number(v)}`}
                            />
                          )}
                        />
                        <Bar dataKey="cost" fill={fill} radius={4} maxBarSize={28} isAnimationActive={false} />
                      </BarChart>
                    </ResponsiveContainer>
                  </div>
                </div>
                <div className="flex flex-col items-center justify-center gap-1 px-4 pt-2 text-center text-xs">
                  {trend != null && Math.abs(trend) >= 0.05 && (
                    <div className="flex items-center gap-1.5 font-medium leading-none">
                      {up
                        ? t('dashboard.cost_trend_up', { pct: format.fixed(Math.abs(trend), 1), defaultValue: `近 7 日成本上升 ${Math.abs(trend).toFixed(1)}%` })
                        : t('dashboard.cost_trend_down', { pct: format.fixed(Math.abs(trend), 1), defaultValue: `近 7 日成本下降 ${Math.abs(trend).toFixed(1)}%` })}
                      {up ? <TrendingUp className="size-3" /> : <TrendingDown className="size-3" />}
                    </div>
                  )}
                  <div className="text-muted-foreground leading-none">
                    {t('dashboard.total_spend', '总花费')} {currencySymbol}{format.number(m.total_cost)}
                    <span className="mx-1.5">·</span>
                    {t('dashboard.call_count', '调用次数')} {format.number(m.count)}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
        </>
      ) : (
        <div className="flex min-h-[400px] items-center justify-center text-muted-foreground">
          {loading ? <Spin size="large" /> : data ? t('dashboard.no_data') : (
            <div className="db-empty" role="alert">
              {t('common.fetch_failed')}
              <Button onClick={onRetry}>{t('common.refresh')}</Button>
            </div>
          )}
        </div>
      )}
    </div>
  );
};

export default ModelDistribution30d;
