import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  Avatar,
  Button,
  Card,
  Checkbox,
  Col,
  Form,
  Grid,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Popover,
  Progress,
  Radio,
  Row,
  Segmented,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Timeline,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  ArrowLeftOutlined,
  CheckCircleOutlined,
  CheckSquareOutlined,
  CloseOutlined,
  CopyOutlined,
  DeleteOutlined,
  DollarOutlined,
  EditOutlined,
  LoginOutlined,
  PlusOutlined,
  SearchOutlined,
  FilterOutlined,
  SettingOutlined,
  StopOutlined,
  TeamOutlined,
  UserOutlined,
  WalletOutlined,
} from '@ant-design/icons';
import { useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import request, { coreApi } from '../../utils/request';
import { useAuthStore } from '../../store/auth';
import CreditAdjustmentDialog, { type AdjustmentTarget } from './CreditAdjustmentDialog';
import { walletAmount } from '../../components/walletDisplay';
import { toDisplayLocale } from '../../utils/language';
import { formatApiDateTime } from '../../utils/timedisplay';
import { copyToClipboard } from '../../utils/clipboard';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import ModelSelector from '../../components/ModelSelector';
import UserKycListManager from '../../components/UserKycListManager';
import WalletBalanceDisplay, { type WalletTabKey } from '../../components/WalletBalanceDisplay';
import WalletDetailsModal from '../../components/WalletDetailsModal';
import UserCouponPanel from '../../components/UserCouponPanel';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import { QueryGuard } from '../../utils/queryGuard';
import AdminSectionTabs from './AdminSectionTabs';
import './adminForms.css';

const { Title, Text } = Typography;

const ROLE_RANK: Record<string, number> = {
  user: 0,
  support: 1,
  admin: 2,
  superadmin: 3,
};


type UserListSort =
  | 'default'
  | 'balance_desc'
  | 'balance_asc'
  | 'spend_desc'
  | 'spend_asc'
  | 'calls_desc'
  | 'calls_asc'
  | 'created_desc'
  | 'created_asc';

function genUUID(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `${Date.now()}_${Math.random().toString(36).slice(2, 10)}`;
}

function parseDiscountMap(raw: unknown): Record<string, number> {
  if (!raw) return {};
  if (typeof raw === 'object' && !Array.isArray(raw)) {
    return raw as Record<string, number>;
  }
  if (typeof raw === 'string') {
    try {
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch {
      return {};
    }
  }
  return {};
}

const ModelDiscountHoverTag: React.FC<{
  modelDiscounts: unknown;
  models: any[];
  onOpen?: () => void;
}> = ({ modelDiscounts, models, onOpen }) => {
  const { t } = useTranslation();
  const map = useMemo(() => parseDiscountMap(modelDiscounts), [modelDiscounts]);
  const entries = Object.entries(map).filter(([, v]) => Number.isFinite(Number(v)) && Number(v) > 0);
  if (entries.length === 0) return null;

  const content = (
    <div style={{ maxWidth: 320, maxHeight: 260, overflowY: 'auto', fontSize: 12 }}>
      {entries.map(([mid, disc]) => {
        const m = models.find((it) => it.mid === mid || it.model_id === mid);
        return (
          <div
            key={mid}
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              gap: 12,
              padding: '4px 0',
              borderBottom: '1px dashed var(--ant-color-border-secondary)',
            }}
          >
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {m ? m.name || m.model_id || mid : mid}
            </span>
            <Text strong style={{ fontFamily: 'ui-monospace, monospace', flexShrink: 0 }}>
              {Number(disc)}x ({Number((Number(disc) * 100).toFixed(1))}%)
            </Text>
          </div>
        );
      })}
    </div>
  );

  return (
    <Popover title={t('ui_admin.users_discounts_count', { v0: entries.length })} content={content} trigger={['hover', 'focus']}>
      <Tag
        color="purple"
        style={{ margin: '4px 0 0', fontSize: 11, lineHeight: '18px', padding: '0 6px', cursor: onOpen ? 'pointer' : 'help' }}
        role={onOpen ? 'button' : undefined}
        tabIndex={0}
        onKeyDown={event => {
          if (onOpen && (event.key === 'Enter' || event.key === ' ')) {
            event.preventDefault();
            onOpen();
          }
        }}
        onClick={onOpen}
      >
        {t('ui_admin.users_discounts')} ({entries.length})
      </Tag>
    </Popover>
  );
};

