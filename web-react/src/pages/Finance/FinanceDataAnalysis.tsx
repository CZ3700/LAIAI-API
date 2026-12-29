import { toDisplayLocale } from '../../utils/language';
import { useEffect, useMemo, useState } from 'react';
import { Alert, Button, Card, Col, DatePicker, Empty, Grid, Row, Segmented, Spin, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import type { Dayjs } from 'dayjs';
import {
  Bar, CartesianGrid, ComposedChart, Legend, Line, ResponsiveContainer, Tooltip, XAxis, YAxis,
} from 'recharts';
import PageHeader from '../../components/PageHeader';
import request from '../../utils/request';
import useSettingsStore from '../../store/settings';
import { toCalendarDateParam } from '../../utils/dateRangeParams';
import { financeDailyCalendar } from './financeDailyCalendar';
import { financeDailyCopy } from './financeDailyCopy';
import { formatLedgerUsd } from './financeDisplay';

interface DailyStat {
  date: string;
  total_requests: number;
  total_tokens: number;
  active_tokens: number;
  active_users: number;
  system_recharge_total: number;
  system_cost_total: number;
}

interface FinanceModelStat {
  model: string;
  count: number;
  total_cost: number;
}

interface FinanceStats {
  daily_stats: DailyStat[];
  model_stats: FinanceModelStat[];
}

type ModelRange = 'range' | 'month' | 'all';

function useFinanceStats(enabled: boolean, calendarKey: string, start?: string, end?: string) {
  const [response, setResponse] = useState<{ key: string; report: FinanceStats | null }>();
  const [version, setVersion] = useState(0);
  const key = [calendarKey, start, end, version].join('|');

  useEffect(() => {
    if (!enabled) {
      setResponse(undefined);
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    request.get<unknown, FinanceStats>('/finance/daily-stats', {
      params: { start_date: start, end_date: end }, signal,
    })
      .then((report) => {
        if (signal.aborted) return;
        if (!Array.isArray(report?.daily_stats) || !Array.isArray(report?.model_stats)) {
          throw new Error('Incomplete finance statistics');
        }
        setResponse({ key, report });
      })
      .catch(() => { if (!signal.aborted) setResponse({ key, report: null }); });
    return () => controller.abort();
  }, [enabled, key, start, end]);

  // Never show data from an earlier period under the new date or time zone.
  const result = enabled && response?.key === key ? response.report : undefined;
  return { result, failed: result === null, loading: enabled && result === undefined, retry: () => setVersion(n => n + 1) };
}

export default function FinanceDataAnalysis() {
  const { t, i18n } = useTranslation();
  const copy = financeDailyCopy(i18n.language);
  const isMobile = Boolean(Grid.useBreakpoint().xs);
  const site = useSettingsStore(state => state.settings?.site);
  const settingsLoaded = useSettingsStore(state => state.initialSettingsLoaded);
  const [clock, setClock] = useState(Date.now);
  const calendar = useMemo(
    () => financeDailyCalendar(site?.default_timezone, clock),
    [site?.default_timezone, clock],
  );

  // Roll the default range and model rankings at the next site midnight.
  // Manually selected date labels remain fixed across that transition.
  useEffect(() => {
    const timer = window.setTimeout(() => setClock(Date.now()), Math.max(100, calendar.nextMidnight - Date.now() + 25));
    return () => window.clearTimeout(timer);
  }, [calendar.nextMidnight, clock]);

  const [selected, setSelected] = useState<[Dayjs, Dayjs] | null>(null);
  const dates = selected ?? calendar.dates;
  const [modelRange, setModelRange] = useState<ModelRange>('range');
  const start = toCalendarDateParam(dates[0]);
  const end = toCalendarDateParam(dates[1]);
  const calendarKey = `${calendar.timeZone}/${calendar.nextMidnight}`;
  const main = useFinanceStats(Boolean(site), calendarKey, start, end);
  // With no dates the Go endpoint returns all-time model rankings, but only 30 daily rows.
  const independent = useFinanceStats(
    Boolean(site) && modelRange !== 'range',
    calendarKey,
    modelRange === 'month' ? toCalendarDateParam(calendar.month[0]) : undefined,
    modelRange === 'month' ? toCalendarDateParam(calendar.month[1]) : undefined,
  );
  const ranking = modelRange === 'range' ? main : independent;
  const models = ranking.result?.model_stats ?? [];
  const maxCost = Math.max(0, ...models.map((item) => item.total_cost)) || 1;
  const modelTime = modelRange === 'range' ? start + ' – ' + end
    : modelRange === 'month' ? calendar.month[0].format('YYYY-MM') : copy.allTime;
  const counters = [
    { key: 'total_requests', label: copy.requests, color: '#527488' },
    { key: 'total_tokens', label: copy.tokens, color: '#92764b' },
    { key: 'active_tokens', label: copy.activeTokens, color: '#827397' },
    { key: 'active_users', label: copy.activeOrgs, color: '#55837f' },
  ] as const;
  const reports = [
    { key: 'money', label: copy.money },
    ...counters,
  ] as const;
  const retryAlert = (retry: () => void) => (
    <Alert type="error" title={copy.failed}
      action={<Button size="small" onClick={retry}>{t('common.refresh')}</Button>} />
  );

  if (!site) {
    return settingsLoaded
      ? retryAlert(() => void useSettingsStore.getState().fetchSettings(true))
      : <Spin />;
  }

  return (
    <div>
      <PageHeader title={t('menu.finance_analysis')} description={`${copy.timeZone} · ${calendar.timeZone}`} extra={
        <DatePicker.RangePicker
          style={{ width: isMobile ? '100%' : undefined, maxWidth: '100%' }}
          value={dates}
          onChange={(val) => { if (val?.[0] && val[1]) setSelected([val[0], val[1]]); }}
          disabledDate={(current, { from }) => Boolean(from && Math.abs(current.startOf('day').diff(from.startOf('day'), 'day')) > 179)}
          allowClear={false}
        />
      } />
      {main.failed && retryAlert(main.retry)}
      <Row gutter={isMobile ? [12, 12] : [20, 20]}>
        {!main.failed && reports.map((report) => (
          <Col key={report.key} span={24} lg={12}>
            <Card title={report.label} variant="borderless" styles={{ title: { whiteSpace: 'normal', paddingBlock: 10 } }}>
              <Spin spinning={main.loading}>
                <div style={{ height: isMobile ? 242 : 298 }}>
                  <ResponsiveContainer width="100%" height="100%">
                    <ComposedChart data={main.result?.daily_stats ?? []}
                      margin={{ top: 8, right: 8, bottom: 0, left: isMobile ? -8 : 0 }}>
                      <CartesianGrid strokeDasharray="3 3" stroke="var(--ant-color-border-secondary)" vertical={false} />
                      <XAxis dataKey="date" tickFormatter={(v: string) => v.slice(5)} minTickGap={18}
                        stroke="var(--ant-color-text-secondary)" tickLine={false} axisLine={false} fontSize={11} />
                      <YAxis width={72} allowDecimals={report.key === 'money'}
                        stroke="var(--ant-color-text-secondary)" tickLine={false} axisLine={false} fontSize={11}
                        tickFormatter={(v: number) => v.toLocaleString(toDisplayLocale(i18n.language), { maximumFractionDigits: 8 })} />
                      <Tooltip
                        contentStyle={{ background: 'var(--ant-color-bg-elevated)', borderRadius: 8, borderColor: 'var(--ant-color-border)' }}
                        cursor={{ fill: 'var(--ant-color-fill-quaternary)' }}
                        formatter={(v) => report.key === 'money' ? formatLedgerUsd(Number(v)) : Number(v).toLocaleString(toDisplayLocale(i18n.language))} />
                      {report.key === 'money' ? (
                        <>
                          <Legend iconType="plainline" wrapperStyle={{ paddingTop: 12 }} />
                          <Line dataKey="system_recharge_total" stroke="#527488" strokeWidth={2}
                            name={copy.recharge} dot={dates[0].isSame(dates[1], 'day')} />
                          <Line dataKey="system_cost_total" stroke="#b4674c" strokeWidth={2}
                            name={copy.cost} dot={dates[0].isSame(dates[1], 'day')} />
                        </>
                      ) : (
                        <Bar dataKey={report.key} fill={report.color} radius={[3, 3, 0, 0]} name={report.label} maxBarSize={24} />
                      )}
                    </ComposedChart>
                  </ResponsiveContainer>
                </div>
              </Spin>
            </Card>
          </Col>
        ))}
        <Col span={24} lg={12}>
          <Card variant="borderless" title={copy.ranking} styles={{ title: { whiteSpace: 'normal', paddingBlock: 10 } }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>{modelTime}</Typography.Text>
              <Segmented<ModelRange> size="small" value={modelRange} onChange={setModelRange}
                options={[
                  { label: copy.selected, value: 'range' },
                  { label: copy.month, value: 'month' },
                  { label: copy.all, value: 'all' },
                ]} />
            </div>
            <Spin spinning={ranking.loading}>
              <div style={{ height: isMobile ? 204 : 260, overflowY: 'auto', marginTop: 12 }}>
                {ranking.failed ? retryAlert(ranking.retry) : !ranking.loading && !models.length ? (
                  <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} />
                ) : models.map((item, index) => (
                  <div key={item.model} style={{ marginBottom: 12, display: 'flex', gap: 10, alignItems: 'baseline' }}>
                    <Typography.Text type="secondary" style={{ width: 20, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>
                      {index + 1}
                    </Typography.Text>
                    <div style={{ flex: 1, minWidth: 0 }}>
                      <div style={{ display: 'flex', gap: 6, alignItems: 'baseline', justifyContent: 'space-between', flexWrap: 'wrap' }}>
                        <Typography.Text strong style={{ fontSize: 13, overflowWrap: 'anywhere' }}>{item.model}</Typography.Text>
                        <Typography.Text style={{ fontSize: 12, fontVariantNumeric: 'tabular-nums' }}>
                          {formatLedgerUsd(item.total_cost)}
                        </Typography.Text>
                      </div>
                      <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                        {copy.calls} · {item.count.toLocaleString(toDisplayLocale(i18n.language))}
                      </Typography.Text>
                      <div style={{ marginTop: 3, height: 4, borderRadius: 2, background: 'var(--ant-color-fill-tertiary)' }}>
                        <div style={{ width: Math.max(0, item.total_cost / maxCost * 100) + '%', height: '100%', borderRadius: 2, background: '#527488' }} />
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            </Spin>
          </Card>
        </Col>
      </Row>
    </div>
  );
}
