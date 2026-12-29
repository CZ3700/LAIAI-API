import { dashboardScope } from './dashboardScope';
import { memo, useEffect, useMemo, useState } from 'react';
import { Button, Select, Spin } from 'antd';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { consoleFormat } from '../../layouts/consoleFormat';
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import ErrorBoundary from '../../components/ErrorBoundary';
import { useDisplayCurrency } from '../Console/useDisplayCurrency';
import { displayTrend } from './displayCosts';
import request from '../../utils/request';
import { statsCalendarNow } from '../../utils/dateRangeParams';
import type { ModelTrend30dResponse } from '../../types';
import { buildUsageArea, usageBreakdown, SERIES_LIMIT, type ChartRow, type SeriesMeta } from './usageSeries';

export function daysEndingToday(days: number) {
  const today = statsCalendarNow().startOf('day');
  return Array.from({ length: days }, (_, i) => today.subtract(days - i - 1, 'day').format('YYYY-MM-DD'));
}

function UsageTooltip({ row, series, currencySymbol }: {
  row?: ChartRow;
  series: SeriesMeta[];
  currencySymbol: string;
}) {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  if (!row) return null;
  const { total, items } = usageBreakdown(row, series);
  return (
    <div className="db-tooltip">
      <b>{format.date(row.date, true)}</b>
      {items.map(item => (
        <div key={item.key}>
          <span className="db-swatch" style={{ backgroundColor: item.color }} />
          <span className="db-ellipsis">{item.label}</span>
          <span>{currencySymbol}{format.fixed(item.value, 6)}</span>
          <span>{format.fixed(item.share, 1)}%</span>
        </div>
      ))}
      <footer>
        <span>{t('dashboard.usage_area_total')}</span>
        <b>{currencySymbol}{format.fixed(total, 6)}</b>
      </footer>
    </div>
  );
}

