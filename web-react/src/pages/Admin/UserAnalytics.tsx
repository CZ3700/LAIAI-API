import React, { useEffect, useState } from 'react';
import { Card, Col, DatePicker, Grid, Row, Select, Spin, Typography, theme } from 'antd';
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
import useSettingsStore from '../../store/settings';
import request from '../../utils/request';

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

function formatMoney(value: number, symbol: string): string {
  const n = Number(value) || 0;
  const abs = Math.abs(n);
  if (abs >= 1_000_000) return `${symbol}${(n / 1_000_000).toFixed(1)}M`;
  if (abs >= 10_000) return `${symbol}${(n / 1_000).toFixed(1)}K`;
  if (abs > 0 && abs < 0.01) return `${symbol}${n.toFixed(4)}`;
  return `${symbol}${n.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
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

export const UserAnalytics: React.FC = () => {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const chartHeight = isMobile ? 230 : 280;

  const [data, setData] = useState<UserAnalyticsData>(EMPTY);
  const [loading, setLoading] = useState(true);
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

  const AnalyticsCard: React.FC<{
    title: string;
    desc: string;
    extra?: React.ReactNode;
    spinning?: boolean;
    children: React.ReactNode;
  }> = ({ title, desc, extra, spinning, children }) => (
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

  useEffect(() => {
    let cancelled = false;
    (async () => {
      setLoading(true);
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
        if (!cancelled && res) {
          setData({ ...EMPTY, ...res });
        }
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleRegRangeChange = async (next: RegRange) => {
    setRegRange(next);
    setRegLoading(true);
    try {
      const res: any = await request.get('/users/analytics', { params: { reg_range: next, scope: 'reg' } });
      if (res) setData((p) => ({ ...p, daily_registrations: res.daily_registrations || [] }));
    } finally {
      setRegLoading(false);
    }
  };

  const handleRankMonthChange = async (next: dayjs.Dayjs) => {
    const normalized = next.startOf('month');
    setRankMonth(normalized);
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
        setData((p) => ({
          ...p,
          monthly_consumption_rank: res.monthly_consumption_rank || [],
          monthly_recharge_rank: res.monthly_recharge_rank || [],
          ...(modelRange === 'month' ? { model_consumption_rank: res.model_consumption_rank || [] } : {}),
          ...(referralRange === 'month' ? { referral_user_rank: res.referral_user_rank || [] } : {}),
        }));
      }
    } finally {
      setMonthLoading(false);
    }
  };

  const handleModelRangeChange = async (next: ModelRange) => {
    setModelRange(next);
    setModelLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { month: rankMonth.format('YYYY-MM'), model_range: next, scope: 'model' },
      });
      if (res) setData((p) => ({ ...p, model_consumption_rank: res.model_consumption_rank || [] }));
    } finally {
      setModelLoading(false);
    }
  };

  const handleModelUserRangeChange = async (next: ModelUserRange) => {
    setModelUserRange(next);
    setModelUserLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { model_user_range: next, scope: 'model_user' },
      });
      if (res) setData((p) => ({ ...p, model_user_rank: res.model_user_rank || [] }));
    } finally {
      setModelUserLoading(false);
    }
  };

  const handleReferralRangeChange = async (next: ModelRange) => {
    setReferralRange(next);
    setReferralLoading(true);
    try {
      const res: any = await request.get('/users/analytics', {
        params: { month: rankMonth.format('YYYY-MM'), referral_range: next, scope: 'referral' },
      });
      if (res) setData((p) => ({ ...p, referral_user_rank: res.referral_user_rank || [] }));
    } finally {
      setReferralLoading(false);
    }
  };

  const people = (n: number) => `${n} 人`;
  const money = (n: number) => {
    const num = Number(n) || 0;
    const abs = Math.abs(num);
    if (abs > 0 && abs < 0.01) {
      return `${currencySymbol}${num.toLocaleString('zh-CN', { minimumFractionDigits: 4, maximumFractionDigits: 4 })}`;
    }
    return `${currencySymbol}${num.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
  };
  const empty = t('user_analytics.empty', '暂无数据');

  const renderRankChart = (items: RankItem[], fill: string, fmt: (n: number) => string, isModel = false) => {
    if (!items.length) return <EmptyHint text={empty} />;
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
            tickFormatter={fmt === money ? (v: number) => formatMoney(v, currencySymbol) : undefined}
          />
          <YAxis
            type="category"
            dataKey="name"
            width={isMobile ? 84 : isModel ? 132 : 112}
            interval={0}
            tickLine={false}
            axisLine={false}
            tick={axisTick}
            tickFormatter={isModel ? shortModelName : shortName}
          />
          <Tooltip cursor={false} content={(p) => <ChartTip {...p} titleKey="name" formatValue={fmt} />} />
          <Bar dataKey="amount" fill={fill} radius={[0, 4, 4, 0]} maxBarSize={18}>
            <LabelList dataKey="amount" position="right" fill={token.colorTextSecondary} fontSize={12} formatter={(v: any) => fmt(Number(v))} />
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
    '30d': '最新30天新注册用户',
    current_month: '当月新注册用户',
    monthly: '最近12个月按月新注册用户',
    '60d': '最新60天新注册用户',
    '90d': '最新90天新注册用户',
  };

  const modelDescMap: Record<ModelRange, string> = {
    month: `${rankMonth.format('YYYY-MM')} 模型消费前 10 名`,
    today: '今日模型消费前 10 名',
    '30d': '最近 30 天模型消费前 10 名',
    all: '累计模型消费前 10 名',
  };

  const modelUserDescMap: Record<ModelUserRange, string> = {
    '3d': '最近 3 天模型调用用户数前 10 名',
    today: '今日模型调用用户数前 10 名',
    '7d': '最近 7 天模型调用用户数前 10 名',
    '30d': '最近 30 天模型调用用户数前 10 名',
  };

  const referralDescMap: Record<ModelRange, string> = {
    all: '累计关联下级组织数前 10 名',
    month: `${rankMonth.format('YYYY-MM')} 新增关联组织数前 10 名`,
    '30d': '最近 30 天新增关联组织数前 10 名',
    today: '今日新增关联组织数前 10 名',
  };

  return (
    <div>
      <div style={{ marginBottom: 16, display: 'flex', justifyContent: 'space-between', alignItems: 'flex-end', gap: 12, flexWrap: 'wrap' }}>
        <div>
          <Title level={4} style={{ margin: 0 }}>{t('menu.user_analytics', '用户数据分析')}</Title>
          <Text type="secondary">每日注册与每日新增欠费展示最近 30 天，排行榜默认取前 10 名</Text>
        </div>
        <div>
          <div style={{ fontSize: 12, marginBottom: 4, color: token.colorTextSecondary }}>月排行</div>
          <DatePicker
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

      <Spin spinning={loading}>
        <Row gutter={[16, 16]}>
          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title="每日注册"
              desc={regDescMap[regRange]}
              spinning={regLoading}
              extra={
                <Select<RegRange>
                  size="small"
                  value={regRange}
                  onChange={(v) => void handleRegRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: '30d', label: '最近30天' },
                    { value: 'current_month', label: '当月' },
                    { value: 'monthly', label: '按月' },
                    { value: '60d', label: '60天' },
                    { value: '90d', label: '90天' },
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
            <AnalyticsCard title="每日新增欠费用户" desc="最近30天，当天结束时新进入欠费的账户">
              <ChartFrame>
                <BarChart data={data.daily_new_arrears} margin={{ left: 0, right: 12, top: 8 }}>
                  <CartesianGrid vertical={false} stroke={gridStroke} />
                  <XAxis dataKey="date" tickLine={false} axisLine={false} tickMargin={8} tick={axisTick} tickFormatter={(v: string) => dayjs(v).format('MM-DD')} />
                  <YAxis domain={[0, 'auto']} allowDecimals={false} tickLine={false} axisLine={false} width={36} tick={axisTick} />
                  <Tooltip cursor={false} content={(p) => <ChartTip {...p} titleKey="date" formatValue={people} />} />
                  <Bar dataKey="count" fill={c2} radius={[4, 4, 0, 0]} maxBarSize={28} />
                </BarChart>
              </ChartFrame>
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title="每日消费排行" desc="今日平台消费前 10 名">
              {renderRankChart(data.daily_consumption_rank, c3, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title="月平台消费前 10" desc={rankMonth.format('YYYY-MM')} spinning={monthLoading}>
              {renderRankChart(data.monthly_consumption_rank, c5, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title="月充值金额前 10" desc={rankMonth.format('YYYY-MM')} spinning={monthLoading}>
              {renderRankChart(data.monthly_recharge_rank, c4, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard title="充值总和排行" desc="累计充值金额前 10 名">
              {renderRankChart(data.total_recharge_rank, c2, money)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title="模型消费排行"
              desc={modelDescMap[modelRange]}
              spinning={modelLoading || (modelRange === 'month' && monthLoading)}
              extra={
                <Select<ModelRange>
                  size="small"
                  value={modelRange}
                  onChange={(v) => void handleModelRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: 'month', label: '按月' },
                    { value: 'today', label: '今日' },
                    { value: '30d', label: '最近30天' },
                    { value: 'all', label: '累计' },
                  ]}
                />
              }
            >
              {renderRankChart(data.model_consumption_rank, c1, money, true)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title="模型使用人数排行榜"
              desc={modelUserDescMap[modelUserRange]}
              spinning={modelUserLoading}
              extra={
                <Select<ModelUserRange>
                  size="small"
                  value={modelUserRange}
                  onChange={(v) => void handleModelUserRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: '3d', label: '最近3天' },
                    { value: 'today', label: '今天' },
                    { value: '7d', label: '7天' },
                    { value: '30d', label: '30天' },
                  ]}
                />
              }
            >
              {renderRankChart(data.model_user_rank, c2, people, true)}
            </AnalyticsCard>
          </Col>

          <Col xs={24} md={12} xl={8}>
            <AnalyticsCard
              title="推荐人关联用户数排行榜"
              desc={referralDescMap[referralRange]}
              spinning={referralLoading || (referralRange === 'month' && monthLoading)}
              extra={
                <Select<ModelRange>
                  size="small"
                  value={referralRange}
                  onChange={(v) => void handleReferralRangeChange(v)}
                  popupMatchSelectWidth={false}
                  options={[
                    { value: 'all', label: '累计' },
                    { value: 'month', label: '按月' },
                    { value: '30d', label: '最近30天' },
                    { value: 'today', label: '今日' },
                  ]}
                />
              }
            >
              {renderRankChart(data.referral_user_rank, c3, people)}
            </AnalyticsCard>
          </Col>
        </Row>
      </Spin>
    </div>
  );
};

export default UserAnalytics;