export const UsersOrgsPage: React.FC = () => {
  const { t, i18n } = useTranslation();
  const roleLabels: Record<string, string> = {
    superadmin: t('menu.role_superadmin'),
    admin: t('menu.role_admin'),
    support: t('team.support'),
    user: t('ui_admin.users_standard'),
  };
  const roleOption = (role: string) => `${roleLabels[role]} (${role})`;
  const sortRows = [
    { key: 'balance', short: t('users.balance') },
    { key: 'spend', short: t('ui_admin.users_spend') },
    { key: 'calls', short: t('admin.calls') },
    { key: 'created', short: t('ui_admin.users_registration') },
  ] as const;
  const sortOptions = [
    { value: 'default', label: t('ui_admin.users_default_sort') },
    ...sortRows.flatMap(row => [
      { value: `${row.key}_desc`, label: t('ui_admin.users_descending', { v0: row.short }) },
      { value: `${row.key}_asc`, label: t('ui_admin.users_ascending', { v0: row.short }) },
    ]),
  ];
  const location = useLocation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const money = (value: string | number | undefined) => walletAmount(value, toDisplayLocale(i18n.language));

  const isAdminPage = /\/admins(\/|$)/.test(location.pathname);

  const currentUser = useAuthStore((s) => s.user);
  const currentUserId = Number(currentUser?.id || 0);
  const actorRole = String(currentUser?.plat_role || currentUser?.role || 'user').toLowerCase();
  const isSuperAdmin = actorRole === 'superadmin';

  const canManageRecord = useCallback(
    (record: any): boolean => {
      if (isSuperAdmin) return true;
      const targetRole = String(record?.role || 'user').toLowerCase();
      return (ROLE_RANK[actorRole] ?? 0) > (ROLE_RANK[targetRole] ?? 0);
    },
    [actorRole, isSuperAdmin]
  );

  // View toggle on /users (普通用户 / 团队组织)
  const [activeListView, setActiveListView] = useState<'users' | 'orgs'>('users');

  // List states
  const [loading, setLoading] = useState(true);
  const [users, setUsers] = useState<any[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [kw, setKw] = useState('');
  const [filterStatus, setFilterStatus] = useState<string>('all');
  const [featureFilter, setFeatureFilter] = useState<'all' | 'active' | 'banned' | 'model_discount' | 'pay_disabled'>('all');
  const [filterGroup, setFilterGroup] = useState<string>('all');
  const [filterRole, setFilterRole] = useState<string>('all');
  const [listSort, setListSort] = useState<UserListSort>('default');
  const [showFilters, setShowFilters] = useState(false);
  const [listFailed, setListFailed] = useState(false);
  const [userLevels, setUserLevels] = useState<any[]>([]);
  const [orgs, setOrgs] = useState<any[]>([]);

  // Batch edit mode on /users
  const [isBatchEditMode, setIsBatchEditMode] = useState(false);
  const [selectedRowKeys, setSelectedRowKeys] = useState<React.Key[]>([]);
  const [batchLoading, setBatchLoading] = useState(false);
  const [batchProgress, setBatchProgress] = useState<{ label: string; processed: number; total: number; failed: number } | null>(null);
  const batchCancelRef = useRef(false);

  // Full-page Create / Edit view states
  const [formMode, setFormMode] = useState<'list' | 'create' | 'edit'>('list');
  const [editingUser, setEditingUser] = useState<any | null>(null);
  const [editLoading, setEditLoading] = useState(false);
  const [editFailed, setEditFailed] = useState(false);
  const editQuery = useRef(new QueryGuard());
  const usersQuery = useRef(new QueryGuard());
  const [editSaving, setEditSaving] = useState(false);
  const [editTab, setEditTab] = useState<string>('1');
  const [editAuditLogs, setEditAuditLogs] = useState<any[]>([]);
  const [kycCount, setKycCount] = useState(0);
  const [couponCount, setCouponCount] = useState(0);
  const [walletTimeFilter, setWalletTimeFilter] = useState<'month' | 'all'>(() => {
    try {
      return localStorage.getItem('laiai_wallet_time_filter') === 'all' ? 'all' : 'month';
    } catch {
      return 'month';
    }
  });
  const [walletDetailUser, setWalletDetailUser] = useState<any | null>(null);
  const [walletDetailTab, setWalletDetailTab] = useState<WalletTabKey>('system');
  const [editForm] = Form.useForm();
  const watchedEmail = Form.useWatch('email', editForm);
  const watchedMobile = Form.useWatch('mobile', editForm);
  const watchedWechatId = Form.useWatch('wechat_id', editForm);

  // Model discount states
  const [availableModels, setAvailableModels] = useState<any[]>([]);
  const [discountMids, setDiscountMids] = useState<string[]>([]);
  const [discountMap, setDiscountMap] = useState<Record<string, number>>({});

  const [adjustmentTarget, setAdjustmentTarget] = useState<AdjustmentTarget>();

  // Org modals
  const [createOrgOpen, setCreateOrgOpen] = useState(false);
  const [createOrgSubmitting, setCreateOrgSubmitting] = useState(false);
  const [createOrgForm] = Form.useForm();
  const [joinTarget, setJoinTarget] = useState<any | null>(null);
  const [joinSubmitting, setJoinSubmitting] = useState(false);
  const [joinForm] = Form.useForm();

  useAdminFormLanguage(editForm, formMode !== 'list' && !editLoading && !editFailed);
  useAdminFormLanguage(createOrgForm, createOrgOpen);
  useAdminFormLanguage(joinForm, Boolean(joinTarget));

  const loadUsers = useCallback(
    async (opts?: {
      p?: number; q?: string; status?: string; group?: string; role?: string;
      feature?: string; sort?: UserListSort; period?: 'month' | 'all';
    }) => {
      const signal = usersQuery.current.begin();
      const targetPage = opts?.p ?? page;
      const targetKw = opts?.q ?? kw;
      const targetStatus = opts?.status ?? filterStatus;
      const targetGroup = opts?.group ?? filterGroup;
      const targetRole = opts?.role ?? filterRole;
      setListFailed(false);
      setLoading(true);
      try {
        const params: Record<string, any> = {
          page: targetPage,
          page_size: 30,
          scope: isAdminPage ? 'admins' : 'users',
        };
        if (targetKw.trim()) params.q = targetKw.trim();
        if (targetStatus !== 'all') params.status = targetStatus;
        if (!isAdminPage && targetGroup !== 'all') params.group = targetGroup;
        if (isAdminPage && targetRole !== 'all') params.role = targetRole;
        if (!isAdminPage) {
          const feature = opts?.feature ?? featureFilter;
          const sort = opts?.sort ?? listSort;
          if (feature === 'model_discount' || feature === 'pay_disabled') params.feature = feature;
          if (sort !== 'default') params.sort = sort;
          if (sort.startsWith('spend_')) params.period = opts?.period ?? walletTimeFilter;
        }
        const res: any = await coreApi.get('/admin/users', { params, signal, handleErrorInline: true });
        if (signal.aborted) return;
        if (!Array.isArray(res?.items)) throw new Error('Invalid user list');
        setUsers(res.items);
        setTotal(Number(res?.total || 0));
      } catch {
        if (!signal.aborted) {
          setUsers([]);
          setTotal(0);
          setListFailed(true);
        }
      } finally {
        if (!signal.aborted) setLoading(false);
      }
    },
    [filterGroup, filterRole, filterStatus, isAdminPage, kw, page, featureFilter, listSort, walletTimeFilter]
  );

  const loadOrgs = useCallback(async () => {
    try {
      const res: any = await coreApi.get('/admin/orgs');
      setOrgs(Array.isArray(res?.orgs) ? res.orgs : []);
    } catch {
      // handled
    }
  }, []);

  const loadLevels = useCallback(async () => {
    try {
      const res: any = await request.get('/user_levels');
      setUserLevels(Array.isArray(res?.data) ? res.data : []);
    } catch {
      // ignore
    }
  }, []);

  const loadModels = useCallback(async () => {
    try {
      const res: any = await request.get('/models');
      const list = Array.isArray(res?.data) ? res.data : Array.isArray(res) ? res : [];
      setAvailableModels(list);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    const list = usersQuery.current;
    const editor = editQuery.current;
    setEditLoading(false);
    setEditFailed(false);
    setFormMode('list');
    setEditingUser(null);
    setActiveListView('users');
    setIsBatchEditMode(false);
    setSelectedRowKeys([]);
    setPage(1);
    setKw('');
    setFilterStatus('all');
    setFeatureFilter('all');
    setFilterGroup('all');
    setFilterRole('all');
    setListSort('default');
    setShowFilters(false);
    void loadUsers({ p: 1, q: '', status: 'all', group: 'all', role: 'all', feature: 'all', sort: 'default' });
    void loadLevels();
    if (!isAdminPage) {
      void loadOrgs();
      void loadModels();
    }
    return () => {
      list.dispose();
      editor.dispose();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdminPage]);

  const filterCount = isAdminPage
    ? Number(filterRole !== 'all') + Number(filterStatus !== 'all')
    : Number(filterGroup !== 'all') + Number(featureFilter !== 'all') + Number(listSort !== 'default') + Number(walletTimeFilter === 'all');

  const openCreateView = () => {
    editQuery.current.dispose();
    setEditLoading(false);
    setEditFailed(false);
    setEditingUser(null);
    setEditTab('1');
    setEditAuditLogs([]);
    setDiscountMids([]);
    setDiscountMap({});
    setKycCount(0);
    editForm.resetFields();
    editForm.setFieldsValue({
      email: '',
      display_name: '',
      password: '',
      role: isAdminPage ? 'admin' : 'user',
      group: 'default',
      status: 1,
      admin_remark: '',
      pay_enabled: 1,
    });
    setFormMode('create');
  };

  const openEditUser = async (record: any, initialTab = '1') => {
    const signal = editQuery.current.begin();
    setEditingUser(record);
    setFormMode('edit');
    setEditTab(initialTab);
    setEditLoading(true);
    setEditFailed(false);
    setEditAuditLogs([]);
    setCouponCount(0);
    try {
      const res: any = await coreApi.get(`/admin/users/${record.id}`, { signal });
      if (signal.aborted) return;
      const full = res?.user;
      if (!full || full.id !== record.id) {
        setEditFailed(true);
        return;
      }
      setEditingUser(full);
      setKycCount(Number(full.kyc_count || 0));
      const discounts = parseDiscountMap(full.model_discounts);
      setDiscountMap(discounts);
      setDiscountMids(Object.keys(discounts));
      editForm.resetFields();
      editForm.setFieldsValue({
        email: full.email || '',
        display_name: full.display_name || '',
        admin_remark: full.admin_remark || '',
        mobile: full.mobile || '',
        wechat_id: full.wechat_id || '',
        wechat_name: full.wechat_name || '',
        password: '',
        role: full.role || (isAdminPage ? 'admin' : 'user'),
        group: full.group || 'default',
        status: full.status ?? 1,
        pay_enabled: full.pay_enabled === 0 ? 0 : 1,
      });
      setEditAuditLogs(Array.isArray(res?.audit_logs) ? res.audit_logs : []);
    } catch {
      if (!signal.aborted) setEditFailed(true);
    } finally {
      if (!signal.aborted) setEditLoading(false);
    }
  };

  const handleBackToList = () => {
    if (editSaving) return;
    editQuery.current.dispose();
    setEditLoading(false);
    setEditFailed(false);
    setFormMode('list');
    setEditingUser(null);
  };

  const handleSaveForm = async (v: Record<string, any>) => {
    if (editLoading || editFailed || editSaving) return;
    try {
      setEditSaving(true);
      if (formMode === 'create') {
        const created = await coreApi.post<unknown, { id: number }>('/admin/users', {
          email: String(v.email || '').trim(),
          password: String(v.password || ''),
          display_name: String(v.display_name || '').trim(),
          role: isAdminPage ? v.role || 'admin' : 'user',
          group: String(v.group || 'default').trim() || 'default',
          admin_remark: String(v.admin_remark || '').trim(),
        });
        if (!created?.id) {
          message.error(t('ui_admin.runtime_unconfirmed'));
          return;
        }
        message.success(isAdminPage ? t('ui_admin.users_admin_created') : t('ui_admin.users_created'));
        setFormMode('list');
        setPage(1);
        await Promise.all([loadUsers({ p: 1 }), !isAdminPage ? loadOrgs() : Promise.resolve()]);
        return;
      }
      if (!editingUser) return;
      const isSelf = currentUserId > 0 && Number(editingUser.id) === currentUserId;
      const payload: Record<string, any> = {
        email: String(v.email || '').trim(),
        display_name: String(v.display_name || '').trim(),
        admin_remark: String(v.admin_remark || '').trim(),
        mobile: String(v.mobile || '').trim(),
        wechat_id: String(v.wechat_id || '').trim(),
        wechat_name: String(v.wechat_name || '').trim(),
      };
      if (v.password && String(v.password).trim()) {
        payload.password = String(v.password);
      }
      if (!isSelf) {
        payload.status = Number(v.status);
        if (isSuperAdmin) {
          payload.role = v.role;
        }
      }
      if (!isAdminPage) {
        payload.pay_enabled = v.pay_enabled === 0 ? 0 : 1;
        if (isSuperAdmin) {
          payload.group = String(v.group || 'default').trim() || 'default';
        }
        const cleanedDiscounts: Record<string, number> = {};
        for (const mid of discountMids) {
          const val = Number(discountMap[mid]);
          if (Number.isFinite(val) && val > 0 && val <= 2) {
            cleanedDiscounts[mid] = val;
          }
        }
        payload.model_discounts = cleanedDiscounts;
      }
      const saved = await coreApi.put<unknown, { user: { id: number } }>(`/admin/users/${editingUser.id}`, payload);
      if (saved?.user?.id !== editingUser.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(t('ui_admin.users_updated'));
      setFormMode('list');
      setEditingUser(null);
      await loadUsers();
    } catch {
      // form validation or interceptor feedback
    } finally {
      setEditSaving(false);
    }
  };

  const handleInlineRemarkSave = async (record: any, nextVal: string) => {
    const trimmed = nextVal.trim();
    if (trimmed === (record.admin_remark || '')) return;
    await coreApi.put(`/admin/users/${record.id}`, { admin_remark: trimmed });
    setUsers((prev) => prev.map((u) => (u.id === record.id ? { ...u, admin_remark: trimmed } : u)));
    message.success(t('ui_admin.users_remark_saved'));
  };

  const handleImpersonate = async (record: any) => {
    try {
      const res: any = await coreApi.post(`/admin/users/${record.id}/impersonate`);
      if (!res?.token) return;
      const handoffKey = `imp_handoff_${genUUID()}`;
      localStorage.setItem(handoffKey, res.token);
      message.success(t('ui_admin.users_opening', { v0: record.display_name || record.email }));
      window.open(
        `${window.location.origin}/login?impersonate=1&handoff=${encodeURIComponent(handoffKey)}`,
        '_blank',
        'noopener,noreferrer'
      );
    } catch {
      // handled
    }
  };

  const handleDeleteUser = async (record: any) => {
    await coreApi.delete(`/admin/users/${record.id}`);
    message.success(t('ui_admin.users_deleted'));
    await loadUsers();
  };

  // Batch operations on /users
  const runBatchAction = async (
    label: string,
    executor: (id: number) => Promise<void>
  ) => {
    const ids = selectedRowKeys.map((k) => Number(k)).filter((id) => Number.isFinite(id) && id > 0);
    if (ids.length === 0) return;
    batchCancelRef.current = false;
    setBatchLoading(true);
    let processed = 0;
    let failed = 0;
    setBatchProgress({ label, processed: 0, total: ids.length, failed: 0 });
    for (const id of ids) {
      if (batchCancelRef.current) break;
      try {
        await executor(id);
      } catch {
        failed++;
      } finally {
        processed++;
        setBatchProgress({ label, processed, total: ids.length, failed });
      }
    }
    setBatchLoading(false);
    setBatchProgress(null);
    const summary = { v0: t(label), v1: processed - failed, v2: failed };
    if (processed < ids.length) {
      message.info(t('ui_admin.users_batch_stopped', summary));
    } else if (failed > 0) {
      message.warning(t('ui_admin.users_batch_partial', summary));
    } else {
      message.success(t('ui_admin.users_batch_success', summary));
    }
    setSelectedRowKeys([]);
    await loadUsers();
  };

  // 2-step recharge modal handlers
  // Org modals
  const openCreateOrgModal = () => {
    createOrgForm.resetFields();
    createOrgForm.setFieldsValue({
      allow_join: true,
      join_public: false,
      join_default_role: 'user',
      group: 'default',
    });
    setCreateOrgOpen(true);
  };

  const onCreateTeamOrg = async (v: Record<string, unknown>) => {
    if (createOrgSubmitting) return;
    try {
      setCreateOrgSubmitting(true);
      const created = await coreApi.post<unknown, { id: number }>('/admin/orgs', {
        name: String(v.name || '').trim(),
        owner_email: String(v.owner_email || '').trim(),
        group: String(v.group || 'default').trim() || 'default',
        allow_join: Boolean(v.allow_join),
        join_public: Boolean(v.allow_join && v.join_public),
        join_default_role: v.join_default_role || 'user',
      });
      if (!created?.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(t('ui_admin.users_team_created'));
      setCreateOrgOpen(false);
      createOrgForm.resetFields();
      await loadOrgs();
    } catch {
      // The request interceptor displays errors. Keep the form available.
    } finally {
      setCreateOrgSubmitting(false);
    }
  };

  const openJoinModal = (org: any) => {
    setJoinTarget(org);
    joinForm.setFieldsValue({
      allow_join: Boolean(org.allow_join),
      join_public: Boolean(org.join_public),
      join_default_role: org.join_default_role || 'user',
    });
  };

  const onSaveOrgJoin = async (regenerateCode = false) => {
    if (!joinTarget || joinSubmitting) return;
    try {
      const v = await joinForm.validateFields();
      setJoinSubmitting(true);
      const res: any = await coreApi.put(`/admin/orgs/${joinTarget.id}/join-settings`, {
        allow_join: Boolean(v.allow_join),
        join_public: Boolean(v.allow_join && v.join_public),
        join_default_role: v.join_default_role || 'user',
        regenerate_code: regenerateCode,
      });
      if (res?.org_id !== joinTarget.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(regenerateCode ? t('ui_admin.users_code_reset') : t('ui_admin.users_join_saved'));
      setJoinTarget({ ...joinTarget, ...res });
      await loadOrgs();
    } catch {
      // Validation and request errors are shown in the current dialog.
    } finally {
      setJoinSubmitting(false);
    }
  };

  const roleOptions = [
    ...(!isAdminPage ? [{ value: 'user', label: roleOption('user') }] : []),
    ...['support', 'admin', 'superadmin'].map(value => ({ value, label: roleOption(value), disabled: !isSuperAdmin })),
  ];

  const renderRowActions = (record: any, small = false) => {
    const isSelf = currentUserId > 0 && Number(record.id) === currentUserId;
    const isTargetSuper = String(record.role || '').toLowerCase() === 'superadmin';
    const manageable = canManageRecord(record);
    const sz = small ? 'small' : 'middle';

    const rechargeDisabled = !isSuperAdmin || !record.org_id;
    const rechargeTip = !isSuperAdmin
      ? t('ui_admin.users_adjustments_only')
      : !record.org_id
      ? t('ui_admin.users_no_wallet')
      : t('ui_admin.users_top_up');

    const deleteDisabled = isTargetSuper || isSelf || !manageable;
    const deleteTip = isTargetSuper
      ? t('ui_admin.users_no_delete_super')
      : isSelf
      ? t('ui_admin.users_no_delete_self')
      : !manageable
      ? t('ui_admin.users_no_delete_peer')
      : t('common.delete', '删除');

    return (
      <Space size={6} wrap>
        <Tooltip title={rechargeTip}>
          <Button
            size={sz}
            icon={<WalletOutlined />} aria-label={rechargeTip}
            disabled={rechargeDisabled}
            className="admin-adjust-credit"
            onClick={() => setAdjustmentTarget(record)}
          />
        </Tooltip>

        {!isAdminPage && (
          <Tooltip title={record.status !== 1 ? t('ui_admin.users_banned_sign_in') : t('ui_admin.users_sign_in_as')}>
            <Button
              size={sz}
              icon={<LoginOutlined />} aria-label={t('ui_admin.users_sign_in_as')}
              disabled={record.status !== 1 || !manageable}
              onClick={() => void handleImpersonate(record)}
            />
          </Tooltip>
        )}

        <Tooltip title={!isSelf && !manageable ? t('ui_admin.users_no_edit_peer') : t('common.edit', '编辑')}>
          <Button
            size={sz}
            icon={<EditOutlined />} aria-label={t('common.edit')}
            disabled={!isSelf && !manageable}
            onClick={() => void openEditUser(record, '1')}
          />
        </Tooltip>

        {deleteDisabled ? (
          <Tooltip title={deleteTip}>
            <Button size={sz} aria-label={deleteTip} icon={<DeleteOutlined />} danger disabled />
          </Tooltip>
        ) : (
          <Popconfirm
            title={t('ui_admin.users_delete_account', { v0: record.email })}
            description={t('ui_admin.users_delete_effect')}
            onConfirm={() => void handleDeleteUser(record)}
          >
            <Tooltip title={deleteTip}>
              <Button size={sz} aria-label={deleteTip} icon={<DeleteOutlined />} danger />
            </Tooltip>
          </Popconfirm>
        )}
      </Space>
    );
  };

  const renderUserToolbar = () => (
    <div
      style={{
        display: 'flex',
        flexDirection: isMobile ? 'column' : 'row',
        justifyContent: 'space-between',
        alignItems: isMobile ? 'stretch' : 'center',
        flexWrap: 'wrap',
        marginBottom: 12,
        gap: 12,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
        <Title level={isMobile ? 4 : 2} style={{ margin: 0 }}>
          {isAdminPage ? t('menu.admin_list', '管理员列表') : t('menu.user_list', '普通用户列表')}
        </Title>
        {!isAdminPage && (
          <Segmented
            className="admin-user-view"
            value={activeListView}
            onChange={(v) => setActiveListView(v as 'users' | 'orgs')}
            options={[
              { value: 'users', label: t('ui_admin.users_standard'), icon: <UserOutlined /> },
              { value: 'orgs', label: t('ui_admin.users_teams'), icon: <TeamOutlined /> },
            ]}
          />
        )}
      </div>

      {activeListView === 'orgs' && !isAdminPage ? (
        <Button
          type="primary"
          icon={<PlusOutlined />}
          onClick={openCreateOrgModal}
          style={{ height: 32, borderRadius: 6, fontSize: 12 }}
          block={isMobile}
        >
          {t('ui_admin.users_new_team')}
        </Button>
      ) : (
        <div className="admin-user-filters">
          <div className="admin-user-search">
            <Input.Search
              placeholder={t('ui_admin.users_search')}
              aria-label={t('ui_admin.users_search')}
              allowClear value={kw} onChange={e => setKw(e.target.value)}
              onSearch={value => {
                setKw(value.trim());
                setPage(1);
                void loadUsers({ p: 1, q: value.trim() });
              }}
              enterButton={<Button aria-label={t('common.search')} icon={<SearchOutlined />} />}
            />
            {isMobile && (
              <Button className="admin-filter-toggle" icon={<FilterOutlined />}
                aria-label={t('common.filters')} aria-expanded={showFilters}
                onClick={() => setShowFilters(open => !open)}>
                {filterCount || null}
              </Button>
            )}
          </div>
          {(!isMobile || showFilters) && (
            <div className="admin-user-criteria">
              {!isAdminPage && (
                <Select
                  classNames={{ popup: { root: 'admin-filter-options' } }}
                  aria-label={t('users.group')}
                  value={filterGroup}
                  onChange={(v) => {
                    setFilterGroup(v);
                    setPage(1);
                    void loadUsers({ p: 1, group: v });
                  }}
                  popupMatchSelectWidth={false}
                  style={{ width: isMobile ? '100%' : 136, fontSize: 12, height: 32 }}
                  styles={{ popup: { root: { fontSize: 12, minWidth: 190 } } }}
                  options={[
                    { value: 'all', label: t('ui_admin.users_all_levels') },
                    ...userLevels.map((l: any) => ({
                      value: l.group_key,
                      label: `${l.name} (${l.discount}x)`,
                    })),
                  ]}
                />
              )}
              {isAdminPage && (
                <Select
                  classNames={{ popup: { root: 'admin-filter-options' } }}
                  aria-label={t('ui_admin.users_admin_role')}
                  value={filterRole}
                  onChange={(v) => {
                    setFilterRole(v);
                    setPage(1);
                    void loadUsers({ p: 1, role: v });
                  }}
                  style={{ width: isMobile ? '100%' : 168, fontSize: 12, height: 32 }}
                  styles={{ popup: { root: { fontSize: 12 } } }}
                  options={[
                    { value: 'all', label: t('ui_admin.users_all_roles') },
                    { value: 'superadmin', label: t('menu.role_superadmin') },
                    { value: 'admin', label: t('menu.role_admin') },
                    { value: 'support', label: t('team.support') },
                  ]}
                />
              )}
              {!isAdminPage && (
                <Select
                  classNames={{ popup: { root: 'admin-filter-options' } }}
                  value={listSort}
                  onChange={(sort: UserListSort) => {
                    setListSort(sort);
                    setPage(1);
                    void loadUsers({ p: 1, sort });
                  }}
                  popupMatchSelectWidth={false}
                  style={{ width: isMobile ? '100%' : 152 }}
                  options={sortOptions}
                  aria-label={t('ui_admin.users_sort_by')}
                />
              )}
              {!isAdminPage && (
                <Tooltip trigger={['hover', 'focus']} title={t(walletTimeFilter === 'month' ? 'ui_admin.users_spend_month' : 'ui_admin.users_spend_history')}>
                  <Select
                    classNames={{ popup: { root: 'admin-filter-options' } }}
                    aria-label={t('ui_admin.users_spend_period')}
                    value={walletTimeFilter}
                    onChange={(v: 'month' | 'all') => {
                      setWalletTimeFilter(v);
                      if (listSort.startsWith('spend_')) {
                        setPage(1);
                        void loadUsers({ p: 1, period: v });
                      }
                      try {
                        localStorage.setItem('laiai_wallet_time_filter', v);
                      } catch {
                        // ignore storage errors
                      }
                    }}
                    popupMatchSelectWidth={false}
                    style={{ width: isMobile ? '100%' : 108, fontSize: 12, height: 32 }}
                    styles={{ popup: { root: { fontSize: 12, minWidth: 112 } } }}
                    options={[
                      { value: 'month', label: t('ui_admin.users_month') },
                      { value: 'all', label: t('ui_admin.users_all_data') },
                    ]}
                  />
                </Tooltip>
              )}
              <Select
                classNames={{ popup: { root: 'admin-filter-options' } }}
                aria-label={t('ui_admin.users_filter_user')}
                value={isAdminPage ? filterStatus : featureFilter}
                onChange={(v) => {
                  if (isAdminPage) {
                    setFilterStatus(v);
                    setPage(1);
                    void loadUsers({ p: 1, status: v });
                    return;
                  }
                  const status = v === 'active' ? '1' : v === 'banned' ? '0' : 'all';
                  setFeatureFilter(v as typeof featureFilter);
                  setFilterStatus(status);
                  setPage(1);
                  void loadUsers({ p: 1, status, feature: v });
                }}
                style={{ width: isMobile ? '100%' : 112, fontSize: 12, height: 32 }}
                styles={{ popup: { root: { fontSize: 12 } } }}
                options={
                  isAdminPage
                    ? [
                        { value: 'all', label: t('ui_admin.users_all_status') },
                        { value: '1', label: t('redemptions.status_active') },
                        { value: '0', label: t('admin.banned') },
                      ]
                    : [
                        { value: 'all', label: t('ui_admin.users_all_users') },
                        { value: 'active', label: t('redemptions.status_active') },
                        { value: 'banned', label: t('admin.banned') },
                        { value: 'model_discount', label: t('ui_admin.users_discounts') },
                        { value: 'pay_disabled', label: t('ui_admin.users_payment_blocked') },
                      ]
                }
              />
            </div>
          )}
          <div className="admin-user-tools">
            {!isAdminPage && (
              <Button
                icon={<CheckSquareOutlined />}
                type={isBatchEditMode ? 'primary' : 'default'}
                danger={isBatchEditMode}
                disabled={batchLoading}
                onClick={() => {
                  setIsBatchEditMode((prev) => {
                    if (prev) setSelectedRowKeys([]);
                    return !prev;
                  });
                }}
                style={{ height: 32, borderRadius: 6, fontSize: 12 }}
              >
                {isBatchEditMode ? t('common.exit_selection') : t('common.edit_selection')}
              </Button>
            )}
            <Button
              type="primary"
              icon={<PlusOutlined />}
              onClick={openCreateView}
              disabled={isAdminPage && !isSuperAdmin}
              style={{ height: 32, borderRadius: 6, fontSize: 12 }}
              block={isMobile}
            >
              {isAdminPage ? t('ui_admin.users_add_admin') : t('ui_admin.users_add_user')}
            </Button>
          </div>
        </div>
      )}
    </div>
  );

  const renderBatchToolbar = () => {
    if (!isBatchEditMode || isAdminPage) return null;
    return (
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          flexWrap: 'wrap',
          gap: 8,
          padding: '8px 14px',
          marginBottom: 12,
          borderRadius: 8,
          backgroundColor: 'var(--ui-tint)',
          border: '1px solid var(--ui-line)',
        }}
      >
        <Space wrap size={10} style={{ alignItems: 'center' }}>
          <Button
            size="small"
            disabled={batchLoading}
            onClick={() => {
              const ids = users.map((u) => u.id);
              setSelectedRowKeys((prev) => Array.from(new Set([...prev, ...ids])));
            }}
          >
            {t('common.select_all')}
          </Button>
          <Button
            size="small"
            disabled={selectedRowKeys.length === 0 || batchLoading}
            onClick={() => setSelectedRowKeys([])}
          >
            {t('assets.cancel_selection')}
          </Button>
          <Text strong style={{ fontSize: 13, color: 'var(--ui-accent)', marginLeft: 4 }}>
            {t('ui_admin.users_selected', { v0: selectedRowKeys.length })}
          </Text>
          {batchProgress && (
            <Space size={8} style={{ alignItems: 'center', marginLeft: 8 }}>
              <Progress
                percent={Math.round((batchProgress.processed / Math.max(batchProgress.total, 1)) * 100)}
                size="small"
                status="active"
                style={{ width: 140, margin: 0 }}
              />
              <Text style={{ fontSize: 12, color: 'var(--ui-accent)', whiteSpace: 'nowrap' }}>
                {t('ui_admin.users_working', { v0: t(batchProgress.label) })} {batchProgress.processed}/{batchProgress.total}
                {batchProgress.failed > 0 ? t('ui_admin.users_failures', { v0: batchProgress.failed }) : ''}
              </Text>
              <Button size="small" danger onClick={() => { batchCancelRef.current = true; }}>
                {t('ui_admin.users_stop')}
              </Button>
            </Space>
          )}
        </Space>

        <Space wrap size={8}>
          <Button
            size="small"
            type="primary"
            icon={<CheckCircleOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('ark_monitor.btn_enable', (id) => coreApi.put(`/admin/users/${id}`, { status: 1 }).then(() => undefined))}
          >
            {t('ui_admin.users_enable_users')}
          </Button>
          <Button
            size="small"
            icon={<StopOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('ui_admin.users_disable', (id) => coreApi.put(`/admin/users/${id}`, { status: 0 }).then(() => undefined))}
          >
            {t('ui_admin.users_disable_users')}
          </Button>
          <Button
            size="small"
            icon={<DollarOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('ui_admin.users_allow_payments', (id) => coreApi.put(`/admin/users/${id}`, { pay_enabled: 1 }).then(() => undefined))}
          >
            {t('ui_admin.users_allow_payments')}
          </Button>
          <Button
            size="small"
            icon={<StopOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('ui_admin.users_block_payments', (id) => coreApi.put(`/admin/users/${id}`, { pay_enabled: 0 }).then(() => undefined))}
          >
            {t('ui_admin.users_block_payments')}
          </Button>
          <Popconfirm
            title={t('ui_admin.users_batch_delete')}
            description={t('ui_admin.users_batch_history', { v0: selectedRowKeys.length })}
            onConfirm={() => void runBatchAction('common.delete', (id) => coreApi.delete(`/admin/users/${id}`).then(() => undefined))}
            okText={t('assets.confirm_delete')}
            cancelText={t('common.cancel')}
            okButtonProps={{ danger: true, loading: batchLoading }}
          >
            <Button
              size="small"
              danger
              icon={<DeleteOutlined />}
              disabled={selectedRowKeys.length === 0 || batchLoading}
              loading={batchLoading}
            >
              {t('ui_admin.users_delete_users')}
            </Button>
          </Popconfirm>
        </Space>
      </div>
    );
  };

  const renderUserTable = () => listFailed ? (
    <div role="alert" className="admin-user-error">
      {t('common.request_failed')}
      <Button onClick={() => void loadUsers()}>{t('common.refresh')}</Button>
    </div>
  ) : (
    <>
      {renderBatchToolbar()}
      {isMobile ? (
        <MobileCardList
          loading={loading}
          rowKey="id"
          dataSource={users}
          pagination={{
            current: page,
            pageSize: 30,
            total,
            onChange: (p) => {
              setPage(p);
              void loadUsers({ p });
            },
          }}
          renderCard={(r: any) => {
            const level = userLevels.find((l: any) => l.group_key === r.group);
            return (
              <MobileCard
                title={
                  <Space size={6} wrap>
                    {isBatchEditMode && !isAdminPage && (
                      <Checkbox
                        aria-label={r.email || String(r.id)}
                        checked={selectedRowKeys.includes(r.id)}
                        onChange={(e) => {
                          setSelectedRowKeys((prev) =>
                            e.target.checked ? [...prev, r.id] : prev.filter((k) => k !== r.id)
                          );
                        }}
                      />
                    )}
                    <Avatar size={22} icon={<UserOutlined />} />
                    <Text strong className="admin-user-email">{r.email}</Text>
                  </Space>
                }
                extra={
                  <Space size={4} wrap>
                    <Tag color={r.status === 1 ? 'success' : 'error'} style={{ margin: 0 }}>
                      {r.status === 1 ? t('redemptions.status_active') : t('admin.banned')}
                    </Tag>
                    {!isAdminPage && r.kyc_count > 0 && (
                      <Button type="link" size="small" onClick={() => void openEditUser(r, '6')}>
                        {t('ui_admin.users_identity')} {r.kyc_count}
                      </Button>
                    )}
                  </Space>
                }
              >
                <CardRow label={t('users.uid')}><Text code copyable={{ text: String(r.uid || r.id) }}>{r.uid || r.id}</Text></CardRow>
                {r.display_name && <CardRow label={t('ui_admin.users_nickname')}>{r.display_name}</CardRow>}
                {r.mobile && <CardRow label={t('ui_admin.users_phone')}>{r.mobile}</CardRow>}
                {r.wechat_id && <CardRow label={t('recharge.wechat_short')}>{r.wechat_name || r.wechat_id}</CardRow>}
                <CardRow label={t('common.remark')}>
                  <Text
                    type="secondary"
                    style={{ fontSize: 12 }}
                    editable={{
                      text: r.admin_remark || '',
                      triggerType: ['icon'],
                      tooltip: t('ui_admin.users_edit_note'),
                      onChange: (val) => void handleInlineRemarkSave(r, val),
                    }}
                  >
                    {r.admin_remark || t('ui_admin.users_add_remark')}
                  </Text>
                </CardRow>
                {!isAdminPage ? (
                  <CardRow label={t('users.group')}>
                    <Space size={4}>
                      <Tag color={r.group === 'vip' ? 'gold' : r.group === 'partner' ? 'cyan' : 'default'} style={{ margin: 0 }}>
                        {level ? level.name : r.group || 'default'}
                      </Tag>
                      {r.pay_enabled === 0 && <Tag color="red" style={{ margin: 0 }}>{t('ui_admin.users_payment_blocked')}</Tag>}
                    </Space>
                  </CardRow>
                ) : (
                  <CardRow label={t('ui_admin.users_admin_role')}>
                    <Tag color="purple" style={{ margin: 0 }}>{roleLabels[r.role] || r.role}</Tag>
                  </CardRow>
                )}
                <div style={{ padding: '8px 0', borderBlock: '1px solid var(--ui-line)', marginTop: 6 }}>
                  <WalletBalanceDisplay
                    record={r}
                    showMonth={walletTimeFilter === 'month'}
                    showCalls={!isAdminPage && listSort.startsWith('calls_')}
                    onWalletClick={(rec, tab) => {
                      setWalletDetailUser(rec);
                      setWalletDetailTab(tab || 'system');
                    }}
                  />
                </div>
                <CardRow label={t('users.joined')}><Text type="secondary" style={{ fontSize: 12 }}>{r.created_at ? formatApiDateTime(r.created_at) : '-'}</Text></CardRow>
                <CardActions>{renderRowActions(r, true)}</CardActions>
              </MobileCard>
            );
          }}
        />
      ) : (
        <Table
          className="compact-table"
          loading={loading}
          rowKey="id"
          size="small"
          dataSource={users}
          scroll={{ x: 'max-content' }}
          rowSelection={
            isBatchEditMode && !isAdminPage
              ? {
                  selectedRowKeys,
                  preserveSelectedRowKeys: true,
                  onChange: (keys) => setSelectedRowKeys(keys),
                }
              : undefined
          }
          pagination={{
            current: page,
            pageSize: 30,
            total,
            showSizeChanger: false,
            onChange: (p) => {
              setPage(p);
              void loadUsers({ p });
            },
          }}
          columns={[
            {
              title: t('users.uid'),
              dataIndex: 'uid',
              width: 138,
              render: (_: unknown, r: any) => {
                const displayUid = String(r.uid || r.id || '');
                return (
                  <Text code copyable={{ text: displayUid }} style={{ whiteSpace: 'nowrap', fontSize: 12 }}>
                    {displayUid}
                  </Text>
                );
              },
            },
            {
              title: t('finance.user_info'),
              key: 'user',
              width: 310,
              render: (_: unknown, r: any) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                  <Space align="center" size={6} wrap>
                    <Avatar size={22} icon={<UserOutlined />} />
                    <a
                      onClick={() => void openEditUser(r, '1')}
                      style={{ color: 'inherit', fontWeight: 600 }}
                    >
                      {r.email}
                    </a>
                    {r.display_name && <Text type="secondary">({r.display_name})</Text>}
                    <Tag color={r.status === 1 ? 'success' : 'error'} style={{ fontSize: 11, padding: '0 4px', margin: 0 }}>
                      {r.status === 1 ? t('redemptions.status_active') : t('admin.banned')}
                    </Tag>
                    {!isAdminPage && r.kyc_count > 0 && (
                      <Button type="link" size="small" onClick={() => void openEditUser(r, '6')}>
                        {t('ui_admin.users_identity')} {r.kyc_count}
                      </Button>
                    )}
                    {!isAdminPage && r.pay_enabled === 0 && (
                      <Tag color="red" style={{ margin: 0, fontSize: 11, padding: '0 4px' }}>{t('ui_admin.users_payment_blocked')}</Tag>
                    )}
                    {r.totp_enabled === 1 && (
                      <Tag color="cyan" style={{ margin: 0, fontSize: 11, padding: '0 4px' }}>2FA</Tag>
                    )}
                  </Space>
                  <div style={{ maxWidth: 280, display: 'flex' }}>
                    <Text
                      type="secondary"
                      style={{ fontSize: 12, width: '100%' }}
                      ellipsis={{ tooltip: r.admin_remark || t('ui_admin.users_add_remark') }}
                      editable={{
                        text: r.admin_remark || '',
                        tooltip: t('ui_admin.users_edit_user_note'),
                        triggerType: ['icon'],
                        onChange: (val) => void handleInlineRemarkSave(r, val),
                      }}
                    >
                      {r.admin_remark || t('ui_admin.users_add_remark')}
                    </Text>
                  </div>
                  {!isAdminPage && (
                    <ModelDiscountHoverTag
                      modelDiscounts={r.model_discounts}
                      models={availableModels}
                      onOpen={() => void openEditUser(r, '4')}
                    />
                  )}
                </div>
              ),
            },
            {
              title: t('ui_admin.users_registration_info'),
              key: 'registration_info',
              width: 260,
              render: (_: unknown, r: any) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 2, fontSize: 12, lineHeight: 1.45 }}>
                  <div>
                    <Text type="secondary">{t('users.email')} </Text>
                    <Text>{r.email}</Text>
                  </div>
                  {r.mobile && (
                    <div>
                      <Text type="secondary">{t('ui_admin.users_phone')} </Text>
                      <Text>{r.mobile}</Text>
                    </div>
                  )}
                  {r.wechat_id && (
                    <div>
                      <Text type="secondary">{t('recharge.wechat_short')} </Text>
                      <Text>{r.wechat_name ? `${r.wechat_name} (${r.wechat_id})` : r.wechat_id}</Text>
                    </div>
                  )}
                  <Text type="secondary">{t('users.joined')} {r.created_at ? formatApiDateTime(r.created_at) : '-'}</Text>
                  <Text type="secondary">{t('ui_admin.users_last_active')} {r.updated_at ? formatApiDateTime(r.updated_at) : '-'}</Text>
                </div>
              ),
            },
            {
              title: isAdminPage ? t('ui_admin.users_admin_role') : t('users.group'),
              key: 'group_role',
              width: 150,
              render: (_: unknown, r: any) => {
                if (isAdminPage) {
                  return <Tag color="purple" style={{ margin: 0 }}>{roleLabels[r.role] || r.role}</Tag>;
                }
                const level = userLevels.find((l: any) => l.group_key === r.group);
                const levelName = level ? level.name : (r.group || 'default').toUpperCase();
                return (
                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: 3 }}>
                    <Tag color={r.group === 'vip' ? 'gold' : r.group === 'partner' ? 'cyan' : 'default'} style={{ margin: 0 }}>
                      {levelName}
                    </Tag>
                    {level && (
                      <Text type="secondary" style={{ fontSize: 12 }}>
                        {t('ui_admin.users_multiplier')} {level.discount}x
                      </Text>
                    )}
                  </div>
                );
              },
            },
            {
              title: t('ui_admin.users_wallet'),
              key: 'balance',
              width: 320,
              render: (_: unknown, r: any) => (
                <WalletBalanceDisplay
                  record={r}
                  showMonth={walletTimeFilter === 'month'}
                  showCalls={!isAdminPage && listSort.startsWith('calls_')}
                  onWalletClick={(rec, tab) => {
                    setWalletDetailUser(rec);
                    setWalletDetailTab(tab || 'system');
                  }}
                />
              ),
            },
            {
              title: t('common.actions', '操作'),
              key: 'actions',
              width: isAdminPage ? 150 : 185,
              fixed: 'right',
              render: (_: unknown, r: any) => renderRowActions(r, true),
            },
          ]}
        />
      )}
    </>
  );

  const renderOrgsTable = () => (
    <>
      {isMobile ? (
        <MobileCardList
          rowKey="id"
          dataSource={orgs}
          renderCard={(r: any) => (
            <MobileCard
              title={r.name}
              extra={<Tag color={r.kind === 1 ? 'blue' : 'default'}>{r.kind === 1 ? t('team.kind_team') : t('team.kind_personal')}</Tag>}
            >
              <CardRow label="ID">{r.id}</CardRow>
              <CardRow label={t('ui_admin.users_owner')}><span style={{ wordBreak: 'break-all' }}>{r.owner_email || '-'}</span></CardRow>
              <CardRow label={t('admin.group')}><Tag style={{ margin: 0 }}>{r.group}</Tag></CardRow>
              <CardRow label={t('users.balance')}>{money(r.balance)}</CardRow>
              <CardRow label={t('wallet.total_consumption')}>{money(r.spend)}</CardRow>
              <CardRow label={t('admin.calls')}>{r.calls ?? 0}</CardRow>
              <CardActions>
                <Button
                  size="small"
                  icon={<DollarOutlined />}
                  disabled={!isSuperAdmin}
                  onClick={() => setAdjustmentTarget({ ...r, org_id: r.id, team: true })}
                >
                  {t('admin.adjust')}
                </Button>
                {r.kind === 1 && (
                  <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>
                    {t('ui_admin.users_join_settings')}
                  </Button>
                )}
              </CardActions>
            </MobileCard>
          )}
        />
      ) : (
        <Table
          className="compact-table"
          size="small"
          rowKey="id"
          dataSource={orgs}
          scroll={{ x: 1120 }}
          columns={[
            { title: 'ID', dataIndex: 'id', width: 70 },
            { title: t('common.name'), dataIndex: 'name' },
            {
              title: t('common.type'),
              dataIndex: 'kind',
              width: 90,
              render: (v: number) => <Tag color={v === 1 ? 'blue' : 'default'}>{v === 1 ? t('team.kind_team') : t('team.kind_personal')}</Tag>,
            },
            { title: t('ui_admin.users_owner'), dataIndex: 'owner_email' },
            { title: t('admin.group'), dataIndex: 'group', width: 100, render: (v: string) => <Tag>{v}</Tag> },
            {
              title: t('ui_admin.users_registered_join'),
              width: 210,
              render: (_: unknown, r: any) => {
                if (r.kind !== 1) return <Text type="secondary">-</Text>;
                if (!r.allow_join) return <Tag>{t('ui_admin.users_private_join')}</Tag>;
                return (
                  <Space orientation="vertical" size={2}>
                    <Tag color={r.join_public ? 'green' : 'blue'}>
                      {r.join_public ? t('ui_admin.users_public_join') : t('ui_admin.users_join_code_only')} · {roleLabels[r.join_default_role || 'user'] || r.join_default_role}
                    </Tag>
                    {r.join_code && (
                      <Text copyable style={{ fontSize: 11, fontFamily: 'monospace' }}>
                        {r.join_code}
                      </Text>
                    )}
                  </Space>
                );
              },
            },
            { title: t('users.balance'), dataIndex: 'balance', width: 110, render: money },
            { title: t('wallet.total_consumption'), dataIndex: 'spend', width: 120, render: money },
            { title: t('admin.calls'), dataIndex: 'calls', width: 90 },
            {
              title: t('common.actions'),
              width: 190,
              fixed: 'right',
              render: (_: unknown, r: any) => (
                <Space size={4} wrap>
                  <Button
                    size="small"
                    icon={<DollarOutlined />}
                    disabled={!isSuperAdmin}
                    onClick={() => setAdjustmentTarget({ ...r, org_id: r.id, team: true })}
                  >
                    {t('admin.adjust')}
                  </Button>
                  {r.kind === 1 && (
                    <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>
                      {t('ui_admin.users_join_settings')}
                    </Button>
                  )}
                </Space>
              ),
            },
          ]}
        />
      )}
    </>
  );

  const renderFormView = () => {
    const isCreate = formMode === 'create';
    const isSelf = !isCreate && currentUserId > 0 && Number(editingUser?.id) === currentUserId;
    const savedEmail = String(editingUser?.email || '').trim();
    const savedMobile = String(editingUser?.mobile || '').trim();
    const savedWechatId = String(editingUser?.wechat_id || '').trim();
    const liveEmail = String(watchedEmail ?? savedEmail).trim();
    const liveMobile = String(watchedMobile ?? savedMobile).trim();
    const liveWechatId = String(watchedWechatId ?? savedWechatId).trim();

    const basicTabFields = (
      <div style={{ maxWidth: 780 }}>
        {!isCreate && (
          <Form.Item label={t('ui_admin.users_avatar')}>
            <Avatar size={64} icon={<UserOutlined />} />
          </Form.Item>
        )}
        {!isCreate && editingUser?.id && (
          <Form.Item label={t('users.uid')}>
            <Space.Compact className="admin-uid-copy" block>
              <Input aria-label={t('users.uid')} value={String(editingUser.uid || editingUser.id)} readOnly />
              <Button
                aria-label={t('common.copy') + ' ' + t('users.uid')}
                icon={<CopyOutlined />}
                onClick={async () => {
                  if (await copyToClipboard(String(editingUser.uid || editingUser.id))) {
                    message.success(t('ui_admin.users_copied_uid'));
                  } else message.error(t('tokens.copy_failed'));
                }}
              >
                {t('common.copy')}
              </Button>
            </Space.Compact>
          </Form.Item>
        )}
        <Form.Item
          name="email"
          label={t('users.email')}
          rules={[{ required: true, message: t('auth.email_required') }, { type: 'email', message: t('ui_admin.users_invalid_email') }]}
        >
          <Input placeholder="user@example.com" />
        </Form.Item>
        <Form.Item name="display_name" label={t('ui_admin.users_nickname_label')}>
          <Input maxLength={128} placeholder={t('ui_admin.users_nickname_hint')} />
        </Form.Item>
        <Form.Item name="admin_remark" label={t('ui_admin.users_private_note')}>
          <Input.TextArea
            placeholder={t('ui_admin.users_note_hint')}
            autoSize={{ minRows: 2, maxRows: 6 }}
            maxLength={500}
            showCount
          />
        </Form.Item>
        {!isCreate && (
          <Form.Item
            name="mobile"
            label={t('ui_admin.users_phone')}
            extra={t('ui_admin.users_phone_clear')}
          >
            <Input placeholder={t('ui_admin.users_phone_hint')} allowClear />
          </Form.Item>
        )}
        <Form.Item
          name="password"
          label={isCreate ? t('ui_admin.users_initial_password') : t('ui_admin.users_reset_password')}
          rules={
            isCreate
              ? [{ required: true, message: t('ui_admin.users_initial_required') }, { min: 8, message: t('ui_admin.users_short_password') }]
              : [
                  {
                    validator: (_, val) =>
                      !val || String(val).length >= 8
                        ? Promise.resolve()
                        : Promise.reject(new Error(t('ui_admin.users_short_new_password'))),
                  },
                ]
          }
        >
          <Input.Password placeholder={t('auth.password_min')} autoComplete="new-password" />
        </Form.Item>
        {(isAdminPage || (!isCreate && isSuperAdmin)) && (
          <Form.Item
            name="role"
            label={isAdminPage ? t('menu.admin_groups') : t('ui_admin.users_platform_role')}
            extra={isSelf ? t('ui_admin.users_own_role') : undefined}
            rules={isAdminPage ? [{ required: true, message: t('ui_admin.users_select_level') }] : undefined}
          >
            <Select disabled={isSelf} options={roleOptions} />
          </Form.Item>
        )}
        {!isAdminPage && (
          <Form.Item
            name="group"
            label={t('ui_admin.users_user_level')}
            extra={!isSuperAdmin ? t('ui_admin.users_billing_only') : undefined}
          >
            <Select
              disabled={!isSuperAdmin}
              options={
                userLevels.length > 0
                  ? userLevels.map((l: any) => ({
                      value: l.group_key,
                      label: t('ui_admin.users_group_discount', { v0: l.name, v1: l.discount }),
                    }))
                  : [{ value: editingUser?.group || 'default', label: editingUser?.group || 'default' }]
              }
            />
          </Form.Item>
        )}
        {!isCreate && (
          <Form.Item
            name="status"
            label={t('ui_admin.users_account_status')}
            extra={isSelf ? t('ui_admin.users_own_status') : undefined}
          >
            <Select
              disabled={isSelf}
              options={[
                { value: 1, label: t('ui_admin.users_active') },
                { value: 0, label: t('ui_admin.users_banned') },
              ]}
            />
          </Form.Item>
        )}
      </div>
    );

    const basicTab = {
      key: '1',
      label: t('ui_admin.users_basic'),
      forceRender: true,
      children: basicTabFields,
    };

    const detailTab = {
      key: '2',
      label: t('ui_admin.users_details'),
      children: (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16, marginTop: 8, maxWidth: 860 }}>
          <div>
            <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('users.uid')}</Text>
            <Text code copyable={{ text: String(editingUser?.uid || editingUser?.id || '') }} style={{ fontSize: 13 }}>
              {editingUser?.uid || editingUser?.id || t('assets.unknown')}
            </Text>
          </div>
          <div style={{ display: 'flex', gap: 32, flexWrap: 'wrap' }}>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('affiliate_page.col_joined')}</Text>
              <Text>{editingUser?.created_at ? formatApiDateTime(editingUser.created_at) : '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_last_active')}</Text>
              <Text>{editingUser?.updated_at ? formatApiDateTime(editingUser.updated_at) : '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_personal_org_id')}</Text>
              <Text code>{editingUser?.org_id || '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_two_factor')}</Text>
              <Tag color={editingUser?.totp_enabled === 1 ? 'success' : 'default'}>
                {editingUser?.totp_enabled === 1 ? t('ui_admin.users_enabled') : t('common.not_enabled')}
              </Tag>
            </div>
          </div>
          <div style={{ display: 'flex', gap: 32, flexWrap: 'wrap' }}>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_current_balance')}</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15, color: 'var(--ui-ink)' }}>
                {money(editingUser?.balance)}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_total_spend')}</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15 }}>
                {money(editingUser?.spend)}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_total_calls')}</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15 }}>
                {editingUser?.calls ?? 0}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>{t('ui_admin.users_invited_orgs')}</Text>
              <Text strong>{editingUser?.invited ?? 0}</Text>
            </div>
          </div>
          <div>
            <Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>{t('ui_admin.users_audit')}</Text>
            <div
              style={{
                padding: '16px 16px 4px',
                background: 'var(--ant-color-fill-quaternary)',
                borderRadius: 8,
                minHeight: 100,
                border: '1px solid var(--ant-color-border-secondary)',
              }}
            >
              {editAuditLogs.length === 0 ? (
                <Text type="secondary">{t('ui_admin.users_empty_audit')}</Text>
              ) : (
                <Timeline
                  items={editAuditLogs.map((log: any) => ({
                    color: 'blue',
                    children: (
                      <div>
                        <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                          {formatApiDateTime(log.created_at)} · {log.actor_role || 'admin'}
                        </Text>
                        <div style={{ marginTop: 2 }}>
                          <Tag style={{ marginRight: 6 }}>{log.action}</Tag>
                          <Text style={{ fontSize: 12 }}>{log.detail}</Text>
                        </div>
                      </div>
                    ),
                  }))}
                />
              )}
            </div>
          </div>
        </div>
      ),
    };

    const bindTab = {
      key: '3',
      label: t('ui_admin.users_linked_accounts'),
      forceRender: true,
      children: (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginTop: 8, maxWidth: 820 }}>
          {[
            {
              key: 'email',
              label: t('users.email'),
              bound: Boolean(savedEmail),
              dirty: liveEmail !== savedEmail,
              field: (
                <Form.Item name="email" rules={[{ type: 'email', message: t('ui_admin.users_invalid_email') }]} style={{ marginBottom: 0 }}>
                  <Input placeholder={t('users.email')} allowClear />
                </Form.Item>
              ),
            },
            {
              key: 'mobile',
              label: t('ui_admin.users_phone'),
              bound: Boolean(savedMobile),
              dirty: liveMobile !== savedMobile,
              field: (
                <Form.Item name="mobile" style={{ marginBottom: 0 }}>
                  <Input placeholder={t('ui_admin.users_phone')} allowClear />
                </Form.Item>
              ),
            },
            {
              key: 'oauth',
              label: t('ui_admin.users_oauth'),
              bound: false,
              dirty: false,
              field: (
                <div style={{ height: 32, display: 'flex', alignItems: 'center' }}>
                  <Text type="secondary" style={{ fontSize: 13 }}>
                    {t('ui_admin.users_oauth_link')}
                  </Text>
                </div>
              ),
            },
            {
              key: 'wechat',
              label: t('recharge.wechat_short'),
              bound: Boolean(savedWechatId),
              dirty: liveWechatId !== savedWechatId,
              field: (
                <Row gutter={8}>
                  <Col xs={24} sm={14}>
                    <Form.Item name="wechat_id" style={{ marginBottom: 0 }}>
                      <Input placeholder={t('ui_admin.users_wechat_id')} allowClear />
                    </Form.Item>
                  </Col>
                  <Col xs={24} sm={10}>
                    <Form.Item name="wechat_name" style={{ marginBottom: 0 }}>
                      <Input placeholder={t('ui_admin.users_wechat_nick')} allowClear />
                    </Form.Item>
                  </Col>
                </Row>
              ),
            },
          ].map((item) => (
            <div
              key={item.key}
              style={{
                display: 'flex',
                alignItems: isMobile ? 'stretch' : 'flex-start',
                flexDirection: isMobile ? 'column' : 'row',
                gap: 12,
                padding: '10px 14px',
                borderRadius: 8,
                background: 'var(--ant-color-fill-quaternary)',
                border: '1px solid var(--ant-color-border-secondary)',
              }}
            >
              <div style={{ width: isMobile ? '100%' : 118, height: isMobile ? 'auto' : 32, display: 'flex', alignItems: 'center', flexShrink: 0 }}>
                <Text strong>{item.label}</Text>
              </div>
              <div style={{ flex: 1, minWidth: 0 }}>{item.field}</div>
              <div style={{ height: isMobile ? 'auto' : 32, display: 'flex', alignItems: 'center', flexShrink: 0 }}>
                <Tag color={item.dirty ? 'warning' : item.bound ? 'success' : 'default'} style={{ margin: 0 }}>
                  {item.dirty ? t('ui_admin.users_pending_save') : item.bound ? t('profile.bound') : t('profile.not_bound')}
                </Tag>
              </div>
            </div>
          ))}
        </div>
      ),
    };

    const paymentTab = {
      key: '5',
      label: t('menu.payment_settings'),
      forceRender: true,
      children: (
        <div style={{ marginTop: 8, maxWidth: 780 }}>
          <Text type="secondary" style={{ display: 'block', marginBottom: 16, fontSize: 13 }}>
            {t('ui_admin.users_payment_hint')}
          </Text>
          <div
            style={{
              padding: '16px 20px',
              background: 'var(--ui-hover)',
              borderRadius: 8,
              border: '1px solid var(--ui-line)',
            }}
          >
            <Form.Item
              name="pay_enabled"
              label={t('finance.recharge_type_online')}
              style={{ marginBottom: 0 }}
              extra={t('ui_admin.users_payment_methods')}
            >
              <Radio.Group buttonStyle="solid" optionType="button">
                <Radio value={1}>{t('ui_admin.users_payments_allowed')}</Radio>
                <Radio value={0}>{t('ui_admin.users_payment_blocked')}</Radio>
              </Radio.Group>
            </Form.Item>
          </div>
        </div>
      ),
    };

    const discountTab = {
      key: '4',
      label: (
        <span>
          {t('ui_admin.users_discounts')}
          {discountMids.length > 0 && (
            <Tag color="blue" style={{ marginLeft: 6, marginRight: 0 }}>{discountMids.length}</Tag>
          )}
        </span>
      ),
      children: (
        <div style={{ marginTop: 8 }}>
          <Text type="secondary" style={{ display: 'block', marginBottom: 16, fontSize: 13 }}>
            {t('ui_admin.users_discount_hint')}
          </Text>
          <Row gutter={[20, 16]}>
            <Col xs={24} md={10}>
              <div
                style={{
                  padding: 16,
                  background: 'var(--ui-hover)',
                  borderRadius: 8,
                  border: '1px solid var(--ui-line)',
                  minHeight: 300,
                }}
              >
                <Text strong style={{ display: 'block', marginBottom: 12 }}>
                  {t('ui_admin.users_selected_models', { v0: discountMids.length })}
                </Text>
                {discountMids.length === 0 ? (
                  <Text type="secondary" style={{ fontSize: 13 }}>{t('ui_admin.users_pick_model')}</Text>
                ) : (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 8, maxHeight: 500, overflowY: 'auto' }}>
                    {discountMids.map((mid) => {
                      const model = availableModels.find((m: any) => m.mid === mid || m.model_id === mid);
                      const discount = discountMap[mid];
                      const floor =
                        model?.site_discount_enabled && Number(model.site_discount) > 0
                          ? Number(model.site_discount)
                          : null;
                      return (
                        <div
                          key={mid}
                          style={{
                            padding: '8px 12px',
                            background: 'var(--ui-panel)',
                            borderRadius: 6,
                            border: '1px solid var(--ui-line)',
                          }}
                        >
                          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
                            <div style={{ flex: 1, minWidth: 0 }}>
                              <div style={{ fontWeight: 500, fontSize: 13, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                {model ? model.name || model.model_id || mid : mid}
                              </div>
                              <Text type="secondary" style={{ fontSize: 11 }}>
                                {model?.model_id ? `${model.model_id} · ` : ''}MID: {mid}
                              </Text>
                            </div>
                            <Button
                              type="text"
                              size="small"
                              aria-label={t('ui_admin.users_remove_discount', { v0: model?.name || mid })}
                              icon={<CloseOutlined style={{ fontSize: 10 }} />}
                              onClick={() => {
                                setDiscountMids((prev) => prev.filter((id) => id !== mid));
                                setDiscountMap((prev) => {
                                  const next = { ...prev };
                                  delete next[mid];
                                  return next;
                                });
                              }}
                            />
                          </div>
                          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                            <InputNumber
                              size="small"
                              min={floor ?? 0.001}
                              max={2}
                              step={0.05}
                              precision={3}
                              value={discount ?? 1}
                              onChange={(val) =>
                                setDiscountMap((prev) => ({
                                  ...prev,
                                  [mid]: val && Number(val) > 0 ? Number(val) : 1,
                                }))
                              }
                              style={{ width: 108 }}
                              suffix="x"
                            />
                            <Text type="secondary" style={{ fontSize: 11 }}>
                              {discount !== undefined ? `${Number((discount * 100).toFixed(1))}%` : '100%'}
                            </Text>
                            {floor !== null && (
                              <Tag color="orange" style={{ margin: 0, fontSize: 10 }}>
                                {t('models.floor_short')} {floor}x
                              </Tag>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </Col>
            <Col xs={24} md={14}>
              <div
                style={{
                  padding: 16,
                  background: 'var(--ui-panel)',
                  borderRadius: 8,
                  border: '1px solid var(--ui-line)',
                }}
              >
                <ModelSelector
                  selectedMids={discountMids}
                  onSelectionChange={(mids) => {
                    setDiscountMids(mids);
                    setDiscountMap((prev) => {
                      const next = { ...prev };
                      for (const m of mids) {
                        if (next[m] === undefined) next[m] = 1;
                      }
                      return next;
                    });
                  }}
                  onModelsLoaded={(models) => setAvailableModels(models)}
                  allowDuplicateModelId={true}
                  title={t('channels.select_models')}
                />
              </div>
            </Col>
          </Row>
        </div>
      ),
    };

    const kycTab = {
      key: '6',
      label: (
        <span>
          {t('ui_admin.users_verification')}
          {kycCount > 0 && (
            <Tag color="blue" style={{ marginLeft: isMobile ? 4 : 8, marginRight: 0, fontSize: isMobile ? 10 : 12 }}>
              {isMobile ? `${kycCount}` : t('ui_admin.users_verified_count', { v0: kycCount })}
            </Tag>
          )}
        </span>
      ),
      children: editingUser ? (
        <UserKycListManager
          userId={editingUser.id}
          username={editingUser.display_name || editingUser.email}
          onKycCountChange={(cnt) => setKycCount(cnt)}
        />
      ) : null,
    };

    const couponTab = {
      key: '8',
      label: (
        <span>
          {t('ui_admin.users_coupons')}
          {couponCount > 0 && (
            <Tag color="cyan" style={{ marginLeft: isMobile ? 4 : 8, marginRight: 0, fontSize: isMobile ? 10 : 12 }}>
              {couponCount}
            </Tag>
          )}
        </span>
      ),
      children: editingUser ? (
        <UserCouponPanel
          userId={editingUser.id}
          onCountChange={setCouponCount}
          onWalletChanged={() => void loadUsers()}
        />
      ) : null,
    };

    const editTabs = isAdminPage
      ? [basicTab, detailTab, bindTab]
      : [basicTab, detailTab, bindTab, paymentTab, discountTab, kycTab, couponTab];

    return (
      <div style={{ animation: 'fadeIn 0.25s' }}>
        <div style={{ display: 'flex', alignItems: 'center', marginBottom: 12, gap: isMobile ? 8 : 16 }}>
          <Button className="admin-edit-back" icon={<ArrowLeftOutlined />} disabled={editSaving} onClick={handleBackToList}>{t('common.back')}</Button>
          <Title level={isMobile ? 4 : 3} style={{ margin: 0, minWidth: 0 }}>
            {isCreate
              ? isAdminPage
                ? t('ui_admin.users_add_admin')
                : t('ui_admin.users_add_user')
              : <>{isAdminPage ? t('ui_admin.users_edit_admin') : t('users.edit_user')}{' '}
                  <Text type="secondary" className="admin-user-id">#{editingUser?.id}</Text>
                </>}
          </Title>
        </div>

        {editLoading && !isCreate ? (
          <div style={{ textAlign: 'center', padding: '80px 0' }}>
            <Spin size="large" />
          </div>
        ) : editFailed && !isCreate ? (
          <Alert type="error" showIcon title={t('ui_admin.runtime_data_error')}
            action={<Button onClick={() => void openEditUser(editingUser, editTab)}>{t('common.refresh')}</Button>} />
        ) : (
          <Form form={editForm} layout="vertical" onFinish={handleSaveForm} disabled={editSaving}
            onFinishFailed={({ errorFields }) => {
              const first = errorFields[0]?.name;
              if (!first) return;
              if (!isCreate && editTab !== '1' && !(editTab === '3' && first[0] === 'email')) setEditTab('1');
              requestAnimationFrame(() => editForm.scrollToField(first, { focus: true, block: 'center' }));
            }}>
            {isCreate ? (
              basicTabFields
            ) : (
              <AdminSectionTabs label={t('finance.user_info')} activeKey={editTab} onChange={setEditTab} items={editTabs} />
            )}

            {(isCreate || (editTab !== '6' && editTab !== '8')) && (
              <div style={{ marginTop: 24, display: 'flex', gap: 12 }}>
                <Button type="primary" loading={editSaving} onClick={() => editForm.submit()} style={isMobile ? { flex: 1 } : undefined}>
                  {t('common.save')}
                </Button>
                <Button onClick={handleBackToList} style={isMobile ? { flex: 1 } : undefined}>
                  {t('common.cancel')}
                </Button>
              </div>
            )}
          </Form>
        )}
      </div>
    );
  };

  return (
    <Card variant="borderless" className="admin-users admin-localized">
      {formMode === 'list' ? (
        <>
          {renderUserToolbar()}
          {!isAdminPage && activeListView === 'orgs' ? renderOrgsTable() : renderUserTable()}
        </>
      ) : (
        renderFormView()
      )}

      {adjustmentTarget && <CreditAdjustmentDialog
        target={adjustmentTarget}
        close={(refresh) => {
          setAdjustmentTarget(undefined);
          if (refresh) {
            void loadUsers();
            if (!isAdminPage) void loadOrgs();
          }
        }}
      />}

      {/* Team Org Modals */}
      <Modal className="admin-dialog"
        title={t('ui_admin.users_new_team')}
        okText={t('common.confirm')} cancelText={t('common.cancel')}
        open={createOrgOpen}
        confirmLoading={createOrgSubmitting}
        onCancel={() => { if (!createOrgSubmitting) setCreateOrgOpen(false); }}
        onOk={() => createOrgForm.submit()}
        destroyOnHidden
      >
        <Form form={createOrgForm} layout="vertical" disabled={createOrgSubmitting} onFinish={onCreateTeamOrg}>
          <Form.Item name="name" label={t('ui_admin.users_team_name')} rules={[{ required: true, whitespace: true, message: t('ui_admin.users_name_required') }]}>
            <Input maxLength={64} placeholder={t('ui_admin.users_name_hint')} />
          </Form.Item>
          <Form.Item name="owner_email" label={t('ui_admin.users_owner_email')}
            rules={[{ type: 'email', message: t('ui_admin.users_invalid_email') }]}>
            <Input placeholder="owner@example.com" />
          </Form.Item>
          {isSuperAdmin && (
            <Form.Item name="group" label={t('ui_admin.users_billing_group')}>
              <Input placeholder="default" />
            </Form.Item>
          )}
          <Form.Item name="allow_join" label={t('ui_admin.users_allow_join')} valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label={t('ui_admin.users_show_public')} valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label={t('ui_admin.users_default_role')}>
            <Select
              options={[
                { value: 'user', label: roleOption('user') },
                { value: 'support', label: roleOption('support') },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal className="admin-dialog"
        title={t('ui_admin.users_team_join', { v0: joinTarget?.name || '' })}
        open={Boolean(joinTarget)}
        onCancel={() => { if (!joinSubmitting) setJoinTarget(null); }}
        destroyOnHidden
        footer={
          <Space wrap>
            <Button disabled={joinSubmitting} onClick={() => setJoinTarget(null)}>{t('common.close')}</Button>
            <Button loading={joinSubmitting} onClick={() => void onSaveOrgJoin(true)}>{t('team.reset_code')}</Button>
            <Button type="primary" loading={joinSubmitting} onClick={() => void onSaveOrgJoin(false)}>{t('common.save')}</Button>
          </Space>
        }
      >
        <Form form={joinForm} layout="vertical" disabled={joinSubmitting}>
          <Form.Item name="allow_join" label={t('ui_admin.users_allow_join')} valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label={t('ui_admin.users_no_code')} valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label={t('ui_admin.users_default_role')}>
            <Select
              options={[
                { value: 'user', label: roleOption('user') },
                { value: 'support', label: roleOption('support') },
              ]}
            />
          </Form.Item>
          {joinTarget?.join_code && (
            <Space wrap>
              <Text>{t('ui_admin.users_current_code')}</Text>
              <Text code copyable={{ text: joinTarget.join_code }}>{joinTarget.join_code}</Text>
            </Space>
          )}
        </Form>
      </Modal>

      <WalletDetailsModal
        user={walletDetailUser}
        initialTab={walletDetailTab}
        onClose={() => setWalletDetailUser(null)}
      />
    </Card>
  );
};

export default UsersOrgsPage;
