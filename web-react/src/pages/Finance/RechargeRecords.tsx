import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Table, Card, Typography, Space, Input, Button, Tag, Select, Grid, List } from 'antd';
import { listPagination, useListPager } from '../../components/ListPagination';
import { SyncOutlined, SearchOutlined } from '@ant-design/icons';
import PageHeader from '../../components/PageHeader';
import './financeRecords.css';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { QueryGuard } from '../../utils/queryGuard';
import { formatLedgerUsd, isFinanceReport, ledgerFilterTypes } from './financeDisplay';
import { formatApiDateTime } from '../../utils/timedisplay';
import { defaultMonthRange, toTimeRangeParams } from '../../utils/dateRangeParams';
import LogDateTimeRangePicker from '../../components/LogDateTimeRangePicker';
import { rechargeTypeLabel, extractOrderNo, cleanRemark } from '../../utils/rechargeType';
import type { Dayjs } from 'dayjs';

const { Text } = Typography;
const { Option } = Select;

interface RechargeRecord {
  id: number;
  user_id: string;
  username: string;
  uid: string;
  amount: number;
  recharge_type: string;
  order_no?: string | null;
  remark: string | null;
  operator: string | null;
  created_at: string;
  referrer_uid?: string;
  referrer_username?: string;
}

const RechargeRecords: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const [data, setData] = useState<RechargeRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [total, setTotal] = useState(0);
  const { page, pageSize, setPage, onChange } = useListPager();
  const [search, setSearch] = useState('');
  const [referrerSearch, setReferrerSearch] = useState('');
  const [rechargeTypes, setRechargeTypes] = useState<string[]>([]);
  const [selectedType, setSelectedType] = useState<string | undefined>();
  const [totalAmount, setTotalAmount] = useState<number>(0);
  const [dateRange, setDateRange] = useState<[Dayjs, Dayjs] | null>(() => defaultMonthRange());

  const typeLabel = (type: string) => {
    const labels: Record<string, string> = {
      online_recharge: t('wallet.online_recharge'),
      admin_add: t('ui_shared.wallet_admin_add'),
      admin_deduct: t('ui_shared.wallet_admin_deduct'),
      admin_override: t('ui_shared.wallet_override'),
    };
    return labels[type] || rechargeTypeLabel(type);
  };

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    request.get<unknown, string[]>('/finance/recharge_types', { signal })
      .then((types) => {
        if (!signal.aborted && Array.isArray(types)) setRechargeTypes(ledgerFilterTypes(types));
      })
      .catch(() => { if (!signal.aborted) setRechargeTypes([]); });
    return () => controller.abort();
  }, []);

  const query = useRef(new QueryGuard());
  const fetchData = useCallback(async () => {
    const signal = query.current.begin();
    setLoadFailed(false);
    setLoading(true);
    try {
      const resp = await (request.get('/finance/recharges', {
        signal,
        params: {
          page,
          per_page: pageSize,
          user_id: search || undefined,
          referrer: referrerSearch || undefined,
          recharge_type: selectedType || undefined,
          ...toTimeRangeParams(dateRange),
        }
      }) as unknown as Promise<{ data: RechargeRecord[]; total: number; total_amount: number }>);
      if (signal.aborted) return;
      if (!isFinanceReport(resp)) throw new Error('Incomplete financial report');
      setData(resp.data);
      setTotal(resp.total);
      setTotalAmount(resp.total_amount);
    } catch {
      if (signal.aborted) return;
      setLoadFailed(true);
      setData([]);
      setTotal(0);
      setTotalAmount(0);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [page, pageSize, search, referrerSearch, selectedType, dateRange]);

  useEffect(() => {
    void fetchData();
    return () => query.current.dispose();
  }, [fetchData]);

  const columns = [
    {
      title: t('finance.order_no', { defaultValue: '订单号' }),
      key: 'order_no',
      width: 220,
      render: (_: unknown, record: RechargeRecord) => {
        const orderNo = extractOrderNo(record);
        if (orderNo) {
          return (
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
              {orderNo}
            </Text>
          );
        }
        return <Text type="secondary" style={{ fontSize: 11 }}>-</Text>;
      },
    },
    {
      title: t('finance.user_info'),
      key: 'user',
      render: (record: RechargeRecord) => (
        <Space vertical size={0}>
          <Text strong>{record.username || '-'}</Text>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {record.uid ? `UID: ${record.uid}` : '-'}
          </Text>
        </Space>
      ),
    },
    {
      title: t('ui_shared.ledger_kind'),
      dataIndex: 'recharge_type',
      key: 'recharge_type',
      render: (type: string) => (
        <Tag>{typeLabel(type)}</Tag>
      ),
    },
    {
      title: t('finance.amount'),
      dataIndex: 'amount',
      key: 'amount',
      render: (val: number) => (
        <Text strong style={{ color: val >= 0 ? 'var(--ui-ink)' : 'var(--ui-danger, #ad4732)' }}>
          {formatLedgerUsd(val)}
        </Text>
      ),
    },
    {
      title: t('logs.time'),
      dataIndex: 'created_at',
      key: 'created_at',
      width: 180,
      render: (text: string) => formatApiDateTime(text),
    },
    {
      title: t('ui_shared.ledger_referrer'),
      key: 'referrer',
      render: (record: RechargeRecord) => {
        if (!record.referrer_uid) return '-';
        return (
          <Space vertical size={0}>
            <Text strong>{record.referrer_username || '-'}</Text>
            <Text type="secondary" style={{ fontSize: 12 }}>
              UID: {record.referrer_uid}
            </Text>
          </Space>
        );
      },
    },
    {
      title: t('finance.remark', { defaultValue: '备注' }),
      dataIndex: 'remark',
      key: 'remark',
      render: (_: unknown, record: RechargeRecord) => {
        const cleaned = cleanRemark(record.remark, record.order_no);
        return <Text style={{ fontSize: 12 }}>{cleaned || '-'}</Text>;
      },
    },
    {
      title: t('ui_shared.ledger_source'),
      dataIndex: 'operator',
      key: 'operator',
      render: (text: string) => text || '-',
    },
  ];

  return (
    <div className="finance-records">
      <PageHeader
        title={t('finance.recharge_title')}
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
          className="finance-type-filter"
          placeholder={t('ui_shared.ledger_kind')}
          disabled={rechargeTypes.length === 0}
          allowClear
          value={selectedType}
          onChange={(val) => {
            setSelectedType(val);
            setPage(1);
          }}
          style={{ width: 140 }}
        >
          {rechargeTypes.map(rt => (
            <Option key={rt} value={rt}>{rt === 'gift' ? (t('ui_shared.ledger_gifts')) : typeLabel(rt)}</Option>
          ))}
        </Select>
        <Input
          placeholder={t('ui_shared.ledger_lookup')}
          prefix={<SearchOutlined />}
          value={search}
          onChange={e => {
            setSearch(e.target.value);
            setPage(1);
          }}
          onPressEnter={fetchData}
          allowClear
          style={{ width: 200 }}
        />
        <Input
          placeholder={t('ui_shared.ledger_by')}
          prefix={<SearchOutlined />}
          value={referrerSearch}
          onChange={e => {
            setReferrerSearch(e.target.value);
            setPage(1);
          }}
          onPressEnter={fetchData}
          allowClear
          style={{ width: 180 }}
        />
      </div>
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
            size: "small"
          })}
          renderItem={(record) => {
            const label = typeLabel(record.recharge_type);

            return (
              <List.Item style={{ padding: '0 0 8px 0', border: 'none' }}>
                <Card 
                  size="small" 
                  style={{ width: '100%', borderRadius: 8, boxShadow: 'none' }}
                  title={<Text strong>{record.username || '-'}</Text>}
                  extra={<Tag>{label}</Tag>}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                    <Text type="secondary" style={{ fontSize: 12 }}>UID</Text>
                    <Text style={{ fontSize: 12 }}>{record.uid || '-'}</Text>
                  </div>
                  {extractOrderNo(record) && (
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
                      <Text type="secondary" style={{ fontSize: 12 }}>{t('finance.order_no', { defaultValue: '订单号' })}</Text>
                      <Text
                        copyable
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          whiteSpace: 'normal', overflowWrap: 'anywhere', maxWidth: '72%',
                          fontSize: 11,
                          fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
                          letterSpacing: '-0.2px',
                        }}
                      >
                        {extractOrderNo(record)}
                      </Text>
                    </div>
                  )}
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                    <Text type="secondary" style={{ fontSize: 12 }}>{t('finance.amount')}</Text>
                    <Text strong style={{ color: record.amount >= 0 ? 'var(--ui-ink)' : 'var(--ui-danger, #ad4732)' }}>
                      {formatLedgerUsd(record.amount)}
                    </Text>
                  </div>
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                    <Text type="secondary" style={{ fontSize: 12 }}>{t('common.time')}</Text>
                    <Text style={{ fontSize: 12 }}>{formatApiDateTime(record.created_at)}</Text>
                  </div>
                  {record.referrer_uid && (
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4, alignItems: 'center' }}>
                    <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_shared.ledger_referrer')}</Text>
                    <Space vertical size={0} align="end">
                      <Text strong style={{ fontSize: 12 }}>{record.referrer_username || '-'}</Text>
                      <Text type="secondary" style={{ fontSize: 10 }}>UID: {record.referrer_uid}</Text>
                    </Space>
                  </div>
                  )}
                  {cleanRemark(record.remark, record.order_no) && (
                    <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                      <Text type="secondary" style={{ fontSize: 12 }}>{t('finance.remark', { defaultValue: '备注' })}</Text>
                      <Text style={{ fontSize: 12, wordBreak: 'break-all', maxWidth: '60%', textAlign: 'right' }}>
                        {cleanRemark(record.remark, record.order_no)}
                      </Text>
                    </div>
                  )}
                  {record.operator && (
                  <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 0 }}>
                    <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_shared.ledger_source')}</Text>
                    <Text style={{ fontSize: 12 }}>{record.operator}</Text>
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

export default RechargeRecords;
