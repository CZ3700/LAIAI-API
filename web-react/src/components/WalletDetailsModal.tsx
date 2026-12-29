import React, { useEffect, useState } from 'react';
import { Alert, Button, DatePicker, Grid, Modal, Select, Spin, Table, Typography } from 'antd';
import { useTranslation } from 'react-i18next';
import type { Dayjs } from 'dayjs';
import { coreApi } from '../utils/request';
import { formatApiDateTime, resolveTimedisplay } from '../utils/timedisplay';
import { timedisplayNow, toCalendarDateRangeParams } from '../utils/dateRangeParams';
import { toDisplayLocale } from '../utils/language';
import type { WalletTabKey } from './WalletBalanceDisplay';
import { walletAmount, walletEntryLabel } from './walletDisplay';
import MobileCardList, { MobileCard, CardRow } from './MobileCardList';
import './walletDetails.css';

const presetLabels = {
  today: 'logs.range_today', yesterday: 'logs.range_yesterday',
  thisMonth: 'logs.range_this_month', lastMonth: 'dashboard.last_month',
  thisYear: 'ui_shared.wallet_since_jan', lastHalfYear: 'ui_shared.wallet_half',
  lastYear: 'ui_shared.wallet_year', all: 'common.all',
};
type PresetKey = keyof typeof presetLabels;
const tabLabels = {
  system: 'ui_shared.wallet_credit', gift: 'ui_shared.wallet_gifts', commission: 'ui_shared.wallet_commission',
};
const pageSize = 10;

function getPresetRange(key: PresetKey): [Dayjs, Dayjs] | null {
  const now = timedisplayNow();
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
  system_total: number;
  gift_total: number;
  commission_total: number;
  system_entries: WalletEntry[];
  gift_entries: WalletEntry[];
  commission_entries: WalletEntry[];
}

export interface WalletDetailsModalProps {
  user: { id: number; display_name?: string; email?: string } | null;
  initialTab?: WalletTabKey;
  onClose: () => void;
}

export function WalletDetailsModal({ user, initialTab = 'system', onClose }: WalletDetailsModalProps) {
  const { t } = useTranslation();
  return (
    <Modal
      title={<div className="wallet-title">
        {t('ui_shared.wallet_title')} <span>{user?.display_name || user?.email}</span>
      </div>}
      open={Boolean(user)}
      onCancel={onClose}
      footer={null}
      width={840}
      centered
      destroyOnHidden
    >
      {user && <WalletActivity key={user.id} userId={user.id} initialTab={initialTab} />}
    </Modal>
  );
}

