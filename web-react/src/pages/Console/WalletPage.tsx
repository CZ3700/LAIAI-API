import React, { useEffect, useState } from 'react';
import {
  Button,
  Card,
  Col,
  Form,
  Grid,
  Input,
  InputNumber,
  Modal,
  Row,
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
import { DollarOutlined, GiftOutlined, PlusOutlined, WalletOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import request, { coreApi } from '../../utils/request';
import { formatApiDateTime } from '../../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow } from '../../components/MobileCardList';

export const WalletPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [loading, setLoading] = useState(true);
  const [wallet, setWallet] = useState<any>({});
  const [recharges, setRecharges] = useState<any[]>([]);
  const [ledgerRows, setLedgerRows] = useState<any[]>([]);
  const [methods, setMethods] = useState<any[]>([]);
  const [topupOpen, setTopupOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [redeemCode, setRedeemCode] = useState('');
  const [redeeming, setRedeeming] = useState(false);
  const [form] = Form.useForm();

  const loadData = async () => {
    setLoading(true);
    try {
      const [wRes, rRes, lRes, mRes] = await Promise.all([
        request.get('/user/wallet'),
        request.get('/user/recharge_records'),
        coreApi.get('/ledger').catch(() => ({ entries: [] })),
        coreApi.get('/payment/methods').catch(() => ({ methods: [] })),
      ]);
      setWallet(wRes || {});
      const rList = Array.isArray((rRes as any)?.data) ? (rRes as any).data : Array.isArray(rRes) ? rRes : [];
      setRecharges(rList);
      const lList = Array.isArray((lRes as any)?.entries) ? (lRes as any).entries : Array.isArray(lRes) ? lRes : [];
      setLedgerRows(lList);
      const mList = Array.isArray((mRes as any)?.methods) ? (mRes as any).methods : Array.isArray(mRes) ? mRes : [];
      setMethods(mList);
    } catch {
      // handled
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadData();
  }, []);

  const handleTopup = async () => {
    const vals = await form.validateFields();
    setCreating(true);
    try {
      const res: any = await coreApi.post('/payment/create', {
        amount_usd: vals.amount_usd,
        provider: vals.provider,
      });
      setTopupOpen(false);
      if (res?.pay_url) {
        window.open(res.pay_url, '_blank', 'noopener,noreferrer');
      }
      message.success(t('wallet.order_created', '充值订单已创建'));
      await loadData();
    } catch {
      // handled
    } finally {
      setCreating(false);
    }
  };

  const handleRedeem = async () => {
    const code = redeemCode.trim();
    if (!code) {
      message.warning(t('wallet.redeem_empty', '请输入兑换码'));
      return;
    }
    setRedeeming(true);
    try {
      const res: any = await request.post('/redemptions/redeem', { code });
      message.success(t('wallet.redeem_success', `兑换成功，已到账 $${Number(res?.amount || 0).toFixed(4)}`));
      setRedeemCode('');
      await loadData();
    } catch {
      // handled by interceptor
    } finally {
      setRedeeming(false);
    }
  };

  const payEnabled = wallet.pay_enabled !== false;
  const redemptionEnabled = Boolean(wallet.redemption_enabled);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Row gutter={isMobile ? [10, 10] : [16, 16]}>
        <Col xs={12} sm={12} lg={6}>
          <Card loading={loading}>
            <Statistic
              title={t('wallet.balance', '可用余额 ($)')}
              value={Number(wallet.balance || 0)}
              precision={4}
              prefix={<DollarOutlined />}
              styles={isMobile ? { content: { fontSize: 18 } } : undefined}
            />
          </Card>
        </Col>
        <Col xs={12} sm={12} lg={6}>
          <Card loading={loading}>
            <Statistic
              title={t('wallet.held', '任务预扣冻结 ($)')}
              value={Number(wallet.held || 0)}
              precision={4}
              styles={isMobile ? { content: { fontSize: 18 } } : undefined}
            />
          </Card>
        </Col>
        <Col xs={12} sm={12} lg={6}>
          <Card loading={loading}>
            <Statistic
              title={t('wallet.total_recharged', '累计充值 ($)')}
              value={Number(wallet.total_recharged || 0)}
              precision={2}
              styles={isMobile ? { content: { fontSize: 18 } } : undefined}
            />
          </Card>
        </Col>
        <Col xs={12} sm={12} lg={6}>
          <Card loading={loading}>
            <Statistic
              title={t('wallet.total_consumed', '累计消费 ($)')}
              value={Number(wallet.total_consumed || 0)}
              precision={4}
              styles={isMobile ? { content: { fontSize: 18 } } : undefined}
            />
          </Card>
        </Col>
      </Row>

      {!payEnabled && (
        <Alert
          type="warning"
          showIcon
          message={t('wallet.pay_disabled_notice', '当前账户已禁止在线充值，如需充值请联系管理员处理。')}
        />
      )}

      {redemptionEnabled && (
        <Card
          size="small"
          title={
            <Space>
              <GiftOutlined />
              <span>{t('wallet.redeem_title', '兑换码充值')}</span>
            </Space>
          }
        >
          <Space.Compact style={{ width: '100%', maxWidth: 460 }}>
            <Input
              placeholder={t('wallet.redeem_placeholder', '请输入兑换码（如 LAIAI-XXXX-XXXX-XXXX）')}
              value={redeemCode}
              onChange={(e) => setRedeemCode(e.target.value)}
              onPressEnter={handleRedeem}
              allowClear
            />
            <Button type="primary" loading={redeeming} onClick={handleRedeem}>
              {t('wallet.redeem_btn', '立即兑换')}
            </Button>
          </Space.Compact>
        </Card>
      )}

      <Card
        title={
          <Space>
            <WalletOutlined />
            <span>{t('menu.wallet', '钱包与账务明细')}</span>
          </Space>
        }
        extra={
          payEnabled ? (
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setTopupOpen(true)}>
              {t('wallet.topup', '在线充值')}
            </Button>
          ) : null
        }
      >
        <Tabs
          items={[
            {
              key: 'recharges',
              label: t('wallet.recharge_records', '充值订单'),
              children: isMobile ? (
                <MobileCardList
                  loading={loading}
                  rowKey="id"
                  dataSource={recharges}
                  renderCard={(row: any) => (
                    <MobileCard
                      title={<Typography.Text code style={{ fontSize: 12 }}>{row.order_no}</Typography.Text>}
                      extra={<Tag color={row.status === 'paid' ? 'green' : 'default'}>{row.status}</Tag>}
                    >
                      <CardRow label={t('wallet.amount_col', '金额 ($)')}>
                        <Typography.Text strong>${Number(row.amount_usd || 0).toFixed(2)}</Typography.Text>
                      </CardRow>
                      <CardRow label={t('wallet.provider', '支付渠道')}>{row.provider || '-'}</CardRow>
                      <CardRow label={t('common.time', '创建时间')}>{formatApiDateTime(row.created_at)}</CardRow>
                    </MobileCard>
                  )}
                />
              ) : (
                <Table
                  loading={loading}
                  rowKey="id"
                  dataSource={recharges}
                  scroll={{ x: 'max-content' }}
                  columns={[
                    { title: t('common.time', '创建时间'), dataIndex: 'created_at', render: (v: string) => formatApiDateTime(v) },
                    { title: t('wallet.order_no', '订单号'), dataIndex: 'order_no', render: (v: string) => <Typography.Text code>{v}</Typography.Text> },
                    { title: t('wallet.provider', '支付渠道'), dataIndex: 'provider' },
                    {
                      title: t('wallet.amount_col', '金额 ($)'),
                      dataIndex: 'amount_usd',
                      render: (v: string | number) => `$${Number(v || 0).toFixed(2)}`,
                    },
                    {
                      title: t('common.status', '状态'),
                      dataIndex: 'status',
                      render: (v: string) => <Tag color={v === 'paid' ? 'green' : 'default'}>{v}</Tag>,
                    },
                  ]}
                />
              ),
            },
            {
              key: 'ledger',
              label: t('wallet.ledger', '资金流水 (Ledger)'),
              children: isMobile ? (
                <MobileCardList
                  loading={loading}
                  rowKey="id"
                  dataSource={ledgerRows}
                  renderCard={(row: any) => (
                    <MobileCard
                      title={<Tag>{row.entry_type}</Tag>}
                      extra={<Typography.Text strong>${Number(row.delta || 0).toFixed(4)}</Typography.Text>}
                    >
                      <CardRow label={t('wallet.balance_after', '结余 ($)')}>${Number(row.balance_after || 0).toFixed(4)}</CardRow>
                      <CardRow label={t('common.remark', '说明')}>
                        <span style={{ wordBreak: 'break-word' }}>{row.description || '-'}</span>
                      </CardRow>
                      <CardRow label={t('common.time', '时间')}>{formatApiDateTime(row.created_at)}</CardRow>
                    </MobileCard>
                  )}
                />
              ) : (
                <Table
                  loading={loading}
                  rowKey="id"
                  dataSource={ledgerRows}
                  scroll={{ x: 'max-content' }}
                  columns={[
                    { title: t('common.time', '时间'), dataIndex: 'created_at', render: (v: string) => formatApiDateTime(v) },
                    { title: t('common.type', '类型'), dataIndex: 'entry_type', render: (v: string) => <Tag>{v}</Tag> },
                    {
                      title: t('wallet.delta', '变动 ($)'),
                      dataIndex: 'delta',
                      render: (v: string | number) => Number(v || 0).toFixed(6),
                    },
                    {
                      title: t('wallet.balance_after', '结余 ($)'),
                      dataIndex: 'balance_after',
                      render: (v: string | number) => Number(v || 0).toFixed(4),
                    },
                    { title: t('common.remark', '说明'), dataIndex: 'description' },
                  ]}
                />
              ),
            },
          ]}
        />
      </Card>

      <Modal
        title={t('wallet.topup', '在线充值')}
        open={topupOpen}
        onCancel={() => setTopupOpen(false)}
        onOk={handleTopup}
        confirmLoading={creating}
      >
        <Form form={form} layout="vertical" initialValues={{ amount_usd: 10 }}>
          <Form.Item name="amount_usd" label={t('wallet.amount_usd', '充值金额 ($)')} rules={[{ required: true }]}>
            <InputNumber min={1} max={10000} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="provider" label={t('wallet.method', '支付方式')} rules={[{ required: true }]}>
            <Select
              placeholder={t('wallet.select_method', '请选择在线支付渠道')}
              options={methods.map((m: any) => ({
                value: m.provider || m.name || m.id,
                label: m.name || m.provider,
              }))}
            />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};

export default WalletPage;
