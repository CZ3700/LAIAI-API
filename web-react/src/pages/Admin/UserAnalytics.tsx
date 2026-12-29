import React, { useEffect, useState } from 'react';
import { Alert, Button, Card, Col, DatePicker, Grid, Row, Select, Spin, Typography, theme } from 'antd';
import { useTranslation } from 'react-i18next';
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  LabelList,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import dayjs from 'dayjs';
import ErrorBoundary from '../../components/ErrorBoundary';
import request from '../../utils/request';
import { resolveContentLang } from '../../utils/language';
import './adminForms.css';

const { Title, Text } = Typography;

type RegRange = '30d' | 'current_month' | 'monthly' | '60d' | '90d';
type ModelRange = 'month' | 'today' | '30d' | 'all';
type ModelUserRange = '3d' | 'today' | '7d' | '30d';

interface DateCount {
  date: string;
  count: number;
}

interface RankItem {
  name: string;
  amount: number;
}

interface UserAnalyticsData {
  daily_registrations: DateCount[];
  daily_new_arrears: DateCount[];
  daily_consumption_rank: RankItem[];
  monthly_consumption_rank: RankItem[];
  monthly_recharge_rank: RankItem[];
  total_recharge_rank: RankItem[];
  model_consumption_rank: RankItem[];
  model_user_rank: RankItem[];
  referral_user_rank: RankItem[];
}

const EMPTY: UserAnalyticsData = {
  daily_registrations: [],
  daily_new_arrears: [],
  daily_consumption_rank: [],
  monthly_consumption_rank: [],
  monthly_recharge_rank: [],
  total_recharge_rank: [],
  model_consumption_rank: [],
  model_user_rank: [],
  referral_user_rank: [],
};

