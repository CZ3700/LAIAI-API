import React, { useCallback, useEffect, useState } from 'react';
import {
  Button,
  Card,
  Col,
  Drawer,
  Grid,
  Input,
  Pagination,
  Popconfirm,
  Radio,
  Row,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  ArrowLeftOutlined,
  CheckCircleOutlined,
  CheckOutlined,
  ClockCircleOutlined,
  CloseCircleOutlined,
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  EyeOutlined,
  PlusOutlined,
  RollbackOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
  SyncOutlined,
  TeamOutlined,
  WalletOutlined,
} from '@ant-design/icons';
import { useNavigate } from 'react-router-dom';
import dayjs from 'dayjs';
import request from '../../../utils/request';
import useSettingsStore from '../../../store/settings';
import { copyToClipboard } from '../../../utils/clipboard';
import { formatApiDateTime } from '../../../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../../components/MobileCardList';

const { Text, Title } = Typography;

interface RedemptionGroup {
  activity_id?: string;
  name: string;
  code_type: 'balance' | 'model_voucher';
  quota: number;
  worth_quota: number;
  voucher_discount: number;
  allowed_models: string[];
  total_count: number;
  used_count: number;
  active_count: number;
  paused_count: number;
  void_count: number;
  max_uses: number;
  per_user_limit: number;
  starts_at?: string | null;
  expires_at?: string | null;
  valid_days?: number;
  condition_match?: number;
  cond_min_balance?: number;
  cond_month_spend?: number;
  cond_total_spend?: number;
  cond_month_recharge?: number;
  cond_total_recharge?: number;
  remark?: string;
  created_at?: string;
}

interface RedemptionUseLog {
  id: number;
  amount: number;
  refunded: number;
  refunded_at?: string | null;
  created_at: string;
}

interface RedemptionRedeemer {
  user_id: number;
  user_uid?: string;
  email: string;
  display_name?: string;
  uses: RedemptionUseLog[];
}

interface RedemptionItem {
  id: number;
  activity_id?: string;
  name: string;
  code: string;
  code_type: 'balance' | 'model_voucher';
  quota: number;
  worth_quota: number;
  voucher_discount: number;
  allowed_models: string[];
  max_uses: number;
  used_count: number;
  is_used: number;
  per_user_limit: number;
  status: number;
  starts_at?: string | null;
  expires_at?: string | null;
  valid_days?: number;
  remark?: string;
  created_at: string;
  redeemers: RedemptionRedeemer[];
}

interface ModelInfo {
  mid?: string;
  name?: string;
  model_id?: string;
  remark?: string;
}

function fmtMoney(val: number, sym: string): string {
  const num = Number(val) || 0;
  return `${sym}${num.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })}`;
}

function formatDiscountLabel(d?: number | null): string {
  const num = Number(d);
  if (!Number.isFinite(num) || num <= 0 || num >= 1) return '';
  return `${Number((num * 10).toFixed(2))}折 (${Number((num * 100).toFixed(1))}%)`;
}

function eligibilityText(g: RedemptionGroup, sym: string): string {
  const parts: string[] = [];
  if (g.cond_min_balance && g.cond_min_balance > 0) parts.push(`余额≥${sym}${g.cond_min_balance}`);
  if (g.cond_month_spend && g.cond_month_spend > 0) parts.push(`月消费≥${sym}${g.cond_month_spend}`);
  if (g.cond_total_spend && g.cond_total_spend > 0) parts.push(`总消费≥${sym}${g.cond_total_spend}`);
  if (g.cond_month_recharge && g.cond_month_recharge > 0) parts.push(`月充值≥${sym}${g.cond_month_recharge}`);
  if (g.cond_total_recharge && g.cond_total_recharge > 0) parts.push(`总充值≥${sym}${g.cond_total_recharge}`);
  if (!parts.length) return '';
  return `${g.condition_match === 1 ? '满足任一' : '满足全部'}: ${parts.join(' / ')}`;
}

function hasOpenUses(r: RedemptionItem): boolean {
  if (r.status === -2) return false;
  return (r.redeemers || []).some((rd) => (rd.uses || []).some((u) => (u.refunded ?? 0) === 0));
}