function WalletActivity({ userId, initialTab }: { userId: number; initialTab: WalletTabKey }) {
  const { t, i18n } = useTranslation();
  const locale = toDisplayLocale(i18n.language);
  const mobile = !Grid.useBreakpoint().md;
  const [tab, setTab] = useState(initialTab);
  const [preset, setPreset] = useState<PresetKey | null>('thisMonth');
  const [range, setRange] = useState(() => getPresetRange('thisMonth'));
  const [page, setPage] = useState(1);
  const [retry, setRetry] = useState(0);
  const [details, setDetails] = useState<WalletDetailsPayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setFailed(false);
    coreApi.get<unknown, WalletDetailsPayload>(`/admin/users/${userId}/wallet-details`, {
      params: { tab, page, page_size: pageSize, ...toCalendarDateRangeParams(range) },
      signal: controller.signal,
      handleErrorInline: true,
    }).then((result) => {
      if (controller.signal.aborted) return;
      if (!result?.summary || !Array.isArray(result[`${tab}_entries`]) ||
          !Number.isInteger(result[`${tab}_total`])) {
        setFailed(true);
        return;
      }
      const last = Math.max(1, Math.ceil(result[`${tab}_total`] / pageSize));
      if (page > last) setPage(last);
      else setDetails(result);
    }).catch(() => {
      if (!controller.signal.aborted) setFailed(true);
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [userId, page, range, tab, retry]);

  function selectPeriod(value: PresetKey) {
    setPage(1);
    setPreset(value);
    setRange(getPresetRange(value));
  }

  function updateBoundary(side: 0 | 1, date: Dayjs | null) {
    if (!date) return selectPeriod('all');
    const start = side === 0 ? date : range?.[0];
    const end = side === 1 ? date : range?.[1];
    const valid = start && end && !start.isAfter(end, 'day');
    setRange(valid ? [start, end] : [date, date]);
    setPreset(null);
    setPage(1);
  }

  const sum = details?.summary;
  const stats = {
    system: [
      ['wallet_balance', sum?.balance], ['wallet_net', sum?.period_recharge],
      ['wallet_used', sum?.period_spend], ['wallet_spend', sum?.total_spend],
    ],
    gift: [
      ['wallet_net_gift', sum?.period_gift], ['wallet_credited', sum?.total_gift],
      ['wallet_code', sum?.period_redemption], ['wallet_other_gift', sum?.period_admin_gift],
    ],
    commission: [
      ['wallet_commission', sum?.commission_balance], ['wallet_earned', sum?.period_commission_earned],
      ['wallet_claw', sum?.period_commission_clawback], ['wallet_out', sum?.period_commission_transfer],
    ],
  } as const;
  const entries = details?.[`${tab}_entries`] || [];
  const pagination = {
    current: page, pageSize, total: details?.[`${tab}_total`], showSizeChanger: false,
    onChange: setPage, size: 'small' as const, hideOnSinglePage: true,
  };
  const type = (r: WalletEntry) => t(walletEntryLabel(r, tab === 'commission'));
  const order = (r: WalletEntry) => r.order_no
    ? <Typography.Text code copyable={{ text: r.order_no }}>{r.order_no}</Typography.Text> : '—';
  const amount = (r: WalletEntry) => (
    <strong className={r.amount > 0 ? 'wallet-in' : r.amount < 0 ? 'wallet-out' : undefined}>
      {walletAmount(r.amount, locale, true)}
    </strong>
  );

  return (
    <div className="wallet-activity">
      <div className="wallet-range">
        <Select
          aria-label={t('ui_shared.wallet_period')}
          placeholder={t('dashboard.custom')}
          value={preset}
          options={Object.entries(presetLabels).map(([value, key]) => ({ value, label: t(key) }))}
          onChange={selectPeriod}
          popupMatchSelectWidth={false}
        />
        <div className="wallet-bounds">
          {([0, 1] as const).map((side) => {
            const label = t(side === 0 ? 'logs.start_date' : 'logs.end_date');
            return <DatePicker
              key={side} aria-label={label} placeholder={label} value={range?.[side] || null}
              onChange={(date) => updateBoundary(side, date)} inputReadOnly={mobile}
              suffixIcon={mobile ? null : undefined}
            />;
          })}
        </div>
        <Button type="text" onClick={() => selectPeriod('thisMonth')}>{t('logs.reset')}</Button>
      </div>
      <div className="wallet-tabs">
        {(Object.keys(tabLabels) as WalletTabKey[]).map((key) => (
          <button key={key} type="button" aria-pressed={tab === key}
            onClick={() => { setTab(key); setPage(1); }}>
            {t(tabLabels[key])}
          </button>
        ))}
      </div>
      <div className="wallet-results" aria-busy={loading}>
        {loading ? <Spin /> : failed ? (
          <Alert type="error" message={t('ui_shared.wallet_error')} action={
            <Button onClick={() => setRetry((x) => x + 1)}>{t('common.try_again')}</Button>
          } />
        ) : <>
          <dl className="wallet-stats">
            {stats[tab].map(([label, value]) => <div key={label}>
              <dt>{t('ui_shared.' + label)}</dt><dd>{walletAmount(value, locale)}</dd>
            </div>)}
          </dl>
          <p className="wallet-zone">
            USD · {resolveTimedisplay()} {tab === 'system' && t('ui_shared.wallet_history')}
          </p>
          {mobile ? (
            <MobileCardList
              dataSource={entries} pagination={pagination} paginationMode="remote" rowKey="id" compact
              renderCard={(entry) => (
                <MobileCard title={type(entry)} extra={amount(entry)} compact>
                  <CardRow compact label={t('wallet.order_no')}>{order(entry)}</CardRow>
                  <CardRow compact label={t('common.time')}>{formatApiDateTime(entry.created_at)}</CardRow>
                  {entry.remark && <CardRow compact label={t('common.remark')}>{entry.remark}</CardRow>}
                </MobileCard>
              )}
            />
          ) : (
            <Table<WalletEntry> rowKey="id" size="small" scroll={{ x: 680 }} pagination={pagination}
              dataSource={entries}
              columns={[
                { title: t('wallet.order_no'), render: (_, r) => order(r) },
                { title: t('common.type'), render: (_, r) => type(r) },
                { title: t('finance.amount'), align: 'right', render: (_, r) => amount(r) },
                { title: t('common.time'), render: (_, r) => formatApiDateTime(r.created_at) },
                { title: t('common.remark'), dataIndex: 'remark' },
              ]}
            />
          )}
        </>}
      </div>
    </div>
  );
}

export default WalletDetailsModal;
