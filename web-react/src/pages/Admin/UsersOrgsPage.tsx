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
  Tabs,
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
import { useThemeStore } from '../../store/theme';
import useSettingsStore from '../../store/settings';
import { formatApiDateTime } from '../../utils/timedisplay';
import { copyToClipboard } from '../../utils/clipboard';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import ModelSelector from '../../components/ModelSelector';
import UserKycListManager from '../../components/UserKycListManager';
import WalletBalanceDisplay, { type WalletTabKey } from '../../components/WalletBalanceDisplay';
import WalletDetailsModal from '../../components/WalletDetailsModal';
import UserCouponPanel from '../../components/UserCouponPanel';

const { Title, Text } = Typography;

const ROLE_LABELS: Record<string, string> = {
  superadmin: '超级管理员',
  admin: '管理员',
  support: '客服支持',
  user: '普通用户',
};

const ROLE_OPTIONS_LABELS: Record<string, string> = {
  superadmin: '超级管理员 (superadmin)',
  admin: '管理员 (admin)',
  support: '客服支持 (support)',
  user: '普通用户 (user)',
};

const ROLE_RANK: Record<string, number> = {
  user: 0,
  support: 1,
  admin: 2,
  superadmin: 3,
};

const QUICK_RECHARGE_AMOUNTS = [10, 50, 100, 500, 1000, 10000, 20000, 100000];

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

const USER_LIST_SORT_ROWS: Array<{ key: 'balance' | 'spend' | 'calls' | 'created'; label: string }> = [
  { key: 'balance', label: '账户余额' },
  { key: 'spend', label: '累计消费' },
  { key: 'calls', label: '调用次数' },
  { key: 'created', label: '注册时间' },
];

const SORT_LABELS: Record<UserListSort, string> = {
  default: '默认排序',
  balance_desc: '余额 ↓',
  balance_asc: '余额 ↑',
  spend_desc: '消费 ↓',
  spend_asc: '消费 ↑',
  calls_desc: '调用 ↓',
  calls_asc: '调用 ↑',
  created_desc: '注册 ↓',
  created_asc: '注册 ↑',
};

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
    <Popover title={`专属模型折扣 (${entries.length})`} content={content} trigger="hover">
      <Tag
        color="purple"
        style={{ margin: '4px 0 0', fontSize: 11, lineHeight: '18px', padding: '0 6px', cursor: onOpen ? 'pointer' : 'help' }}
        onClick={onOpen}
      >
        模型打折 ({entries.length})
      </Tag>
    </Popover>
  );
};

interface PendingRechargeConfirm {
  record: any;
  mode: 'add' | 'subtract' | 'override';
  creditCategory: 'system' | 'gift';
  amountUsd: number;
  reason: string;
}

