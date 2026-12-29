import { Link, useSearchParams } from 'react-router-dom';
import { Gift, Plus, RefreshCw } from 'lucide-react';
import '../Shared/consoleFlow.css';
import './accountPages.css';
import React, { useEffect, useRef, useState } from 'react';
import type { Dayjs } from 'dayjs';
import { listPagination } from '../../components/ListPagination';
import {
  readLedgerPage, walletTime, orderStatus, paymentCatalog, paymentAction, paymentAmount, topupPayload,
  type LedgerPage, type RechargeRecord, type PaymentMethods, type PaymentAction,
} from './walletRecords';
import { estimateCredit, checkoutCredit, type BonusTier } from './topupBonus';
import { accountCopy } from '../Auth/accountCopy';
import { currencyCopy } from './currencyCopy';
import { useOrderHistory } from './useOrderHistory';
import { useDisplayCurrency, type MoneyValue } from './useDisplayCurrency';
import { currencyFormatter, walletPlaces } from './displayCurrency';
import type { AccountUsage } from '../Dashboard/firstUse';
import { rememberPaymentOrder } from './PaymentReturn';
import {
  Button,
  DatePicker,
  Form,
  Grid,
  Input,
  InputNumber,
  Modal,
  Skeleton,
  Select,
  Space,
  Statistic,
  Table,
  Tabs,
  Tag,
  Typography,
  Alert,
  message,
} from 'antd';
import { useTranslation } from 'react-i18next';
import request, { coreApi } from '../../utils/request';
import { formatApiDateTime } from '../../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow } from '../../components/MobileCardList';

const usd = currencyFormatter('USD', null);
type Wallet = AccountUsage & { pay_enabled?: boolean; redemption_enabled?: boolean };

type Checkout = PaymentAction & {
  credit: ReturnType<typeof checkoutCredit>;
  hadTiers: boolean;
};

function CreditEstimate({ credit, tiers = [], hadTiers = false }: {
  credit: ReturnType<typeof checkoutCredit> & { threshold?: string } | null;
  tiers?: BonusTier[];
  hadTiers?: boolean;
}) {
  const { i18n } = useTranslation();
  const copy = accountCopy(i18n.language);
  const showBonus = tiers.length > 0 || hadTiers || Boolean(credit && credit.bonus !== '0.00');
  if (!credit && !tiers.length) return null;
  return (
    <div className="wallet-credit-estimate">
      {tiers.length > 0 && (
        <Space size={[4, 6]} wrap>
          <Typography.Text type="secondary">{copy.bonusTiers}</Typography.Text>
          {tiers.map(tier => (
            <Tag key={tier.minUsd} color={tier.minUsd === credit?.threshold ? 'green' : undefined}>
              ≥ ${tier.minUsd} · +{tier.percent}%
            </Tag>
          ))}
        </Space>
      )}
      {credit && (
        <div aria-live="polite" className="wallet-credit-total">
          <Typography.Text strong>{copy.estimatedCredit} ${credit.total}</Typography.Text>
          {showBonus && <Typography.Text>${credit.amount} + ${credit.bonus} ({copy.bonus})</Typography.Text>}
        </div>
      )}
      {showBonus && <Typography.Text type="secondary">{copy.bonusHint}</Typography.Text>}
    </div>
  );
}

