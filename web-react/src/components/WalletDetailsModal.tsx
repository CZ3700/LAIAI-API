import React, { useCallback, useEffect, useState } from 'react';
import {
  Button,
  Card,
  Col,
  DatePicker,
  Grid,
  Modal,
  Radio,
  Row,
  Spin,
  Statistic,
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import dayjs, { type Dayjs } from 'dayjs';
import { coreApi } from '../utils/request';
import { useThemeStore } from '../store/theme';
import useSettingsStore from '../store/settings';
import { formatApiDateTime } from '../utils/timedisplay';
import type { WalletTabKey } from './WalletBalanceDisplay';
import MobileCardList, { MobileCard, CardRow } from './MobileCardList';

const { Text } = Typography;

type PresetKey = 'today' | 'yesterday' | 'thisMonth' | 'lastMonth' | 'thisYear' | 'lastHalfYear' | 'lastYear' | 'all';

const PRESET_OPTIONS: Array<{ key: PresetKey; label: string }> = [
  { key: 'today', label: '当日' },
  { key: 'yesterday', label: '前一日' },
  { key: 'thisMonth', label: '当月' },
  { key: 'lastMonth', label: '上月' },
  { key: 'thisYear', label: '当年' },
  { key: 'lastHalfYear', label: '最近半年' },
  { key: 'lastYear', label: '最近一年' },
  { key: 'all', label: '全部' },
];

const RECHARGE_TYPE_META: Record<string, { label: string; color: string }> = {
  online_recharge: { label: '在线充值', color: 'green' },
  admin_add: { label: '后台加款', color: 'blue' },
  admin_deduct: { label: '后台扣款', color: 'red' },
  admin_override: { label: '余额订正', color: 'gold' },
  gift: { label: '活动赠送/补偿', color: 'purple' },
  redemption: { label: '兑换码入账', color: 'cyan' },
  redemption_refund: { label: '兑换码退回', color: 'volcano' },
  ark_video_consume: { label: '方舟视频消费', color: 'default' },
  ark_video_refund: { label: '方舟视频退款', color: 'lime' },
};

function getPresetRange(key: PresetKey): [Dayjs, Dayjs] | null {
  const now = dayjs();
  switch (key) {
    case 'today':
      return [now.startOf('day'), now.endOf('day')];
    case 'yesterday': {
      const y = now.subtract(1, 'day');
      return [y.startOf('day'), y.endOf('day')];
    }
    case 'thisMonth':
      return [now.startOf('month'), now.endOf('month')];
    case 'lastMonth': {
      const lm = now.subtract(1, 'month');
      return [lm.startOf('month'), lm.endOf('month')];
    }
    case 'thisYear':
      return [now.startOf('year'), now.endOf('year')];
    case 'lastHalfYear':
      return [now.subtract(6, 'month').startOf('day'), now.endOf('day')];
    case 'lastYear':
      return [now.subtract(1, 'year').startOf('day'), now.endOf('day')];
    case 'all':
    default:
      return null;
  }
}

function getPrefix(preset: PresetKey | null): string {
  switch (preset) {
    case 'today':
      return '当日';
    case 'yesterday':
      return '前一日';
    case 'thisMonth':
      return '当月';
    case 'lastMonth':
      return '上月';
    case 'thisYear':
      return '当年';
    case 'lastHalfYear':
      return '近半年';
    case 'lastYear':
      return '近一年';
    case 'all':
      return '全部';
    default:
      return '筛选期内';
  }
}

interface WalletEntry {
  id: number;
  order_no?: string;
  recharge_type: string;
  amount: number;
  created_at: string;
  remark?: string;
  ref_type?: string;
}

interface WalletDetailsPayload {
  summary: {
    balance: number;
    commission_balance: number;
    total_spend: number;
    period_spend: number;
    period_recharge: number;
    period_gift: number;
    total_gift: number;
    period_redemption: number;
    period_admin_gift: number;
    period_commission_earned: number;
    period_commission_clawback: number;
    period_commission_transfer: number;
  };
  system_entries: WalletEntry[];
  gift_entries: WalletEntry[];
  commission_entries: WalletEntry[];
}

export interface WalletDetailsModalProps {
  user: any | null;
  initialTab?: WalletTabKey;
  onClose: () => void;
}

export const WalletDetailsModal: React.FC<WalletDetailsModalProps> = ({
  user,
  initialTab = 'system',
  onClose,
}) => {
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);

  const [activeTab, setActiveTab] = useState<WalletTabKey>(initialTab);
  const [activePreset, setActivePreset] = useState<PresetKey | null>('thisMonth');
  const [range, setRange] = useState<[Dayjs, Dayjs] | null>(() => getPresetRange('thisMonth'));
  const [loading, setLoading] = useState(false);
  const [details, setDetails] = useState<WalletDetailsPayload | null>(null);

  useEffect(() => {
    if (user) {
      setActiveTab(initialTab || 'system');
    }
  }, [user, initialTab]);

  const fetchDetails = useCallback(async () => {
    if (!user?.id) return;
    setLoading(true);
    try {
      const params: Record<string, string> = {};
      if (range && range[0] && range[1]) {
        params.start_date = range[0].format('YYYY-MM-DD');
        params.end_date = range[1].format('YYYY-MM-DD');
      }
      const res: any = await coreApi.get(`/admin/users/${user.id}/wallet-details`, { params });
      setDetails(res as WalletDetailsPayload);
    } catch {
      setDetails(null);
    } finally {
      setLoading(false);
    }
  }, [user?.id, range]);

  useEffect(() => {
    if (user?.id) {
      void fetchDetails();
    }
  }, [user?.id, fetchDetails]);

  const handlePresetClick = (key: PresetKey) => {
    setActivePreset(key);
    setRange(getPresetRange(key));
  };

  const handleReset = () => {
    setActivePreset('thisMonth');
    setRange(getPresetRange('thisMonth'));
  };

  const prefix = getPrefix(activePreset);
  const sum = details?.summary;
  const statCardStyle: React.CSSProperties = {
    background: isLight ? '#fafafa' : 'rgba(255,255,255,0.03)',
    border: `1px solid ${isLight ? '#e4e4e7' : '#27272a'}`,
    borderRadius: 8,
  };
  const statValStyle: React.CSSProperties = {
    fontSize: 16,
    fontWeight: 600,
    fontFamily: 'ui-monospace, monospace',
  };

  const makeColumns = (isCommission = false) => [
    {
      title: '订单号',
      dataIndex: 'order_no',
      width: 170,
      ellipsis: true,
      render: (v: string) =>
        v ? <Text code copyable={{ text: v }} style={{ fontSize: 11 }}>{v}</Text> : <Text type="secondary">-</Text>,
    },
    {
      title: '类型',
      dataIndex: 'recharge_type',
      width: 120,
      render: (v: string, r: WalletEntry) => {
        if (isCommission) {
          return <Tag color={r.amount >= 0 ? 'gold' : 'default'}>{r.ref_type || '佣金变动'}</Tag>;
        }
        const meta = RECHARGE_TYPE_META[v] || { label: r.ref_type || v || '流水', color: 'default' };
        return <Tag color={meta.color} style={{ margin: 0 }}>{meta.label}</Tag>;
      },
    },
    {
      title: '金额',
      dataIndex: 'amount',
      width: 130,
      render: (v: number) => {
        const num = Number(v || 0);
        const pos = num >= 0;
        return (
          <Text strong style={{ fontFamily: 'ui-monospace, monospace', color: pos ? '#16a34a' : '#dc2626' }}>
            {pos ? '+' : ''}{currencySymbol}{num.toFixed(6)}
          </Text>
        );
      },
    },
    {
      title: '时间',
      dataIndex: 'created_at',
      width: 160,
      render: (v: string) => (v ? formatApiDateTime(v) : '-'),
    },
    {
      title: '备注',
      dataIndex: 'remark',
      ellipsis: true,
      render: (v: string) => v || '-',
    },
  ];

  const renderStatRow = (items: Array<{ title: string; value: number }>) => (
    <Row gutter={[10, 10]} style={{ marginBottom: 14 }}>
      {items.map((it) => (
        <Col key={it.title} xs={12} md={6}>
          <Card size="small" style={statCardStyle} styles={{ body: { padding: '10px 12px' } }}>
            <Statistic
              title={<span style={{ fontSize: 12 }}>{it.title}</span>}
              value={Number(it.value || 0)}
              precision={6}
              prefix={currencySymbol}
              styles={{ content: statValStyle }}
            />
          </Card>
        </Col>
      ))}
    </Row>
  );

  const renderEntries = (entries: WalletEntry[], isCommission: boolean, emptyText: string) =>
    isMobile ? (
      <MobileCardList
        rowKey="id"
        dataSource={entries}
        compact
        pagination={{ pageSize: 8, size: 'small', showSizeChanger: false }}
        renderCard={(r: WalletEntry) => {
          const num = Number(r.amount || 0);
          const pos = num >= 0;
          const meta = isCommission
            ? { label: r.ref_type || '佣金变动', color: pos ? 'gold' : 'default' }
            : RECHARGE_TYPE_META[r.recharge_type] || { label: r.ref_type || r.recharge_type || '流水', color: 'default' };
          return (
            <MobileCard
              compact
              title={
                <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13, color: pos ? '#16a34a' : '#dc2626' }}>
                  {pos ? '+' : ''}{currencySymbol}{num.toFixed(6)}
                </Text>
              }
              extra={<Tag color={meta.color} style={{ margin: 0, fontSize: 11 }}>{meta.label}</Tag>}
            >
              <CardRow compact label="订单号">
                {r.order_no ? <Text code copyable={{ text: r.order_no }} style={{ fontSize: 11 }}>{r.order_no}</Text> : <Text type="secondary">-</Text>}
              </CardRow>
              <CardRow compact label="时间">{r.created_at ? formatApiDateTime(r.created_at) : '-'}</CardRow>
              {r.remark && <CardRow compact label="备注"><span style={{ wordBreak: 'break-word' }}>{r.remark}</span></CardRow>}
            </MobileCard>
          );
        }}
      />
    ) : (
      <Table
        size="small"
        rowKey="id"
        dataSource={entries}
        columns={makeColumns(isCommission)}
        scroll={{ x: 680 }}
        pagination={{ pageSize: 8, size: 'small', showSizeChanger: false }}
        locale={{ emptyText }}
      />
    );

  return (
    <Modal
      title={`${user?.display_name || user?.email || ''} 的钱包明细`}
      open={Boolean(user)}
      onCancel={onClose}
      footer={null}
      width={isMobile ? 'calc(100vw - 24px)' : 840}
      centered
      destroyOnHidden
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginBottom: 12 }}>
        <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
          <Radio.Group
            size="small"
            value={activePreset || undefined}
            onChange={(e) => handlePresetClick(e.target.value as PresetKey)}
            style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}
          >
            {PRESET_OPTIONS.map((p) => (
              <Radio.Button key={p.key} value={p.key}>
                {p.label}
              </Radio.Button>
            ))}
          </Radio.Group>
          <Button type="link" size="small" onClick={handleReset} style={{ paddingInline: 4 }}>
            重置
          </Button>
        </div>
        <DatePicker.RangePicker
          style={{ width: '100%' }}
          value={range}
          onChange={(vals) => {
            setActivePreset(null);
            setRange(vals && vals[0] && vals[1] ? [vals[0], vals[1]] : null);
          }}
        />
      </div>

      <Spin spinning={loading}>
        <Tabs
          activeKey={activeTab}
          onChange={(k) => setActiveTab(k as WalletTabKey)}
          items={[
            {
              key: 'system',
              label: '账户钱包明细',
              children: (
                <>
                  {renderStatRow([
                    { title: '当前账户余额', value: sum?.balance ?? Number(user?.balance || 0) },
                    { title: `${prefix}充值记录`, value: sum?.period_recharge ?? 0 },
                    { title: `${prefix}消费合计`, value: sum?.period_spend ?? 0 },
                    { title: '历史全部消费合计', value: sum?.total_spend ?? Number(user?.spend || 0) },
                  ])}
                  {renderEntries(details?.system_entries || [], false, '该期间暂无账户钱包明细')}
                </>
              ),
            },
            {
              key: 'gift',
              label: '赠额与活动明细',
              children: (
                <>
                  {renderStatRow([
                    { title: `${prefix}获赠合计`, value: sum?.period_gift ?? 0 },
                    { title: '历史累计获赠', value: sum?.total_gift ?? Number(user?.gift_received || 0) },
                    { title: `${prefix}兑换码入账`, value: sum?.period_redemption ?? 0 },
                    { title: `${prefix}活动/补偿入账`, value: sum?.period_admin_gift ?? 0 },
                  ])}
                  {renderEntries(details?.gift_entries || [], false, '该期间暂无赠额与活动明细')}
                </>
              ),
            },
            {
              key: 'commission',
              label: '佣金钱包明细',
              children: (
                <>
                  {renderStatRow([
                    { title: '当前佣金余额', value: sum?.commission_balance ?? Number(user?.commission_balance || 0) },
                    { title: `${prefix}返佣入账`, value: sum?.period_commission_earned ?? 0 },
                    { title: `${prefix}佣金扣回`, value: sum?.period_commission_clawback ?? 0 },
                    { title: `${prefix}划转支出`, value: sum?.period_commission_transfer ?? 0 },
                  ])}
                  {renderEntries(details?.commission_entries || [], true, '该期间暂无佣金钱包明细')}
                </>
              ),
            },
          ]}
        />
      </Spin>
    </Modal>
  );
};

export default WalletDetailsModal;
