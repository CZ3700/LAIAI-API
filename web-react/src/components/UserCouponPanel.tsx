import React, { useCallback, useEffect, useState } from 'react';
import {
  Button,
  Descriptions,
  Grid,
  Input,
  Modal,
  Popconfirm,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  EyeOutlined,
  GiftOutlined,
  ReloadOutlined,
  RollbackOutlined,
  StopOutlined,
} from '@ant-design/icons';
import request from '../utils/request';
import useSettingsStore from '../store/settings';
import { formatApiDateTime } from '../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow, CardActions } from './MobileCardList';

const { Text } = Typography;

interface CouponRow {
  id: number;
  log_id: number;
  redemption_id: number;
  source: 'balance' | 'redeem';
  code_type: 'balance' | 'model_voucher';
  name: string;
  code: string;
  face_value: number;
  worth_value: number;
  credit_discount: number;
  remaining: number;
  models: string[];
  expires_at?: string | null;
  created_at?: string | null;
  status: 'active' | 'expired' | 'voided' | 'credited' | 'returned';
  voidable: boolean;
}

const STATUS_META: Record<string, { label: string; color: string }> = {
  active: { label: '有效', color: 'success' },
  expired: { label: '已过期', color: 'default' },
  voided: { label: '已作废', color: 'error' },
  credited: { label: '已入账', color: 'orange' },
  returned: { label: '已退回', color: 'default' },
};

export interface UserCouponPanelProps {
  userId: string | number;
  onCountChange?: (cnt: number) => void;
  onWalletChanged?: () => void;
}