export function UsagePlot({ rows, series, currencySymbol }: {
  rows: ChartRow[];
  series: SeriesMeta[];
  currencySymbol: string;
}) {
  const { i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  const yMax = rows.reduce((max, row) => {
    const total = series.reduce((sum, item) => sum + Number(row[item.key] || 0), 0);
    return Math.max(max, total);
  }, 0);
  const digits = yMax === 0 || yMax >= 100 ? 0 : yMax >= 1 ? 2 : yMax >= 0.01 ? 4 : 6;
  const formatTick = (value: number) => format.axis(value, currencySymbol, digits);
  const axisWidth = Math.max(38, Math.max(formatTick(yMax).length, formatTick(0).length) * 7 + 16);
  return (
    <div className="db-plot">
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart data={rows} margin={{ left: 0, right: 16, top: 10 }} accessibilityLayer>
          <defs>
            {series.map(item => (
              <linearGradient key={item.key} id={'usageFill-' + item.key} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={item.color} stopOpacity={0.42} />
                <stop offset="100%" stopColor={item.color} stopOpacity={0.045} />
              </linearGradient>
            ))}
          </defs>
          <CartesianGrid vertical={false} stroke="var(--ui-line)" strokeDasharray="3 4" />
          <YAxis
            domain={[0, 'auto']}
            tickLine={false}
            axisLine={false}
            tickMargin={8}
            width={axisWidth}
            tick={{ fontSize: 11, fill: 'var(--ui-muted)' }}
            tickFormatter={formatTick}
          />
          <XAxis
            dataKey="date"
            tickLine={false}
            axisLine={false}
            tickMargin={10}
            minTickGap={32}
            tick={{ fontSize: 11, fill: 'var(--ui-muted)' }}
            tickFormatter={(value: string) => format.date(value)}
          />
          <Tooltip
            isAnimationActive={false}
            wrapperStyle={{ zIndex: 4 }}
            cursor={{ stroke: 'var(--ui-muted)', strokeDasharray: '3 3' }}
            content={({ active, payload }) => active && (
              <UsageTooltip row={payload?.[0]?.payload} series={series} currencySymbol={currencySymbol} />
            )}
          />
          {series.map(item => (
            <Area
              key={item.key}
              dataKey={item.key}
              name={item.label}
              type="monotone"
              fill={'url(#usageFill-' + item.key + ')'}
              stroke={item.color}
              strokeWidth={1.8}
              stackId="usage"
              activeDot={{ r: 4, stroke: 'var(--ui-panel)', strokeWidth: 2, className: 'db-probe' }}
              isAnimationActive={false}
            />
          ))}
        </AreaChart>
      </ResponsiveContainer>
    </div>
  );
}

function UsageAreaChart({ basePath, refresh, setup }: {
  basePath: string;
  refresh: number;
  setup: { hasKey: boolean; needsBinding: boolean } | null;
}) {
  const { t } = useTranslation();
  const money = useDisplayCurrency(!basePath);
  const currencySymbol = money.symbol;
  const [days, setDays] = useState(30);
  const [rawData, setData] = useState<ModelTrend30dResponse | null>(null);
  const data = useMemo(() => displayTrend(rawData, money), [rawData, money]);
  const [loading, setLoading] = useState(true);
  const [retry, setRetry] = useState(0);
  const [focusedKey, setFocusedKey] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setFocusedKey(null);
    request
      .get<ModelTrend30dResponse, ModelTrend30dResponse>('/dashboard/models_30d', {
        params: { ...dashboardScope(basePath), days, limit: SERIES_LIMIT, include_other: true },
      })
      .then(res => {
        if (!cancelled) setData(res);
      })
      .catch(() => {
        if (!cancelled) setData(null);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [basePath, days, refresh, retry]);

  const otherLabel = t('dashboard.usage_area_other');
  const { rows, series } = useMemo(
    () => buildUsageArea(data, daysEndingToday(days), otherLabel),
    [data, days, otherLabel],
  );
  const rangeLabel = (n: number) => t('dashboard.usage_area_range_' + n + 'd');
  const visible = focusedKey ? series.filter(item => item.key === focusedKey) : series;

  if (setup && !loading && data?.daily_data?.length === 0 && data.top_models?.length === 0) {
    const links = [
      ...(!setup.hasKey && setup.needsBinding ? [{ to: '/profile', label: t('tokens.go_bind') }] : []),
      { to: '/home/models', label: t('menu.model_marketplace') },
      { to: '/apikeys', label: setup.hasKey ? t('menu.apikeys') : t('tokens.create_api_token') },
      { to: '/docs', label: t('docs_api:preset_slugs.examples') },
      { to: '/logs/all', label: t('tokens.view_usage_logs') },
    ];
    return (
      <section className="db-panel db-start">
        <h2>{t('tokens.api_quickstart')}</h2>
        <ol>
          {links.map(({ to, label }, index) => (
            <li key={to}>
              <Link to={to}>
                <span aria-hidden>0{index + 1}</span>
                {label}
              </Link>
            </li>
          ))}
        </ol>
      </section>
    );
  }
  return (
    <ErrorBoundary>
      <section className="db-panel db-chart" aria-busy={loading}>
        <header className="db-panel-head">
          <div>
            <h2>{t('dashboard.usage_area_title')}</h2>
            <span>{t('dashboard.usage_area_desc', { range: rangeLabel(days) })}</span>
          </div>
          <div className="db-chart-actions">
            <Select
              value={days}
              aria-label={t('dashboard.usage_area_title')}
              onChange={setDays}
              options={[7, 30, 90].map(value => ({ value, label: rangeLabel(value) }))}
            />
            <Link to={basePath + '/dashboard/model-distribution'}>
              {t('dashboard.view_30d_trend')}
            </Link>
          </div>
        </header>
        {loading ? <div className="db-empty"><Spin /></div> : !data ? (
          <div className="db-empty" role="alert">
            {t('common.fetch_failed')}
            <Button onClick={() => setRetry(value => value + 1)}>{t('common.refresh')}</Button>
          </div>
        ) : series.length ? (
          <>
            <UsagePlot key={focusedKey} rows={rows} series={visible} currencySymbol={currencySymbol} />
            <div className="db-legend">
              {series.map(item => (
                <button
                  type="button"
                  key={item.key}
                  aria-pressed={item.key === focusedKey}
                  onClick={() => setFocusedKey(item.key === focusedKey ? null : item.key)}
                >
                  <span className="db-swatch" style={{ backgroundColor: item.color }} />
                  <span className="db-ellipsis" title={item.label}>{item.label}</span>
                </button>
              ))}
            </div>
          </>
        ) : (
          <div className="db-empty">{t('dashboard.no_data')}</div>
        )}
      </section>
    </ErrorBoundary>
  );
}

export default memo(UsageAreaChart);