export const UsersOrgsPage: React.FC = () => {
  const { t } = useTranslation();
  const location = useLocation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';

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
  const [sortMenuOpen, setSortMenuOpen] = useState(false);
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

  // Enhanced 2-step recharge modal states
  const [rechargeUser, setRechargeUser] = useState<any | null>(null);
  const [rechargeLoading, setRechargeLoading] = useState(false);
  const [rechargeForm] = Form.useForm();
  const rechargeMode = (Form.useWatch('mode', rechargeForm) || 'add') as 'add' | 'subtract' | 'override';
  const [confirmRecharge, setConfirmRecharge] = useState<PendingRechargeConfirm | null>(null);

  // Org modals
  const [createOrgOpen, setCreateOrgOpen] = useState(false);
  const [createOrgSubmitting, setCreateOrgSubmitting] = useState(false);
  const [createOrgForm] = Form.useForm();
  const [joinTarget, setJoinTarget] = useState<any | null>(null);
  const [joinSubmitting, setJoinSubmitting] = useState(false);
  const [joinForm] = Form.useForm();

  const loadUsers = useCallback(
    async (opts?: { p?: number; q?: string; status?: string; group?: string; role?: string }) => {
      const targetPage = opts?.p ?? page;
      const targetKw = opts?.q ?? kw;
      const targetStatus = opts?.status ?? filterStatus;
      const targetGroup = opts?.group ?? filterGroup;
      const targetRole = opts?.role ?? filterRole;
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
        const res: any = await coreApi.get('/admin/users', { params });
        setUsers(Array.isArray(res?.items) ? res.items : []);
        setTotal(Number(res?.total || 0));
      } finally {
        setLoading(false);
      }
    },
    [filterGroup, filterRole, filterStatus, isAdminPage, kw, page]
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
    void loadUsers({ p: 1, q: '', status: 'all', group: 'all', role: 'all' });
    void loadLevels();
    if (!isAdminPage) {
      void loadOrgs();
      void loadModels();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdminPage]);

  const displayedUsers = useMemo(() => {
    let rows = [...users];
    if (!isAdminPage) {
      if (featureFilter === 'model_discount') {
        rows = rows.filter((u) => Object.keys(parseDiscountMap(u.model_discounts)).length > 0);
      } else if (featureFilter === 'pay_disabled') {
        rows = rows.filter((u) => u.pay_enabled === 0);
      }
    }
    if (listSort !== 'default') {
      rows.sort((a, b) => {
        if (listSort === 'balance_desc') return Number(b.balance || 0) - Number(a.balance || 0);
        if (listSort === 'balance_asc') return Number(a.balance || 0) - Number(b.balance || 0);
        if (listSort === 'spend_desc') return Number(b.spend || 0) - Number(a.spend || 0);
        if (listSort === 'spend_asc') return Number(a.spend || 0) - Number(b.spend || 0);
        if (listSort === 'calls_desc') return Number(b.calls || 0) - Number(a.calls || 0);
        if (listSort === 'calls_asc') return Number(a.calls || 0) - Number(b.calls || 0);
        if (listSort === 'created_desc') return new Date(b.created_at || 0).getTime() - new Date(a.created_at || 0).getTime();
        if (listSort === 'created_asc') return new Date(a.created_at || 0).getTime() - new Date(b.created_at || 0).getTime();
        return 0;
      });
    }
    return rows;
  }, [users, isAdminPage, featureFilter, listSort]);

  const openCreateView = () => {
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
    setEditingUser(record);
    setFormMode('edit');
    setEditTab(initialTab);
    setEditLoading(true);
    setEditAuditLogs([]);
    setKycCount(Number(record.kyc_count || 0));
    const md = parseDiscountMap(record.model_discounts);
    setDiscountMap(md);
    setDiscountMids(Object.keys(md));
    editForm.setFieldsValue({
      email: record.email || '',
      display_name: record.display_name || '',
      admin_remark: record.admin_remark || '',
      mobile: record.mobile || '',
      wechat_id: record.wechat_id || '',
      wechat_name: record.wechat_name || '',
      password: '',
      role: record.role || (isAdminPage ? 'admin' : 'user'),
      group: record.group || 'default',
      status: record.status ?? 1,
      pay_enabled: record.pay_enabled === 0 ? 0 : 1,
    });
    try {
      const res: any = await coreApi.get(`/admin/users/${record.id}`);
      const full = res?.user;
      if (full) {
        setEditingUser(full);
        setKycCount(Number(full.kyc_count || 0));
        const fullMd = parseDiscountMap(full.model_discounts);
        setDiscountMap(fullMd);
        setDiscountMids(Object.keys(fullMd));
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
      }
      setEditAuditLogs(Array.isArray(res?.audit_logs) ? res.audit_logs : []);
    } catch {
      // keep initial row snapshot
    } finally {
      setEditLoading(false);
    }
  };

  const handleBackToList = () => {
    setFormMode('list');
    setEditingUser(null);
  };

  const handleSaveForm = async () => {
    try {
      const v = await editForm.validateFields();
      setEditSaving(true);
      if (formMode === 'create') {
        await coreApi.post('/admin/users', {
          email: String(v.email || '').trim(),
          password: String(v.password || ''),
          display_name: String(v.display_name || '').trim(),
          role: isAdminPage ? v.role || 'admin' : 'user',
          group: String(v.group || 'default').trim() || 'default',
          admin_remark: String(v.admin_remark || '').trim(),
        });
        message.success(isAdminPage ? '管理员创建成功' : t('admin.user_created', '用户创建成功'));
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
      await coreApi.put(`/admin/users/${editingUser.id}`, payload);
      message.success(t('admin.user_updated', '用户信息已保存'));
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
    message.success('备注已更新');
  };

  const handleImpersonate = async (record: any) => {
    try {
      const res: any = await coreApi.post(`/admin/users/${record.id}/impersonate`);
      if (!res?.token) return;
      const handoffKey = `imp_handoff_${genUUID()}`;
      localStorage.setItem(handoffKey, res.token);
      message.success(`正在打开用户端: ${record.display_name || record.email}`);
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
    message.success(t('common.deleted', '用户已删除'));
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
    if (failed > 0) {
      message.warning(`批量${label}完成：成功 ${processed - failed}，失败 ${failed}`);
    } else {
      message.success(`批量${label}成功（共 ${processed} 项）`);
    }
    setSelectedRowKeys([]);
    await loadUsers();
  };

  // 2-step recharge modal handlers
  const openRechargeModal = (record: any) => {
    setRechargeUser(record);
    setConfirmRecharge(null);
    rechargeForm.resetFields();
    rechargeForm.setFieldsValue({ mode: 'add', credit_category: 'system', amount_usd: '', reason: '' });
  };

  const handlePrepareRechargeConfirm = async () => {
    if (!rechargeUser?.org_id) return;
    try {
      const v = await rechargeForm.validateFields();
      const amt = Number(v.amount_usd);
      setConfirmRecharge({
        record: rechargeUser,
        mode: (v.mode || 'add') as 'add' | 'subtract' | 'override',
        creditCategory: v.credit_category === 'gift' ? 'gift' : 'system',
        amountUsd: amt,
        reason: String(v.reason || '').trim(),
      });
    } catch {
      // validation message shown
    }
  };

  const handleExecuteRecharge = async () => {
    if (!confirmRecharge?.record?.org_id) return;
    setRechargeLoading(true);
    try {
      await coreApi.post('/admin/credits', {
        org_id: confirmRecharge.record.org_id,
        mode: confirmRecharge.mode,
        credit_category: confirmRecharge.mode === 'add' ? confirmRecharge.creditCategory : 'system',
        amount_usd: String(confirmRecharge.amountUsd),
        reason: confirmRecharge.reason,
        idempotency_key: `ui-${confirmRecharge.record.org_id}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      });
      message.success(t('common.saved', '调账成功'));
      setConfirmRecharge(null);
      setRechargeUser(null);
      rechargeForm.resetFields();
      await Promise.all([loadUsers(), !isAdminPage ? loadOrgs() : Promise.resolve()]);
    } finally {
      setRechargeLoading(false);
    }
  };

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

  const onCreateTeamOrg = async () => {
    try {
      const v = await createOrgForm.validateFields();
      setCreateOrgSubmitting(true);
      await coreApi.post('/admin/orgs', {
        name: String(v.name || '').trim(),
        owner_email: String(v.owner_email || '').trim(),
        group: String(v.group || 'default').trim() || 'default',
        allow_join: Boolean(v.allow_join),
        join_public: Boolean(v.allow_join && v.join_public),
        join_default_role: v.join_default_role || 'user',
      });
      message.success('团队组织创建成功');
      setCreateOrgOpen(false);
      createOrgForm.resetFields();
      await loadOrgs();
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
    if (!joinTarget) return;
    try {
      const v = await joinForm.validateFields();
      setJoinSubmitting(true);
      const res: any = await coreApi.put(`/admin/orgs/${joinTarget.id}/join-settings`, {
        allow_join: Boolean(v.allow_join),
        join_public: Boolean(v.allow_join && v.join_public),
        join_default_role: v.join_default_role || 'user',
        regenerate_code: regenerateCode,
      });
      message.success(regenerateCode ? '加入码已重置' : '组织加入策略已保存');
      setJoinTarget({ ...joinTarget, ...res });
      await loadOrgs();
    } finally {
      setJoinSubmitting(false);
    }
  };

  const roleOptions = useMemo(
    () =>
      isAdminPage
        ? [
            { value: 'support', label: ROLE_OPTIONS_LABELS.support, disabled: !isSuperAdmin },
            { value: 'admin', label: ROLE_OPTIONS_LABELS.admin, disabled: !isSuperAdmin },
            { value: 'superadmin', label: ROLE_OPTIONS_LABELS.superadmin, disabled: !isSuperAdmin },
          ]
        : [
            { value: 'user', label: ROLE_OPTIONS_LABELS.user },
            { value: 'support', label: ROLE_OPTIONS_LABELS.support, disabled: !isSuperAdmin },
            { value: 'admin', label: ROLE_OPTIONS_LABELS.admin, disabled: !isSuperAdmin },
            { value: 'superadmin', label: ROLE_OPTIONS_LABELS.superadmin, disabled: !isSuperAdmin },
          ],
    [isAdminPage, isSuperAdmin]
  );

  const renderRowActions = (record: any, small = false) => {
    const isSelf = currentUserId > 0 && Number(record.id) === currentUserId;
    const isTargetSuper = String(record.role || '').toLowerCase() === 'superadmin';
    const manageable = canManageRecord(record);
    const sz = small ? 'small' : 'middle';

    const rechargeDisabled = !isSuperAdmin || !record.org_id;
    const rechargeTip = !isSuperAdmin
      ? '仅超级管理员可调账'
      : !record.org_id
      ? '该用户暂无个人组织钱包'
      : '充值';

    const deleteDisabled = isTargetSuper || isSelf || !manageable;
    const deleteTip = isTargetSuper
      ? '超级管理员不可删除'
      : isSelf
      ? '不可删除当前登录账号'
      : !manageable
      ? '权限不足，不可删除同级或上级账号'
      : t('common.delete', '删除');

    return (
      <Space size={6} wrap>
        <Tooltip title={rechargeTip}>
          <Button
            size={sz}
            icon={<WalletOutlined />}
            disabled={rechargeDisabled}
            style={rechargeDisabled ? undefined : { color: '#52c41a', borderColor: '#52c41a' }}
            onClick={() => openRechargeModal(record)}
          />
        </Tooltip>

        {!isAdminPage && (
          <Tooltip title={record.status !== 1 ? '已封禁用户不可模拟登录' : '登录此用户'}>
            <Button
              size={sz}
              icon={<LoginOutlined />}
              disabled={record.status !== 1 || !manageable}
              style={record.status !== 1 || !manageable ? undefined : { color: '#1677ff', borderColor: '#1677ff' }}
              onClick={() => void handleImpersonate(record)}
            />
          </Tooltip>
        )}

        <Tooltip title={!isSelf && !manageable ? '权限不足，不可编辑同级或上级账号' : t('common.edit', '编辑')}>
          <Button
            size={sz}
            icon={<EditOutlined />}
            disabled={!isSelf && !manageable}
            onClick={() => void openEditUser(record, '1')}
          />
        </Tooltip>

        {deleteDisabled ? (
          <Tooltip title={deleteTip}>
            <Button size={sz} icon={<DeleteOutlined />} danger disabled />
          </Tooltip>
        ) : (
          <Popconfirm
            title={`确认删除账号「${record.email}」？`}
            description="删除后将撤销其 API Key 并移除组织成员关系，历史账本与调用记录将保留。"
            onConfirm={() => void handleDeleteUser(record)}
          >
            <Tooltip title={deleteTip}>
              <Button size={sz} icon={<DeleteOutlined />} danger />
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
            value={activeListView}
            onChange={(v) => setActiveListView(v as 'users' | 'orgs')}
            options={[
              { value: 'users', label: '普通用户', icon: <UserOutlined /> },
              { value: 'orgs', label: '团队组织', icon: <TeamOutlined /> },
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
          新建团队组织
        </Button>
      ) : (
        <Space wrap size={8} style={{ width: isMobile ? '100%' : 'auto' }}>
          {!isAdminPage && (
            <Select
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
                { value: 'all', label: '全部用户等级' },
                ...userLevels.map((l: any) => ({
                  value: l.group_key,
                  label: `${l.name} (${l.discount}x)`,
                })),
              ]}
            />
          )}
          {isAdminPage && (
            <Select
              value={filterRole}
              onChange={(v) => {
                setFilterRole(v);
                setPage(1);
                void loadUsers({ p: 1, role: v });
              }}
              style={{ width: isMobile ? '100%' : 168, fontSize: 12, height: 32 }}
              styles={{ popup: { root: { fontSize: 12 } } }}
              options={[
                { value: 'all', label: '全部管理角色' },
                { value: 'superadmin', label: '超级管理员' },
                { value: 'admin', label: '管理员' },
                { value: 'support', label: '客服支持' },
              ]}
            />
          )}
          {!isAdminPage && (
            <Select
              value={listSort}
              open={sortMenuOpen}
              onOpenChange={setSortMenuOpen}
              onChange={setListSort}
              popupMatchSelectWidth={false}
              style={{ width: isMobile ? '100%' : 108, fontSize: 12, height: 32 }}
              styles={{ popup: { root: { fontSize: 12, padding: 4, minWidth: 210 } } }}
              options={Object.entries(SORT_LABELS).map(([value, label]) => ({ value, label }))}
              popupRender={() => (
                <div onMouseDown={(e) => e.preventDefault()}>
                  <div
                    onClick={() => {
                      setListSort('default');
                      setSortMenuOpen(false);
                    }}
                    style={{
                      padding: '6px 8px',
                      borderRadius: 4,
                      cursor: 'pointer',
                      background:
                        listSort === 'default'
                          ? isLight
                            ? 'rgba(22,119,255,0.08)'
                            : 'rgba(22,119,255,0.2)'
                          : 'transparent',
                    }}
                  >
                    默认排序
                  </div>
                  {USER_LIST_SORT_ROWS.map((row) => {
                    const desc = `${row.key}_desc` as UserListSort;
                    const asc = `${row.key}_asc` as UserListSort;
                    const dirBtn = (value: UserListSort, glyph: string) => {
                      const active = listSort === value;
                      return (
                        <button
                          type="button"
                          onClick={() => {
                            setListSort(value);
                            setSortMenuOpen(false);
                          }}
                          style={{
                            width: 28,
                            height: 24,
                            border: 'none',
                            borderRadius: 4,
                            cursor: 'pointer',
                            fontSize: 13,
                            lineHeight: '24px',
                            padding: 0,
                            background: active ? '#1677ff' : 'transparent',
                            color: active ? '#fff' : isLight ? 'rgba(0,0,0,0.65)' : 'rgba(255,255,255,0.75)',
                          }}
                        >
                          {glyph}
                        </button>
                      );
                    };
                    return (
                      <div
                        key={row.key}
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 12,
                          padding: '2px 4px 2px 8px',
                          borderRadius: 4,
                        }}
                      >
                        <span>{row.label}</span>
                        <span style={{ display: 'flex', gap: 2 }}>
                          {dirBtn(desc, '↓')}
                          {dirBtn(asc, '↑')}
                        </span>
                      </div>
                    );
                  })}
                </div>
              )}
            />
          )}
          {!isAdminPage && (
            <Select
              value={walletTimeFilter}
              onChange={(v: 'month' | 'all') => {
                setWalletTimeFilter(v);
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
                { value: 'month', label: '当月数据' },
                { value: 'all', label: '全部数据' },
              ]}
            />
          )}
          <Select
            value={isAdminPage ? filterStatus : featureFilter}
            onChange={(v) => {
              if (isAdminPage) {
                setFilterStatus(v);
                setPage(1);
                void loadUsers({ p: 1, status: v });
                return;
              }
              setFeatureFilter(v as typeof featureFilter);
              if (v === 'active') {
                setFilterStatus('1');
                setPage(1);
                void loadUsers({ p: 1, status: '1' });
              } else if (v === 'banned') {
                setFilterStatus('0');
                setPage(1);
                void loadUsers({ p: 1, status: '0' });
              } else {
                setFilterStatus('all');
                setPage(1);
                void loadUsers({ p: 1, status: 'all' });
              }
            }}
            style={{ width: isMobile ? '100%' : 112, fontSize: 12, height: 32 }}
            styles={{ popup: { root: { fontSize: 12 } } }}
            options={
              isAdminPage
                ? [
                    { value: 'all', label: '全部状态' },
                    { value: '1', label: '正常' },
                    { value: '0', label: '已封禁' },
                  ]
                : [
                    { value: 'all', label: '全部用户' },
                    { value: 'active', label: '正常' },
                    { value: 'banned', label: '已封禁' },
                    { value: 'model_discount', label: '模型打折' },
                    { value: 'pay_disabled', label: '禁止支付' },
                  ]
            }
          />
          <Input
            prefix={<SearchOutlined style={{ color: 'var(--ant-color-text-quaternary, #bfbfbf)' }} />}
            placeholder="搜索邮箱 / 昵称 / 手机号 / 备注 / UID..."
            allowClear
            value={kw}
            onChange={(e) => {
              const next = e.target.value;
              setKw(next);
              if (!next) {
                setPage(1);
                void loadUsers({ p: 1, q: '' });
              }
            }}
            onBlur={() => {
              const trimmed = kw.trim();
              if (trimmed !== kw) setKw(trimmed);
            }}
            onPressEnter={() => {
              setPage(1);
              void loadUsers({ p: 1, q: kw.trim() });
            }}
            style={{ width: isMobile ? '100%' : 250, fontSize: 12, height: 32 }}
          />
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
              {isBatchEditMode ? '退出选择' : '选择编辑'}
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
            {isAdminPage ? '添加管理员' : '添加普通用户'}
          </Button>
        </Space>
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
          backgroundColor: isLight ? '#e6f4ff' : '#111b26',
          border: isLight ? '1px solid #91caff' : '1px solid #154173',
        }}
      >
        <Space wrap size={10} style={{ alignItems: 'center' }}>
          <Button
            size="small"
            disabled={batchLoading}
            onClick={() => {
              const ids = displayedUsers.map((u) => u.id);
              setSelectedRowKeys((prev) => Array.from(new Set([...prev, ...ids])));
            }}
          >
            全选
          </Button>
          <Button
            size="small"
            disabled={selectedRowKeys.length === 0 || batchLoading}
            onClick={() => setSelectedRowKeys([])}
          >
            取消选择
          </Button>
          <Text strong style={{ fontSize: 13, color: isLight ? '#0958d9' : '#69b1ff', marginLeft: 4 }}>
            已选择 <span style={{ fontSize: 15, fontWeight: 700 }}>{selectedRowKeys.length}</span> 项
          </Text>
          {batchProgress && (
            <Space size={8} style={{ alignItems: 'center', marginLeft: 8 }}>
              <Progress
                percent={Math.round((batchProgress.processed / Math.max(batchProgress.total, 1)) * 100)}
                size="small"
                status="active"
                style={{ width: 140, margin: 0 }}
              />
              <Text style={{ fontSize: 12, color: isLight ? '#0958d9' : '#69b1ff', whiteSpace: 'nowrap' }}>
                正在{batchProgress.label} {batchProgress.processed}/{batchProgress.total}
                {batchProgress.failed > 0 ? ` (失败 ${batchProgress.failed})` : ''}
              </Text>
              <Button size="small" danger onClick={() => { batchCancelRef.current = true; }}>
                停止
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
            onClick={() => void runBatchAction('启用', (id) => coreApi.put(`/admin/users/${id}`, { status: 1 }).then(() => undefined))}
            style={{ backgroundColor: '#52c41a', borderColor: '#52c41a' }}
          >
            用户启用
          </Button>
          <Button
            size="small"
            icon={<StopOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('禁用', (id) => coreApi.put(`/admin/users/${id}`, { status: 0 }).then(() => undefined))}
          >
            用户禁用
          </Button>
          <Button
            size="small"
            icon={<DollarOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('开启支付', (id) => coreApi.put(`/admin/users/${id}`, { pay_enabled: 1 }).then(() => undefined))}
          >
            支付开启
          </Button>
          <Button
            size="small"
            icon={<StopOutlined />}
            disabled={selectedRowKeys.length === 0 || batchLoading}
            loading={batchLoading}
            onClick={() => void runBatchAction('关闭支付', (id) => coreApi.put(`/admin/users/${id}`, { pay_enabled: 0 }).then(() => undefined))}
          >
            支付关闭
          </Button>
          <Popconfirm
            title="确定要批量删除选中的用户吗？"
            description={`将分批安全删除选中的 ${selectedRowKeys.length} 个用户，历史账本与调用记录将保留。`}
            onConfirm={() => void runBatchAction('删除', (id) => coreApi.delete(`/admin/users/${id}`).then(() => undefined))}
            okText="确认删除"
            cancelText="取消"
            okButtonProps={{ danger: true, loading: batchLoading }}
          >
            <Button
              size="small"
              danger
              icon={<DeleteOutlined />}
              disabled={selectedRowKeys.length === 0 || batchLoading}
              loading={batchLoading}
            >
              用户删除
            </Button>
          </Popconfirm>
        </Space>
      </div>
    );
  };

  const renderUserTable = () => (
    <>
      {renderBatchToolbar()}
      {isMobile ? (
        <MobileCardList
          loading={loading}
          rowKey="id"
          dataSource={displayedUsers}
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
                        checked={selectedRowKeys.includes(r.id)}
                        onChange={(e) => {
                          setSelectedRowKeys((prev) =>
                            e.target.checked ? [...prev, r.id] : prev.filter((k) => k !== r.id)
                          );
                        }}
                      />
                    )}
                    <Avatar size={22} icon={<UserOutlined />} />
                    <Text strong style={{ wordBreak: 'break-all' }}>{r.email}</Text>
                  </Space>
                }
                extra={
                  <Space size={4} wrap>
                    <Tag color={r.status === 1 ? 'success' : 'error'} style={{ margin: 0 }}>
                      {r.status === 1 ? '正常' : '已封禁'}
                    </Tag>
                    {!isAdminPage && r.kyc_count > 0 && (
                      <Tag color="blue" style={{ margin: 0, cursor: 'pointer' }} onClick={() => void openEditUser(r, '6')}>
                        实名 {r.kyc_count}
                      </Tag>
                    )}
                  </Space>
                }
              >
                <CardRow label="用户 UID"><Text code copyable={{ text: String(r.uid || r.id) }}>{r.uid || r.id}</Text></CardRow>
                {r.display_name && <CardRow label="昵称">{r.display_name}</CardRow>}
                {r.mobile && <CardRow label="手机号">{r.mobile}</CardRow>}
                {r.wechat_id && <CardRow label="微信">{r.wechat_name || r.wechat_id}</CardRow>}
                <CardRow label="备注">
                  <Text
                    type="secondary"
                    style={{ fontSize: 12 }}
                    editable={{
                      text: r.admin_remark || '',
                      triggerType: ['icon'],
                      tooltip: '点击编辑备注',
                      onChange: (val) => void handleInlineRemarkSave(r, val),
                    }}
                  >
                    {r.admin_remark || '添加备注'}
                  </Text>
                </CardRow>
                {!isAdminPage ? (
                  <CardRow label="用户等级分组">
                    <Space size={4}>
                      <Tag color={r.group === 'vip' ? 'gold' : r.group === 'partner' ? 'cyan' : 'default'} style={{ margin: 0 }}>
                        {level ? level.name : r.group || 'default'}
                      </Tag>
                      {r.pay_enabled === 0 && <Tag color="red" style={{ margin: 0 }}>禁止支付</Tag>}
                    </Space>
                  </CardRow>
                ) : (
                  <CardRow label="管理员角色">
                    <Tag color="purple" style={{ margin: 0 }}>{ROLE_LABELS[r.role] || r.role}</Tag>
                  </CardRow>
                )}
                <div style={{ padding: '8px 0', borderTop: `1px solid ${isLight ? '#f0f0f0' : '#27272a'}`, borderBottom: `1px solid ${isLight ? '#f0f0f0' : '#27272a'}`, marginTop: 6 }}>
                  <WalletBalanceDisplay
                    record={r}
                    showMonth={walletTimeFilter === 'month'}
                    onWalletClick={(rec, tab) => {
                      setWalletDetailUser(rec);
                      setWalletDetailTab(tab || 'system');
                    }}
                  />
                </div>
                <CardRow label="加入时间"><Text type="secondary" style={{ fontSize: 12 }}>{r.created_at ? formatApiDateTime(r.created_at) : '-'}</Text></CardRow>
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
          dataSource={displayedUsers}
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
              title: '用户 UID',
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
              title: '用户信息',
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
                      {r.status === 1 ? '正常' : '已封禁'}
                    </Tag>
                    {!isAdminPage && r.kyc_count > 0 && (
                      <Tag
                        color="blue"
                        style={{ margin: 0, fontSize: 11, padding: '0 4px', cursor: 'pointer' }}
                        onClick={() => void openEditUser(r, '6')}
                      >
                        实名 {r.kyc_count}
                      </Tag>
                    )}
                    {!isAdminPage && r.pay_enabled === 0 && (
                      <Tag color="red" style={{ margin: 0, fontSize: 11, padding: '0 4px' }}>禁止支付</Tag>
                    )}
                    {r.totp_enabled === 1 && (
                      <Tag color="cyan" style={{ margin: 0, fontSize: 11, padding: '0 4px' }}>2FA</Tag>
                    )}
                  </Space>
                  <div style={{ maxWidth: 280, display: 'flex' }}>
                    <Text
                      type="secondary"
                      style={{ fontSize: 12, width: '100%' }}
                      ellipsis={{ tooltip: r.admin_remark || '添加备注' }}
                      editable={{
                        text: r.admin_remark || '',
                        tooltip: '点击编辑用户备注',
                        triggerType: ['icon'],
                        onChange: (val) => void handleInlineRemarkSave(r, val),
                      }}
                    >
                      {r.admin_remark || '添加备注'}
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
              title: '注册信息',
              key: 'registration_info',
              width: 260,
              render: (_: unknown, r: any) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 2, fontSize: 12, lineHeight: 1.45 }}>
                  <div>
                    <Text type="secondary">邮箱: </Text>
                    <Text>{r.email}</Text>
                  </div>
                  {r.mobile && (
                    <div>
                      <Text type="secondary">手机号: </Text>
                      <Text>{r.mobile}</Text>
                    </div>
                  )}
                  {r.wechat_id && (
                    <div>
                      <Text type="secondary">微信: </Text>
                      <Text>{r.wechat_name ? `${r.wechat_name} (${r.wechat_id})` : r.wechat_id}</Text>
                    </div>
                  )}
                  <Text type="secondary">加入时间: {r.created_at ? formatApiDateTime(r.created_at) : '-'}</Text>
                  <Text type="secondary">最后活跃: {r.updated_at ? formatApiDateTime(r.updated_at) : '-'}</Text>
                </div>
              ),
            },
            {
              title: isAdminPage ? '管理员角色' : '用户等级分组',
              key: 'group_role',
              width: 150,
              render: (_: unknown, r: any) => {
                if (isAdminPage) {
                  return <Tag color="purple" style={{ margin: 0 }}>{ROLE_LABELS[r.role] || r.role}</Tag>;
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
                        折扣倍率: {level.discount}x
                      </Text>
                    )}
                  </div>
                );
              },
            },
            {
              title: '钱包余额',
              key: 'balance',
              width: 320,
              render: (_: unknown, r: any) => (
                <WalletBalanceDisplay
                  record={r}
                  showMonth={walletTimeFilter === 'month'}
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
              extra={<Tag color={r.kind === 1 ? 'blue' : 'default'}>{r.kind === 1 ? '团队' : '个人'}</Tag>}
            >
              <CardRow label="ID">{r.id}</CardRow>
              <CardRow label="拥有者"><span style={{ wordBreak: 'break-all' }}>{r.owner_email || '-'}</span></CardRow>
              <CardRow label="分组"><Tag style={{ margin: 0 }}>{r.group}</Tag></CardRow>
              <CardRow label="余额">{currencySymbol}{Number(r.balance || 0).toFixed(4)}</CardRow>
              <CardRow label="累计消耗">{currencySymbol}{Number(r.spend || 0).toFixed(4)}</CardRow>
              <CardRow label="调用数">{r.calls ?? 0}</CardRow>
              <CardActions>
                <Button
                  size="small"
                  icon={<DollarOutlined />}
                  disabled={!isSuperAdmin}
                  onClick={() => openRechargeModal({ ...r, org_id: r.id, email: r.name })}
                >
                  调账
                </Button>
                {r.kind === 1 && (
                  <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>
                    加入设置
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
            { title: '名称', dataIndex: 'name' },
            {
              title: '类型',
              dataIndex: 'kind',
              width: 90,
              render: (v: number) => <Tag color={v === 1 ? 'blue' : 'default'}>{v === 1 ? '团队' : '个人'}</Tag>,
            },
            { title: '拥有者', dataIndex: 'owner_email' },
            { title: '分组', dataIndex: 'group', width: 100, render: (v: string) => <Tag>{v}</Tag> },
            {
              title: '注册用户加入',
              width: 210,
              render: (_: unknown, r: any) => {
                if (r.kind !== 1) return <Text type="secondary">-</Text>;
                if (!r.allow_join) return <Tag>禁止自助加入</Tag>;
                return (
                  <Space orientation="vertical" size={2}>
                    <Tag color={r.join_public ? 'green' : 'blue'}>
                      {r.join_public ? '公开开放' : '凭加入码'} · {r.join_default_role || 'user'}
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
            { title: '余额', dataIndex: 'balance', width: 110, render: (v: any) => Number(v || 0).toFixed(4) },
            { title: '累计消耗', dataIndex: 'spend', width: 120, render: (v: any) => Number(v || 0).toFixed(4) },
            { title: '调用数', dataIndex: 'calls', width: 90 },
            {
              title: '操作',
              width: 190,
              fixed: 'right',
              render: (_: unknown, r: any) => (
                <Space size={4}>
                  <Button
                    size="small"
                    icon={<DollarOutlined />}
                    disabled={!isSuperAdmin}
                    onClick={() => openRechargeModal({ ...r, org_id: r.id, email: r.name })}
                  >
                    调账
                  </Button>
                  {r.kind === 1 && (
                    <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>
                      加入设置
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
          <Form.Item label="用户头像">
            <Avatar size={64} icon={<UserOutlined />} />
          </Form.Item>
        )}
        {!isCreate && editingUser?.id && (
          <Form.Item label="用户 UID">
            <Space.Compact style={{ width: '100%' }}>
              <Input value={String(editingUser.uid || editingUser.id)} disabled />
              <Button
                icon={<CopyOutlined />}
                onClick={async () => {
                  if (await copyToClipboard(String(editingUser.uid || editingUser.id))) {
                    message.success('已复制用户 UID');
                  }
                }}
              >
                复制
              </Button>
            </Space.Compact>
          </Form.Item>
        )}
        <Form.Item
          name="email"
          label="邮箱"
          rules={[{ required: true, message: '请输入邮箱' }, { type: 'email', message: '请输入合法邮箱地址' }]}
        >
          <Input placeholder="user@example.com" />
        </Form.Item>
        <Form.Item name="display_name" label="用户昵称">
          <Input maxLength={128} placeholder="留空默认取邮箱前缀" />
        </Form.Item>
        <Form.Item name="admin_remark" label="用户备注 (管理员可见)">
          <Input.TextArea
            placeholder="写入简便备注，例如：VIP 客户 / 渠道合作方"
            autoSize={{ minRows: 2, maxRows: 6 }}
            maxLength={500}
            showCount
          />
        </Form.Item>
        {!isCreate && (
          <Form.Item
            name="mobile"
            label="手机号"
            extra="清空保存即可解绑手机号。"
          >
            <Input placeholder="输入用户手机号 (可选)" allowClear />
          </Form.Item>
        )}
        <Form.Item
          name="password"
          label={isCreate ? '初始密码' : '重置密码（留空则不修改）'}
          rules={
            isCreate
              ? [{ required: true, message: '请输入初始密码' }, { min: 8, message: '密码至少需要 8 位字符' }]
              : [
                  {
                    validator: (_, val) =>
                      !val || String(val).length >= 8
                        ? Promise.resolve()
                        : Promise.reject(new Error('新密码至少需要 8 位字符')),
                  },
                ]
          }
        >
          <Input.Password placeholder="至少 8 位字符" autoComplete="new-password" />
        </Form.Item>
        {(isAdminPage || (!isCreate && isSuperAdmin)) && (
          <Form.Item
            name="role"
            label={isAdminPage ? '管理员等级' : '平台角色'}
            extra={isSelf ? '不可修改当前登录账号的角色' : undefined}
            rules={isAdminPage ? [{ required: true, message: '请选择管理员等级' }] : undefined}
          >
            <Select disabled={isSelf} options={roleOptions} />
          </Form.Item>
        )}
        {!isAdminPage && (
          <Form.Item
            name="group"
            label="普通用户等级"
            extra={!isSuperAdmin ? '仅超级管理员可修改计费分组' : undefined}
          >
            <Select
              disabled={!isSuperAdmin}
              options={
                userLevels.length > 0
                  ? userLevels.map((l: any) => ({
                      value: l.group_key,
                      label: `${l.name} (折扣倍率: ${l.discount}x)`,
                    }))
                  : [{ value: editingUser?.group || 'default', label: editingUser?.group || 'default' }]
              }
            />
          </Form.Item>
        )}
        {!isCreate && (
          <Form.Item
            name="status"
            label="账号状态"
            extra={isSelf ? '不可禁用当前登录账号' : undefined}
          >
            <Select
              disabled={isSelf}
              options={[
                { value: 1, label: '正常启用' },
                { value: 0, label: '封禁禁用' },
              ]}
            />
          </Form.Item>
        )}
      </div>
    );

    const basicTab = {
      key: '1',
      label: '用户基本信息',
      forceRender: true,
      children: basicTabFields,
    };

    const detailTab = {
      key: '2',
      label: '用户详细',
      children: (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16, marginTop: 8, maxWidth: 860 }}>
          <div>
            <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>用户 UID:</Text>
            <Text code copyable={{ text: String(editingUser?.uid || editingUser?.id || '') }} style={{ fontSize: 13 }}>
              {editingUser?.uid || editingUser?.id || '未知'}
            </Text>
          </div>
          <div style={{ display: 'flex', gap: 32, flexWrap: 'wrap' }}>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>注册时间:</Text>
              <Text>{editingUser?.created_at ? formatApiDateTime(editingUser.created_at) : '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>最后活跃:</Text>
              <Text>{editingUser?.updated_at ? formatApiDateTime(editingUser.updated_at) : '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>个人组织 ID:</Text>
              <Text code>{editingUser?.org_id || '-'}</Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>2FA 状态:</Text>
              <Tag color={editingUser?.totp_enabled === 1 ? 'success' : 'default'}>
                {editingUser?.totp_enabled === 1 ? '已开启' : '未开启'}
              </Tag>
            </div>
          </div>
          <div style={{ display: 'flex', gap: 32, flexWrap: 'wrap' }}>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>当前余额:</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15, color: '#1677ff' }}>
                {currencySymbol}{Number(editingUser?.balance || 0).toFixed(4)}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>累计消费:</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15 }}>
                {currencySymbol}{Number(editingUser?.spend || 0).toFixed(4)}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>累计调用次数:</Text>
              <Text strong style={{ fontFamily: 'ui-monospace, monospace', fontSize: 15 }}>
                {editingUser?.calls ?? 0}
              </Text>
            </div>
            <div>
              <Text type="secondary" style={{ display: 'block', marginBottom: 4 }}>邀请组织数:</Text>
              <Text strong>{editingUser?.invited ?? 0}</Text>
            </div>
          </div>
          <div>
            <Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>关联操作审计记录:</Text>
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
                <Text type="secondary">暂无相关操作记录</Text>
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
      label: '账号绑定',
      forceRender: true,
      children: (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10, marginTop: 8, maxWidth: 820 }}>
          {[
            {
              key: 'email',
              label: '📧 邮箱',
              bound: Boolean(savedEmail),
              dirty: liveEmail !== savedEmail,
              field: (
                <Form.Item name="email" rules={[{ type: 'email', message: '邮箱格式无效' }]} style={{ marginBottom: 0 }}>
                  <Input placeholder="邮箱" allowClear />
                </Form.Item>
              ),
            },
            {
              key: 'mobile',
              label: '📱 手机号',
              bound: Boolean(savedMobile),
              dirty: liveMobile !== savedMobile,
              field: (
                <Form.Item name="mobile" style={{ marginBottom: 0 }}>
                  <Input placeholder="手机号" allowClear />
                </Form.Item>
              ),
            },
            {
              key: 'oauth',
              label: '🔵 第三方 OAuth',
              bound: false,
              dirty: false,
              field: (
                <div style={{ height: 32, display: 'flex', alignItems: 'center' }}>
                  <Text type="secondary" style={{ fontSize: 13 }}>
                    Google / GitHub OAuth 登录默认通过已验证邮箱自动关联至本账号。
                  </Text>
                </div>
              ),
            },
            {
              key: 'wechat',
              label: '💬 微信',
              bound: Boolean(savedWechatId),
              dirty: liveWechatId !== savedWechatId,
              field: (
                <Row gutter={8}>
                  <Col xs={24} sm={14}>
                    <Form.Item name="wechat_id" style={{ marginBottom: 0 }}>
                      <Input placeholder="微信 OpenID / UnionID" allowClear />
                    </Form.Item>
                  </Col>
                  <Col xs={24} sm={10}>
                    <Form.Item name="wechat_name" style={{ marginBottom: 0 }}>
                      <Input placeholder="微信昵称（可选）" allowClear />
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
                  {item.dirty ? '待保存' : item.bound ? '已绑定' : '未绑定'}
                </Tag>
              </div>
            </div>
          ))}
        </div>
      ),
    };

    const paymentTab = {
      key: '5',
      label: '支付设置',
      forceRender: true,
      children: (
        <div style={{ marginTop: 8, maxWidth: 780 }}>
          <Text type="secondary" style={{ display: 'block', marginBottom: 16, fontSize: 13 }}>
            控制该用户是否可使用在线充值功能。关闭后，用户端「钱包与账务明细」将隐藏在线充值按钮，且服务端会拒绝其发起新的支付请求。
          </Text>
          <div
            style={{
              padding: '16px 20px',
              background: isLight ? '#f9fafb' : 'rgba(255,255,255,0.04)',
              borderRadius: 8,
              border: isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.1)',
            }}
          >
            <Form.Item
              name="pay_enabled"
              label="在线支付"
              style={{ marginBottom: 0 }}
              extra="开启后用户可在「我的钱包」使用在线充值功能（Stripe、易支付等）"
            >
              <Radio.Group buttonStyle="solid" optionType="button">
                <Radio value={1}>✅ 允许支付</Radio>
                <Radio value={0}>🚫 禁止支付</Radio>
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
          模型折扣
          {discountMids.length > 0 && (
            <Tag color="blue" style={{ marginLeft: 6, marginRight: 0 }}>{discountMids.length}</Tag>
          )}
        </span>
      ),
      children: (
        <div style={{ marginTop: 8 }}>
          <Text type="secondary" style={{ display: 'block', marginBottom: 16, fontSize: 13 }}>
            为该用户针对特定模型设置单独折扣倍率（0.001x–2x）。网关计费时取该折扣与分组/全站折扣中的较低值，并受模型最低限价（site_discount）兜底保护。
          </Text>
          <Row gutter={[20, 16]}>
            <Col xs={24} md={10}>
              <div
                style={{
                  padding: 16,
                  background: isLight ? '#f9fafb' : 'rgba(255,255,255,0.04)',
                  borderRadius: 8,
                  border: isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)',
                  minHeight: 300,
                }}
              >
                <Text strong style={{ display: 'block', marginBottom: 12 }}>
                  已选模型折扣 ({discountMids.length})
                </Text>
                {discountMids.length === 0 ? (
                  <Text type="secondary" style={{ fontSize: 13 }}>从右侧选择模型后设置折扣</Text>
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
                            background: isLight ? '#fff' : 'rgba(255,255,255,0.06)',
                            borderRadius: 6,
                            border: isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.1)',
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
                                限价 {floor}x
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
                  background: isLight ? '#fff' : 'rgba(255,255,255,0.02)',
                  borderRadius: 8,
                  border: isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)',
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
                  isLightTheme={isLight}
                  title="选择模型"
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
          用户实名
          {kycCount > 0 && (
            <Tag color="blue" style={{ marginLeft: isMobile ? 4 : 8, marginRight: 0, fontSize: isMobile ? 10 : 12 }}>
              {isMobile ? `${kycCount}` : `${kycCount} 条实名`}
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
          卡券详细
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
          <Button icon={<ArrowLeftOutlined />} onClick={handleBackToList}>返回</Button>
          <Title level={isMobile ? 4 : 3} style={{ margin: 0 }}>
            {isCreate
              ? isAdminPage
                ? '添加管理员'
                : '添加普通用户'
              : `${isAdminPage ? '编辑管理员' : '编辑用户'} (ID: ${editingUser?.id || ''})`}
          </Title>
        </div>

        {editLoading && !isCreate ? (
          <div style={{ textAlign: 'center', padding: '80px 0' }}>
            <Spin size="large" />
          </div>
        ) : (
          <Form form={editForm} layout="vertical" onFinish={() => void handleSaveForm()}>
            {isCreate ? (
              basicTabFields
            ) : (
              <Tabs activeKey={editTab} onChange={setEditTab} items={editTabs} />
            )}

            {(isCreate || (editTab !== '6' && editTab !== '8')) && (
              <div style={{ marginTop: 24, display: 'flex', gap: 12 }}>
                <Button type="primary" loading={editSaving} onClick={() => editForm.submit()} style={isMobile ? { flex: 1 } : undefined}>
                  保存
                </Button>
                <Button onClick={handleBackToList} style={isMobile ? { flex: 1 } : undefined}>
                  取消
                </Button>
              </div>
            )}
          </Form>
        )}
      </div>
    );
  };

  // Compute preview balance for 2-step Shadcn confirmation modal
  const confirmCurrentBal = Number(confirmRecharge?.record?.balance || 0);
  const confirmAfterBal = confirmRecharge
    ? confirmRecharge.mode === 'add'
      ? confirmCurrentBal + confirmRecharge.amountUsd
      : confirmRecharge.mode === 'subtract'
      ? confirmCurrentBal - confirmRecharge.amountUsd
      : confirmRecharge.amountUsd
    : 0;
  const cardBg = isLight ? '#f4f4f5' : '#18181b';
  const cardBorder = isLight ? '#e4e4e7' : '#27272a';
  const textPrimary = isLight ? '#09090b' : '#fafafa';
  const textSecondary = isLight ? '#71717a' : '#a1a1aa';

  return (
    <Card variant="borderless">
      {formMode === 'list' ? (
        <>
          {renderUserToolbar()}
          {!isAdminPage && activeListView === 'orgs' ? renderOrgsTable() : renderUserTable()}
        </>
      ) : (
        renderFormView()
      )}

      {/* Step 1: Enhanced Recharge Modal (aligned with tkeapi Users.tsx) */}
      <Modal
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <WalletOutlined style={{ color: '#1677ff' }} />
            <span>账户余额调账</span>
          </div>
        }
        open={Boolean(rechargeUser)}
        onCancel={() => setRechargeUser(null)}
        onOk={() => void handlePrepareRechargeConfirm()}
        okText="下一步"
        cancelText="取消"
        width={560}
        destroyOnHidden
      >
        <div style={{ marginBottom: 16 }}>
          <div style={{ marginBottom: 10, lineHeight: 1.6 }}>
            <Text type="secondary" style={{ fontSize: 14, marginRight: 6 }}>目标对象:</Text>
            <Text strong style={{ fontSize: 14 }}>{rechargeUser?.email || rechargeUser?.name}</Text>
            {rechargeUser?.id && (
              <Text type="secondary" style={{ fontSize: 13, marginLeft: 8 }}>ID: {rechargeUser.id}</Text>
            )}
          </div>
          <div
            style={{
              padding: '10px 14px',
              borderRadius: 8,
              background: isLight ? '#f5f8ff' : 'rgba(22,119,255,0.08)',
              border: `1px solid ${isLight ? '#d6e4ff' : 'rgba(22,119,255,0.25)'}`,
            }}
          >
            <Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 2 }}>当前账户余额 (user_credit)</Text>
            <Text strong style={{ color: '#1677ff', fontSize: 18, fontFamily: 'ui-monospace, monospace' }}>
              {currencySymbol}{Number(rechargeUser?.balance || 0).toFixed(6)}
            </Text>
          </div>
        </div>

        <Form form={rechargeForm} layout="vertical" initialValues={{ mode: 'add', credit_category: 'system', amount_usd: '', reason: '' }}>
          <Form.Item name="mode" label={<Text strong style={{ fontSize: 13 }}>操作类型</Text>} rules={[{ required: true }]} style={{ marginBottom: 12 }}>
            <Radio.Group style={{ width: '100%', display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: 8 }}>
              <Radio.Button value="add" style={{ textAlign: 'center', borderRadius: 6 }}>增加金额 (+)</Radio.Button>
              <Radio.Button value="subtract" style={{ textAlign: 'center', borderRadius: 6 }}>扣减金额 (-)</Radio.Button>
              <Radio.Button value="override" style={{ textAlign: 'center', borderRadius: 6 }}>订正目标值</Radio.Button>
            </Radio.Group>
          </Form.Item>

          {rechargeMode === 'add' && (
            <Form.Item
              name="credit_category"
              label={<Text strong style={{ fontSize: 13 }}>入账性质（用于流水口径统计）</Text>}
              style={{ marginBottom: 12 }}
            >
              <Radio.Group style={{ width: '100%', display: 'grid', gridTemplateColumns: 'repeat(2, 1fr)', gap: 8 }}>
                <Radio.Button value="system" style={{ textAlign: 'center', borderRadius: 6 }}>正常充值 / 账务调账</Radio.Button>
                <Radio.Button value="gift" style={{ textAlign: 'center', borderRadius: 6 }}>活动赠送 / 消费补偿</Radio.Button>
              </Radio.Group>
            </Form.Item>
          )}

          <Alert
            type="warning"
            showIcon
            title="所有调账均写入不可篡改的账本流水（Ledger）与操作审计日志，请填写清晰对账原因。"
            style={{ marginBottom: 14, borderRadius: 6 }}
          />

          <Form.Item
            name="amount_usd"
            label={<Text strong style={{ fontSize: 13 }}>{rechargeMode === 'override' ? `目标余额 (${currencySymbol})` : `调整金额 (${currencySymbol})`}</Text>}
            style={{ marginBottom: 14 }}
            rules={[
              { required: true, message: '请输入金额' },
              {
                validator: (_, value) => {
                  const num = Number(value);
                  if (!Number.isFinite(num) || num < 0) return Promise.reject(new Error('请输入合法的非负数字金额'));
                  if (rechargeMode !== 'override' && num === 0) return Promise.reject(new Error('调整金额需大于 0'));
                  if (!/^\d+(\.\d{1,6})?$/.test(String(value).trim())) {
                    return Promise.reject(new Error('最多保留六位小数'));
                  }
                  return Promise.resolve();
                },
              },
            ]}
          >
            <Input
              size="large"
              style={{ width: '100%', borderRadius: 6, fontFamily: 'ui-monospace, monospace' }}
              prefix={<span style={{ color: 'var(--ant-color-text-secondary)', marginRight: 4 }}>{currencySymbol}</span>}
              placeholder="0.000000"
            />
          </Form.Item>

          <div style={{ marginBottom: 16 }}>
            <Text type="secondary" style={{ fontSize: 12, marginBottom: 8, display: 'block' }}>
              快捷输入：
            </Text>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(4, 1fr)', gap: 8 }}>
              {QUICK_RECHARGE_AMOUNTS.map((val) => {
                const isSub = rechargeMode === 'subtract';
                return (
                  <Button
                    key={val}
                    style={{
                      borderRadius: 6,
                      height: 32,
                      width: '100%',
                      fontWeight: 500,
                      fontSize: 13,
                      color: isSub ? '#ff4d4f' : '#52c41a',
                      borderColor: isSub ? 'rgba(255, 77, 79, 0.4)' : 'rgba(82, 196, 26, 0.4)',
                      background: isSub ? 'rgba(255, 77, 79, 0.04)' : 'rgba(82, 196, 26, 0.04)',
                    }}
                    onClick={() => {
                      const cur = Number(rechargeForm.getFieldValue('amount_usd') || 0);
                      const next = rechargeMode === 'override'
                        ? val
                        : Math.round((cur + val) * 1_000_000) / 1_000_000;
                      rechargeForm.setFieldsValue({ amount_usd: String(next) });
                    }}
                  >
                    {isSub ? '-' : rechargeMode === 'override' ? '=' : '+'}{val}
                  </Button>
                );
              })}
            </div>
          </div>

          <Form.Item
            name="reason"
            label={<Text strong style={{ fontSize: 13 }}>原因备注（写入审计）</Text>}
            rules={[{ required: true, message: '请填写调账原因' }]}
            style={{ marginBottom: 0 }}
          >
            <Input.TextArea rows={2} placeholder="例如：对公转账充值 / 活动赠额 / 异常补偿" style={{ borderRadius: 6 }} />
          </Form.Item>
        </Form>
      </Modal>

      {/* Step 2: Shadcn-style Confirmation Modal (aligned with tkeapi ConfirmModalContent) */}
      <Modal
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 15, fontWeight: 600, color: textPrimary }}>
            <WalletOutlined style={{ color: textSecondary }} />
            <span>确认余额调整</span>
          </div>
        }
        open={Boolean(confirmRecharge)}
        centered
        width={440}
        footer={null}
        onCancel={() => !rechargeLoading && setConfirmRecharge(null)}
        destroyOnHidden
      >
        {confirmRecharge && (
          <div style={{ marginTop: 12 }}>
            <div
              style={{
                padding: '8px 12px',
                borderRadius: 6,
                background: cardBg,
                border: `1px solid ${cardBorder}`,
                display: 'flex',
                flexDirection: 'column',
                gap: 6,
                marginBottom: 10,
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
                <span style={{ color: textSecondary }}>目标用户</span>
                <span style={{ fontWeight: 600, color: textPrimary }}>
                  {confirmRecharge.record.email || confirmRecharge.record.name}
                  <span style={{ color: textSecondary, fontSize: 12, fontWeight: 400, marginLeft: 6 }}>
                    (UID: {confirmRecharge.record.uid || confirmRecharge.record.id})
                  </span>
                </span>
              </div>
              {confirmRecharge.reason && (
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13, borderTop: `1px solid ${cardBorder}`, paddingTop: 6 }}>
                  <span style={{ color: textSecondary }}>调整备注</span>
                  <span style={{ color: textPrimary, fontSize: 12, maxWidth: 240, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {confirmRecharge.reason}
                  </span>
                </div>
              )}
            </div>

            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                padding: '12px 14px',
                borderRadius: 6,
                background: cardBg,
                border: `1px solid ${cardBorder}`,
              }}
            >
              <div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginBottom: 4 }}>
                  <span
                    style={{
                      fontSize: 11,
                      lineHeight: '16px',
                      padding: '1px 6px',
                      borderRadius: 4,
                      fontWeight: 600,
                      background: isLight ? '#e4e4e7' : '#27272a',
                      color: textPrimary,
                    }}
                  >
                    {confirmRecharge.mode === 'subtract' ? '减少' : confirmRecharge.mode === 'override' ? '订正' : '增加'}
                  </span>
                  <span style={{ fontSize: 12, color: textSecondary }}>
                    {confirmRecharge.mode === 'add'
                      ? confirmRecharge.creditCategory === 'gift'
                        ? '活动赠送 / 消费补偿'
                        : '正常充值 / 账务调账'
                      : '账户余额'}
                  </span>
                </div>
                <div
                  style={{
                    fontSize: 22,
                    fontWeight: 700,
                    color: textPrimary,
                    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                    letterSpacing: '-0.02em',
                    lineHeight: 1.2,
                  }}
                >
                  {confirmRecharge.mode === 'subtract' ? '-' : confirmRecharge.mode === 'override' ? '=' : '+'}
                  {currencySymbol}{confirmRecharge.amountUsd}
                </div>
              </div>
              <div style={{ textAlign: 'right' }}>
                <div style={{ fontSize: 12, color: textSecondary, marginBottom: 4 }}>调整后余额</div>
                <div
                  style={{
                    fontSize: 16,
                    fontWeight: 700,
                    color: textPrimary,
                    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                    lineHeight: 1.2,
                  }}
                >
                  {currencySymbol}{Number(confirmAfterBal.toFixed(6))}
                </div>
                <div style={{ fontSize: 11, color: textSecondary, marginTop: 2 }}>
                  当前: {currencySymbol}{Number(confirmCurrentBal.toFixed(6))}
                </div>
              </div>
            </div>

            <div style={{ display: 'flex', gap: 8, marginTop: 16 }}>
              <Button
                style={{ flex: 1, height: 34, borderRadius: 6, borderColor: cardBorder, color: textPrimary, background: 'transparent', fontWeight: 500 }}
                disabled={rechargeLoading}
                onClick={() => setConfirmRecharge(null)}
              >
                取消
              </Button>
              <Button
                type="primary"
                style={{
                  flex: 1,
                  height: 34,
                  borderRadius: 6,
                  background: isLight ? '#09090b' : '#fafafa',
                  borderColor: isLight ? '#09090b' : '#fafafa',
                  color: isLight ? '#fafafa' : '#09090b',
                  fontWeight: 500,
                }}
                loading={rechargeLoading}
                onClick={() => void handleExecuteRecharge()}
              >
                确认调整
              </Button>
            </div>
          </div>
        )}
      </Modal>

      {/* Team Org Modals */}
      <Modal
        title="新建团队组织"
        open={createOrgOpen}
        confirmLoading={createOrgSubmitting}
        onCancel={() => setCreateOrgOpen(false)}
        onOk={() => void onCreateTeamOrg()}
        destroyOnHidden
      >
        <Form form={createOrgForm} layout="vertical">
          <Form.Item name="name" label="团队名称" rules={[{ required: true, message: '请输入团队名称' }]}>
            <Input maxLength={64} placeholder="如：客户支持中心 / 研发团队" />
          </Form.Item>
          <Form.Item name="owner_email" label="拥有者邮箱（可选，留空默认当前管理员）">
            <Input placeholder="owner@example.com" />
          </Form.Item>
          {isSuperAdmin && (
            <Form.Item name="group" label="计费分组">
              <Input placeholder="default" />
            </Form.Item>
          )}
          <Form.Item name="allow_join" label="允许注册用户加入该团队" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label="公开在开放团队列表/注册页展示" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label="新加入成员默认角色">
            <Select
              options={[
                { value: 'user', label: ROLE_OPTIONS_LABELS.user },
                { value: 'support', label: ROLE_OPTIONS_LABELS.support },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={`团队加入设置 - ${joinTarget?.name || ''}`}
        open={Boolean(joinTarget)}
        onCancel={() => setJoinTarget(null)}
        destroyOnHidden
        footer={
          <Space>
            <Button onClick={() => setJoinTarget(null)}>关闭</Button>
            <Button loading={joinSubmitting} onClick={() => void onSaveOrgJoin(true)}>重置加入码</Button>
            <Button type="primary" loading={joinSubmitting} onClick={() => void onSaveOrgJoin(false)}>保存</Button>
          </Space>
        }
      >
        <Form form={joinForm} layout="vertical">
          <Form.Item name="allow_join" label="允许注册用户加入该团队" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label="公开展示（注册页与控制台免输码直接加入）" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label="新加入成员默认角色">
            <Select
              options={[
                { value: 'user', label: ROLE_OPTIONS_LABELS.user },
                { value: 'support', label: ROLE_OPTIONS_LABELS.support },
              ]}
            />
          </Form.Item>
          {joinTarget?.join_code && (
            <Text copyable style={{ fontFamily: 'monospace' }}>
              当前加入码：{joinTarget.join_code}
            </Text>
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
