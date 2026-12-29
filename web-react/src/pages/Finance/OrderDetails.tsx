import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  Table,
  Card,
  Typography,
  Space,
  Input,
  Button,
  Tag,
  Select,
  Grid,
  List,
} from 'antd';
import { listPagination, useListPager } from '../../components/ListPagination';
import {
  SyncOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import PageHeader from '../../components/PageHeader';
import './financeRecords.css';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { QueryGuard } from '../../utils/queryGuard';
import { formatChannelAmount, formatLedgerUsd, isFinanceReport, orderStatusOptions } from './financeDisplay';
import { formatApiDateTime } from '../../utils/timedisplay';
import { defaultMonthRange, toTimeRangeParams } from '../../utils/dateRangeParams';
import LogDateTimeRangePicker from '../../components/LogDateTimeRangePicker';
import type { Dayjs } from 'dayjs';

const { Text } = Typography;

interface OrderRecord {
  id: number;
  out_trade_no: string;
  user_id: string;
  username: string;
  uid: string;
  payment_method: string;
  amount: number;
  pay_amount?: number | null;
  pay_currency?: string | null;
  status: string;
  trade_no: string | null;
  created_at: string;
  paid_at: string | null;
}

const methodLabels: Record<string, string> = {
  stripe: 'Stripe', epay: 'EPay', paypal: 'PayPal', crypto: 'Crypto', alipay: 'Alipay',
  wechat: 'WeChat Pay', hyperbc: 'HyperBC', bonuspay: 'BonusPay',
};

const OrderDetails: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const statusOptions = orderStatusOptions(t);
  const statusLabel = (status: string) => statusOptions.find((option) => option.value === status)?.label || status;
  const methodLabel = (method: string) => {
    if (method === 'alipay') return t('recharge.alipay');
    if (method === 'wechat') return t('recharge.wechat_pay');
    return methodLabels[method] || method;
  };
  const [data, setData] = useState<OrderRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [total, setTotal] = useState(0);
  const [totalAmount, setTotalAmount] = useState<number>(0);
  const [paymentMethods, setPaymentMethods] = useState<string[]>([]);
  const { page, pageSize, setPage, onChange } = useListPager();
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<string | undefined>();
  const [methodFilter, setMethodFilter] = useState<string | undefined>();
  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs] | null>(() => defaultMonthRange());

  const query = useRef(new QueryGuard());
  const fetchData = useCallback(async () => {
    const signal = query.current.begin();
    setLoadFailed(false);
    setLoading(true);
    try {
      const resp = await (request.get('/finance/orders', {
        signal,
        params: {
          page,
          per_page: pageSize,
          user_id: search || undefined,
          status: statusFilter,
          payment_method: methodFilter,
          ...toTimeRangeParams(dateRange),
        },
      }) as unknown as Promise<{
        data: OrderRecord[];
        total: number;
        total_amount: number;
        payment_methods?: string[];
      }>);
      if (signal.aborted) return;
      if (!isFinanceReport(resp)) throw new Error('Incomplete financial report');
      setData(resp.data);
      setTotal(resp.total);
      setTotalAmount(resp.total_amount);
      if (Array.isArray(resp.payment_methods)) {
        setPaymentMethods(resp.payment_methods);
      } else if (!methodFilter) {
        setPaymentMethods(
          Array.from(new Set((resp.data || []).map((r) => r.payment_method).filter(Boolean)))
        );
      }
    } catch {
      if (signal.aborted) return;
      setLoadFailed(true);
      setData([]);
      setTotal(0);
      setTotalAmount(0);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [page, pageSize, search, statusFilter, methodFilter, dateRange]);

  const methodOptions = Array.from(new Set(paymentMethods.filter(Boolean))).map((method) => ({
    label: methodLabel(method), value: method,
  }));

  useEffect(() => {
    void fetchData();
    return () => query.current.dispose();
  }, [fetchData]);

  const columns = [
    {
      title: t('finance.order_no', { defaultValue: '订单号' }),
      dataIndex: 'out_trade_no',
      key: 'out_trade_no',
      width: 220,
      render: (text: string) => (
        <Text
          copyable
          style={{
            display: 'inline-flex',
            alignItems: 'center',
            whiteSpace: 'nowrap',
            fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
            fontSize: 11,
            letterSpacing: '-0.2px',
          }}
        >
          {text}
        </Text>
      ),
    },
    {
      title: t('finance.user_info'),
      key: 'user',
      width: 150,
      render: (_: unknown, record: OrderRecord) => (
        <Space vertical size={0}>
          <Text strong>{record.username || '-'}</Text>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {record.uid ? `UID: ${record.uid}` : '-'}
          </Text>
        </Space>
      ),
    },
    {
      title: t('wallet.provider'),
      dataIndex: 'payment_method',
      key: 'payment_method',
      width: 100,
      render: (method: string) => <Tag>{methodLabel(method)}</Tag>,
    },
    {
      title: t('ui_shared.channel_amount'),
      key: 'pay_amount',
      width: 130,
      render: (_: unknown, record: OrderRecord) => (
        <Text style={{ color: 'var(--ui-ink)', whiteSpace: 'nowrap' }}>
          {formatChannelAmount(record)}
        </Text>
      ),
    },
    {
      title: t('orders.col_amount'),
      dataIndex: 'amount',
      key: 'amount',
      width: 140,
      render: (val: number) => (
        <Text strong style={{ color: 'var(--ui-ink)', whiteSpace: 'nowrap' }}>
          {formatLedgerUsd(val)}
        </Text>
      ),
    },
    {
      title: t('finance.status'),
      dataIndex: 'status',
      key: 'status',
      width: 150,
      render: (status: string) => <Tag>{statusLabel(status)}</Tag>,
    },
    {
      title: t('ui_shared.transaction_id'),
      dataIndex: 'trade_no',
      key: 'trade_no',
      render: (text: string | null) =>
        text ? (
          <Text
            copyable
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              whiteSpace: 'nowrap',
              fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
              fontSize: 11,
              letterSpacing: '-0.2px',
            }}
          >
            {text}
          </Text>
        ) : (
          <Text type="secondary" style={{ fontSize: 11 }}>
            -
          </Text>
        ),
    },
    {
      title: t('orders.created_time_label'),
      dataIndex: 'created_at',
      key: 'created_at',
      width: 170,
      render: (text: string) => formatApiDateTime(text),
    },
    {
      title: t('orders.paid_time_label'),
      dataIndex: 'paid_at',
      key: 'paid_at',
      width: 170,
      render: (text: string | null) =>
        text ? (
          formatApiDateTime(text)
        ) : (
          <Text type="secondary">-</Text>
        ),
    },
  ];

  return (
    <div className="finance-records">
      <PageHeader
        title={t('finance.order_title')}
        marginBottom={16}
        description={<>{t('ui_shared.ledger_total')} <Text strong>{loading || loadFailed ? '—' : formatLedgerUsd(totalAmount)}</Text></>}
        extra={<Button icon={<SyncOutlined />} loading={loading} onClick={fetchData}>{t('common.refresh')}</Button>}
      />
      <div className="finance-record-filters">
        <LogDateTimeRangePicker
          value={dateRange}
          onChange={(val) => {
            setDateRange(val);
            setPage(1);
          }}
          isAdmin
          className="finance-record-range"
        />
        <Select
          placeholder={t('invoices_page.col_payment')}
          allowClear
          value={statusFilter}
          onChange={(val) => {
            setStatusFilter(val);
            setPage(1);
          }}
          style={{ width: 178 }}
          options={statusOptions}
        />
        <Select
          placeholder={t('wallet.provider')}
          allowClear
          value={methodFilter}
          onChange={(val) => {
            setMethodFilter(val);
            setPage(1);
          }}
          style={{ width: 120 }}
          options={methodOptions}
        />
        <Input
          placeholder={t('ui_shared.order_lookup')}
          prefix={<SearchOutlined />}
          value={search}
          onChange={(e) => {
            setSearch(e.target.value);
            setPage(1);
          }}
          onPressEnter={fetchData}
          allowClear
          style={{ width: 260 }}
        />
      </div>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
        {t('ui_shared.order_source')}
      </Typography.Paragraph>
      {loadFailed ? (
        <Alert type="error" title={t('ui_shared.ledger_error')} />
      ) : screens.xs ? (
        <List
          dataSource={data}
          loading={loading}
          pagination={listPagination({
            total,
            current: page,
            pageSize,
            onChange,
            size: 'small',
          })}
          renderItem={(record) => {
            return (
              <List.Item style={{ padding: '0 0 8px 0', border: 'none' }}>
                <Card
                  size="small"
                  style={{
                    width: '100%',
                    borderRadius: 8,
                    boxShadow: 'none',
                  }}
                  title={<Text strong>{record.username || '-'}</Text>}
                  extra={<Tag>{statusLabel(record.status)}</Tag>}
                >
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {t('wallet.order_no')}
                    </Text>
                    <Text
                      copyable
                      style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        whiteSpace: 'normal', overflowWrap: 'anywhere', maxWidth: '72%',
                        fontFamily:
                          'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
                        fontSize: 11,
                        letterSpacing: '-0.2px',
                      }}
                    >
                      {record.out_trade_no}
                    </Text>
                  </div>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      UID
                    </Text>
                    <Text style={{ fontSize: 12 }}>{record.uid || '-'}</Text>
                  </div>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {t('wallet.provider')}
                    </Text>
                    <Tag style={{ margin: 0, maxWidth: '70%', whiteSpace: 'normal', overflowWrap: 'anywhere' }}>
                      {methodLabel(record.payment_method)}
                    </Tag>
                  </div>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {t('ui_shared.channel_amount')}
                    </Text>
                    <Text style={{ fontSize: 12, color: 'var(--ui-ink)' }}>
                      {formatChannelAmount(record)}
                    </Text>
                  </div>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {t('orders.col_amount')}
                    </Text>
                    <Text strong style={{ color: 'var(--ui-ink)' }}>
                      {formatLedgerUsd(record.amount)}
                    </Text>
                  </div>
                  {record.trade_no && (
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'center',
                        marginBottom: 4,
                      }}
                    >
                      <Text type="secondary" style={{ fontSize: 12 }}>
                        {t('ui_shared.transaction_id')}
                      </Text>
                      <Text
                        copyable
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          whiteSpace: 'normal', overflowWrap: 'anywhere', maxWidth: '72%',
                          fontFamily:
                            'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
                          fontSize: 11,
                          letterSpacing: '-0.2px',
                        }}
                      >
                        {record.trade_no}
                      </Text>
                    </div>
                  )}
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      marginBottom: 4,
                    }}
                  >
                    <Text type="secondary" style={{ fontSize: 12 }}>
                      {t('orders.created_time_label')}
                    </Text>
                    <Text style={{ fontSize: 12 }}>
                      {formatApiDateTime(record.created_at)}
                    </Text>
                  </div>
                  {record.paid_at && (
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        marginBottom: 4,
                      }}
                    >
                      <Text type="secondary" style={{ fontSize: 12 }}>
                        {t('orders.paid_time_label')}
                      </Text>
                      <Text style={{ fontSize: 12 }}>
                        {formatApiDateTime(record.paid_at)}
                      </Text>
                    </div>
                  )}
                </Card>
              </List.Item>
            );
          }}
        />
      ) : (
        <Table
          dataSource={data}
          columns={columns}
          rowKey="id"
          className="compact-table"
          loading={loading}
          pagination={listPagination({
            total,
            current: page,
            pageSize,
            onChange,
          })}
          size="small"
          scroll={{ x: 'max-content' }}
        />
      )}
    </div>
  );
};

export default OrderDetails;