export const UserCouponPanel: React.FC<UserCouponPanelProps> = ({
  userId,
  onCountChange,
  onWalletChanged,
}) => {
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);

  const [loading, setLoading] = useState(false);
  const [rows, setRows] = useState<CouponRow[]>([]);
  const [redeemOpen, setRedeemOpen] = useState(false);
  const [redeemCode, setRedeemCode] = useState('');
  const [redeeming, setRedeeming] = useState(false);
  const [detail, setDetail] = useState<CouponRow | null>(null);

  const loadCoupons = useCallback(async () => {
    if (!userId) return;
    setLoading(true);
    try {
      const res: any = await request.get(`/users/${encodeURIComponent(String(userId))}/coupons`);
      const list: CouponRow[] = Array.isArray(res?.coupons) ? res.coupons : [];
      setRows(list);
      onCountChange?.(list.length);
    } catch {
      setRows([]);
      onCountChange?.(0);
    } finally {
      setLoading(false);
    }
  }, [userId, onCountChange]);

  useEffect(() => {
    void loadCoupons();
  }, [loadCoupons]);

  const handleRedeemForUser = async () => {
    const code = redeemCode.trim();
    if (!code) {
      message.warning('请输入兑换码');
      return;
    }
    setRedeeming(true);
    try {
      const res: any = await request.post(`/users/${encodeURIComponent(String(userId))}/coupons/redeem`, { code });
      message.success(`已代用户兑换：${res?.name || code}`);
      setRedeemOpen(false);
      setRedeemCode('');
      await loadCoupons();
      onWalletChanged?.();
    } finally {
      setRedeeming(false);
    }
  };

  const handleRefundBalance = async (row: CouponRow) => {
    await request.post(`/redemptions/${row.redemption_id}/refund-balance`, { log_id: row.log_id });
    message.success('已退回该笔余额并同步账本流水');
    await loadCoupons();
    onWalletChanged?.();
  };

  const handleRevokeVoucher = async (row: CouponRow) => {
    await request.post(`/redemptions/${row.redemption_id}/revoke-voucher`, { log_id: row.log_id });
    message.success('已作废该模型代金券记录');
    await loadCoupons();
  };

  return (
    <div style={{ marginTop: 4 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, marginBottom: 8 }}>
        <Space size={8}>
          <Button type="primary" size="small" icon={<GiftOutlined />} onClick={() => setRedeemOpen(true)}>
            代用户兑换
          </Button>
          <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void loadCoupons()}>
            刷新
          </Button>
        </Space>
      </div>
      <Text type="secondary" style={{ display: 'block', marginBottom: 10, fontSize: 12 }}>
        作废/退回后将立即更新该用户卡券状态并同步账本流水，请谨慎操作。
      </Text>

      {isMobile ? (
        <MobileCardList
          rowKey={(r) => `${r.source}-${r.log_id}`}
          loading={loading}
          dataSource={rows}
          compact
          pagination={rows.length > 10 ? { pageSize: 10, size: 'small', showSizeChanger: false } : false}
          renderCard={(r: CouponRow) => {
            const meta = STATUS_META[r.status] || { label: r.status, color: 'default' };
            return (
              <MobileCard
                compact
                title={<Text strong style={{ fontSize: 13 }}>{r.name || '-'}</Text>}
                extra={
                  <Space size={4}>
                    <Tag color={r.code_type === 'model_voucher' ? 'cyan' : 'orange'} style={{ margin: 0, fontSize: 10 }}>
                      {r.code_type === 'model_voucher' ? '代金券' : '余额码'}
                    </Tag>
                    <Tag color={meta.color} style={{ margin: 0, fontSize: 10 }}>{meta.label}</Tag>
                  </Space>
                }
              >
                <CardRow compact label="面额 / 剩余">
                  <Text style={{ fontFamily: 'ui-monospace, monospace', fontSize: 11 }}>
                    {r.source === 'balance'
                      ? `${currencySymbol}${Number(r.face_value || 0).toFixed(4)}`
                      : `${currencySymbol}${Number(r.remaining || 0).toFixed(2)} / ${currencySymbol}${Number(r.face_value || 0).toFixed(2)}`}
                  </Text>
                </CardRow>
                <CardRow compact label="兑换码">
                  <Text code copyable={{ text: r.code }} style={{ fontSize: 11 }}>{r.code}</Text>
                </CardRow>
                {r.source !== 'balance' && (
                  <CardRow compact label="到期时间">{r.expires_at ? formatApiDateTime(r.expires_at) : '长期有效'}</CardRow>
                )}
                <CardRow compact label="获取时间">{r.created_at ? formatApiDateTime(r.created_at) : '-'}</CardRow>
                <CardActions>
                  <Button size="small" icon={<EyeOutlined />} onClick={() => setDetail(r)}>详情</Button>
                  {r.source === 'balance' && r.status !== 'returned' && r.redemption_id > 0 && (
                    <Popconfirm
                      title="退回该笔余额并标记已退回？"
                      okText="确认退回"
                      cancelText="取消"
                      okButtonProps={{ danger: true }}
                      onConfirm={() => void handleRefundBalance(r)}
                    >
                      <Button danger size="small" icon={<RollbackOutlined />}>退回</Button>
                    </Popconfirm>
                  )}
                  {r.source === 'redeem' && r.voidable && r.redemption_id > 0 && (
                    <Popconfirm
                      title="确认作废该模型代金券？"
                      okText="确认作废"
                      cancelText="取消"
                      okButtonProps={{ danger: true }}
                      onConfirm={() => void handleRevokeVoucher(r)}
                    >
                      <Button danger size="small" icon={<StopOutlined />}>作废</Button>
                    </Popconfirm>
                  )}
                </CardActions>
              </MobileCard>
            );
          }}
        />
      ) : (
      <Table
        size="small"
        rowKey={(r) => `${r.source}-${r.log_id}`}
        loading={loading}
        dataSource={rows}
        scroll={{ x: 'max-content' }}
        pagination={rows.length > 10 ? { pageSize: 10, size: 'small', showSizeChanger: false } : false}
        locale={{ emptyText: '该用户暂无卡券记录' }}
        columns={[
          {
            title: '名称',
            dataIndex: 'name',
            width: 160,
            ellipsis: true,
          },
          {
            title: '类型',
            dataIndex: 'code_type',
            width: 115,
            render: (ct: string) =>
              ct === 'model_voucher' ? (
                <Tag color="cyan" style={{ margin: 0 }}>模型代金券</Tag>
              ) : (
                <Tag color="orange" style={{ margin: 0 }}>余额兑换码</Tag>
              ),
          },
          {
            title: '状态',
            dataIndex: 'status',
            width: 90,
            render: (st: string) => {
              const meta = STATUS_META[st] || { label: st, color: 'default' };
              return <Tag color={meta.color} style={{ margin: 0 }}>{meta.label}</Tag>;
            },
          },
          {
            title: '面额 / 剩余',
            key: 'face',
            width: 150,
            render: (_: unknown, r: CouponRow) => (
              <Text style={{ fontFamily: 'ui-monospace, monospace', fontSize: 12 }}>
                {r.source === 'balance'
                  ? `${currencySymbol}${Number(r.face_value || 0).toFixed(4)}`
                  : `${currencySymbol}${Number(r.remaining || 0).toFixed(2)} / ${currencySymbol}${Number(r.face_value || 0).toFixed(2)}`}
              </Text>
            ),
          },
          {
            title: '兑换码',
            dataIndex: 'code',
            width: 185,
            render: (c: string) => (
              <Text code copyable={{ text: c }} style={{ fontSize: 11 }}>
                {c}
              </Text>
            ),
          },
          {
            title: '到期时间',
            dataIndex: 'expires_at',
            width: 155,
            render: (v: string | null | undefined, r: CouponRow) => {
              if (r.source === 'balance') return <Text type="secondary">-</Text>;
              return v ? formatApiDateTime(v) : '长期有效';
            },
          },
          {
            title: '获取时间',
            dataIndex: 'created_at',
            width: 155,
            render: (v: string | null | undefined) => (v ? formatApiDateTime(v) : '-'),
          },
          {
            title: '操作',
            key: 'actions',
            width: 110,
            fixed: 'right',
            render: (_: unknown, r: CouponRow) => (
              <Space size={2}>
                <Tooltip title="查看详情">
                  <Button type="text" size="small" icon={<EyeOutlined />} onClick={() => setDetail(r)} />
                </Tooltip>
                {r.source === 'balance' && r.status !== 'returned' && r.redemption_id > 0 && (
                  <Popconfirm
                    placement="topRight"
                    title="退回该笔余额并标记已退回？"
                    okText="确认退回"
                    cancelText="取消"
                    okButtonProps={{ danger: true }}
                    onConfirm={() => void handleRefundBalance(r)}
                  >
                    <Tooltip title="退回余额">
                      <Button type="text" danger size="small" icon={<RollbackOutlined />} />
                    </Tooltip>
                  </Popconfirm>
                )}
                {r.source === 'redeem' && r.voidable && r.redemption_id > 0 && (
                  <Popconfirm
                    placement="topRight"
                    title="确认作废该模型代金券？"
                    okText="确认作废"
                    cancelText="取消"
                    okButtonProps={{ danger: true }}
                    onConfirm={() => void handleRevokeVoucher(r)}
                  >
                    <Tooltip title="作废卡券">
                      <Button type="text" danger size="small" icon={<StopOutlined />} />
                    </Tooltip>
                  </Popconfirm>
                )}
              </Space>
            ),
          },
        ]}
      />
      )}

      {/* Detail Modal */}
      <Modal
        title={detail?.name || '卡券详情'}
        open={Boolean(detail)}
        onCancel={() => setDetail(null)}
        footer={null}
        width={isMobile ? 'calc(100vw - 24px)' : 460}
        centered
        destroyOnHidden
      >
        {detail && (
          <Descriptions size="small" column={1} bordered>
            <Descriptions.Item label="名称">{detail.name || '-'}</Descriptions.Item>
            <Descriptions.Item label="类型">
              {detail.code_type === 'model_voucher' ? '模型代金券' : '余额兑换码'}
            </Descriptions.Item>
            <Descriptions.Item label="来源">
              {detail.source === 'balance' ? '余额码兑换入账' : '兑换码领取'}
            </Descriptions.Item>
            <Descriptions.Item label="状态">
              {STATUS_META[detail.status]?.label || detail.status}
            </Descriptions.Item>
            <Descriptions.Item label="面额 / 剩余">
              {currencySymbol}{Number(detail.remaining || 0).toFixed(4)} / {currencySymbol}{Number(detail.face_value || 0).toFixed(4)}
              {detail.worth_value > detail.face_value ? ` (参考面值 ${currencySymbol}${Number(detail.worth_value).toFixed(2)})` : ''}
            </Descriptions.Item>
            {detail.code_type === 'model_voucher' && (
              <>
                <Descriptions.Item label="折扣倍率">
                  {detail.credit_discount > 0 && detail.credit_discount < 1
                    ? `${Number((detail.credit_discount * 10).toFixed(2))}折 (${detail.credit_discount}x)`
                    : '1x (原价)'}
                </Descriptions.Item>
                <Descriptions.Item label="适用模型">
                  {detail.models?.length > 0 ? detail.models.join('、') : '全部模型'}
                </Descriptions.Item>
              </>
            )}
            <Descriptions.Item label="兑换码">
              <Text code copyable={{ text: detail.code }} style={{ fontSize: 12 }}>
                {detail.code}
              </Text>
            </Descriptions.Item>
            <Descriptions.Item label="到期时间">
              {detail.source === 'balance' ? '-' : detail.expires_at ? formatApiDateTime(detail.expires_at) : '长期有效'}
            </Descriptions.Item>
            <Descriptions.Item label="获取时间">
              {detail.created_at ? formatApiDateTime(detail.created_at) : '-'}
            </Descriptions.Item>
          </Descriptions>
        )}
      </Modal>

      {/* Admin Redeem-For-User Modal */}
      <Modal
        title="代用户兑换"
        open={redeemOpen}
        onCancel={() => setRedeemOpen(false)}
        onOk={() => void handleRedeemForUser()}
        confirmLoading={redeeming}
        okText="确认兑换"
        cancelText="取消"
        width={isMobile ? 'calc(100vw - 24px)' : 420}
        centered
        destroyOnHidden
      >
        <div style={{ marginBottom: 8 }}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            输入有效的余额兑换码或模型代金券码，将直接兑换至该用户账户（不受前端总开关限制）。
          </Text>
        </div>
        <Input
          placeholder="请输入兑换码（如 LAIAI-XXXX-XXXX-XXXX）"
          value={redeemCode}
          onChange={(e) => setRedeemCode(e.target.value)}
          onPressEnter={() => void handleRedeemForUser()}
          autoFocus
        />
      </Modal>
    </div>
  );
};

export default UserCouponPanel;
