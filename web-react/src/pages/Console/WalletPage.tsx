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
import { useDisplayCurrency, type MoneyValue } from './useDisplayCurrency';
import { currencyFormatter } from './displayCurrency';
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
  const returnedOrder = searchParams.get('order_no');
  const cancelled = searchParams.get('status') === 'cancel';
  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs] | null>(null);
  const [provider, setProvider] = useState<string>();
  const [status, setStatus] = useState<string>();
  const [loadError, setLoadError] = useState(false);
  const [showRedeem, setShowRedeem] = useState(false);
  const [loading, setLoading] = useState(true);
  const [wallet, setWallet] = useState<any>({});
  const [recharges, setRecharges] = useState<RechargeRecord[]>([]);
  const [ledger, setLedger] = useState<LedgerPage>({ rows: [] });
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [ledgerError, setLedgerError] = useState(false);
  const ledgerRequest = useRef(0);
  const walletRequest = useRef(0);
  const [catalog, setCatalog] = useState(() => paymentCatalog({ methods: [] }));
  const { methods, amounts, tiers } = catalog;
  const [methodsError, setMethodsError] = useState(false);
  const [ordersError, setOrdersError] = useState(false);
  const [checkout, setCheckout] = useState<Checkout | null>(null);
  const [topupOpen, setTopupOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [redeemCode, setRedeemCode] = useState('');
  const [redeeming, setRedeeming] = useState(false);
  const [form] = Form.useForm();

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
      const [wRes, rRes, mRes] = await Promise.all([
        request.get('/user/wallet'),
        request.get<unknown, { data: RechargeRecord[] }>('/user/recharge_records').catch(() => null),
        coreApi.get<unknown, PaymentMethods>('/payment/methods').then(paymentCatalog).catch(() => null),
      ]);
      if (version !== walletRequest.current) return;
      setWallet(wRes || {});
      setOrdersError(!Array.isArray(rRes?.data));
      if (Array.isArray(rRes?.data)) {
        setRecharges(rRes.data);
        setCheckout(previous => {
          if (!previous) return null;
          const entry = rRes.data.find(row => row.order_no === previous.order);
          return entry && orderStatus(entry.status) !== 'pending' ? null : previous;
        });
      }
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

  useEffect(() => {
    if (!checkout) return;
    const refreshAfterPayment = () => void loadData();
    window.addEventListener('focus', refreshAfterPayment);
    return () => window.removeEventListener('focus', refreshAfterPayment);
  }, [checkout]);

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
  const returnedRecord = returnedOrder ? recharges.find(row => row.order_no === returnedOrder) : undefined;
  const checkoutRecord = checkout && recharges.find(row => row.order_no === checkout.order);
  const returnedStatus = returnedRecord && orderStatus(returnedRecord.status);
  const clearReturn = () => {
    const next = new URLSearchParams(searchParams);
    next.delete('order_no');
    next.delete('status');
    setSearchParams(next, { replace: true });
  };
  const start = dateRange?.[0].format('YYYY-MM-DD');
  const end = dateRange?.[1].format('YYYY-MM-DD');
  const filtered = recharges.filter(row => {
    if (provider && row.provider !== provider) return false;
    if (status && orderStatus(row.status) !== status) return false;
    if (!start || !end) return true;
    const day = formatApiDateTime(walletTime(row.created_at), 'YYYY-MM-DD');
    return day >= start && day <= end;
  });
  const ledgerPagination = listPagination({
    ...ledger.pagination,
    showSizeChanger: false,
    showQuickJumper: !isMobile,
    hideOnSinglePage: true,
    onChange: ledger.pagination ? loadLedger : undefined,
  });
  const orderPagination = listPagination({
    pageSize: 10,
    showSizeChanger: false,
    showQuickJumper: false,
    hideOnSinglePage: true,
  });
  const formatTime = (value: number | string) => formatApiDateTime(walletTime(value));
  const ledgerKind = (kind?: string) => {
    if (kind === 'credit') return t('wallet.filter_increase');
    if (kind === 'debit') return t('wallet.filter_decrease');
    return kind || '—';
  };
  const summaryAmount = (label: string, value: MoneyValue, precision: number) => (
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
  const ledgerAmount = (value: MoneyValue, precision: number, signed = false) => (
    <span className="wallet-amount">
      {usd.format(value, precision, signed)}
      {converted && value != null && (
        <small className="wallet-reference">≈{preference.format(value, precision, signed)}</small>
      )}
    </span>
  );
  const ledgerDelta = (value: string | number) => (
    <strong className="wallet-delta" data-credit={Number(value) > 0}>
      {ledgerAmount(value, 6, true)}
    </strong>
  );

  const orderFilters = (
    <div className="wallet-filters">
      <DatePicker.RangePicker
        value={dateRange}
        onChange={dates => setDateRange(dates?.[0] && dates[1] ? [dates[0], dates[1]] : null)}
        inputReadOnly={isMobile}
        placeholder={[t('logs.start_date'), t('logs.end_date')]}
      />
      <Select
        allowClear
        aria-label={t('wallet.provider')}
        placeholder={t('wallet.provider')}
        value={provider}
        onChange={setProvider}
        options={[...new Set(recharges.map(row => row.provider).filter(Boolean))].map(value => ({ value, label: value }))}
      />
      <Select
        allowClear
        aria-label={t('common.status')}
        placeholder={t('common.status')}
        value={status}
        onChange={setStatus}
        options={[...new Set(recharges.map(row => orderStatus(row.status)).filter(Boolean))]
          .map(value => ({ value, label: orderStatuses[value] ?? value }))}
      />
      {(provider || status || dateRange) && (
        <Button type="text" onClick={() => {
          setProvider(undefined);
          setStatus(undefined);
          setDateRange(null);
        }}>{t('logs.reset')}</Button>
      )}
      {recharges.length > 0 && (
        <small aria-live="polite">
          {provider || status || dateRange
            ? t('common.total_records', { total: filtered.length }) + ' / ' + recharges.length
            : t('dashboard.recent_logs_count', { count: recharges.length })}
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
            loading={loading || preference.loading} onClick={() => { void loadData(); void preference.reload(); }} />
        </Space>
      </header>
      {!checkout && !loadError && !loading && !ordersError && (returnedOrder || cancelled) && (
        <Alert
          type={returnedStatus === 'paid' ? 'success' : 'info'}
          title={returnedRecord
            ? <Space wrap><Typography.Text copyable>{returnedRecord.order_no}</Typography.Text>{renderStatus(returnedRecord.status)}</Space>
            : t('wallet.recharge_records')}
          description={cancelled && (!returnedStatus || returnedStatus === 'pending')
            ? copy.paymentInterrupted : !returnedRecord ? copy.paymentUnconfirmed : undefined}
          action={returnedStatus !== 'paid' && <Button onClick={loadData}>{t('common.refresh')}</Button>}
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
                {summaryAmount(t('wallet.balance'), wallet.balance, 4)}
                <Space wrap>
                  {payEnabled && (
                    <Button type="primary" icon={<Plus size={16} />} disabled={!methods.length} onClick={() => setTopupOpen(true)}>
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
                {summaryAmount(t('wallet.held'), wallet.held, 4)}
                {summaryAmount(t('wallet.total_recharged'), wallet.total_recharged, 2)}
                {summaryAmount(t('wallet.total_consumed'), wallet.total_consumed, 4)}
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
            <Alert type={methodsError ? 'warning' : 'info'} showIcon
              title={methodsError ? t('recharge.pay_info_fail') : copy.noMethods}
              action={<Button onClick={loadData}>{t('common.try_again')}</Button>}
            />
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
                  <Alert type="error" title={t('common.fetch_failed')} action={<Button onClick={loadData}>{t('common.try_again')}</Button>} />
                ) : (
                  <>
                    {recharges.length >= 100 && <Typography.Paragraph type="secondary">{copy.recentOrders}</Typography.Paragraph>}
                    {orderFilters}
                    {isMobile ? (
                      <MobileCardList
                        loading={loading}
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
                        loading={loading}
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
                label: t('wallet.ledger', '资金流水 (Ledger)'),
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
                        <CardRow label={t('wallet.balance_after', '结余 ($)')}>{ledgerAmount(row.balance_after, 4)}</CardRow>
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
                        render: (v: string | number) => ledgerAmount(v, 4),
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