export const WalletPage: React.FC = () => {
  const { t, i18n } = useTranslation();
  const copy = accountCopy(i18n.language);
  const preference = useDisplayCurrency();
  const labels = currencyCopy(i18n.language);
  const converted = preference.currency === 'CNY';
  const screens = Grid.useBreakpoint();
  const [searchParams, setSearchParams] = useSearchParams();
  const isMobile = screens.md === false;
  const activeTab = searchParams.get('tab') === 'ledger' ? 'ledger' : 'recharges';
  const rawOrder = searchParams.get('order_no') ?? '';
  const returnedOrder = /^[\w.-]{1,128}$/.test(rawOrder) ? rawOrder : undefined;
  const cancelled = searchParams.get('status') === 'cancel';
  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs] | null>(null);
  const [provider, setProvider] = useState<string>();
  const [status, setStatus] = useState<string>();
  const [loadError, setLoadError] = useState(false);
  const [showRedeem, setShowRedeem] = useState(false);
  const [loading, setLoading] = useState(true);
  const [wallet, setWallet] = useState<Partial<Wallet>>({});
  const [orderPage, setOrderPage] = useState(1);
  const [ledger, setLedger] = useState<LedgerPage>({ rows: [] });
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [ledgerError, setLedgerError] = useState(false);
  const ledgerRequest = useRef(0);
  const walletRequest = useRef(0);
  const [catalog, setCatalog] = useState(() => paymentCatalog({ methods: [] }));
  const { methods, amounts, tiers } = catalog;
  const [methodsError, setMethodsError] = useState(false);
  const [checkout, setCheckout] = useState<Checkout | null>(null);
  const [topupOpen, setTopupOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [redeemCode, setRedeemCode] = useState('');
  const [redeeming, setRedeeming] = useState(false);
  const [form] = Form.useForm();
  const { history, loading: ordersLoading, error: ordersError, refresh: refreshOrders } = useOrderHistory({
    page: orderPage, provider, status,
    start_date: dateRange?.[0].format('YYYY-MM-DD'),
    end_date: dateRange?.[1].format('YYYY-MM-DD'),
    focus_order: checkout?.order || returnedOrder,
  });
  const focused = history?.focused;
  const checkoutRecord = checkout && focused?.order_no === checkout.order ? focused : undefined;
  const returnedRecord = focused?.order_no === returnedOrder ? focused : undefined;
  const filtered = history?.rows ?? [];

  const loadLedger = async (page: number) => {
    const version = ++ledgerRequest.current;
    setLedgerLoading(true);
    setLedgerError(false);
    try {
      const data = await coreApi.get<unknown, Parameters<typeof readLedgerPage>[0]>('/ledger', { params: { page } });
      if (version === ledgerRequest.current) setLedger(readLedgerPage(data));
    } catch {
      if (version === ledgerRequest.current) setLedgerError(true);
    } finally {
      if (version === ledgerRequest.current) setLedgerLoading(false);
    }
  };

  const loadData = async () => {
    const version = ++walletRequest.current;
    setLoading(true);
    try {
      setLoadError(false);
      void loadLedger(1);
      const [wRes, mRes] = await Promise.all([
        request.get<unknown, Wallet>('/user/wallet', { handleErrorInline: true }),
        coreApi.get<unknown, PaymentMethods>('/payment/methods', { handleErrorInline: true }).then(paymentCatalog).catch(() => null),
      ]);
      if (version !== walletRequest.current) return;
      setWallet(wRes || {});
      setCatalog(mRes ?? paymentCatalog({ methods: [] }));
      setMethodsError(!mRes);
    } catch {
      if (version === walletRequest.current) setLoadError(true);
    } finally {
      if (version === walletRequest.current) setLoading(false);
    }
  };

  useEffect(() => {
    void loadData();
    return () => { walletRequest.current++; ledgerRequest.current++; };
  }, []);

  const refreshWallet = () => {
    void loadData();
    refreshOrders();
  };

  useEffect(() => {
    if (!checkout) return;
    if (checkoutRecord && orderStatus(checkoutRecord.status) !== 'pending') {
      setCheckout(null);
      setSearchParams(previous => {
        const next = new URLSearchParams(previous);
        next.set('order_no', checkout.order);
        next.delete('status');
        return next;
      }, { replace: true });
      return;
    }
    window.addEventListener('focus', refreshWallet);
    return () => window.removeEventListener('focus', refreshWallet);
  }, [checkout, checkoutRecord]);

  const handleTopup = async (values: Parameters<typeof topupPayload>[0]) => {
    if (creating || !payEnabled || !methods.some(method => method.value === values.provider)) return;
    setCreating(true);
    try {
      const res = await coreApi.post<unknown, Parameters<typeof paymentAction>[0]>('/payment/create', topupPayload(values));
      if (!res?.order_no) {
        message.error(t('recharge.pay_info_fail'));
        return;
      }
      setCheckout({
        ...paymentAction(res),
        credit: checkoutCredit(values.amount_usd, res.bonus_usd),
        hadTiers: tiers.length > 0,
      });
      setTopupOpen(false);
      form.resetFields();
      void loadData();
    } catch {
      // handled
    } finally {
      setCreating(false);
    }
  };

  const handleRedeem = async () => {
    if (redeeming) return;
    const code = redeemCode.trim();
    if (!code) {
      message.warning(t('wallet.redeem_empty', '请输入兑换码'));
      return;
    }
    setRedeeming(true);
    try {
      const res: any = await request.post('/redemptions/redeem', { code });
      if (!res?.ok) {
        message.error(t('common.action_failed'));
        return;
      }
      const successKey = res?.code_type === 'model_voucher'
        ? 'coupon_records.redeem_success_voucher'
        : 'coupon_records.redeem_success_sys';
      message.success(res?.amount == null ? t('common.success') : t(successKey, { amount: `$${Number(res.amount).toFixed(4)}` }));
      setRedeemCode('');
      await loadData();
    } catch {
      // handled by interceptor
    } finally {
      setRedeeming(false);
    }
  };

  const payEnabled = wallet.pay_enabled !== false && catalog.enabled;
  const redemptionEnabled = Boolean(wallet.redemption_enabled);

  const orderStatuses: Record<string, string> = {
    paid: t('orders.status_paid'),
    pending: t('orders.status_unpaid'),
    failed: t('logs.fail'),
    expired: t('tokens.reason_expired'),
  };
  const renderStatus = (value: RechargeRecord['status']) => {
    const key = orderStatus(value);
    return <Tag color={key === 'paid' ? 'success' : key === 'failed' ? 'error' : 'default'}>{orderStatuses[key] ?? key}</Tag>;
  };
  const returnedStatus = returnedRecord && orderStatus(returnedRecord.status);
  const clearReturn = () => {
    const next = new URLSearchParams(searchParams);
    next.delete('order_no');
    next.delete('status');
    setSearchParams(next, { replace: true });
  };
  const ledgerPagination = listPagination({
    ...ledger.pagination,
    showSizeChanger: false,
    showQuickJumper: !isMobile,
    hideOnSinglePage: true,
    onChange: ledger.pagination ? loadLedger : undefined,
  });
  const orderPagination = listPagination({
    pageSize: 10,
    ...history?.pagination,
    onChange: history?.pagination ? setOrderPage : undefined,
    showSizeChanger: false,
    showQuickJumper: !isMobile,
    hideOnSinglePage: true,
  });
  const formatTime = (value: number | string) => formatApiDateTime(walletTime(value));
  const ledgerKind = (kind?: string) => {
    if (kind === 'credit') return t('wallet.filter_increase');
    if (kind === 'debit') return t('wallet.filter_decrease');
    if (kind === 'capture' || kind === 'grant' || kind === 'expire') return labels[kind];
    return kind || '—';
  };
  const summaryAmount = (label: string, value: MoneyValue, precision = walletPlaces(value)) => (
    <Statistic
      title={label.replace(/\s*[(（]\$[)）]$/, '')}
      value={value ?? '—'}
      formatter={() => (
        <>
          {converted && value != null ? '≈' : ''}{preference.format(value, precision)}
          {converted && value != null && <small className="wallet-reference">{usd.format(value, precision)}</small>}
        </>
      )}
    />
  );
  const ledgerAmount = (value: MoneyValue, signed = false) => (
    <span className="wallet-amount">
      {usd.format(value, walletPlaces(value), signed)}
      {converted && value != null && (
        <small className="wallet-reference">≈{preference.format(value, walletPlaces(value), signed)}</small>
      )}
    </span>
  );
  const ledgerDelta = (value: string | number) => (
    <strong className="wallet-delta" data-credit={Number(value) > 0}>
      {ledgerAmount(value, true)}
    </strong>
  );

  const orderFilters = (
    <div className="wallet-filters">
      <DatePicker.RangePicker
        value={dateRange}
        onChange={dates => {
          setOrderPage(1);
          setDateRange(dates?.[0] && dates[1] ? [dates[0], dates[1]] : null);
        }}
        inputReadOnly={isMobile}
        placeholder={[t('logs.start_date'), t('logs.end_date')]}
      />
      <Select
        allowClear
        aria-label={t('wallet.provider')}
        placeholder={t('wallet.provider')}
        value={provider}
        onChange={value => { setOrderPage(1); setProvider(value); }}
        options={history?.providers.map(value => ({ value, label: value }))}
      />
      <Select
        allowClear
        aria-label={t('common.status')}
        placeholder={t('common.status')}
        value={status}
        onChange={value => { setOrderPage(1); setStatus(value); }}
        options={history?.statuses.map(value => ({ value, label: orderStatuses[value] ?? value }))}
      />
      {(provider || status || dateRange) && (
        <Button type="text" onClick={() => {
          setOrderPage(1);
          setProvider(undefined);
          setStatus(undefined);
          setDateRange(null);
        }}>{t('logs.reset')}</Button>
      )}
      {!ordersLoading && !ordersError && (
        <small aria-live="polite">
          {t('common.total_records', { total: history?.pagination?.total ?? filtered.length })}
        </small>
      )}
    </div>
  );

  return (
    <div className="account-page wallet-page">
      <header className="flow-bar">
        <h1>{t('wallet.title')}</h1>
        <Space size={12}>
          <Link to="/logs/all" className="flow-link">{t('tokens.view_usage_logs')}</Link>
          <Button type="text" aria-label={t('common.refresh')} title={t('common.refresh')} icon={<RefreshCw size={16} />}
            loading={loading || ordersLoading || preference.loading} onClick={() => { refreshWallet(); void preference.reload(); }} />
        </Space>
      </header>
      {!checkout && !loadError && !loading && !ordersError && !ordersLoading && (returnedOrder || cancelled) && (
        <Alert
          type={returnedStatus === 'paid' ? 'success' : 'info'}
          title={returnedRecord
            ? <Space wrap><Typography.Text copyable>{returnedRecord.order_no}</Typography.Text>{renderStatus(returnedRecord.status)}</Space>
            : t('wallet.recharge_records')}
          description={cancelled && (!returnedStatus || returnedStatus === 'pending')
            ? copy.paymentInterrupted : !returnedRecord ? copy.paymentUnconfirmed : undefined}
          action={returnedStatus !== 'paid' && <Button onClick={refreshWallet}>{t('common.refresh')}</Button>}
          closable
          onClose={clearReturn}
        />
      )}
      {checkout && (
        <Alert
          type={checkout.url || checkout.requirements ? 'info' : 'warning'}
          title={t('wallet.order_created')}
          closable
          onClose={() => setCheckout(null)}
          description={
            <Space orientation="vertical" style={{ maxWidth: '100%' }}>
              <Typography.Text copyable>{checkout.order}</Typography.Text>
              {checkoutRecord?.pay_amount != null && checkoutRecord.pay_currency && (
                <Typography.Text>{copy.amountDue} {paymentAmount(checkoutRecord)}</Typography.Text>
              )}
              <CreditEstimate credit={checkout.credit} hadTiers={checkout.hadTiers} />
              {checkout.url ? (
                <Button type="primary" href={checkout.url} onClick={() => rememberPaymentOrder(checkout.order)}>
                  {t('recharge.go_pay')}
                </Button>
              ) : checkout.requirements ? (
                <>
                  <Typography.Text>{copy.requirements}</Typography.Text>
                  <Typography.Paragraph copyable code style={{ overflowWrap: 'anywhere' }}>{checkout.requirements}</Typography.Paragraph>
                </>
              ) : <Typography.Text>{t('recharge.pay_info_fail')}</Typography.Text>}
            </Space>
          }
        />
      )}
      {loadError ? (
        <Alert type="error" showIcon message={t('common.fetch_failed')} action={<Button onClick={loadData}>{t('common.try_again')}</Button>} />
      ) : (
        <>
          <section className="wallet-summary flow-ledger" aria-label={t('wallet.balance')}>
            <Skeleton active loading={loading} paragraph={{ rows: 2 }}>
              <div className="wallet-funds">
                <div>
                  {wallet.available_balance == null
                    ? summaryAmount(t('wallet.balance'), wallet.balance)
                    : summaryAmount(labels.available, wallet.available_balance)}
                  {wallet.available_balance != null && Number(wallet.held) > 0 && (
                    <small className="wallet-reference">{t('wallet.balance')} {usd.format(wallet.balance, walletPlaces(wallet.balance))}</small>
                  )}
                </div>
                <Space wrap>
                  {payEnabled && methods.length > 0 && (
                    <Button type="primary" icon={<Plus size={16} />} onClick={() => setTopupOpen(true)}>
                      {t('wallet.topup')}
                    </Button>
                  )}
                  {redemptionEnabled && (
                    <Button icon={<Gift size={16} />} aria-expanded={showRedeem} onClick={() => setShowRedeem(open => !open)}>
                      {t('wallet.redeem_title')}
                    </Button>
                  )}
                </Space>
              </div>
              <div className="wallet-totals">
                {summaryAmount(t('wallet.held'), wallet.held)}
                {summaryAmount(t('wallet.total_recharged'), wallet.total_recharged)}
                {summaryAmount(t('wallet.total_consumed'), wallet.total_consumed)}
              </div>
            </Skeleton>
          </section>
          {converted && (
            <Typography.Text type="secondary" className="wallet-rate">
              1 USD ≈ {preference.cnyPerUsd} CNY · {labels.reference}
            </Typography.Text>
          )}
          {!payEnabled && !loading && (
            <Alert type="warning" showIcon message={t('wallet.pay_disabled_notice')} />
          )}
          {payEnabled && !loading && !methods.length && (
            methodsError ? <Alert type="warning" showIcon title={t('recharge.pay_info_fail')}
              action={<Button onClick={loadData}>{t('common.try_again')}</Button>} />
              : <Typography.Text type="secondary" className="wallet-rate">{copy.noMethods}</Typography.Text>
          )}
          {redemptionEnabled && showRedeem && (
            <Space.Compact className="wallet-redeem">
              <Input
                aria-label={t('wallet.redeem_title')}
                placeholder={t('wallet.redeem_placeholder')}
                value={redeemCode}
                onChange={e => setRedeemCode(e.target.value)}
                onPressEnter={handleRedeem}
                allowClear
              />
              <Button type="primary" loading={redeeming} onClick={handleRedeem}>
                {t('wallet.redeem_btn')}
              </Button>
            </Space.Compact>
          )}
          <Tabs
            className="wallet-history"
            activeKey={activeTab}
            onChange={tab => {
              const next = new URLSearchParams(searchParams);
              next.set('tab', tab);
              setSearchParams(next, { replace: true });
            }}
            items={[
              {
                key: 'recharges',
                label: t('wallet.recharge_records', '充值订单'),
                children: ordersError ? (
                  <Alert type="error" title={t('common.fetch_failed')} action={<Button onClick={refreshOrders}>{t('common.try_again')}</Button>} />
                ) : (
                  <>
                    {history?.limited && <Typography.Paragraph type="secondary">{copy.recentOrders}</Typography.Paragraph>}
                    {orderFilters}
                    {isMobile ? (
                      <MobileCardList
                        loading={ordersLoading}
                        rowKey="id"
                        dataSource={filtered}
                        pagination={orderPagination}
                        renderCard={row => (
                          <MobileCard
                            title={<Typography.Text code style={{ fontSize: 12 }}>{row.order_no}</Typography.Text>}
                            extra={renderStatus(row.status)}
                          >
                            <CardRow label={t('wallet.amount_col', '金额 ($)')}>
                              <Typography.Text strong>{usd.format(row.amount_usd, 2)}</Typography.Text>
                            </CardRow>
                            <CardRow label={labels.payAmount}>{paymentAmount(row)}</CardRow>
                            <CardRow label={t('wallet.provider', '支付渠道')}>{row.provider || '-'}</CardRow>
                            <CardRow label={t('common.time', '创建时间')}>{formatTime(row.created_at)}</CardRow>
                          </MobileCard>
                        )}
                      />
                    ) : (
                      <Table
                        loading={ordersLoading}
                        rowKey="id"
                        dataSource={filtered}
                        pagination={orderPagination}
                        scroll={{ x: 'max-content' }}
                        columns={[
                          { title: t('common.time', '创建时间'), dataIndex: 'created_at', render: formatTime },
                          { title: t('wallet.order_no', '订单号'), dataIndex: 'order_no', render: (v: string) => <Typography.Text code>{v}</Typography.Text> },
                          { title: t('wallet.provider', '支付渠道'), dataIndex: 'provider' },
                          {
                            title: t('wallet.amount_col', '金额 ($)'),
                            dataIndex: 'amount_usd',
                            align: 'right',
                            render: (v: string | number) => usd.format(v, 2),
                          },
                          {
                            title: labels.payAmount,
                            align: 'right',
                            render: (_, row) => paymentAmount(row),
                          },
                          {
                            title: t('common.status', '状态'),
                            dataIndex: 'status',
                            render: renderStatus,
                          },
                        ]}
                      />
                    )}
                  </>
                ),
              },
              {
                key: 'ledger',
                label: t('wallet.ledger', '资金流水'),
                children: ledgerError ? (
                  <Alert type="error" message={t('common.fetch_failed')} action={<Button onClick={() => loadLedger(1)}>{t('common.try_again')}</Button>} />
                ) : isMobile ? (
                  <MobileCardList
                    loading={ledgerLoading}
                    rowKey="id"
                    dataSource={ledger.rows}
                    pagination={ledgerPagination}
                    renderCard={row => (
                      <MobileCard
                        title={<Tag>{ledgerKind(row.kind || row.entry_type)}</Tag>}
                        extra={ledgerDelta(row.delta)}
                      >
                        <CardRow label={t('wallet.balance_after', '结余 ($)')}>{ledgerAmount(row.balance_after)}</CardRow>
                        <CardRow label={t('common.remark', '说明')}>
                          <span style={{ wordBreak: 'break-word' }}>{row.reason || row.description || '—'}</span>
                        </CardRow>
                        <CardRow label={t('common.time', '时间')}>{formatTime(row.created_at)}</CardRow>
                      </MobileCard>
                    )}
                  />
                ) : (
                  <Table
                    loading={ledgerLoading}
                    rowKey="id"
                    dataSource={ledger.rows}
                    pagination={ledgerPagination}
                    scroll={{ x: 'max-content' }}
                    columns={[
                      { title: t('common.time', '时间'), dataIndex: 'created_at', render: formatTime },
                      { title: t('common.type', '类型'), render: (_, row) => <Tag>{ledgerKind(row.kind || row.entry_type)}</Tag> },
                      {
                        title: t('wallet.delta', '变动 ($)'),
                        dataIndex: 'delta',
                        align: 'right',
                        render: ledgerDelta,
                      },
                      {
                        title: t('wallet.balance_after', '结余 ($)'),
                        dataIndex: 'balance_after',
                        align: 'right',
                        render: (v: string | number) => ledgerAmount(v),
                      },
                      { title: t('common.remark', '说明'), render: (_, row) => <span className="wallet-reason">{row.reason || row.description || '—'}</span> },
                    ]}
                  />
                ),
              },
            ]}
          />
        </>
      )}

      <Modal
        title={t('wallet.topup', '在线充值')}
        open={topupOpen}
        onCancel={() => { if (!creating) setTopupOpen(false); }}
        onOk={() => form.submit()}
        okButtonProps={{ disabled: !methods.length || !payEnabled }}
        cancelButtonProps={{ disabled: creating }}
        confirmLoading={creating}
      >
        <Form form={form} layout="vertical" initialValues={{ amount_usd: '10' }} onFinish={handleTopup} disabled={creating}>
          <Form.Item name="amount_usd" label={t('wallet.amount_usd', '充值金额 ($)')} rules={[{ required: true }]}
            extra={amounts.length > 0 && (
              <Space wrap size={[6, 4]} style={{ marginTop: 8 }}>
                {amounts.map(amount => (
                  <Button size="small" key={amount} onClick={() => form.setFieldValue('amount_usd', String(amount))}>${amount}</Button>
                ))}
              </Space>
            )}
          >
            <InputNumber stringMode min="1" max="10000" style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="provider" label={t('wallet.method', '支付方式')} rules={[{ required: true }]}>
            <Select
              placeholder={t('wallet.select_method', '请选择在线支付渠道')}
              options={methods}
            />
          </Form.Item>
          <Form.Item noStyle shouldUpdate={(before, after) => before.amount_usd !== after.amount_usd}>
            {({ getFieldValue }) => <CreditEstimate credit={estimateCredit(getFieldValue('amount_usd'), tiers)} tiers={tiers} />}
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
};

export default WalletPage;
