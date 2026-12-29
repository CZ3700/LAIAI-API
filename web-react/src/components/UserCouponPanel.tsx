import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Descriptions, Grid, Input, Modal, Popconfirm, Space, Table, Tag, Typography, message } from 'antd';
import { GiftOutlined, ReloadOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import request from '../utils/request';
import { formatApiDateTime } from '../utils/timedisplay';
import { couponAction } from './couponRecord';
import MobileCardList, { MobileCard, CardRow, CardActions } from './MobileCardList';

const { Text } = Typography;
interface CouponRow {
  log_id: number;
  redemption_id: number;
  source: 'balance' | 'redeem';
  code_type: 'balance' | 'model_voucher';
  name: string;
  code: string;
  face_value: number;
  worth_value: number;
  credit_discount: number;
  models: string[];
  expires_at?: string | null;
  created_at?: string | null;
  status: 'active' | 'expired' | 'voided' | 'credited' | 'returned';
  voidable: boolean;
}

export interface UserCouponPanelProps {
  userId: string | number;
  onCountChange?: (cnt: number) => void;
  onWalletChanged?: () => void;
}

export function UserCouponPanel(props: UserCouponPanelProps) {
  return <CouponRecords key={props.userId} {...props} />;
}

function CouponRecords({ userId, onCountChange, onWalletChanged }: UserCouponPanelProps) {
  const { t, i18n } = useTranslation();
  const mobile = !Grid.useBreakpoint().md;
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);
  const [rows, setRows] = useState<CouponRow[]>([]);
  const [redeemOpen, setRedeemOpen] = useState(false);
  const [redeemCode, setRedeemCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [detail, setDetail] = useState<CouponRow | null>(null);
  const sequence = useRef(0);
  const lock = useRef(false);
  const source = '/users/' + encodeURIComponent(String(userId)) + '/coupons';
  const loadingList = useCallback(async () => {
    if (!userId) return;
    const id = ++sequence.current;
    setLoading(true);
    try {
      const res = await request.get<never, { coupons: CouponRow[] }>(source);
      if (sequence.current !== id) return;
      if (!Array.isArray(res?.coupons)) throw new Error('Invalid coupon list');
      setFailed(false);
      setRows(res.coupons);
      onCountChange?.(res.coupons.length);
    } catch {
      if (sequence.current === id) setFailed(true);
    } finally {
      if (sequence.current === id) setLoading(false);
    }
  }, [userId, source, onCountChange]);

  useEffect(() => {
    void loadingList();
    return () => { sequence.current++; };
  }, [loadingList]);

  const money = new Intl.NumberFormat(i18n.language === 'zhTW' ? 'zh-TW' : i18n.language, {
    currency: 'USD', style: 'currency', minimumFractionDigits: 2, maximumFractionDigits: 8,
  });
  const amount = (r: CouponRow) => money.format(r.face_value);
  const typeName = (r: CouponRow) => r.code_type === 'model_voucher'
    ? t('redemptions.ucp_type_model_voucher') : t('redemptions.gen_code_type_balance');
  const status = (r: CouponRow) => {
    const labels = {
      active: t('redemptions.status_valid'), expired: t('redemptions.ucp_status_expired'),
      voided: t('redemptions.ucp_status_voided'), credited: t('redemptions.ucp_status_credited'),
      returned: t('ui_shared.debited'),
    };
    return <Tag color={['active', 'credited'].includes(r.status) ? 'success' : 'default'}>{labels[r.status] || r.status}</Tag>;
  };
  const code = (r: CouponRow) => r.code
    ? <Text code copyable={{ text: r.code }} style={{ overflowWrap: 'anywhere' }}>{r.code}</Text> : '—';
  const expiry = (r: CouponRow) => r.source === 'balance' ? '—'
    : r.expires_at ? formatApiDateTime(r.expires_at) : t('redemptions.permanent');
  const created = (r: CouponRow) => r.created_at ? formatApiDateTime(r.created_at) : '—';

  async function perform(row?: CouponRow) {
    if (lock.current || !userId) return;
    const action = row && couponAction(row);
    if ((row && !action) || (!row && !redeemCode.trim())) return;
    lock.current = true;
    setBusy(true);
    try {
      if (action) {
        const result = await request.post<never, { refunded_count?: number; revoked_count?: number }>(action.path, action.body);
        const changed = action.kind === 'debit' ? result.refunded_count : result.revoked_count;
        if (changed === 1) message.success(action.kind === 'debit' ? t('ui_shared.debited') : t('redemptions.ucp_void_success'));
        else message.info(t('ui_shared.record_changed'));
      } else {
        await request.post(source + '/redeem', { code: redeemCode.trim() });
        message.success(t('redemptions.ucp_redeem_for_user_success'));
        setRedeemOpen(false);
        setRedeemCode('');
      }
      await loadingList();
      if (action?.kind !== 'void') onWalletChanged?.();
    } catch {
      // The request interceptor reports rejection. Keep input for correction.
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }

  function actions(record: CouponRow) {
    const action = couponAction(record);
    const debit = action?.kind === 'debit';
    const text = debit ? t('ui_shared.debit') : t('redemptions.btn_void');
    return <>
      <Button type="text" size="small" onClick={() => setDetail(record)}>{t('common.detail')}</Button>
      {action && <Popconfirm
        title={debit ? t('ui_shared.confirm_debit', { amount: amount(record) }) : t('ui_shared.confirm_void')}
        styles={{ root: { maxWidth: 'min(340px, 90vw)' } }}
        okButtonProps={{ danger: true, loading: busy }} okText={text} cancelText={t('common.cancel')}
        onConfirm={() => perform(record)}
      >
        <Button type="text" danger size="small" disabled={busy || loading}>{text}</Button>
      </Popconfirm>}
    </>;
  }

  const pager = rows.length > 10 ? { pageSize: 10, size: 'small' as const, showSizeChanger: false } : false;
  return (
    <div style={{ marginTop: 4 }}>
      <Space wrap size={8}>
        <Button type="primary" icon={<GiftOutlined />} disabled={busy || !userId} onClick={() => setRedeemOpen(true)}>
          {t('redemptions.ucp_btn_redeem_for_user')}
        </Button>
        <Button icon={<ReloadOutlined />} loading={loading} onClick={loadingList}>{t('common.refresh')}</Button>
      </Space>
      <Typography.Paragraph type="secondary" style={{ marginBlock: 12 }}>{t('ui_shared.coupon_notice')}</Typography.Paragraph>
      {failed ? <Text type="danger" role="alert">{t('redemptions.ucp_load_failed')}</Text> : mobile ? (
        <MobileCardList<CouponRow> rowKey="log_id" loading={loading} dataSource={rows} compact pagination={pager}
          renderCard={r => <MobileCard compact title={<Text strong>{r.name || typeName(r)}</Text>} extra={status(r)}>
            <CardRow compact label={typeName(r)}>{amount(r)}</CardRow>
            <CardRow compact label={t('redemptions.code')}>{code(r)}</CardRow>
            {r.source !== 'balance' && <CardRow compact label={t('ui_shared.record_expiry')}>{expiry(r)}</CardRow>}
            <CardRow compact label={t('redemptions.ucp_col_time')}>{created(r)}</CardRow>
            <CardActions>{actions(r)}</CardActions>
          </MobileCard>}
        />
      ) : (
        <Table<CouponRow> size="small" rowKey="log_id" loading={loading} dataSource={rows}
          scroll={{ x: 'max-content' }} pagination={pager} locale={{ emptyText: t('redemptions.ucp_empty') }}
          columns={[
            { title: t('common.name'), dataIndex: 'name', render: name => name || '—' },
            { title: t('common.type'), key: 'type', render: (_, row) => typeName(row) },
            { title: t('common.status'), key: 'status', render: (_, row) => status(row) },
            { title: t('ui_shared.credited_amount'), key: 'amount', align: 'right', render: (_, row) => amount(row) },
            { title: t('redemptions.code'), key: 'code', render: (_, row) => code(row) },
            { title: t('ui_shared.record_expiry'), key: 'expiry', render: (_, row) => expiry(row) },
            { title: t('redemptions.ucp_col_time'), key: 'created', render: (_, row) => created(row) },
            { title: t('common.actions'), key: 'actions', fixed: 'right', render: (_, row) => actions(row) },
          ]} />
      )}

      <Modal title={detail?.name || t('redemptions.ucp_tab_title')} open={!!detail}
        onCancel={() => setDetail(null)} footer={null} width={460} centered destroyOnHidden>
        {detail && <Descriptions size="small" column={1} bordered>
          <Descriptions.Item label={t('common.type')}>{typeName(detail)}</Descriptions.Item>
          <Descriptions.Item label={t('common.status')}>{status(detail)}</Descriptions.Item>
          <Descriptions.Item label={t('ui_shared.credited_amount')}>{amount(detail)}</Descriptions.Item>
          {detail.worth_value > 0 && detail.worth_value !== detail.face_value && (
            <Descriptions.Item label={t('ui_shared.reference_value')}>{money.format(detail.worth_value)}</Descriptions.Item>
          )}
          {detail.code_type === 'model_voucher' && <>
            <Descriptions.Item label={t('ui_shared.record_expiry')}>{expiry(detail)}</Descriptions.Item>
            {(!!detail.models?.length || detail.credit_discount !== 1) &&
              <Descriptions.Item label={t('ui_shared.legacy_terms')}>
                <div style={{ overflowWrap: 'anywhere' }}>×{detail.credit_discount} · {detail.models?.join(', ') || t('redemptions.ucp_detail_all_models')}</div>
                <Text type="secondary">{t('ui_shared.coupon_notice')}</Text>
              </Descriptions.Item>}
          </>}
          <Descriptions.Item label={t('redemptions.code')}>{code(detail)}</Descriptions.Item>
          <Descriptions.Item label={t('redemptions.ucp_col_time')}>{created(detail)}</Descriptions.Item>
        </Descriptions>}
      </Modal>
      <Modal title={t('redemptions.ucp_btn_redeem_for_user')} open={redeemOpen}
        onCancel={() => { if (!busy) { setRedeemOpen(false); setRedeemCode(''); } }}
        onOk={() => perform()} confirmLoading={busy} cancelButtonProps={{ disabled: busy }}
        okText={t('redemptions.ucp_redeem_ok')} okButtonProps={{ disabled: !redeemCode.trim() }}
        cancelText={t('common.cancel')} width={420} centered destroyOnHidden>
        <Typography.Paragraph>{t('ui_shared.credit_user', { id: userId })}</Typography.Paragraph>
        <Input placeholder={t('wallet.redeem_placeholder')} value={redeemCode} disabled={busy} autoFocus
          aria-label={t('redemptions.code')} onChange={e => setRedeemCode(e.target.value)} />
      </Modal>
    </div>
  );
}

export default UserCouponPanel;