export const Redemptions: React.FC = () => {
  const navigate = useNavigate();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';

  const [enabled, setEnabled] = useState(false);
  const [toggleLoading, setToggleLoading] = useState(false);
  const [loading, setLoading] = useState(true);
  const [groups, setGroups] = useState<RedemptionGroup[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState('');
  const [codeType, setCodeType] = useState<string>('all');
  const [modelMap, setModelMap] = useState<Record<string, ModelInfo>>({});

  // Inline remark editing
  const [editingRemarkName, setEditingRemarkName] = useState<string | null>(null);
  const [editingRemarkVal, setEditingRemarkVal] = useState('');
  const [savingRemark, setSavingRemark] = useState(false);

  // Full-page drill-down detail view
  const [selectedGroup, setSelectedGroup] = useState<RedemptionGroup | null>(null);
  const [detailCodes, setDetailCodes] = useState<RedemptionItem[]>([]);
  const [detailTotal, setDetailTotal] = useState(0);
  const [detailPage, setDetailPage] = useState(1);
  const [detailLoading, setDetailLoading] = useState(false);
  const [codeKw, setCodeKw] = useState('');

  // Right-side Redemption Logs Drawer
  const [activeLogCode, setActiveLogCode] = useState<RedemptionItem | null>(null);
  const [logSearch, setLogSearch] = useState('');
  const [logFilter, setLogFilter] = useState<'all' | 'open' | 'refunded'>('all');
  const [logPage, setLogPage] = useState(1);

  const fetchModels = useCallback(async () => {
    try {
      const res: any = await request.get('/models');
      const arr: ModelInfo[] = Array.isArray(res?.data) ? res.data : Array.isArray(res) ? res : [];
      const map: Record<string, ModelInfo> = {};
      for (const m of arr) {
        if (m.mid) map[m.mid] = m;
        if (m.model_id) map[m.model_id] = m;
      }
      setModelMap(map);
    } catch {
      // optional tooltip enrichment
    }
  }, []);

  const fetchGroups = useCallback(
    async (p = page, q = search, ct = codeType) => {
      setLoading(true);
      try {
        const res: any = await request.get('/redemptions/groups', {
          params: {
            page: p,
            page_size: 20,
            ...(q.trim() ? { name: q.trim() } : {}),
            ...(ct !== 'all' ? { code_type: ct } : {}),
          },
        });
        const list: RedemptionGroup[] = Array.isArray(res?.data) ? res.data : [];
        setGroups(list);
        setTotal(Number(res?.total || 0));
        if (typeof res?.enabled === 'boolean') setEnabled(res.enabled);
        setSelectedGroup((prev) => (prev ? list.find((it) => it.name === prev.name) || prev : null));
      } finally {
        setLoading(false);
      }
    },
    [codeType, page, search]
  );

  const fetchDetailCodes = useCallback(async (groupName: string, p = 1, kw = '') => {
    setDetailLoading(true);
    try {
      const res: any = await request.get('/redemptions', {
        params: {
          name: groupName,
          page: p,
          page_size: 20,
          ...(kw.trim() ? { code: kw.trim() } : {}),
        },
      });
      const list: RedemptionItem[] = Array.isArray(res?.data) ? res.data : [];
      setDetailCodes(list);
      setDetailTotal(Number(res?.total || 0));
      setActiveLogCode((prev) => (prev ? list.find((it) => it.id === prev.id) || prev : null));
    } finally {
      setDetailLoading(false);
    }
  }, []);

  useEffect(() => {
    void fetchGroups(1, '', 'all');
    void fetchModels();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleToggleEnabled = async (checked: boolean) => {
    setToggleLoading(true);
    try {
      await request.put('/redemptions/settings', { enabled: checked });
      setEnabled(checked);
      message.success(checked ? '已开启兑换码功能' : '已关闭兑换码功能');
    } finally {
      setToggleLoading(false);
    }
  };

  const handleSaveRemark = async (name: string) => {
    setSavingRemark(true);
    try {
      await request.put('/redemptions/groups/remark', { name, remark: editingRemarkVal });
      message.success('备注已更新');
      setEditingRemarkName(null);
      await fetchGroups();
    } finally {
      setSavingRemark(false);
    }
  };

  const handleDeleteGroup = async (name: string) => {
    await request.delete('/redemptions/groups', { params: { name } });
    message.success('已删除活动分组');
    if (selectedGroup?.name === name) setSelectedGroup(null);
    await fetchGroups();
  };

  const handleCodeStatus = async (item: RedemptionItem, status: number) => {
    await request.put(`/redemptions/${item.id}/status`, { status });
    message.success('状态已更新');
    if (selectedGroup) {
      await Promise.all([fetchDetailCodes(selectedGroup.name, detailPage, codeKw), fetchGroups()]);
    }
  };

  const handleRefundBalance = async (item: RedemptionItem, opts?: { log_id?: number; user_id?: number }) => {
    await request.post(`/redemptions/${item.id}/refund-balance`, opts || {});
    message.success('已撤回并扣回账本余额');
    if (selectedGroup) {
      await Promise.all([fetchDetailCodes(selectedGroup.name, detailPage, codeKw), fetchGroups()]);
    }
  };

  const handleRevokeVoucher = async (item: RedemptionItem, opts?: { log_id?: number; user_id?: number }) => {
    await request.post(`/redemptions/${item.id}/revoke-voucher`, opts || {});
    message.success('已作废模型券记录');
    if (selectedGroup) {
      await Promise.all([fetchDetailCodes(selectedGroup.name, detailPage, codeKw), fetchGroups()]);
    }
  };

  const handleDeleteCode = async (item: RedemptionItem) => {
    await request.delete(`/redemptions/${item.id}`);
    message.success('已删除兑换码');
    if (selectedGroup) {
      await Promise.all([fetchDetailCodes(selectedGroup.name, detailPage, codeKw), fetchGroups()]);
    }
  };

  const openGroupDetail = (g: RedemptionGroup) => {
    setSelectedGroup(g);
    setDetailPage(1);
    setCodeKw('');
    void fetchDetailCodes(g.name, 1, '');
  };

  const renderModelTooltip = (modelKeys: string[]) => (
    <div style={{ maxHeight: 280, overflowY: 'auto', fontSize: 12, lineHeight: 1.5, minWidth: 240 }}>
      <div style={{ fontWeight: 600, marginBottom: 6, borderBottom: '1px solid rgba(255,255,255,0.16)', paddingBottom: 4 }}>
        适用模型 ({modelKeys.length})
      </div>
      {modelKeys.map((rawKey) => {
        const info = modelMap[rawKey];
        return (
          <div key={rawKey} style={{ padding: '3px 0', borderBottom: '1px dashed rgba(255,255,255,0.12)' }}>
            <div><span style={{ opacity: 0.72 }}>MID: </span><span style={{ fontFamily: 'monospace' }}>{info?.mid || rawKey}</span></div>
            <div><span style={{ opacity: 0.72 }}>名称: </span><span>{info?.name || '-'}</span></div>
            <div><span style={{ opacity: 0.72 }}>Model ID: </span><span style={{ fontFamily: 'monospace' }}>{info?.model_id || rawKey}</span></div>
          </div>
        );
      })}
    </div>
  );

  const renderValidity = (startsAt?: string | null, expiresAt?: string | null) => {
    const now = dayjs();
    const notStarted = Boolean(startsAt && dayjs(startsAt).isAfter(now));
    const expired = Boolean(expiresAt && dayjs(expiresAt).isBefore(now));
    return (
      <div style={{ fontSize: 12, lineHeight: 1.45 }}>
        <Space size={4} wrap>
          <span>{expiresAt ? formatApiDateTime(expiresAt) : '永久有效'}</span>
          {notStarted ? (
            <Tag color="warning" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>未开始</Tag>
          ) : expired ? (
            <Tag color="default" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>已过期</Tag>
          ) : (
            <Tag color="success" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>有效</Tag>
          )}
        </Space>
        {startsAt && (
          <div>
            <Text type="secondary" style={{ fontSize: 11 }}>起: {formatApiDateTime(startsAt)}</Text>
          </div>
        )}
      </div>
    );
  };

  const renderInlineRemark = (name: string, remark?: string) => {
    const isEditing = editingRemarkName === name;
    const remarkText = (remark || '').trim();
    if (isEditing) {
      return (
        <Space size={4}>
          <Input
            size="small"
            value={editingRemarkVal}
            maxLength={500}
            disabled={savingRemark}
            autoFocus
            placeholder="输入备注..."
            onChange={(e) => setEditingRemarkVal(e.target.value)}
            onPressEnter={() => void handleSaveRemark(name)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.stopPropagation();
                setEditingRemarkName(null);
              }
            }}
            style={{ width: 150, fontSize: 12 }}
          />
          <Button
            type="text"
            size="small"
            loading={savingRemark}
            icon={<CheckOutlined style={{ fontSize: 12, color: 'var(--ant-color-primary)' }} />}
            onClick={() => void handleSaveRemark(name)}
            style={{ width: 22, height: 22, padding: 0 }}
          />
          <Button
            type="text"
            size="small"
            disabled={savingRemark}
            icon={<CloseCircleOutlined style={{ fontSize: 12, color: 'var(--ant-color-text-tertiary)' }} />}
            onClick={() => setEditingRemarkName(null)}
            style={{ width: 22, height: 22, padding: 0 }}
          />
        </Space>
      );
    }
    return (
      <span
        role="button"
        tabIndex={0}
        onClick={() => {
          setEditingRemarkName(name);
          setEditingRemarkVal(remark || '');
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            setEditingRemarkName(name);
            setEditingRemarkVal(remark || '');
          }
        }}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          gap: 4,
          maxWidth: 175,
          cursor: 'pointer',
          fontSize: 12,
          color: remarkText ? 'var(--ant-color-text-secondary)' : 'var(--ant-color-text-quaternary)',
        }}
      >
        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {remarkText || '添加备注'}
        </span>
        <EditOutlined style={{ fontSize: 11, opacity: 0.75, flexShrink: 0 }} />
      </span>
    );
  };

  const renderStatusPill = (r: RedemptionItem) => {
    const now = dayjs();
    if (r.status === -2) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>已退回关闭</Tag>;
    }
    if (r.status === -1) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-tertiary)', fontSize: 12 }}>已作废</Tag>;
    }
    if (r.status === 0) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>已暂停</Tag>;
    }
    if (r.starts_at && dayjs(r.starts_at).isAfter(now)) {
      return <Tag style={{ border: '1px solid var(--ant-color-border-secondary)', background: 'var(--ant-color-fill-quaternary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>未开始</Tag>;
    }
    if (r.expires_at && dayjs(r.expires_at).isBefore(now)) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-tertiary)', fontSize: 12 }}>已过期</Tag>;
    }
    if (r.max_uses > 0 && r.used_count >= r.max_uses) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>已用完</Tag>;
    }
    return (
      <Tag
        style={{
          border: 'none',
          background: 'var(--ant-color-text)',
          color: 'var(--ant-color-bg-container)',
          fontWeight: 500,
          fontSize: 12,
          padding: '1px 8px',
          borderRadius: 4,
        }}
      >
        启用中
      </Tag>
    );
  };

  // ==================== FULL-PAGE DRILL-DOWN DETAIL VIEW ====================
  if (selectedGroup) {
    const isVoucher = selectedGroup.code_type === 'model_voucher';
    const totalQuota = (Number(selectedGroup.quota) || 0) * (Number(selectedGroup.total_count) || 0);
    const closedOrVoid = (Number(selectedGroup.void_count) || 0);
    const elig = eligibilityText(selectedGroup, currencySymbol);
    const copyPageCodes = async () => {
      const codes = detailCodes.map((c) => c.code).filter(Boolean);
      if (codes.length === 0) {
        message.warning('当前页暂无兑换码');
        return;
      }
      if (await copyToClipboard(codes.join('\n'))) {
        message.success(`已复制本页 ${codes.length} 个兑换码`);
      }
    };

    const detailColumns = [
      {
        title: '兑换码',
        dataIndex: 'code',
        key: 'code',
        render: (code: string) => (
          <Space size={6}>
            <Text
              style={{
                fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                fontSize: 13,
                fontWeight: 500,
                padding: '2px 8px',
                borderRadius: 4,
                background: 'var(--ant-color-fill-quaternary)',
                border: '1px solid var(--ant-color-border-secondary)',
                letterSpacing: '0.04em',
              }}
            >
              {code}
            </Text>
            <Tooltip title="复制兑换码">
              <Button
                type="text"
                size="small"
                icon={<CopyOutlined style={{ fontSize: 13 }} />}
                onClick={async () => {
                  if (await copyToClipboard(code)) message.success('已复制');
                }}
              />
            </Tooltip>
          </Space>
        ),
      },
      {
        title: '面额',
        dataIndex: 'quota',
        key: 'quota',
        render: (q: number, r: RedemptionItem) => {
          const disc = r.code_type === 'model_voucher' ? formatDiscountLabel(r.voucher_discount) : '';
          return (
            <div style={{ lineHeight: 1.35 }}>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>
                {fmtMoney(q, currencySymbol)}
              </Text>
              {r.code_type === 'model_voucher' && (r.worth_quota > 0 || disc) && (
                <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)' }}>
                  {[r.worth_quota > 0 ? `参考 ${fmtMoney(r.worth_quota, currencySymbol)}` : '', disc].filter(Boolean).join(' · ')}
                </div>
              )}
            </div>
          );
        },
      },
      {
        title: '可用 / 已用',
        key: 'uses',
        width: 110,
        render: (_: unknown, r: RedemptionItem) => (
          <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>
            {r.max_uses === 0 ? '不限' : r.max_uses}/{r.used_count}
          </Text>
        ),
      },
      {
        title: '核销用户',
        key: 'used_by',
        render: (_: unknown, r: RedemptionItem) => {
          const people = r.redeemers || [];
          if (!people.length) return <Text type="secondary">-</Text>;
          const closed = r.status === -2;
          const totalUses = people.reduce((acc, p) => acc + (p.uses?.length || 0), 0);
          const totalRefunded = people.reduce(
            (acc, p) => acc + (p.uses ? p.uses.filter((u) => closed || u.refunded !== 0).length : 0),
            0
          );

          if (people.length === 1 && totalUses <= 2) {
            const person = people[0];
            return (
              <div
                style={{
                  padding: '6px 10px',
                  borderRadius: 6,
                  background: 'var(--ant-color-fill-quaternary)',
                  border: '1px solid var(--ant-color-border-secondary)',
                  minWidth: 240,
                  maxWidth: 300,
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 6 }}>
                  <Space size={6} style={{ minWidth: 0, overflow: 'hidden' }}>
                    <Text strong style={{ fontSize: 12, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                      {person.display_name || person.email || '-'}
                    </Text>
                    <Tag style={{ border: 'none', margin: 0, padding: '0 5px', fontSize: 11, background: 'var(--ant-color-fill-secondary)', fontFamily: 'ui-monospace, monospace' }}>
                      UID: {person.user_uid || person.user_id}
                    </Tag>
                  </Space>
                  <Tooltip title="查看核销明细">
                    <Button
                      size="small"
                      type="text"
                      icon={<EyeOutlined />}
                      style={{ height: 22, width: 22 }}
                      onClick={() => {
                        setActiveLogCode(r);
                        setLogSearch('');
                        setLogFilter('all');
                        setLogPage(1);
                      }}
                    />
                  </Tooltip>
                </div>
                {(person.uses || []).map((u) => {
                  const returned = closed || u.refunded !== 0;
                  const voucher = r.code_type === 'model_voucher';
                  return (
                    <div
                      key={u.id}
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'center',
                        gap: 8,
                        marginTop: 4,
                        paddingTop: 3,
                        borderTop: '1px dashed var(--ant-color-border-secondary)',
                      }}
                    >
                      <Space size={6}>
                        <Text type="secondary" style={{ fontSize: 11, fontFamily: 'ui-monospace, monospace' }}>
                          {dayjs(u.created_at).format('MM-DD HH:mm')}
                        </Text>
                        <Text style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace', fontWeight: 500 }}>
                          {fmtMoney(u.amount, currencySymbol)}
                        </Text>
                      </Space>
                      {returned ? (
                        <Tag style={{ border: 'none', margin: 0, fontSize: 10, padding: '0 4px', background: 'var(--ant-color-fill-secondary)' }}>
                          {voucher ? '已作废' : '已退回'}
                        </Tag>
                      ) : (
                        <Popconfirm
                          title={voucher ? '作废此笔券记录？' : '退回此笔账本余额？'}
                          okText="确认"
                          cancelText="取消"
                          okButtonProps={{ danger: true }}
                          onConfirm={() =>
                            void (voucher
                              ? handleRevokeVoucher(r, { log_id: u.id })
                              : handleRefundBalance(r, { log_id: u.id }))
                          }
                        >
                          <Button danger size="small" type="link" style={{ padding: 0, height: 'auto', fontSize: 11 }}>
                            {voucher ? '作废' : '退回'}
                          </Button>
                        </Popconfirm>
                      )}
                    </div>
                  );
                })}
              </div>
            );
          }

          return (
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                padding: '6px 12px',
                borderRadius: 6,
                background: 'var(--ant-color-fill-quaternary)',
                border: '1px solid var(--ant-color-border-secondary)',
                minWidth: 250,
                maxWidth: 310,
                gap: 10,
              }}
            >
              <div style={{ minWidth: 0, flex: 1 }}>
                <Space size={6}>
                  <TeamOutlined style={{ fontSize: 13, color: 'var(--ant-color-text-secondary)' }} />
                  <Text strong style={{ fontSize: 12 }}>共 {people.length} 位用户</Text>
                  <Tag style={{ border: 'none', margin: 0, padding: '0 5px', fontSize: 11, background: 'var(--ant-color-fill-secondary)', fontFamily: 'ui-monospace, monospace' }}>
                    {totalUses} 次
                  </Tag>
                  {totalRefunded > 0 && (
                    <Tag style={{ border: 'none', margin: 0, padding: '0 4px', fontSize: 10, background: 'var(--ant-color-fill-secondary)' }}>
                      退 {totalRefunded}
                    </Tag>
                  )}
                </Space>
                <div style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  <Text type="secondary" style={{ fontSize: 11 }}>
                    {people.slice(0, 2).map((p) => p.display_name || p.email).join(', ')}
                    {people.length > 2 ? ' 等' : ''}
                  </Text>
                </div>
              </div>
              <Button
                size="small"
                type="primary"
                ghost
                onClick={() => {
                  setActiveLogCode(r);
                  setLogSearch('');
                  setLogFilter('all');
                  setLogPage(1);
                }}
              >
                核销明细
              </Button>
            </div>
          );
        },
      },
      {
        title: '最后核销时间',
        key: 'used_at',
        width: 145,
        render: (_: unknown, r: RedemptionItem) => {
          let latest = '';
          for (const p of r.redeemers || []) {
            for (const u of p.uses || []) {
              if (!latest || dayjs(u.created_at).isAfter(dayjs(latest))) latest = u.created_at;
            }
          }
          return latest ? (
            <Text style={{ fontFamily: 'ui-monospace, monospace', fontSize: 12 }}>
              {dayjs(latest).format('YYYY-MM-DD HH:mm')}
            </Text>
          ) : (
            <Text type="secondary">-</Text>
          );
        },
      },
      {
        title: '状态',
        key: 'status',
        width: 105,
        render: (_: unknown, r: RedemptionItem) => renderStatusPill(r),
      },
      {
        title: '操作',
        key: 'actions',
        width: 170,
        fixed: 'right' as const,
        render: (_: unknown, r: RedemptionItem) => {
          const voucher = r.code_type === 'model_voucher';
          const openUses = hasOpenUses(r);
          return (
            <Space size={6}>
              {r.status === 1 && (
                <Tooltip title="暂停核销">
                  <Button size="small" icon={<StopOutlined />} onClick={() => void handleCodeStatus(r, 0)} />
                </Tooltip>
              )}
              {r.status === 0 && (
                <Tooltip title="恢复核销">
                  <Button size="small" icon={<CheckCircleOutlined />} onClick={() => void handleCodeStatus(r, 1)} />
                </Tooltip>
              )}
              {r.used_count > 0 && openUses && (
                <Popconfirm
                  title={voucher ? '作废该码全部核销记录并关闭？' : '撤回该码全部未退回余额并关闭？'}
                  okText="确认"
                  cancelText="取消"
                  okButtonProps={{ danger: true }}
                  onConfirm={() => void (voucher ? handleRevokeVoucher(r) : handleRefundBalance(r))}
                >
                  <Tooltip title={voucher ? '全部作废并关闭' : '全部退回并关闭'}>
                    <Button size="small" icon={<RollbackOutlined />} danger />
                  </Tooltip>
                </Popconfirm>
              )}
              {(r.status === 1 || r.status === 0) && (
                <Popconfirm
                  title="确认永久作废该兑换码？"
                  okText="作废"
                  cancelText="取消"
                  okButtonProps={{ danger: true }}
                  onConfirm={() => void handleCodeStatus(r, -1)}
                >
                  <Tooltip title="永久作废">
                    <Button size="small" icon={<CloseCircleOutlined />} danger />
                  </Tooltip>
                </Popconfirm>
              )}
              {r.used_count === 0 && (
                <Popconfirm
                  title="确认物理删除该未核销兑换码？"
                  okText="删除"
                  cancelText="取消"
                  okButtonProps={{ danger: true }}
                  onConfirm={() => void handleDeleteCode(r)}
                >
                  <Tooltip title="删除">
                    <Button size="small" icon={<DeleteOutlined />} danger />
                  </Tooltip>
                </Popconfirm>
              )}
            </Space>
          );
        },
      },
    ];

    // Logs drawer derived stats
    const drawerPeople = activeLogCode?.redeemers || [];
    const drawerClosed = activeLogCode?.status === -2;
    const drawerVoucher = activeLogCode?.code_type === 'model_voucher';
    let statTotalUses = 0;
    let statRefundedUses = 0;
    let statCredited = 0;
    for (const p of drawerPeople) {
      for (const u of p.uses || []) {
        statTotalUses++;
        if (drawerClosed || u.refunded !== 0) {
          statRefundedUses++;
        } else {
          statCredited += Number(u.amount) || 0;
        }
      }
    }
    const statOpenUses = statTotalUses - statRefundedUses;
    const qLog = logSearch.trim().toLowerCase();
    const filteredPeople = drawerPeople.filter((p) => {
      if (qLog) {
        const match =
          String(p.email || '').toLowerCase().includes(qLog) ||
          String(p.display_name || '').toLowerCase().includes(qLog) ||
          String(p.user_uid || '').toLowerCase().includes(qLog) ||
          String(p.user_id).includes(qLog);
        if (!match) return false;
      }
      const uses = p.uses || [];
      const allRefunded = drawerClosed || (uses.length > 0 && uses.every((u) => u.refunded !== 0));
      if (logFilter === 'open' && allRefunded) return false;
      if (logFilter === 'refunded' && !allRefunded) return false;
      return true;
    });
    const LOG_PAGE_SIZE = 10;
    const pagedPeople = filteredPeople.slice((logPage - 1) * LOG_PAGE_SIZE, logPage * LOG_PAGE_SIZE);

    return (
      <Card variant="borderless" styles={{ body: { padding: isMobile ? '12px' : '20px 24px' } }}>
        {/* Header Bar */}
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            marginBottom: 20,
            flexWrap: 'wrap',
            gap: 12,
            paddingBottom: 16,
            borderBottom: '1px solid var(--ant-color-border-secondary)',
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap', minWidth: 0 }}>
            <Button icon={<ArrowLeftOutlined />} onClick={() => setSelectedGroup(null)} style={{ borderRadius: 6, fontWeight: 500 }}>
              返回列表
            </Button>
            <Title level={4} style={{ margin: 0, fontWeight: 700, fontSize: 18 }}>
              {selectedGroup.name}
            </Title>
            <Tag
              style={{
                border: 'none',
                background: 'var(--ant-color-text)',
                color: 'var(--ant-color-bg-container)',
                fontWeight: 600,
                fontSize: 12,
                padding: '2px 8px',
                borderRadius: 4,
                margin: 0,
              }}
            >
              {isVoucher ? '模型代金券' : '余额兑换码'}
            </Tag>
            <Tag
              style={{
                border: 'none',
                background: 'var(--ant-color-fill-secondary)',
                color: 'var(--ant-color-text-secondary)',
                fontFamily: 'ui-monospace, monospace',
                fontSize: 11,
                margin: 0,
              }}
            >
              ID: {selectedGroup.activity_id || selectedGroup.name}
            </Tag>
          </div>

          <Space size={8} wrap style={isMobile ? { width: '100%' } : undefined}>
            <Input.Search
              placeholder="搜索兑换码..."
              allowClear
              value={codeKw}
              onChange={(e) => {
                const next = e.target.value;
                setCodeKw(next);
                if (!next) {
                  setDetailPage(1);
                  void fetchDetailCodes(selectedGroup.name, 1, '');
                }
              }}
              onSearch={(v) => {
                setDetailPage(1);
                void fetchDetailCodes(selectedGroup.name, 1, v);
              }}
              style={{ width: isMobile ? '100%' : 220 }}
            />
            <Button icon={<CopyOutlined />} onClick={() => void copyPageCodes()}>
              {isMobile ? '复制本页' : '复制本页全部兑换码'}
            </Button>
            <Button icon={<SyncOutlined />} onClick={() => void fetchDetailCodes(selectedGroup.name, detailPage, codeKw)}>
              刷新
            </Button>
          </Space>
        </div>

        {/* 4 KPI Metric Cards */}
        <Row gutter={[isMobile ? 8 : 16, isMobile ? 8 : 16]} style={{ marginBottom: 16 }}>
          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>单码面额</Text>
                  <WalletOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace', letterSpacing: '-0.03em' }}>
                  {fmtMoney(selectedGroup.quota, currencySymbol)}
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)', display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 4 }}>
                <span>总面额: <strong style={{ color: 'var(--ant-color-text)', fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQuota, currencySymbol)}</strong></span>
                <span>共 <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.total_count}</strong> 码</span>
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>累计核销</Text>
                  <CheckCircleOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace' }}>
                  {selectedGroup.used_count}
                  <span style={{ fontSize: 12, fontWeight: 400, marginLeft: 4, color: 'var(--ant-color-text-tertiary)' }}>次</span>
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)', display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 4 }}>
                <span>单码: <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.max_uses > 0 ? selectedGroup.max_uses : '不限'}</strong></span>
                <span>每人: <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.per_user_limit > 0 ? selectedGroup.per_user_limit : '不限'}</strong></span>
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>有效可用码</Text>
                  <SafetyCertificateOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace' }}>
                  {selectedGroup.active_count}
                  <span style={{ fontSize: 12, fontWeight: 400, marginLeft: 4, color: 'var(--ant-color-text-tertiary)' }}>/ {selectedGroup.total_count}</span>
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)' }}>
                暂停 {selectedGroup.paused_count} · 关闭 {closedOrVoid}
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>有效期</Text>
                  <ClockCircleOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                {selectedGroup.expires_at ? (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span style={{ fontSize: isMobile ? 12 : 15, fontWeight: 600, fontFamily: 'ui-monospace, monospace' }}>
                      {dayjs(selectedGroup.expires_at).format('YYYY-MM-DD HH:mm')}
                    </span>
                    <Tag color={dayjs(selectedGroup.expires_at).isBefore(dayjs()) ? 'default' : 'success'} style={{ margin: 0, fontSize: 11 }}>
                      {dayjs(selectedGroup.expires_at).isBefore(dayjs()) ? '已过期' : '有效'}
                    </Tag>
                  </div>
                ) : (
                  <div style={{ fontSize: isMobile ? 16 : 18, fontWeight: 700 }}>永久有效</div>
                )}
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)' }}>
                生效: <span style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.starts_at ? formatApiDateTime(selectedGroup.starts_at) : '立即生效'}</span>
              </div>
            </div>
          </Col>
        </Row>

        {/* Secondary Meta Strip */}
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            flexWrap: 'wrap',
            gap: 12,
            padding: '10px 16px',
            marginBottom: 20,
            borderRadius: 8,
            background: 'var(--ant-color-fill-quaternary)',
            border: '1px solid var(--ant-color-border-secondary)',
            fontSize: 12,
          }}
        >
          <Space size={14} wrap>
            <Text type="secondary" style={{ fontSize: 12 }}>
              创建时间: <span style={{ color: 'var(--ant-color-text)', fontFamily: 'ui-monospace, monospace' }}>{selectedGroup.created_at ? formatApiDateTime(selectedGroup.created_at) : '-'}</span>
            </Text>
            <span style={{ color: 'var(--ant-color-border)' }}>|</span>
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
              <Text type="secondary" style={{ fontSize: 12 }}>管理员备注:</Text>
              {renderInlineRemark(selectedGroup.name, selectedGroup.remark)}
            </div>
            {elig && (
              <>
                <span style={{ color: 'var(--ant-color-border)' }}>|</span>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  领取门槛: <span style={{ color: 'var(--ant-color-text)', fontWeight: 500 }}>{elig}</span>
                </Text>
              </>
            )}
            {isVoucher && (
              <>
                <span style={{ color: 'var(--ant-color-border)' }}>|</span>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  券后有效期: <span style={{ color: 'var(--ant-color-text)', fontWeight: 500 }}>{(selectedGroup.valid_days || 0) > 0 ? `${selectedGroup.valid_days} 天` : '永久有效'}</span>
                </Text>
              </>
            )}
            {isVoucher && selectedGroup.allowed_models?.length > 0 && (
              <>
                <span style={{ color: 'var(--ant-color-border)' }}>|</span>
                <Space size={4} wrap>
                  <Text type="secondary" style={{ fontSize: 12 }}>适用模型:</Text>
                  {formatDiscountLabel(selectedGroup.voucher_discount) && (
                    <Tag color="green" style={{ margin: 0, fontSize: 11 }}>{formatDiscountLabel(selectedGroup.voucher_discount)}</Tag>
                  )}
                  {selectedGroup.allowed_models.map((m) => {
                    const info = modelMap[m];
                    return (
                      <Tooltip key={m} title={renderModelTooltip([m])}>
                        <Tag style={{ border: 'none', margin: 0, fontSize: 11, background: 'var(--ant-color-fill-secondary)', cursor: 'help' }}>
                          {info?.name || info?.model_id || m}
                        </Tag>
                      </Tooltip>
                    );
                  })}
                </Space>
              </>
            )}
          </Space>
          <Text type="secondary" style={{ fontSize: 12 }}>
            共展示 {detailCodes.length} / {detailTotal} 个兑换码
          </Text>
        </div>

        {isMobile ? (
          <MobileCardList
            loading={detailLoading}
            rowKey="id"
            dataSource={detailCodes}
            compact
            pagination={{
              current: detailPage,
              pageSize: 20,
              total: detailTotal,
              onChange: (p) => {
                setDetailPage(p);
                void fetchDetailCodes(selectedGroup.name, p, codeKw);
              },
            }}
            renderCard={(r: RedemptionItem) => {
              const voucher = r.code_type === 'model_voucher';
              const openUses = hasOpenUses(r);
              return (
                <MobileCard
                  compact
                  title={<Text code copyable={{ text: r.code }} style={{ fontSize: 12 }}>{r.code}</Text>}
                  extra={renderStatusPill(r)}
                >
                  <CardRow compact label="面额">
                    <Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(r.quota, currencySymbol)}</Text>
                  </CardRow>
                  <CardRow compact label="可用 / 已用">
                    <Text style={{ fontFamily: 'ui-monospace, monospace' }}>{r.max_uses === 0 ? '不限' : r.max_uses}/{r.used_count}</Text>
                  </CardRow>
                  <CardRow compact label="核销用户">{r.redeemers?.length || 0} 人</CardRow>
                  <CardActions>
                    {r.redeemers?.length > 0 && (
                      <Button
                        size="small"
                        icon={<EyeOutlined />}
                        onClick={() => {
                          setActiveLogCode(r);
                          setLogSearch('');
                          setLogFilter('all');
                          setLogPage(1);
                        }}
                      >
                        明细
                      </Button>
                    )}
                    {r.status === 1 && <Button size="small" icon={<StopOutlined />} onClick={() => void handleCodeStatus(r, 0)}>暂停</Button>}
                    {r.status === 0 && <Button size="small" icon={<CheckCircleOutlined />} onClick={() => void handleCodeStatus(r, 1)}>恢复</Button>}
                    {r.used_count > 0 && openUses && (
                      <Popconfirm
                        title={voucher ? '作废该码全部核销记录并关闭？' : '撤回该码全部未退回余额并关闭？'}
                        onConfirm={() => void (voucher ? handleRevokeVoucher(r) : handleRefundBalance(r))}
                      >
                        <Button size="small" icon={<RollbackOutlined />} danger />
                      </Popconfirm>
                    )}
                    {r.used_count === 0 && (
                      <Popconfirm title="确认物理删除该未核销兑换码？" onConfirm={() => void handleDeleteCode(r)}>
                        <Button size="small" icon={<DeleteOutlined />} danger />
                      </Popconfirm>
                    )}
                  </CardActions>
                </MobileCard>
              );
            }}
          />
        ) : (
        <Table
          className="compact-table"
          size="small"
          loading={detailLoading}
          rowKey="id"
          dataSource={detailCodes}
          columns={detailColumns}
          scroll={{ x: 'max-content' }}
          pagination={{
            current: detailPage,
            pageSize: 20,
            total: detailTotal,
            showSizeChanger: false,
            onChange: (p) => {
              setDetailPage(p);
              void fetchDetailCodes(selectedGroup.name, p, codeKw);
            },
          }}
        />
        )}

        {/* Right-Side Redemption Logs Drawer */}
        <Drawer
          title={
            <Space size={8} wrap>
              <Text strong style={{ fontSize: 16 }}>核销明细</Text>
              {activeLogCode && (
                <>
                  <Tag style={{ border: 'none', margin: 0, fontFamily: 'ui-monospace, monospace', fontSize: 12, background: 'var(--ant-color-fill-secondary)' }}>
                    {activeLogCode.code}
                  </Tag>
                  <Button
                    type="text"
                    size="small"
                    icon={<CopyOutlined />}
                    onClick={async () => {
                      if (await copyToClipboard(activeLogCode.code)) message.success('已复制');
                    }}
                  />
                </>
              )}
            </Space>
          }
          placement="right"
          size={isMobile ? '100%' : 720}
          open={Boolean(activeLogCode)}
          onClose={() => setActiveLogCode(null)}
          styles={{
            body: {
              padding: '16px 20px',
              background: 'var(--ant-color-bg-layout)',
              display: 'flex',
              flexDirection: 'column',
              gap: 16,
            },
          }}
        >
          {activeLogCode && (
            <>
              {/* 4 Top Stat Cards */}
              <Row gutter={[10, 10]}>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>核销人数</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{drawerPeople.length}</Text>
                    <Text type="secondary" style={{ fontSize: 12, marginLeft: 4 }}>人</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>总核销次数</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{statTotalUses}</Text>
                    <Text type="secondary" style={{ fontSize: 12, marginLeft: 4 }}>次</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>有效入账金额</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(statCredited, currencySymbol)}</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>已退回笔数</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace', color: statRefundedUses > 0 ? 'var(--ant-color-text-tertiary)' : undefined }}>
                      {statRefundedUses}
                    </Text>
                    <Text type="secondary" style={{ fontSize: 12, marginLeft: 4 }}>笔</Text>
                  </div>
                </Col>
              </Row>

              {/* Search & Filter Toolbar */}
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 10,
                  flexWrap: 'wrap',
                  background: 'var(--ant-color-bg-container)',
                  padding: '10px 14px',
                  borderRadius: 8,
                  border: '1px solid var(--ant-color-border-secondary)',
                }}
              >
                <Space wrap>
                  <Input
                    allowClear
                    placeholder="搜索用户邮箱 / 昵称 / UID"
                    value={logSearch}
                    onChange={(e) => {
                      setLogSearch(e.target.value);
                      setLogPage(1);
                    }}
                    style={{ width: isMobile ? '100%' : 220 }}
                  />
                  <Radio.Group
                    value={logFilter}
                    onChange={(e) => {
                      setLogFilter(e.target.value);
                      setLogPage(1);
                    }}
                  >
                    <Radio.Button value="all">全部</Radio.Button>
                    <Radio.Button value="open">有效</Radio.Button>
                    <Radio.Button value="refunded">{drawerVoucher ? '已作废' : '已退回'}</Radio.Button>
                  </Radio.Group>
                </Space>
                {statOpenUses > 0 && !drawerClosed && (
                  <Popconfirm
                    title={drawerVoucher ? '确认作废全部核销记录？' : '确认退回全部未退回余额？'}
                    okText="确认"
                    cancelText="取消"
                    okButtonProps={{ danger: true }}
                    onConfirm={() => void (drawerVoucher ? handleRevokeVoucher(activeLogCode) : handleRefundBalance(activeLogCode))}
                  >
                    <Button danger>{drawerVoucher ? '全部作废' : '全部退回'}</Button>
                  </Popconfirm>
                )}
              </div>

              {/* Per-user grouped log cards */}
              {pagedPeople.length === 0 ? (
                <div style={{ padding: '40px 0', textAlign: 'center', background: 'var(--ant-color-bg-container)', borderRadius: 8, border: '1px solid var(--ant-color-border-secondary)' }}>
                  <Text type="secondary">暂无匹配的核销记录</Text>
                </div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                  {pagedPeople.map((person) => {
                    const uses = person.uses || [];
                    const openUses = uses.filter((u) => !drawerClosed && u.refunded === 0);
                    const openAmount = openUses.reduce((acc, u) => acc + (Number(u.amount) || 0), 0);
                    return (
                      <div
                        key={person.user_id}
                        style={{
                          padding: '12px 16px',
                          borderRadius: 8,
                          background: 'var(--ant-color-bg-container)',
                          border: '1px solid var(--ant-color-border-secondary)',
                        }}
                      >
                        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8, marginBottom: 8 }}>
                          <Space size={8} wrap>
                            <Text strong style={{ fontSize: 14 }}>{person.display_name || person.email || '-'}</Text>
                            <Tag style={{ border: 'none', margin: 0, fontSize: 11, background: 'var(--ant-color-fill-secondary)', fontFamily: 'ui-monospace, monospace' }}>
                              UID: {person.user_uid || person.user_id}
                            </Tag>
                            {person.display_name && person.email && (
                              <Text type="secondary" style={{ fontSize: 12 }}>{person.email}</Text>
                            )}
                          </Space>
                          <Space size={8}>
                            <Text type="secondary" style={{ fontSize: 12 }}>核销 {uses.length} 次</Text>
                            <Text type="secondary" style={{ fontSize: 12 }}>·</Text>
                            <Text strong style={{ fontSize: 13, fontFamily: 'ui-monospace, monospace' }}>
                              有效: {fmtMoney(openAmount, currencySymbol)}
                            </Text>
                            {openUses.length > 1 && (
                              <Popconfirm
                                title={drawerVoucher ? '作废该用户全部核销？' : '退回该用户全部余额？'}
                                okText="确认"
                                cancelText="取消"
                                okButtonProps={{ danger: true }}
                                onConfirm={() =>
                                  void (drawerVoucher
                                    ? handleRevokeVoucher(activeLogCode, { user_id: person.user_id })
                                    : handleRefundBalance(activeLogCode, { user_id: person.user_id }))
                                }
                              >
                                <Button danger size="small" type="link" style={{ padding: '0 4px', height: 'auto', fontSize: 12 }}>
                                  {drawerVoucher ? '作废该用户' : '退回该用户'}
                                </Button>
                              </Popconfirm>
                            )}
                          </Space>
                        </div>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                          {uses.map((u) => {
                            const returned = drawerClosed || u.refunded !== 0;
                            return (
                              <div
                                key={u.id}
                                style={{
                                  display: 'flex',
                                  justifyContent: 'space-between',
                                  alignItems: 'center',
                                  padding: '6px 12px',
                                  borderRadius: 6,
                                  background: 'var(--ant-color-fill-quaternary)',
                                  border: '1px solid var(--ant-color-border-secondary)',
                                }}
                              >
                                <Space size={12}>
                                  <Text type="secondary" style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace' }}>
                                    {dayjs(u.created_at).format('YYYY-MM-DD HH:mm:ss')}
                                  </Text>
                                  <Text strong style={{ fontSize: 13, fontFamily: 'ui-monospace, monospace' }}>
                                    +{fmtMoney(u.amount, currencySymbol)}
                                  </Text>
                                </Space>
                                {returned ? (
                                  <Tag style={{ border: 'none', margin: 0, fontSize: 11, background: 'var(--ant-color-fill-secondary)' }}>
                                    {drawerVoucher ? '已作废' : '已退回'}
                                  </Tag>
                                ) : (
                                  <Popconfirm
                                    title={drawerVoucher ? '作废此笔券记录？' : '退回此笔账本余额？'}
                                    okText="确认"
                                    cancelText="取消"
                                    okButtonProps={{ danger: true }}
                                    onConfirm={() =>
                                      void (drawerVoucher
                                        ? handleRevokeVoucher(activeLogCode, { log_id: u.id })
                                        : handleRefundBalance(activeLogCode, { log_id: u.id }))
                                    }
                                  >
                                    <Button danger size="small" type="link" style={{ padding: 0, height: 'auto', fontSize: 12 }}>
                                      {drawerVoucher ? '作废此笔' : '退回此笔'}
                                    </Button>
                                  </Popconfirm>
                                )}
                              </div>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })}
                  <div style={{ display: 'flex', justifyContent: 'flex-end', paddingTop: 4 }}>
                    <Pagination
                      size="small"
                      current={logPage}
                      pageSize={LOG_PAGE_SIZE}
                      total={filteredPeople.length}
                      showSizeChanger={false}
                      onChange={setLogPage}
                      showTotal={(tot) => `共 ${tot} 位用户`}
                    />
                  </div>
                </div>
              )}
            </>
          )}
        </Drawer>
      </Card>
    );
  }

  // ==================== LIST VIEW (aligned with tkeapi Redemptions.tsx) ====================
  const groupColumns = [
    {
      title: '活动 ID / 备注',
      dataIndex: 'name',
      key: 'name_remark',
      width: 195,
      render: (name: string, g: RedemptionGroup) => (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
          <div><Text code>{g.activity_id || name}</Text></div>
          {renderInlineRemark(name, g.remark)}
        </div>
      ),
    },
    {
      title: '类型',
      dataIndex: 'code_type',
      key: 'code_type',
      width: 132,
      filters: [
        { text: '全部', value: 'all' },
        { text: '余额', value: 'balance' },
        { text: '模型代金券', value: 'model_voucher' },
      ],
      filterMultiple: false,
      filteredValue: [codeType],
      render: (ct: string) =>
        ct === 'model_voucher' ? <Tag color="purple">模型代金券</Tag> : <Tag color="blue">余额</Tag>,
    },
    {
      title: '活动名称',
      dataIndex: 'name',
      key: 'activity_name',
      render: (name: string, g: RedemptionGroup) => (
        <Button type="link" style={{ padding: 0, height: 'auto', fontWeight: 600 }} onClick={() => openGroupDetail(g)}>
          {name}
        </Button>
      ),
    },
    {
      title: '总码数',
      key: 'total_count',
      width: 145,
      render: (_: unknown, g: RedemptionGroup) => (
        <Space size={8} style={{ whiteSpace: 'nowrap' }}>
          <Tag color="geekblue" style={{ margin: 0 }}>{g.total_count}</Tag>
          <Text type="secondary" style={{ fontSize: 12 }}>
            已核销: <Text strong>{g.used_count}</Text>
          </Text>
        </Space>
      ),
    },
    {
      title: '总面额',
      key: 'total_quota',
      width: 210,
      render: (_: unknown, g: RedemptionGroup) => {
        const isVoucher = g.code_type === 'model_voucher';
        const totalQ = (Number(g.quota) || 0) * (Number(g.total_count) || 0);
        const disc = isVoucher ? formatDiscountLabel(g.voucher_discount) : '';
        return (
          <div style={{ lineHeight: 1.35 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQ, currencySymbol)}</Text>
              {isVoucher && g.allowed_models?.length > 0 && (
                <Tooltip title={renderModelTooltip(g.allowed_models)}>
                  <Tag color="cyan" style={{ margin: 0, fontSize: 10, lineHeight: '16px', padding: '0 4px', cursor: 'help' }}>
                    限 {g.allowed_models.length} 个模型
                  </Tag>
                </Tooltip>
              )}
            </div>
            {isVoucher && (g.worth_quota > 0 || disc) && (
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)' }}>
                {[g.worth_quota > 0 ? `参考 ${fmtMoney(g.worth_quota, currencySymbol)}` : '', disc].filter(Boolean).join(' · ')}
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: '核销规则',
      key: 'rule',
      width: 125,
      render: (_: unknown, g: RedemptionGroup) => (
        <div style={{ fontSize: 12, color: 'var(--ant-color-text-secondary)', lineHeight: 1.5 }}>
          <div>单码: <Text strong>{g.max_uses > 0 ? g.max_uses : '不限'}</Text></div>
          <div>每人: <Text strong>{g.per_user_limit > 0 ? g.per_user_limit : '不限'}</Text></div>
        </div>
      ),
    },
    {
      title: '有效期',
      key: 'validity',
      width: 185,
      render: (_: unknown, g: RedemptionGroup) => renderValidity(g.starts_at, g.expires_at),
    },
    {
      title: '创建时间',
      dataIndex: 'created_at',
      key: 'created_at',
      width: 145,
      render: (dt: string) => (dt ? dayjs(dt).format('YYYY-MM-DD HH:mm') : '-'),
    },
    {
      title: '操作',
      key: 'actions',
      width: 100,
      fixed: 'right' as const,
      render: (_: unknown, g: RedemptionGroup) => (
        <Space size={6}>
          <Tooltip title="查看活动明细">
            <Button size="small" icon={<EyeOutlined />} onClick={() => openGroupDetail(g)} />
          </Tooltip>
          <Popconfirm title={`确认删除活动「${g.name}」全部兑换码？`} onConfirm={() => void handleDeleteGroup(g.name)}>
            <Tooltip title="删除整组">
              <Button size="small" icon={<DeleteOutlined />} danger />
            </Tooltip>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <Card variant="borderless">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 16, flexWrap: 'wrap', gap: 12 }}>
        <Title level={isMobile ? 4 : 2} style={{ margin: 0 }}>兑换券管理</Title>
        <Space wrap>
          <Input.Search
            placeholder="搜索活动名称 / 备注..."
            allowClear
            value={search}
            onChange={(e) => {
              const next = e.target.value;
              setSearch(next);
              if (!next) {
                setPage(1);
                void fetchGroups(1, '', codeType);
              }
            }}
            onSearch={(v) => {
              setPage(1);
              void fetchGroups(1, v, codeType);
            }}
            style={{ width: isMobile ? 200 : 260 }}
          />
          <Button icon={<SyncOutlined />} onClick={() => void fetchGroups()} loading={loading}>
            刷新
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => navigate('new')}>
            批量生成兑换码
          </Button>
        </Space>
      </div>

      {/* Full-width Feature Toggle Banner aligned with tkeapi */}
      <div
        style={{
          marginBottom: 24,
          padding: '12px 16px',
          borderRadius: 8,
          border: '1px solid var(--ant-color-border)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 16,
          flexWrap: 'wrap',
        }}
      >
        <div>
          <Text strong>兑换码功能开关</Text>
          <div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              开启后用户端钱包将显示兑换码充值入口，关闭后用户端隐藏入口并拒绝核销请求。
            </Text>
          </div>
        </div>
        <Switch
          checked={enabled}
          loading={toggleLoading}
          onChange={(checked) => void handleToggleEnabled(checked)}
          checkedChildren="已开启"
          unCheckedChildren="已关闭"
        />
      </div>

      {isMobile ? (
        <MobileCardList
          loading={loading}
          rowKey="name"
          dataSource={groups}
          pagination={{
            current: page,
            pageSize: 20,
            total,
            onChange: (p) => {
              setPage(p);
              void fetchGroups(p);
            },
          }}
          renderCard={(g: RedemptionGroup) => {
            const isVoucher = g.code_type === 'model_voucher';
            const totalQ = (Number(g.quota) || 0) * (Number(g.total_count) || 0);
            return (
              <MobileCard
                title={<Button type="link" style={{ padding: 0, fontWeight: 600 }} onClick={() => openGroupDetail(g)}>{g.name}</Button>}
                extra={<Tag color={isVoucher ? 'purple' : 'blue'}>{isVoucher ? '模型代金券' : '余额'}</Tag>}
              >
                <CardRow label="活动 ID"><Text code>{g.activity_id || g.name}</Text></CardRow>
                <CardRow label="总码数 / 已核销">{g.total_count} / {g.used_count}</CardRow>
                <CardRow label="总面额"><Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQ, currencySymbol)}</Text></CardRow>
                <CardRow label="规则">单码 {g.max_uses > 0 ? g.max_uses : '不限'} · 每人 {g.per_user_limit > 0 ? g.per_user_limit : '不限'}</CardRow>
                <CardRow label="备注">{renderInlineRemark(g.name, g.remark)}</CardRow>
                <CardActions>
                  <Button size="small" icon={<EyeOutlined />} onClick={() => openGroupDetail(g)}>查看明细</Button>
                  <Popconfirm title="确认删除整组兑换码？" onConfirm={() => void handleDeleteGroup(g.name)}>
                    <Button size="small" icon={<DeleteOutlined />} danger>删除</Button>
                  </Popconfirm>
                </CardActions>
              </MobileCard>
            );
          }}
        />
      ) : (
        <Table
          className="compact-table"
          size="small"
          loading={loading}
          rowKey="name"
          dataSource={groups}
          columns={groupColumns}
          scroll={{ x: 'max-content' }}
          onChange={(_pagination, filters, _sorter, extra) => {
            if (extra.action === 'filter') {
              const raw = filters.code_type;
              const selected = raw && raw.length > 0 ? String(raw[0]) : 'all';
              setCodeType(selected);
              setPage(1);
              void fetchGroups(1, search, selected);
            }
          }}
          pagination={{
            current: page,
            pageSize: 20,
            total,
            showSizeChanger: false,
            onChange: (p) => {
              setPage(p);
              void fetchGroups(p);
            },
          }}
        />
      )}
    </Card>
  );
};

export default Redemptions;