function formatUsd(value: number, locale: string, compact = false): string {
  const amount = Number(value) || 0;
  const absolute = Math.abs(amount);
  if (compact && absolute >= 10_000) {
    return '$' + amount.toLocaleString(locale, { notation: 'compact', maximumFractionDigits: 1 });
  }
  const digits = absolute > 0 && absolute < 0.01 ? 4 : 2;
  return '$' + amount.toLocaleString(locale, { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

const shortName = (v: string) => (v.length > 10 ? `${v.slice(0, 10)}…` : v);
const shortModelName = (v: string) => (v.length > 16 ? `${v.slice(0, 16)}…` : v);

const ChartFrame: React.FC<{ height?: number; children: React.ReactElement }> = ({ height = 280, children }) => (
  <div style={{ height, width: '100%' }}>
    <ResponsiveContainer width="100%" height="100%">
      {children}
    </ResponsiveContainer>
  </div>
);

const EmptyHint: React.FC<{ text: string }> = ({ text }) => (
  <div style={{ height: 280, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
    <Text type="secondary">{text}</Text>
  </div>
);

const AnalyticsCard: React.FC<{
  title: string;
  desc: string;
  extra?: React.ReactNode;
  spinning?: boolean;
  children: React.ReactNode;
}> = ({ title, desc, extra, spinning, children }) => {
  const isMobile = Boolean(Grid.useBreakpoint().xs);
  return (
    <Card variant="borderless" style={{ borderRadius: 12 }} styles={{ body: { padding: isMobile ? '12px 10px 8px' : '16px 12px 8px' } }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: 8, padding: '0 8px 8px' }}>
        <div>
          <div style={{ fontSize: 14, fontWeight: 500 }}>{title}</div>
          <Text type="secondary" style={{ fontSize: 12 }}>{desc}</Text>
        </div>
        {extra}
      </div>
      <Spin spinning={Boolean(spinning)}>
        <ErrorBoundary>{children}</ErrorBoundary>
      </Spin>
    </Card>
  );
};

export const UserAnalytics: React.FC = () => {
  const { t, i18n } = useTranslation();
  const locale = resolveContentLang(i18n.resolvedLanguage);
  const { token } = theme.useToken();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const chartHeight = isMobile ? 230 : 280;

  const [data, setData] = useState<UserAnalyticsData>(EMPTY);
  const [loading, setLoading] = useState(true);
  const [loadingFailed, setLoadingFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [regLoading, setRegLoading] = useState(false);
  const [monthLoading, setMonthLoading] = useState(false);
  const [modelLoading, setModelLoading] = useState(false);
  const [modelUserLoading, setModelUserLoading] = useState(false);
  const [referralLoading, setReferralLoading] = useState(false);

  const [rankMonth, setRankMonth] = useState(() => dayjs().startOf('month'));
  const [regRange, setRegRange] = useState<RegRange>('30d');
  const [modelRange, setModelRange] = useState<ModelRange>('month');
  const [modelUserRange, setModelUserRange] = useState<ModelUserRange>('3d');
  const [referralRange, setReferralRange] = useState<ModelRange>('all');

  const axisTick = { fontSize: 12, fill: token.colorTextTertiary };
  const gridStroke = token.colorBorderSecondary;

  const ChartTip = ({ active, payload, label, titleKey, formatValue }: any) => {
    if (!active || !payload?.length) return null;
    const row = payload[0];
    const title = row?.payload?.[titleKey] || (label != null ? String(label) : '');
    return (
      <div
        style={{
          background: token.colorBgElevated,
          color: token.colorText,
          border: `1px solid ${token.colorBorderSecondary}`,
          borderRadius: 8,
          padding: '6px 10px',
          boxShadow: '0 8px 24px rgba(0,0,0,0.12)',
          fontSize: 12,
        }}
      >
        <div style={{ marginBottom: 2, color: token.colorTextSecondary }}>{title}</div>
        <div style={{ fontWeight: 600 }}>{formatValue(Number(row?.value ?? 0))}</div>
      </div>
    );
  };

  useEffect(() => {
    let cancelled = false;
    (async () => {
      setLoading(true);
      setLoadingFailed(false);
      try {
        const res: any = await request.get('/users/analytics', {
          params: {
            month: rankMonth.format('YYYY-MM'),
            reg_range: regRange,
            model_range: modelRange,
            model_user_range: modelUserRange,
            referral_range: referralRange,
          },
        });
        if (cancelled) return;
        if (res) setData({ ...EMPTY, ...res });
        else setLoadingFailed(true);
      } catch {
        if (!cancelled) setLoadingFailed(true);
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refresh]);

  const handleRegRangeChange = async (next: RegRange) => {
    setRegLoading(true);
    try {
      const res: any = await request.get('/users/analytics', { params: { reg_range: next, scope: 'reg' } });
      if (res) {
        setRegRange(next);
        setData((p) => ({ ...p, daily_registrations: res.daily_registrations || [] }));
      }
    } catch {
      // Keep the last confirmed range. HTTP errors are shown by the request interceptor.
    } finally {
      setRegLoading(false);
    }
  };

  const handleRankMonthChange = async (next: dayjs.Dayjs) => {
    const normalized = next.startOf('month');
    setMonthLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: {
          month: normalized.format('YYYY-MM'),
          model_range: modelRange,
          referral_range: referralRange,
          scope: 'month',
        },
      });
      if (res) {
        setRankMonth(normalized);
        setData((p) => ({
          ...p,
          monthly_consumption_rank: res.monthly_consumption_rank || [],
          monthly_recharge_rank: res.monthly_recharge_rank || [],
          ...(modelRange === 'month' ? { model_consumption_rank: res.model_consumption_rank || [] } : {}),
          ...(referralRange === 'month' ? { referral_user_rank: res.referral_user_rank || [] } : {}),
        }));
      }
    } catch {
      // Keep the last confirmed range. HTTP errors are shown by the request interceptor.
    } finally {
      setMonthLoading(false);
    }
  };

  const handleModelRangeChange = async (next: ModelRange) => {
    setModelLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { month: rankMonth.format('YYYY-MM'), model_range: next, scope: 'model' },
      });
      if (res) {
        setModelRange(next);
        setData((p) => ({ ...p, model_consumption_rank: res.model_consumption_rank || [] }));
      }
    } catch {
      // Keep the last confirmed range. HTTP errors are shown by the request interceptor.
    } finally {
      setModelLoading(false);
    }
  };

  const handleModelUserRangeChange = async (next: ModelUserRange) => {
    setModelUserLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { model_user_range: next, scope: 'model_user' },
      });
      if (res) {
        setModelUserRange(next);
        setData((p) => ({ ...p, model_user_rank: res.model_user_rank || [] }));
      }
    } catch {
      // Keep the last confirmed range. HTTP errors are shown by the request interceptor.
    } finally {
      setModelUserLoading(false);
    }
  };

  const handleReferralRangeChange = async (next: ModelRange) => {
    setReferralLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { month: rankMonth.format('YYYY-MM'), referral_range: next, scope: 'referral' },
      });
      if (res) {
        setReferralRange(next);
        setData((p) => ({ ...p, referral_user_rank: res.referral_user_rank || [] }));
      }
    } catch {
      // Keep the last confirmed range. HTTP errors are shown by the request interceptor.
    } finally {
      setReferralLoading(false);
    }
  };

  const people = (n: number) => t('ui_admin.analytics_users', { v0: n.toLocaleString(locale) });
  const organizations = (n: number) => t('ui_admin.analytics_organizations', { v0: n.toLocaleString(locale) });
  const money = (n: number) => formatUsd(n, locale);
  const shortMoney = (n: number) => formatUsd(n, locale, true);
  const empty = t('user_analytics.empty', '暂无数据');

  const renderRankChart = (items: RankItem[], fill: string, fmt: (n: number) => string, isModel = false) => {
    if (!items.length) return <EmptyHint text={empty} />;
    const label = (value: unknown) => {
      const n = Number(value);
      if (fmt !== money) return n.toLocaleString(locale);
      return isMobile ? shortMoney(n) : money(n);
    };
    return (
      <ChartFrame height={chartHeight}>
        <BarChart data={items} layout="vertical" margin={{ left: isMobile ? 0 : 8, right: isMobile ? 64 : 84, top: 4, bottom: 4 }}>
          <CartesianGrid horizontal={false} stroke={gridStroke} />
          <XAxis
            type="number"
            allowDecimals={fmt === money}
            tickLine={false}
            axisLine={false}
            tick={axisTick}
            tickFormatter={fmt === money ? shortMoney : undefined}
          />
          <YAxis
            type="category"
            dataKey="name"
            width={isMobile ? 84 : isModel ? 132 : 112}
            interval={0}
            tickLine={false}
            axisLine={false}
            tick={axisTick}
            tickFormatter={isModel && !isMobile ? shortModelName : shortName}
          />
          <Tooltip cursor={false} content={(p) => <ChartTip {...p} titleKey="name" formatValue={fmt} />} />
          <Bar dataKey="amount" fill={fill} radius={[0, 4, 4, 0]} maxBarSize={18}>
            <LabelList dataKey="amount" position="right" fill={token.colorTextSecondary} fontSize={12} formatter={label} />
          </Bar>
        </BarChart>
      </ChartFrame>
    );
  };

  const c1 = '#2563eb';
  const c2 = '#16a34a';
  const c3 = '#ea580c';
  const c4 = '#7c3aed';
  const c5 = '#0891b2';

  const regDescMap: Record<RegRange, string> = {
    '30d': t('ui_admin.analytics_recent', { v0: 30 }),
    current_month: t('ui_admin.analytics_this_month'),
    monthly: t('ui_admin.analytics_monthly_signups'),
    '60d': t('ui_admin.analytics_recent', { v0: 60 }),
    '90d': t('ui_admin.analytics_recent', { v0: 90 }),
  };

  const modelDescMap: Record<ModelRange, string> = {
    month: t('ui_admin.analytics_models_month', { v0: rankMonth.format('YYYY-MM') }),
    today: t('ui_admin.analytics_models_today'),
    '30d': t('ui_admin.analytics_models_recent'),
    all: t('ui_admin.analytics_models_total'),
  };

  const modelUserDescMap: Record<ModelUserRange, string> = {
    '3d': t('ui_admin.analytics_audience_days', { v0: 3 }),
    today: t('ui_admin.analytics_audience_today'),
    '7d': t('ui_admin.analytics_audience_days', { v0: 7 }),
    '30d': t('ui_admin.analytics_audience_days', { v0: 30 }),
  };

  const referralDescMap: Record<ModelRange, string> = {
    all: t('ui_admin.analytics_invites_all'),
    month: t('ui_admin.analytics_invites_month', { v0: rankMonth.format('YYYY-MM') }),
    '30d': t('ui_admin.analytics_invites_recent'),
    today: t('ui_admin.analytics_invites_today'),
  };

  return (
    <div className="admin-localized">
      <div style={{ marginBottom: 16, display: 'flex', justifyContent: 'space-between', alignItems: 'flex-end', gap: 12, flexWrap: 'wrap' }}>
        <div>
          <Title level={4} style={{ margin: 0 }}>{t('menu.user_analytics', '用户数据分析')}</Title>
          <Text type="secondary">{t('ui_admin.analytics_summary')}</Text>
        </div>
        <div>
          <div style={{ fontSize: 12, marginBottom: 4, color: token.colorTextSecondary }}>{t('ui_admin.analytics_month')}</div>
          <DatePicker
            aria-label={t('ui_admin.analytics_month')}
            disabled={loading || loadingFailed || monthLoading || modelLoading || referralLoading}
            picker="month"
            value={rankMonth}
            allowClear={false}
            inputReadOnly
            disabledDate={(cur) => Boolean(cur && cur.isAfter(dayjs(), 'month'))}
            onChange={(val) => {
              if (val) void handleRankMonthChange(val);
            }}
          />
        </div>
      </div>

      {loadingFailed ? (
        <Alert type="error" showIcon title={t('ui_admin.analytics_failed')}
          action={<Button onClick={() => setRefresh((n) => n + 1)}>{t('common.refresh')}</Button>} />
      ) : <Spin spinning={loading}>
        <Row gutter={[16, 16]}>
          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title={t('ui_admin.analytics_registrations')}
              desc={regDescMap[regRange]}
              spinning={regLoading}
              extra={
                <Select<RegRange>
                  size={isMobile ? "middle" : "small"}
                  aria-label={t('ui_admin.analytics_registrations')}
                  disabled={loading || regLoading}
                  value={regRange}
                  onChange={(v) => void handleRegRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: '30d', label: t('user_analytics.range_30d') },
                    { value: 'current_month', label: t('user_analytics.range_current_month') },
                    { value: 'monthly', label: t('ui_admin.analytics_monthly') },
                    { value: '60d', label: t('user_analytics.range_60d') },
                    { value: '90d', label: t('user_analytics.range_90d') },
                  ]}
                />
              }
            >
              <ChartFrame>
                <AreaChart data={data.daily_registrations} margin={{ left: 0, right: 12, top: 8 }}>
                  <defs>
                    <linearGradient id="userRegFill" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="5%" stopColor={c1} stopOpacity={0.55} />
                      <stop offset="95%" stopColor={c1} stopOpacity={0.04} />
                    </linearGradient>
                  </defs>
                  <CartesianGrid vertical={false} stroke={gridStroke} />
                  <XAxis
                    dataKey="date"
                    tickLine={false}
                    axisLine={false}
                    tickMargin={8}
                    tick={axisTick}
                    tickFormatter={(v: string) => (v.length === 7 ? v.slice(2) : dayjs(v).format('MM-DD'))}
                  />
                  <YAxis domain={[0, 'auto']} allowDecimals={false} tickLine={false} axisLine={false} width={36} tick={axisTick} />
                  <Tooltip cursor={false} content={(p) => <ChartTip {...p} titleKey="date" formatValue={people} />} />
                  <Area dataKey="count" type="monotone" baseValue={0} fill="url(#userRegFill)" stroke={c1} strokeWidth={2} />
                </AreaChart>
              </ChartFrame>
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title={t('ui_admin.analytics_negatives')} desc={t('ui_admin.analytics_negatives_hint')}>
              <ChartFrame>
                <BarChart data={data.daily_new_arrears} margin={{ left: 0, right: 12, top: 8 }}>
                  <CartesianGrid vertical={false} stroke={gridStroke} />
                  <XAxis dataKey="date" tickLine={false} axisLine={false} tickMargin={8} tick={axisTick} tickFormatter={(v: string) => dayjs(v).format('MM-DD')} />
                  <YAxis domain={[0, 'auto']} allowDecimals={false} tickLine={false} axisLine={false} width={36} tick={axisTick} />
                  <Tooltip cursor={false} content={(p) => <ChartTip {...p} titleKey="date" formatValue={organizations} />} />
                  <Bar dataKey="count" fill={c2} radius={[4, 4, 0, 0]} maxBarSize={28} />
                </BarChart>
              </ChartFrame>
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title={t('ui_admin.analytics_spend')} desc={t('ui_admin.analytics_spend_hint')}>
              {renderRankChart(data.daily_consumption_rank, c3, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title={t('ui_admin.analytics_month_spend')} desc={rankMonth.format('YYYY-MM')} spinning={monthLoading}>
              {renderRankChart(data.monthly_consumption_rank, c5, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title={t('ui_admin.analytics_month_topup')} desc={rankMonth.format('YYYY-MM')} spinning={monthLoading}>
              {renderRankChart(data.monthly_recharge_rank, c4, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title={t('ui_admin.analytics_topups')} desc={t('ui_admin.analytics_topups_hint')}>
              {renderRankChart(data.total_recharge_rank, c2, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title={t('ui_admin.analytics_models')}
              desc={modelDescMap[modelRange]}
              spinning={modelLoading || (modelRange === 'month' && monthLoading)}
              extra={
                <Select<ModelRange>
                  size={isMobile ? "middle" : "small"}
                  aria-label={t('ui_admin.analytics_models')}
                  disabled={loading || modelLoading || monthLoading}
                  value={modelRange}
                  onChange={(v) => void handleModelRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: 'month', label: t('ui_admin.analytics_monthly') },
                    { value: 'today', label: t('user_analytics.range_today') },
                    { value: '30d', label: t('user_analytics.range_30d') },
                    { value: 'all', label: t('ui_admin.analytics_lifetime') },
                  ]}
                />
              }
            >
              {renderRankChart(data.model_consumption_rank, c1, money, true)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title={t('ui_admin.analytics_audience')}
              desc={modelUserDescMap[modelUserRange]}
              spinning={modelUserLoading}
              extra={
                <Select<ModelUserRange>
                  size={isMobile ? "middle" : "small"}
                  aria-label={t('ui_admin.analytics_audience')}
                  disabled={loading || modelUserLoading}
                  value={modelUserRange}
                  onChange={(v) => void handleModelUserRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: '3d', label: t('user_analytics.range_3d') },
                    { value: 'today', label: t('user_analytics.range_today_short') },
                    { value: '7d', label: t('user_analytics.range_7d') },
                    { value: '30d', label: t('user_analytics.range_30d_short') },
                  ]}
                />
              }
            >
              {renderRankChart(data.model_user_rank, c2, people, true)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title={t('ui_admin.analytics_invites')}
              desc={referralDescMap[referralRange]}
              spinning={referralLoading || (referralRange === 'month' && monthLoading)}
              extra={
                <Select<ModelRange>
                  size={isMobile ? "middle" : "small"}
                  aria-label={t('ui_admin.analytics_invites')}
                  disabled={loading || referralLoading || monthLoading}
                  value={referralRange}
                  onChange={(v) => void handleReferralRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: 'all', label: t('ui_admin.analytics_lifetime') },
                    { value: 'month', label: t('ui_admin.analytics_monthly') },
                    { value: '30d', label: t('user_analytics.range_30d') },
                    { value: 'today', label: t('user_analytics.range_today') },
                  ]}
                />
              }
            >
              {renderRankChart(data.referral_user_rank, c3, organizations)}
            </AnalyticsCard>
          </Col>
        </Row>
      </Spin>}
    </div>
  );
};

export default UserAnalytics;
