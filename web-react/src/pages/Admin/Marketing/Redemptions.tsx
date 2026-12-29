import React, { useCallback, useEffect, useMemo, useState } from 'react';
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
  SearchOutlined,
  SafetyCertificateOutlined,
  StopOutlined,
  SyncOutlined,
  TeamOutlined,
  WalletOutlined,
} from '@ant-design/icons';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import dayjs from 'dayjs';
import request from '../../../utils/request';
import { copyToClipboard } from '../../../utils/clipboard';
import { formatApiDateTime, parseApiTimeAsUtc } from '../../../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../../components/MobileCardList';
import { toDisplayLocale } from '../../../utils/language';
import { inlineErrors, reportMarketingError } from './MarketingFeedback';
import { redemptionReversal, voucherRecordDeadline, type ReversalTarget } from './redemptionRuntime';
import './Marketing.css';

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

function hasOpenUses(r: RedemptionItem): boolean {
  if (r.status === -2) return false;
  return (r.redeemers || []).some((rd) => (rd.uses || []).some((u) => (u.refunded ?? 0) === 0));
}

export const Redemptions: React.FC = () => {
  const navigate = useNavigate();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const { t, i18n } = useTranslation();
  const money = useMemo(() => new Intl.NumberFormat(toDisplayLocale(i18n.language), {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 2,
    maximumFractionDigits: 4,
  }), [i18n.language]);
  const fmtMoney = (value: number) => money.format(Number(value) || 0);

  const formatDiscountLabel = (rate?: number | null) => {
    const num = Number(rate);
    if (!Number.isFinite(num) || num <= 0 || num === 1) return '';
    return t('ui_marketing.legacy_multiplier', {
      rate: num.toLocaleString(toDisplayLocale(i18n.language), { maximumFractionDigits: 4 }),
    });
  };

  const eligibilityText = (g: RedemptionGroup) => {
    const conditions: [string, number | undefined][] = [
      [t('ui_marketing.min_balance'), g.cond_min_balance],
      [t('ui_marketing.min_month_spend'), g.cond_month_spend],
      [t('ui_marketing.min_spend'), g.cond_total_spend],
      [t('ui_marketing.min_month_topup'), g.cond_month_recharge],
      [t('ui_marketing.min_topup'), g.cond_total_recharge],
    ];
    const parts = conditions.flatMap(([label, amount]) =>
      amount && amount > 0 ? [label + ' ' + fmtMoney(amount)] : []
    );
    if (!parts.length) return '';
    const match = g.condition_match === 1 ? t('ui_marketing.match_any') : t('ui_marketing.match_all');
    return [match, ...parts].join(' · ');
  };

  // A legacy voucher may expire a fixed number of days after redemption.
  // Otherwise its record inherits the code deadline. Neither affects the wallet.
  const voucherExpiry = (item: RedemptionItem | RedemptionGroup) => {
    if (item.valid_days && item.valid_days > 0) {
      return t('ui_marketing.voucher_days', { days: item.valid_days });
    }
    return item.expires_at ? t('ui_marketing.voucher_deadline') : t('ui_marketing.no_expiry');
  };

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
      const res: any = await request.get('/models', inlineErrors);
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
          ...inlineErrors,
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
      } catch (error) {
        reportMarketingError(error, 'common.fetch_failed');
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
        ...inlineErrors,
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
    } catch (error) {
      reportMarketingError(error, 'common.fetch_failed');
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
      await request.put('/redemptions/settings', { enabled: checked }, inlineErrors);
      setEnabled(checked);
      message.success(checked ? t('ui_marketing.redemption_enabled') : t('ui_marketing.redemption_disabled'));
    } catch (error) {
      reportMarketingError(error);
    } finally {
      setToggleLoading(false);
    }
  };

  const handleSaveRemark = async (name: string) => {
    setSavingRemark(true);
    try {
      await request.put('/redemptions/groups/remark', { name, remark: editingRemarkVal }, inlineErrors);
      message.success(t('ui_marketing.note_updated'));
      setEditingRemarkName(null);
      await fetchGroups();
    } catch (error) {
      reportMarketingError(error);
    } finally {
      setSavingRemark(false);
    }
  };

  const handleDeleteGroup = async (name: string) => {
    try {
      await request.delete('/redemptions/groups', { ...inlineErrors, params: { name } });
      message.success(t('ui_marketing.campaign_removed'));
      if (selectedGroup?.name === name) setSelectedGroup(null);
      await fetchGroups();
    } catch (error) {
      reportMarketingError(error);
    }
  };

  const updateCode = async (run: () => Promise<unknown>, successKey: string) => {
    try {
      const result = await run() as { revoked_count?: number; refunded_count?: number };
      if (result?.revoked_count === 0 || result?.refunded_count === 0) {
        message.info(t('ui_marketing.unchanged_record'));
      } else {
        message.success(i18n.t(successKey));
      }
      if (selectedGroup) {
        await Promise.all([fetchDetailCodes(selectedGroup.name, detailPage, codeKw), fetchGroups()]);
      }
    } catch (error) {
      reportMarketingError(error);
    }
  };

  const handleCodeStatus = (item: RedemptionItem, status: -1 | 0 | 1) => updateCode(
    () => request.put('/redemptions/' + item.id + '/status', { status }, inlineErrors),
    'ui_marketing.status_updated',
  );

  const handleReversal = (item: RedemptionItem, target: ReversalTarget) => {
    const action = redemptionReversal(item, target);
    if (!action) {
      message.error(t('ui_marketing.invalid_target'));
      return;
    }
    return updateCode(
      () => request.post(action.url, action.body, inlineErrors),
      item.code_type === 'model_voucher' ? 'ui_marketing.record_voided' : 'ui_marketing.credit_reversed',
    );
  };

  const handleDeleteCode = (item: RedemptionItem) => updateCode(
    () => request.delete('/redemptions/' + item.id, inlineErrors),
    'ui_marketing.code_deleted',
  );

  const openGroupDetail = (g: RedemptionGroup) => {
    setSelectedGroup(g);
    setDetailPage(1);
    setCodeKw('');
    void fetchDetailCodes(g.name, 1, '');
  };

  const renderModelTooltip = (modelKeys: string[]) => (
    <div style={{ maxHeight: 280, overflowY: 'auto', fontSize: 12, lineHeight: 1.5, width: 'min(215px, 72vw)', overflowWrap: 'anywhere' }}>
      <div style={{ fontWeight: 600, marginBottom: 6, borderBottom: '1px solid rgba(255,255,255,0.16)', paddingBottom: 4 }}>
        {t('ui_marketing.legacy_models')}
      </div>
      {modelKeys.map((rawKey) => {
        const info = modelMap[rawKey];
        return (
          <div key={rawKey} style={{ padding: '3px 0', borderBottom: '1px dashed rgba(255,255,255,0.12)' }}>
            <div><span style={{ opacity: 0.72 }}>MID: </span><span style={{ fontFamily: 'monospace' }}>{info?.mid || rawKey}</span></div>
            <div><span style={{ opacity: 0.72 }}>{t('common.name')}: </span><span>{info?.name || '-'}</span></div>
            <div><span style={{ opacity: 0.72 }}>{t('ui_marketing.model_id')}: </span><span style={{ fontFamily: 'monospace' }}>{info?.model_id || rawKey}</span></div>
          </div>
        );
      })}
    </div>
  );

  const renderVoucherDetails = (item: RedemptionItem | RedemptionGroup) => {
    if (item.code_type !== 'model_voucher') return null;
    const rate = formatDiscountLabel(item.voucher_discount);
    const models = item.allowed_models || [];
    if (!rate && !models.length && !(item.worth_quota > 0)) return null;
    return (
      <div className="marketing-voucher-details">
        {item.worth_quota > 0 && <span>{t('ui_marketing.reference', { value: fmtMoney(item.worth_quota) })}</span>}
        {rate && <span>{rate}</span>}
        {models.length > 0 && (
          <details>
            <summary>{t('ui_marketing.legacy_count', { total: models.length })}</summary>
            <Space size={4} wrap>
              {models.map((key) => {
                const info = modelMap[key];
                return (
                  <Tooltip key={key} title={renderModelTooltip([key])}>
                    <Tag>{info?.name || info?.model_id || key}</Tag>
                  </Tooltip>
                );
              })}
            </Space>
          </details>
        )}
      </div>
    );
  };

  const renderValidity = (startsAt?: string | null, expiresAt?: string | null, showStart = true) => {
    const now = dayjs();
    const notStarted = Boolean(startsAt && dayjs(startsAt).isAfter(now));
    const expired = Boolean(expiresAt && dayjs(expiresAt).isBefore(now));
    return (
      <div style={{ fontSize: 12, lineHeight: 1.45 }}>
        <Space size={4} wrap>
          <span>{expiresAt ? formatApiDateTime(expiresAt) : t('ui_marketing.no_expiry')}</span>
          {notStarted ? (
            <Tag color="warning" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>{t('ui_marketing.not_started')}</Tag>
          ) : expired ? (
            <Tag color="default" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>{t('ui_marketing.expired')}</Tag>
          ) : (
            <Tag color="success" style={{ margin: 0, fontSize: 10, padding: '0 4px' }}>{t('ui_marketing.in_window')}</Tag>
          )}
        </Space>
        {showStart && startsAt && (
          <div>
            <Text type="secondary" style={{ fontSize: 11 }}>{t('ui_marketing.starts')}: {formatApiDateTime(startsAt)}</Text>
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
        <Space size={4} wrap className="marketing-remark">
          <Input aria-label={t('ui_marketing.edit_note')}
            size="small"
            value={editingRemarkVal}
            maxLength={500}
            disabled={savingRemark}
            autoFocus
            placeholder={t('ui_marketing.note_placeholder')}
            onChange={(e) => setEditingRemarkVal(e.target.value)}
            onPressEnter={() => void handleSaveRemark(name)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.stopPropagation();
                setEditingRemarkName(null);
              }
            }}
            style={{ width: 150, maxWidth: '100%', fontSize: 12 }}
          />
          <Button aria-label={t('common.save')}
            type="text"
            size="small"
            loading={savingRemark}
            icon={<CheckOutlined style={{ fontSize: 12, color: 'var(--ant-color-primary)' }} />}
            onClick={() => void handleSaveRemark(name)}
            style={{ width: 22, height: 22, padding: 0 }}
          />
          <Button aria-label={t('common.cancel')}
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
      <button
        type="button"
        aria-label={remarkText ? t('ui_marketing.edit_note') + ' · ' + remarkText : t('ui_marketing.add_note')}
        onClick={() => {
          setEditingRemarkName(name);
          setEditingRemarkVal(remark || '');
        }}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          gap: 4,
          maxWidth: 'min(100%, 175px)',
          background: 'none',
          border: 0,
          padding: 0,
          font: 'inherit',
          cursor: 'pointer',
          fontSize: 12,
          color: remarkText ? 'var(--ant-color-text-secondary)' : 'var(--ant-color-text-quaternary)',
        }}
      >
        <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          {remarkText || t('ui_marketing.add_note')}
        </span>
        <EditOutlined style={{ fontSize: 11, opacity: 0.75, flexShrink: 0 }} />
      </button>
    );
  };

  const renderStatusPill = (r: RedemptionItem) => {
    const now = dayjs();
    if (r.status === -2) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>{r.code_type === 'model_voucher' ? t('ui_marketing.void_closed') : t('ui_marketing.reverse_closed')}</Tag>;
    }
    if (r.status === -1) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-tertiary)', fontSize: 12 }}>{t('ui_marketing.voided')}</Tag>;
    }
    if (r.status === 0) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>{t('ui_marketing.paused')}</Tag>;
    }
    if (r.starts_at && dayjs(r.starts_at).isAfter(now)) {
      return <Tag style={{ border: '1px solid var(--ant-color-border-secondary)', background: 'var(--ant-color-fill-quaternary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>{t('ui_marketing.not_started')}</Tag>;
    }
    if (r.expires_at && dayjs(r.expires_at).isBefore(now)) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-tertiary)', fontSize: 12 }}>{t('ui_marketing.expired')}</Tag>;
    }
    if (r.max_uses > 0 && r.used_count >= r.max_uses) {
      return <Tag style={{ border: 'none', background: 'var(--ant-color-fill-secondary)', color: 'var(--ant-color-text-secondary)', fontSize: 12 }}>{t('ui_marketing.exhausted')}</Tag>;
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
        {t('common.enabled')}
      </Tag>
    );
  };

  // ==================== FULL-PAGE DRILL-DOWN DETAIL VIEW ====================
  if (selectedGroup) {
    const isVoucher = selectedGroup.code_type === 'model_voucher';
    const totalQuota = (Number(selectedGroup.quota) || 0) * (Number(selectedGroup.total_count) || 0);
    const closedOrVoid = (Number(selectedGroup.void_count) || 0);
    const elig = eligibilityText(selectedGroup);
    const copyPageCodes = async () => {
      const codes = detailCodes.map((c) => c.code).filter(Boolean);
      if (codes.length === 0) {
        message.warning(t('ui_marketing.no_codes'));
        return;
      }
      if (await copyToClipboard(codes.join('\n'))) {
        message.success(t('ui_marketing.copied_count', { total: codes.length }));
      } else {
        message.error(t('logs.copy_failed'));
      }
    };

    const detailColumns = [
      {
        title: t('redemptions.code'),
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
            <Tooltip title={t('redemptions.copy_code')}>
              <Button aria-label={t('redemptions.copy_code')}
                type="text"
                size="small"
                icon={<CopyOutlined style={{ fontSize: 13 }} />}
                onClick={async () => {
                  if (await copyToClipboard(code)) message.success(t('common.copied'));
                  else message.error(t('logs.copy_failed'));
                }}
              />
            </Tooltip>
          </Space>
        ),
      },
      {
        title: t('ui_marketing.face_value'),
        dataIndex: 'quota',
        key: 'quota',
        render: (q: number, r: RedemptionItem) => (
          <div style={{ lineHeight: 1.35 }}>
            <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>
              {fmtMoney(q)}
            </Text>
            {r.code_type !== selectedGroup.code_type && (
              <div>{r.code_type === 'model_voucher' ? t('ui_marketing.model_voucher') : t('ui_marketing.balance_code')}</div>
            )}
            {renderVoucherDetails(r)}
          </div>
        ),
      },
      {
        title: t('ui_marketing.redeem_until'),
        key: 'redemption_window',
        width: 196,
        render: (_: unknown, r: RedemptionItem) => (
          <div>
            {renderValidity(r.starts_at, r.expires_at)}
            {r.code_type === 'model_voucher' && (
              <Text type="secondary" style={{ fontSize: 11 }}>
                {t('ui_marketing.voucher_expiry')}: {voucherExpiry(r)}
              </Text>
            )}
          </div>
        ),
      },
      {
        title: t('ui_marketing.limit_used'),
        key: 'uses',
        width: 110,
        render: (_: unknown, r: RedemptionItem) => (
          <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>
            {r.max_uses === 0 ? t('redemptions.unlimited_short') : r.max_uses}/{r.used_count}
          </Text>
        ),
      },
      {
        title: t('ui_marketing.redeemers'),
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
                  <Tooltip title={t('ui_marketing.redemption_details')}>
                    <Button aria-label={t('ui_marketing.redemption_details')}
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
                      <Space size={6} wrap>
                        <Text type="secondary" style={{ fontSize: 11, fontFamily: 'ui-monospace, monospace' }}>
                          {formatApiDateTime(u.created_at, 'MM-DD HH:mm')}
                        </Text>
                        <Text style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace', fontWeight: 500 }}>
                          {fmtMoney(u.amount)}
                        </Text>
                      </Space>
                      {returned ? (
                        <Tag style={{ border: 'none', margin: 0, fontSize: 10, padding: '0 4px', background: 'var(--ant-color-fill-secondary)' }}>
                          {voucher ? t('ui_marketing.voided') : t('ui_marketing.reversed')}
                        </Tag>
                      ) : (
                        <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                          title={voucher ? t('ui_marketing.confirm_void_record') : t('ui_marketing.confirm_reverse_credit')}
                          okText={t('common.confirm')}
                          cancelText={t('common.cancel')}
                          okButtonProps={{ danger: true }}
                          onConfirm={() => handleReversal(r, { log_id: u.id })}
                        >
                          <Button danger size="small" type="link" style={{ padding: 0, height: 'auto', fontSize: 11 }}>
                            {voucher ? t('ui_marketing.void_record') : t('ui_marketing.reverse_credit')}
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
                <Space size={6} wrap>
                  <TeamOutlined style={{ fontSize: 13, color: 'var(--ant-color-text-secondary)' }} />
                  <Text strong style={{ fontSize: 12 }}>{t('ui_marketing.users_count', { total: people.length })}</Text>
                  <Tag style={{ border: 'none', margin: 0, padding: '0 5px', fontSize: 11, background: 'var(--ant-color-fill-secondary)', fontFamily: 'ui-monospace, monospace' }}>
                    {t('ui_marketing.uses_count', { total: totalUses })}
                  </Tag>
                  {totalRefunded > 0 && (
                    <Tag style={{ border: 'none', margin: 0, padding: '0 4px', fontSize: 10, background: 'var(--ant-color-fill-secondary)' }}>
                      {r.code_type === 'model_voucher' ? t('ui_marketing.voided') : t('ui_marketing.reversed')} {totalRefunded}
                    </Tag>
                  )}
                </Space>
                <div style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  <Text type="secondary" style={{ fontSize: 11 }}>
                    {people.slice(0, 2).map((p) => p.display_name || p.email).join(', ')}
                    {people.length > 2 ? '…' : ''}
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
                {t('ui_marketing.redemption_details')}
              </Button>
            </div>
          );
        },
      },
      {
        title: t('ui_marketing.last_redeemed'),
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
              {formatApiDateTime(latest, 'YYYY-MM-DD HH:mm')}
            </Text>
          ) : (
            <Text type="secondary">-</Text>
          );
        },
      },
      {
        title: t('common.status'),
        key: 'status',
        width: 105,
        render: (_: unknown, r: RedemptionItem) => renderStatusPill(r),
      },
      {
        title: t('common.actions'),
        key: 'actions',
        width: 170,
        fixed: 'right' as const,
        render: (_: unknown, r: RedemptionItem) => {
          const voucher = r.code_type === 'model_voucher';
          const openUses = hasOpenUses(r);
          return (
            <Space size={6}>
              {r.status === 1 && (
                <Tooltip title={t('ui_marketing.pause')}>
                  <Button aria-label={t('ui_marketing.pause')} size="small" icon={<StopOutlined />} onClick={() => void handleCodeStatus(r, 0)} />
                </Tooltip>
              )}
              {r.status === 0 && (
                <Tooltip title={t('ui_marketing.resume')}>
                  <Button aria-label={t('ui_marketing.resume')} size="small" icon={<CheckCircleOutlined />} onClick={() => void handleCodeStatus(r, 1)} />
                </Tooltip>
              )}
              {r.used_count > 0 && openUses && (
                <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                  title={voucher ? t('ui_marketing.confirm_void_all') : t('ui_marketing.confirm_reverse_all')}
                  okText={t('common.confirm')}
                  cancelText={t('common.cancel')}
                  okButtonProps={{ danger: true }}
                  onConfirm={() => handleReversal(r, 'code')}
                >
                  <Tooltip title={voucher ? t('ui_marketing.void_close') : t('ui_marketing.reverse_close')}>
                    <Button aria-label={voucher ? t('ui_marketing.void_close') : t('ui_marketing.reverse_close')} size="small" icon={<RollbackOutlined />} danger />
                  </Tooltip>
                </Popconfirm>
              )}
              {(r.status === 1 || r.status === 0) && (
                <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                  title={t('ui_marketing.confirm_void_code')}
                  okText={t('ui_marketing.void_code')}
                  cancelText={t('common.cancel')}
                  okButtonProps={{ danger: true }}
                  onConfirm={() => handleCodeStatus(r, -1)}
                >
                  <Tooltip title={t('ui_marketing.void_code')}>
                    <Button aria-label={t('ui_marketing.void_code')} size="small" icon={<CloseCircleOutlined />} danger />
                  </Tooltip>
                </Popconfirm>
              )}
              {r.used_count === 0 && (
                <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                  title={t('ui_marketing.confirm_delete_code')}
                  okText={t('common.delete')}
                  cancelText={t('common.cancel')}
                  okButtonProps={{ danger: true }}
                  onConfirm={() => handleDeleteCode(r)}
                >
                  <Tooltip title={t('common.delete')}>
                    <Button aria-label={t('common.delete')} size="small" icon={<DeleteOutlined />} danger />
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
      <Card className="marketing-redemptions" variant="borderless" styles={{ body: { padding: isMobile ? '12px' : '20px 24px' } }}>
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
              {t('redemptions.back_to_list')}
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
              {isVoucher ? t('ui_marketing.model_voucher') : t('ui_marketing.balance_code')}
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
              {t('ui_marketing.campaign_id')}: {selectedGroup.activity_id || selectedGroup.name}
            </Tag>
          </div>

          <Space className="marketing-search" size={8} wrap>
            <Input.Search
              aria-label={t('ui_marketing.code_search')}
              enterButton={<Button icon={<SearchOutlined />} aria-label={t('common.search')} />}
              placeholder={t('ui_marketing.code_search')}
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
              {t('ui_marketing.copy_page')}
            </Button>
            <Button icon={<SyncOutlined />} onClick={() => void fetchDetailCodes(selectedGroup.name, detailPage, codeKw)}>
              {t('common.refresh')}
            </Button>
          </Space>
        </div>

        <div className="marketing-group-info">
          <div>{t('ui_marketing.group_info')}</div>
          {(isVoucher || detailCodes.some((r) => r.code_type === 'model_voucher')) && (
            <div>{t('ui_marketing.voucher_credit')} {t('ui_marketing.legacy_explanation')}</div>
          )}
        </div>

        {/* 4 KPI Metric Cards */}
        <Row gutter={[isMobile ? 8 : 16, isMobile ? 8 : 16]} style={{ marginBottom: 16 }}>
          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>{t('ui_marketing.face_per_code')}</Text>
                  <WalletOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace', letterSpacing: '-0.03em' }}>
                  {fmtMoney(selectedGroup.quota)}
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)', display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 4 }}>
                <span>{t('ui_marketing.total_estimate')}: <strong style={{ color: 'var(--ant-color-text)', fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQuota)}</strong></span>
                <span>{t('ui_marketing.codes')}: <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.total_count}</strong></span>
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>{t('ui_marketing.stat_uses')}</Text>
                  <CheckCircleOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace' }}>
                  {selectedGroup.used_count}
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)', display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 4 }}>
                <span>{t('ui_marketing.per_code')}: <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.max_uses > 0 ? selectedGroup.max_uses : t('redemptions.unlimited_short')}</strong></span>
                <span>{t('ui_marketing.per_user')}: <strong style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.per_user_limit > 0 ? selectedGroup.per_user_limit : t('redemptions.unlimited_short')}</strong></span>
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>{t('ui_marketing.enabled_codes')}</Text>
                  <SafetyCertificateOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                <div style={{ fontSize: isMobile ? 18 : 24, fontWeight: 700, fontFamily: 'ui-monospace, monospace' }}>
                  {selectedGroup.active_count}
                  <span style={{ fontSize: 12, fontWeight: 400, marginLeft: 4, color: 'var(--ant-color-text-tertiary)' }}>/ {selectedGroup.total_count}</span>
                </div>
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)' }}>
                {t('ui_marketing.status_counts', { paused: selectedGroup.paused_count, closed: closedOrVoid })}
              </div>
            </div>
          </Col>

          <Col xs={12} sm={12} lg={6}>
            <div style={{ background: 'var(--ant-color-fill-quaternary)', border: '1px solid var(--ant-color-border-secondary)', borderRadius: 10, padding: isMobile ? '12px' : '16px 18px', height: '100%', display: 'flex', flexDirection: 'column', justifyContent: 'space-between' }}>
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 6 }}>
                  <Text type="secondary" style={{ fontSize: 12, fontWeight: 500 }}>{t('ui_marketing.redeem_until')}</Text>
                  <ClockCircleOutlined style={{ color: 'var(--ant-color-text-tertiary)', fontSize: 14 }} />
                </div>
                {renderValidity(selectedGroup.starts_at, selectedGroup.expires_at, false)}
              </div>
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)', marginTop: 8, paddingTop: 6, borderTop: '1px solid var(--ant-color-border-secondary)' }}>
                {t('ui_marketing.starts')}: <span style={{ color: 'var(--ant-color-text)' }}>{selectedGroup.starts_at ? formatApiDateTime(selectedGroup.starts_at) : t('ui_marketing.immediate')}</span>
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
              {t('ui_marketing.created')}: <span style={{ color: 'var(--ant-color-text)', fontFamily: 'ui-monospace, monospace' }}>{selectedGroup.created_at ? formatApiDateTime(selectedGroup.created_at) : '-'}</span>
            </Text>
            <span style={{ color: 'var(--ant-color-border)' }}>|</span>
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', maxWidth: '100%' }}>
              <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_marketing.admin_note')}:</Text>
              {renderInlineRemark(selectedGroup.name, selectedGroup.remark)}
            </div>
            {elig && (
              <>
                <span style={{ color: 'var(--ant-color-border)' }}>|</span>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  {t('ui_marketing.eligibility')}: <span style={{ color: 'var(--ant-color-text)', fontWeight: 500 }}>{elig}</span>
                </Text>
              </>
            )}
            {isVoucher && (
              <>
                <span style={{ color: 'var(--ant-color-border)' }}>|</span>
                <Text type="secondary" style={{ fontSize: 12 }}>
                  {t('ui_marketing.voucher_expiry')}: <span style={{ color: 'var(--ant-color-text)', fontWeight: 500 }}>{voucherExpiry(selectedGroup)}</span>
                </Text>
              </>
            )}
            {renderVoucherDetails(selectedGroup)}
          </Space>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {t('ui_marketing.codes_shown', { shown: detailCodes.length, total: detailTotal })}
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
                  <CardRow compact label={t('ui_marketing.face_value')}>
                    <Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(r.quota)}</Text>
                    {renderVoucherDetails(r)}
                  </CardRow>
                  {r.code_type !== selectedGroup.code_type && (
                    <CardRow compact label={t('ui_marketing.code_type')}>
                      {voucher ? t('ui_marketing.model_voucher') : t('ui_marketing.balance_code')}
                    </CardRow>
                  )}
                  <CardRow compact label={t('ui_marketing.redeem_until')}>
                    {renderValidity(r.starts_at, r.expires_at)}
                  </CardRow>
                  {voucher && (
                    <CardRow compact label={t('ui_marketing.voucher_expiry')}>{voucherExpiry(r)}</CardRow>
                  )}
                  <CardRow compact label={t('ui_marketing.limit_used')}>
                    <Text style={{ fontFamily: 'ui-monospace, monospace' }}>{r.max_uses === 0 ? t('redemptions.unlimited_short') : r.max_uses}/{r.used_count}</Text>
                  </CardRow>
                  <CardRow compact label={t('ui_marketing.redeemers')}>{r.redeemers?.length || 0}</CardRow>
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
                        {t('common.detail')}
                      </Button>
                    )}
                    {r.status === 1 && <Button size="small" icon={<StopOutlined />} onClick={() => void handleCodeStatus(r, 0)}>{t('ui_marketing.pause')}</Button>}
                    {r.status === 0 && <Button size="small" icon={<CheckCircleOutlined />} onClick={() => void handleCodeStatus(r, 1)}>{t('ui_marketing.resume')}</Button>}
                    {r.used_count > 0 && openUses && (
                      <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                        title={voucher ? t('ui_marketing.confirm_void_all') : t('ui_marketing.confirm_reverse_all')}
                        okText={t('common.confirm')}
                        cancelText={t('common.cancel')}
                        okButtonProps={{ danger: true }}
                        onConfirm={() => handleReversal(r, 'code')}
                      >
                        <Button aria-label={voucher ? t('ui_marketing.void_close') : t('ui_marketing.reverse_close')} size="small" icon={<RollbackOutlined />} danger />
                      </Popconfirm>
                    )}
                    {r.used_count === 0 && (
                      <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                        okText={t('common.delete')}
                        cancelText={t('common.cancel')}
                        okButtonProps={{ danger: true }}
                        title={t('ui_marketing.confirm_delete_code')}
                        onConfirm={() => handleDeleteCode(r)}
                      >
                        <Button aria-label={t('common.delete')} size="small" icon={<DeleteOutlined />} danger />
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
          className="marketing-redemption-drawer"
          title={
            <Space size={8} wrap>
              <Text strong style={{ fontSize: 16 }}>{t('ui_marketing.redemption_details')}</Text>
              {activeLogCode && (
                <>
                  <Tag style={{ border: 'none', margin: 0, fontFamily: 'ui-monospace, monospace', fontSize: 12, background: 'var(--ant-color-fill-secondary)' }}>
                    {activeLogCode.code}
                  </Tag>
                  <Button aria-label={t('redemptions.copy_code')}
                    type="text"
                    size="small"
                    icon={<CopyOutlined />}
                    onClick={async () => {
                      if (await copyToClipboard(activeLogCode.code)) message.success(t('common.copied'));
                      else message.error(t('logs.copy_failed'));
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
              {drawerVoucher && (
                <div className="marketing-voucher-info">
                  <div>{t('ui_marketing.voucher_credit')}</div>
                  <div>{t('ui_marketing.redeem_until')}: {activeLogCode.expires_at ? formatApiDateTime(activeLogCode.expires_at) : t('ui_marketing.no_expiry')}</div>
                  <div>{t('ui_marketing.voucher_expiry')}: {voucherExpiry(activeLogCode)}</div>
                  {renderVoucherDetails(activeLogCode)}
                </div>
              )}
              {/* 4 Top Stat Cards */}
              <Row gutter={[10, 10]}>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>{t('ui_marketing.stat_redeemers')}</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{drawerPeople.length}</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>{t('ui_marketing.stat_uses')}</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{statTotalUses}</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>{drawerVoucher ? t('ui_marketing.stat_unvoided') : t('ui_marketing.stat_net')}</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(statCredited)}</Text>
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <div style={{ padding: '10px 12px', borderRadius: 8, background: 'var(--ant-color-bg-container)', border: '1px solid var(--ant-color-border-secondary)' }}>
                    <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 2 }}>{drawerVoucher ? t('ui_marketing.stat_voided') : t('ui_marketing.stat_reversed')}</Text>
                    <Text strong style={{ fontSize: 16, fontFamily: 'ui-monospace, monospace', color: statRefundedUses > 0 ? 'var(--ant-color-text-tertiary)' : undefined }}>
                      {statRefundedUses}
                    </Text>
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
                  <Input aria-label={t('ui_marketing.search_people')}
                    allowClear
                    placeholder={t('ui_marketing.search_people')}
                    value={logSearch}
                    onChange={(e) => {
                      setLogSearch(e.target.value);
                      setLogPage(1);
                    }}
                    style={{ width: isMobile ? '100%' : 220 }}
                  />
                  <Radio.Group aria-label={t('common.status')}
                    value={logFilter}
                    onChange={(e) => {
                      setLogFilter(e.target.value);
                      setLogPage(1);
                    }}
                  >
                    <Radio.Button value="all">{t('common.all')}</Radio.Button>
                    <Radio.Button value="open">{drawerVoucher ? t('ui_marketing.unvoided') : t('ui_marketing.unreversed')}</Radio.Button>
                    <Radio.Button value="refunded">{drawerVoucher ? t('ui_marketing.all_voided') : t('ui_marketing.all_reversed')}</Radio.Button>
                  </Radio.Group>
                </Space>
                {statOpenUses > 0 && !drawerClosed && (
                  <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                    title={drawerVoucher ? t('ui_marketing.confirm_void_all') : t('ui_marketing.confirm_reverse_all')}
                    okText={t('common.confirm')}
                    cancelText={t('common.cancel')}
                    okButtonProps={{ danger: true }}
                    onConfirm={() => handleReversal(activeLogCode, 'code')}
                  >
                    <Button danger>{drawerVoucher ? t('ui_marketing.void_close') : t('ui_marketing.reverse_close')}</Button>
                  </Popconfirm>
                )}
              </div>

              {/* Per-user grouped log cards */}
              {pagedPeople.length === 0 ? (
                <div style={{ padding: '40px 0', textAlign: 'center', background: 'var(--ant-color-bg-container)', borderRadius: 8, border: '1px solid var(--ant-color-border-secondary)' }}>
                  <Text type="secondary">{t('ui_marketing.no_matches')}</Text>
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
                          <Space size={8} wrap>
                            <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_marketing.uses_count', { total: uses.length })}</Text>
                            <Text strong style={{ fontSize: 13, fontFamily: 'ui-monospace, monospace' }}>
                              {drawerVoucher ? t('ui_marketing.stat_unvoided') : t('ui_marketing.stat_net')}: {fmtMoney(openAmount)}
                            </Text>
                            {openUses.length > 1 && (
                              <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                                title={drawerVoucher ? t('ui_marketing.confirm_void_user') : t('ui_marketing.confirm_reverse_user')}
                                okText={t('common.confirm')}
                                cancelText={t('common.cancel')}
                                okButtonProps={{ danger: true }}
                                onConfirm={() => handleReversal(activeLogCode, { user_id: person.user_id })}
                              >
                                <Button danger size="small" type="link" style={{ padding: '0 4px', height: 'auto', fontSize: 12 }}>
                                  {drawerVoucher ? t('ui_marketing.void_user') : t('ui_marketing.reverse_user')}
                                </Button>
                              </Popconfirm>
                            )}
                          </Space>
                        </div>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                          {uses.map((u) => {
                            const returned = drawerClosed || u.refunded !== 0;
                            const deadline = drawerVoucher
                              ? voucherRecordDeadline(
                                  activeLogCode.valid_days,
                                  parseApiTimeAsUtc(u.created_at),
                                  parseApiTimeAsUtc(activeLogCode.expires_at),
                                )
                              : null;
                            const expired = deadline && deadline.getTime() <= Date.now();
                            return (
                              <div
                                key={u.id}
                                style={{
                                  display: 'flex',
                                  flexWrap: 'wrap',
                                  gap: 6,
                                  justifyContent: 'space-between',
                                  alignItems: 'center',
                                  padding: '6px 12px',
                                  borderRadius: 6,
                                  background: 'var(--ant-color-fill-quaternary)',
                                  border: '1px solid var(--ant-color-border-secondary)',
                                }}
                              >
                                <Space size={12} wrap>
                                  <Text type="secondary" style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace' }}>
                                    {formatApiDateTime(u.created_at, 'YYYY-MM-DD HH:mm:ss')}
                                  </Text>
                                  <Text strong style={{ fontSize: 13, fontFamily: 'ui-monospace, monospace' }}>
                                    +{fmtMoney(u.amount)}
                                  </Text>
                                  {drawerVoucher && !returned && (
                                    <Tag>{expired ? t('ui_marketing.expired') : t('redemptions.status_valid')}</Tag>
                                  )}
                                </Space>
                                {returned ? (
                                  <Tag style={{ border: 'none', margin: 0, fontSize: 11, background: 'var(--ant-color-fill-secondary)' }}>
                                    {drawerVoucher ? t('ui_marketing.voided') : t('ui_marketing.reversed')}
                                  </Tag>
                                ) : (
                                  <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                                    title={drawerVoucher ? t('ui_marketing.confirm_void_record') : t('ui_marketing.confirm_reverse_credit')}
                                    okText={t('common.confirm')}
                                    cancelText={t('common.cancel')}
                                    okButtonProps={{ danger: true }}
                                    onConfirm={() => handleReversal(activeLogCode, { log_id: u.id })}
                                  >
                                    <Button danger size="small" type="link" style={{ padding: 0, height: 'auto', fontSize: 12 }}>
                                      {drawerVoucher ? t('ui_marketing.void_record') : t('ui_marketing.reverse_credit')}
                                    </Button>
                                  </Popconfirm>
                                )}
                                {deadline && (
                                  <Text type="secondary" style={{ flexBasis: '100%', fontSize: 12 }}>
                                    {t('ui_marketing.voucher_expiry')}: {formatApiDateTime(deadline)}
                                  </Text>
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
                      showTotal={(tot) => t('ui_marketing.users_count', { total: tot })}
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
      title: t('ui_marketing.campaign_id_note'),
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
      title: t('common.type'),
      dataIndex: 'code_type',
      key: 'code_type',
      width: 132,
      filters: [
        { text: t('common.all'), value: 'all' },
        { text: t('redemptions.type_balance'), value: 'balance' },
        { text: t('ui_marketing.model_voucher'), value: 'model_voucher' },
      ],
      filterMultiple: false,
      filteredValue: [codeType],
      render: (ct: string) =>
        ct === 'model_voucher' ? <Tag color="purple">{t('ui_marketing.model_voucher')}</Tag> : <Tag color="blue">{t('redemptions.type_balance')}</Tag>,
    },
    {
      title: t('ui_marketing.campaign_name'),
      dataIndex: 'name',
      key: 'activity_name',
      render: (name: string, g: RedemptionGroup) => (
        <Button type="link" style={{ padding: 0, height: 'auto', fontWeight: 600 }} onClick={() => openGroupDetail(g)}>
          {name}
        </Button>
      ),
    },
    {
      title: t('ui_marketing.codes'),
      key: 'total_count',
      width: 145,
      render: (_: unknown, g: RedemptionGroup) => (
        <Space size={8} wrap>
          <Tag color="geekblue" style={{ margin: 0 }}>{g.total_count}</Tag>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {t('ui_marketing.stat_uses')}: <Text strong>{g.used_count}</Text>
          </Text>
        </Space>
      ),
    },
    {
      title: t('ui_marketing.total_estimate'),
      key: 'total_quota',
      width: 210,
      render: (_: unknown, g: RedemptionGroup) => {
        const isVoucher = g.code_type === 'model_voucher';
        const totalQ = (Number(g.quota) || 0) * (Number(g.total_count) || 0);
        const disc = isVoucher ? formatDiscountLabel(g.voucher_discount) : '';
        return (
          <div style={{ lineHeight: 1.35 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQ)}</Text>
              {isVoucher && g.allowed_models?.length > 0 && (
                <Tooltip title={renderModelTooltip(g.allowed_models)}>
                  <Tag color="cyan" style={{ margin: 0, fontSize: 10, lineHeight: '16px', padding: '0 4px', cursor: 'help' }}>
                    {t('ui_marketing.legacy_count', { total: g.allowed_models.length })}
                  </Tag>
                </Tooltip>
              )}
            </div>
            {isVoucher && (g.worth_quota > 0 || disc) && (
              <div style={{ fontSize: 11, color: 'var(--ant-color-text-secondary)' }}>
                {[g.worth_quota > 0 ? t('ui_marketing.reference', { value: fmtMoney(g.worth_quota) }) : '', disc].filter(Boolean).join(' · ')}
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: t('ui_marketing.rules'),
      key: 'rule',
      width: 125,
      render: (_: unknown, g: RedemptionGroup) => (
        <div style={{ fontSize: 12, color: 'var(--ant-color-text-secondary)', lineHeight: 1.5 }}>
          <div>{t('ui_marketing.per_code')}: <Text strong>{g.max_uses > 0 ? g.max_uses : t('redemptions.unlimited_short')}</Text></div>
          <div>{t('ui_marketing.per_user')}: <Text strong>{g.per_user_limit > 0 ? g.per_user_limit : t('redemptions.unlimited_short')}</Text></div>
        </div>
      ),
    },
    {
      title: t('ui_marketing.redeem_until'),
      key: 'validity',
      width: 185,
      render: (_: unknown, g: RedemptionGroup) => renderValidity(g.starts_at, g.expires_at),
    },
    {
      title: t('ui_marketing.created'),
      dataIndex: 'created_at',
      key: 'created_at',
      width: 145,
      render: (dt: string) => (dt ? formatApiDateTime(dt, 'YYYY-MM-DD HH:mm') : '-'),
    },
    {
      title: t('common.actions'),
      key: 'actions',
      width: 100,
      fixed: 'right' as const,
      render: (_: unknown, g: RedemptionGroup) => (
        <Space size={6}>
          <Tooltip title={t('ui_marketing.campaign_details')}>
            <Button aria-label={t('ui_marketing.campaign_details')} size="small" icon={<EyeOutlined />} onClick={() => openGroupDetail(g)} />
          </Tooltip>
          <Popconfirm classNames={{ root: 'marketing-confirmation' }}
            title={t('ui_marketing.confirm_delete_campaign', { name: g.name })}
            okText={t('common.delete')}
            cancelText={t('common.cancel')}
            okButtonProps={{ danger: true }}
            onConfirm={() => handleDeleteGroup(g.name)}
          >
            <Tooltip title={t('ui_marketing.delete_campaign')}>
              <Button aria-label={t('ui_marketing.delete_campaign')} size="small" icon={<DeleteOutlined />} danger />
            </Tooltip>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <Card className="marketing-redemptions" variant="borderless" styles={{ body: { padding: isMobile ? 12 : 24 } }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 16, flexWrap: 'wrap', gap: 12 }}>
        <Title level={isMobile ? 4 : 2} style={{ margin: 0 }}>{t('ui_marketing.campaigns')}</Title>
        <Space className="marketing-search" wrap>
          <Input.Search
            aria-label={t('ui_marketing.campaign_search')}
            enterButton={<Button icon={<SearchOutlined />} aria-label={t('common.search')} />}
            placeholder={t('ui_marketing.campaign_search')}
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
            style={{ width: isMobile ? '100%' : 260 }}
          />
          <Button icon={<SyncOutlined />} onClick={() => void fetchGroups()} loading={loading}>
            {t('common.refresh')}
          </Button>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => navigate('new')}>
            {t('ui_marketing.generate')}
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
          <Text strong>{t('ui_marketing.redemption_switch')}</Text>
          <div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {t('ui_marketing.redemption_switch_hint')}
            </Text>
          </div>
        </div>
        <Switch aria-label={t('ui_marketing.redemption_switch')}
          checked={enabled}
          loading={toggleLoading}
          onChange={(checked) => void handleToggleEnabled(checked)}
          checkedChildren={t('common.on')}
          unCheckedChildren={t('common.off')}
        />
      </div>

      <div className="marketing-group-info">{t('ui_marketing.group_info')}</div>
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
                extra={<Tag color={isVoucher ? 'purple' : 'blue'}>{isVoucher ? t('ui_marketing.model_voucher') : t('redemptions.type_balance')}</Tag>}
              >
                <CardRow label={t('ui_marketing.campaign_id')}><Text code>{g.activity_id || g.name}</Text></CardRow>
                <CardRow label={t('ui_marketing.codes_used')}>{g.total_count} / {g.used_count}</CardRow>
                <CardRow label={t('ui_marketing.total_estimate')}><Text strong style={{ fontFamily: 'ui-monospace, monospace' }}>{fmtMoney(totalQ)}</Text></CardRow>
                <CardRow label={t('ui_marketing.rules')}>{t('ui_marketing.per_code')} {g.max_uses > 0 ? g.max_uses : t('redemptions.unlimited_short')} · {t('ui_marketing.per_user')} {g.per_user_limit > 0 ? g.per_user_limit : t('redemptions.unlimited_short')}</CardRow>
                <CardRow label={t('common.remark')}>{renderInlineRemark(g.name, g.remark)}</CardRow>
                <CardActions>
                  <Button size="small" icon={<EyeOutlined />} onClick={() => openGroupDetail(g)}>{t('ui_marketing.campaign_details')}</Button>
                  <Popconfirm classNames={{ root: 'marketing-confirmation' }}
                    title={t('ui_marketing.confirm_delete_campaign', { name: g.name })}
                    okText={t('common.delete')}
                    cancelText={t('common.cancel')}
                    okButtonProps={{ danger: true }}
                    onConfirm={() => handleDeleteGroup(g.name)}
                  >
                    <Button size="small" icon={<DeleteOutlined />} danger>{t('common.delete')}</Button>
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
