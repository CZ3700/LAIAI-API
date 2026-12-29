import React, { useEffect, useRef, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Col,
  Form,
  Grid,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Statistic,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  DeleteOutlined,
  DollarOutlined,
  PlusOutlined,
  ReloadOutlined,
  SyncOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import request from '../../utils/request';
import { QueryGuard } from '../../utils/queryGuard';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import AdminSectionTabs from './AdminSectionTabs';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

const { Title, Text } = Typography;

interface ArkAccountRow {
  id: number;
  name: string;
  volc_account_id: string;
  access_key: string;
  secret_key_mask: string;
  region: string;
  remark: string;
  created_at: string;
}

interface ArkBindingRow {
  id: number;
  account_id: number;
  endpoint_id: string;
  org_id: number;
  user_uid: string;
  api_key_mask: string;
  used_quota: string | number;
  wallet_charged_quota: string | number;
  org_available_usd?: string | number;
  status: number;
  fuse_reason: string;
  remark: string;
  updated_at: string;
}

interface ArkTaskRow {
  id: number;
  account_id: number;
  endpoint_id: string;
  task_id: string;
  model: string;
  status: string;
  duration: number;
  resolution: string;
  created_time: string;
  split_amount: string | number;
  is_estimated: boolean;
  total_tokens: number;
}

const ArkMonitorPage: React.FC<{ mode?: 'admin' | 'user' }> = ({ mode = 'admin' }) => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [loading, setLoading] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [accounts, setAccounts] = useState<ArkAccountRow[]>([]);
  const [bindings, setBindings] = useState<ArkBindingRow[]>([]);
  const [tasks, setTasks] = useState<ArkTaskRow[]>([]);
  const [orgAvailableUSD, setOrgAvailableUSD] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [toggling, setToggling] = useState<number | null>(null);
  const [failed, setFailed] = useState(false);
  const query = useRef(new QueryGuard());
  const [endpointFilter, setEndpointFilter] = useState('');

  const [accountModalOpen, setAccountModalOpen] = useState(false);
  const [bindingModalOpen, setBindingModalOpen] = useState(false);
  const [accountForm] = Form.useForm();
  const [bindingForm] = Form.useForm();
  useAdminFormLanguage(accountForm, accountModalOpen);
  useAdminFormLanguage(bindingForm, bindingModalOpen);

  const loadData = async (epOverride?: string) => {
    const signal = query.current.begin();
    setLoading(true);
    try {
      if (mode === 'user') {
        const res: any = await request.get('/ark-monitor/overview', { signal });
        if (signal.aborted) return;
        if (res?.org_available_usd == null || !Number.isFinite(Number(res.org_available_usd))) {
          setFailed(true);
          setOrgAvailableUSD(null);
          return;
        }
        setFailed(false);
        setOrgAvailableUSD(String(res.org_available_usd));
        setBindings(Array.isArray(res?.bindings) ? res.bindings : []);
        setTasks(Array.isArray(res?.tasks) ? res.tasks : []);
        return;
      }
      const ep = (epOverride !== undefined ? epOverride : endpointFilter).trim();
      const [accRes, bindRes, taskRes]: any[] = await Promise.all([
        request.get('/plugins/volcengine_ark_monitor/accounts', { signal }),
        request.get('/plugins/volcengine_ark_monitor/bindings', { signal }),
        request.get('/plugins/volcengine_ark_monitor/tasks', {
          signal,
          params: ep ? { endpoint_id: ep } : undefined,
        }),
      ]);
      if (signal.aborted) return;
      setFailed(false);
      setAccounts(Array.isArray(accRes?.data) ? accRes.data : []);
      setBindings(Array.isArray(bindRes?.data) ? bindRes.data : []);
      setTasks(Array.isArray(taskRes?.data) ? taskRes.data : []);
    } catch {
      if (!signal.aborted) setFailed(true);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  };

  useEffect(() => {
    const current = query.current;
    void loadData();
    return () => current.dispose();
  }, [mode]);

  const handleSyncNow = async () => {
    setSyncing(true);
    try {
      const res: any = await request.post('/plugins/volcengine_ark_monitor/sync');
      const s = res?.summary;
      if (res?.ok !== true || !s || ![s.accounts_processed, s.tasks_upserted, s.bills_reconciled, s.endpoints_fused, s.endpoints_recovered].every(Number.isInteger)) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(
        t('ark_monitor.sync_summary', {
          accounts: s.accounts_processed ?? 0,
          tasks: s.tasks_upserted ?? 0,
          bills: s.bills_reconciled ?? 0,
          fused: s.endpoints_fused ?? 0,
          recovered: s.endpoints_recovered ?? 0,
          defaultValue: `同步完成：账号 ${s.accounts_processed ?? 0}，拉取任务 ${s.tasks_upserted ?? 0}，核销 ${s.bills_reconciled ?? 0}，熔断 ${s.endpoints_fused ?? 0}，恢复 ${s.endpoints_recovered ?? 0}`,
        }),
      );
      await loadData();
    } catch {
      // handled by interceptor
    } finally {
      setSyncing(false);
    }
  };

  const handleCheckBalance = async (id: number, name: string) => {
    try {
      const res: any = await request.post(`/plugins/volcengine_ark_monitor/accounts/${id}/balance`);
      const bal = res?.balance;
      if (!Number.isFinite(bal?.available_balance) || !Number.isFinite(bal?.cash_balance)) {
        message.error(t('ui_admin.runtime_balance_error'));
        return;
      }
      message.info(
        t('ark_monitor.balance_info', {
          name,
          available: Number(bal?.available_balance ?? 0).toFixed(2),
          cash: Number(bal?.cash_balance ?? 0).toFixed(2),
          defaultValue: `[${name}] 可用余额 ¥${Number(bal?.available_balance ?? 0).toFixed(2)}（现金 ¥${Number(bal?.cash_balance ?? 0).toFixed(2)}）`,
        }),
      );
    } catch {
      // handled by interceptor
    }
  };

  const create = async (kind: 'accounts' | 'bindings', values: Record<string, unknown>) => {
    if (saving) return;
    setSaving(true);
    try {
      const res = await request.post<unknown, { data?: { id: number } }>(`/plugins/volcengine_ark_monitor/${kind}`, values);
      if (!res?.data?.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      if (kind === 'accounts') {
        message.success(t('ark_monitor.account_saved'));
        setAccountModalOpen(false);
      } else {
        message.success(t('ark_monitor.binding_saved'));
        setBindingModalOpen(false);
      }
      await loadData();
    } catch {
      // Keep the form available. HTTP errors are displayed by the interceptor.
    } finally {
      setSaving(false);
    }
  };

  const remove = async (kind: 'accounts' | 'bindings', id: number) => {
    try {
      const res = await request.delete<unknown, { deleted?: number }>(`/plugins/volcengine_ark_monitor/${kind}/${id}`);
      if (res?.deleted !== id) {
        message.error(t('ui_admin.finance_delete_unknown'));
        return;
      }
      message.success(t(kind === 'accounts' ? 'ark_monitor.account_deleted' : 'ark_monitor.binding_deleted'));
      await loadData();
    } catch {
      // The request interceptor displays HTTP errors.
    }
  };

  const handleToggleBinding = async (row: ArkBindingRow) => {
    if (toggling !== null) return;
    const target = row.status === 1 ? 0 : 1;
    setToggling(row.id);
    try {
      const res = await request.post<unknown, { data?: ArkBindingRow }>(
        `/plugins/volcengine_ark_monitor/bindings/${row.id}/toggle`, { status: target }, { handleErrorInline: target === 1 },
      );
      if (res?.data?.id !== row.id || res.data.status !== target) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(t(target === 1 ? 'ark_monitor.binding_enabled' : 'ark_monitor.binding_disabled'));
      await loadData();
    } catch (error) {
      if (target !== 1) return;
      const response = isAxiosError(error) ? error.response : undefined;
      if (!response) {
        message.error(t('common.network_error'));
        return;
      }
      if (response.status === 401) return; // Session handling stays global.
      const detail = response.data?.error?.message || response.data?.error || response.data?.message;
      const reason = typeof detail === 'string' ? detail : '';
      if (response.status === 429) {
        message.warning(reason || t('common.rate_limit_wait'));
        return;
      }
      if (response.status === 400 && reason) {
        // v1ArkBindingsToggle returns this exact message without a stable error code.
        const source = await import('./locales/zh.json').catch(() => undefined);
        if (reason === source?.default.runtime_balance_required) {
          message.error(t('ui_admin.runtime_balance_required'));
          return;
        }
      }
      message.error(reason || t('common.request_failed'));
    } finally {
      setToggling(null);
    }
  };

  const renderBindingStatus = (row: ArkBindingRow) =>
    row.status === 1 ? (
      <Tag color="green" style={{ margin: 0 }}>{t('ark_monitor.status_running', '运行中')}</Tag>
    ) : (
      <Tag color={row.fuse_reason === 'manual' ? 'default' : 'red'} style={{ margin: 0 }}>
        {row.fuse_reason === 'manual'
          ? t('ark_monitor.status_manual_stopped', '已手动停用')
          : t('ark_monitor.status_fused', '余额熔断停用')}
      </Tag>
    );

  const bindingColumns = [
    ...(mode === 'admin' ? [{ title: 'ID', dataIndex: 'id', width: 70 }] : []),
    { title: t('ark_monitor.col_endpoint_id', '接入点 ID (Endpoint)'), dataIndex: 'endpoint_id', render: (v: string) => <Text code>{v}</Text> },
    ...(mode === 'admin'
      ? [
          { title: t('ark_monitor.col_account_id', '主账号 ID'), dataIndex: 'account_id', width: 100 },
          { title: t('ark_monitor.col_org_id', '组织 ID'), dataIndex: 'org_id', width: 90 },
          { title: 'API Key', dataIndex: 'api_key_mask', render: (v: string) => v || '-' },
        ]
      : []),
    {
      title: t('ark_monitor.col_used_quota', '累计用量 (CNY)'),
      dataIndex: 'used_quota',
      render: (v: string | number) => `¥${Number(v || 0).toFixed(4)}`,
    },
    ...(mode === 'admin'
      ? [
          {
            title: t('ark_monitor.col_wallet_anchor', '已入账锚点 (CNY)'),
            dataIndex: 'wallet_charged_quota',
            render: (v: string | number) => `¥${Number(v || 0).toFixed(4)}`,
          },
          {
            title: t('ark_monitor.col_org_available', '组织可用余额 (USD)'),
            dataIndex: 'org_available_usd',
            render: (v: string | number) => `$${Number(v || 0).toFixed(4)}`,
          },
        ]
      : []),
    {
      title: t('common.status', '状态'),
      dataIndex: 'status',
      render: (_: unknown, row: ArkBindingRow) => renderBindingStatus(row),
    },
    ...(mode === 'admin'
      ? [
          {
            title: t('common.actions', '操作'),
            width: 170,
            render: (_: any, row: ArkBindingRow) => (
              <Space>
                <Button size="small" loading={toggling === row.id} disabled={toggling !== null} onClick={() => void handleToggleBinding(row)}>
                  {row.status === 1 ? t('ark_monitor.btn_disable', '停用') : t('ark_monitor.btn_enable', '启用')}
                </Button>
                <Popconfirm
                  title={t('ark_monitor.confirm_delete_binding', '确认删除该绑定?')}
                  onConfirm={() => remove('bindings', row.id)}
                >
                  <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                </Popconfirm>
              </Space>
            ),
          },
        ]
      : []),
  ];

  const taskStatuses: Record<string, [string, string]> = {
    success: ['green', t('common.success')],
    succeeded: ['green', t('common.success')],
    failed: ['red', t('task_logs.fail')],
    running: ['blue', t('logs.status_processing')],
    queued: ['blue', t('ui_admin.runtime_queued')],
    canceled: ['default', t('ui_admin.runtime_cancelled')],
    cancelled: ['default', t('ui_admin.runtime_cancelled')],
  };
  const renderTaskStatus = (status: string) => {
    const [color, label] = Object.hasOwn(taskStatuses, status) ? taskStatuses[status] : ['blue', status];
    return <Tag color={color} title={status} style={{ margin: 0 }}>{label}</Tag>;
  };

  const taskColumns = [
    { title: t('ark_monitor.col_task_id', '方舟任务 ID'), dataIndex: 'task_id', render: (v: string) => <Text code>{v}</Text> },
    { title: t('ark_monitor.col_endpoint', '接入点'), dataIndex: 'endpoint_id' },
    { title: t('common.model', '模型'), dataIndex: 'model' },
    {
      title: t('common.status', '状态'),
      dataIndex: 'status',
      render: renderTaskStatus,
    },
    { title: t('ark_monitor.col_spec', '规格'), render: (_: any, r: ArkTaskRow) => `${r.resolution || '-'} / ${r.duration || 0}s` },
    { title: 'Token', dataIndex: 'total_tokens' },
    {
      title: t('ark_monitor.col_amount_cny', '金额 (CNY)'),
      dataIndex: 'split_amount',
      render: (v: string | number, r: ArkTaskRow) => (
        <Space size={4}>
          <span>¥{Number(v || 0).toFixed(4)}</span>
          <Tag color={r.is_estimated ? 'orange' : 'cyan'}>
            {r.is_estimated ? t('ark_monitor.tag_estimated', '估算中') : t('ark_monitor.tag_reconciled', '账单确认')}
          </Tag>
        </Space>
      ),
    },
    { title: t('ark_monitor.col_created_time', '方舟创建时间'), dataIndex: 'created_time' },
  ];

  const renderBindingCard = (row: ArkBindingRow) => (
    <MobileCard title={<Text code>{row.endpoint_id}</Text>} extra={renderBindingStatus(row)}>
      {mode === 'admin' && (
        <>
          <CardRow label={t('ui_admin.runtime_search')}>{t('ui_admin.runtime_account', { v0: row.id, v1: row.account_id, v2: row.org_id })}</CardRow>
          <CardRow label="API Key">{row.api_key_mask || '-'}</CardRow>
        </>
      )}
      <CardRow label={t('ark_monitor.col_used_quota', '累计用量 (CNY)')}>{`¥${Number(row.used_quota || 0).toFixed(4)}`}</CardRow>
      {mode === 'admin' && (
        <>
          <CardRow label={t('ark_monitor.col_wallet_anchor', '已入账锚点 (CNY)')}>{`¥${Number(row.wallet_charged_quota || 0).toFixed(4)}`}</CardRow>
          <CardRow label={t('ark_monitor.col_org_available', '组织可用余额 (USD)')}>{`$${Number(row.org_available_usd || 0).toFixed(4)}`}</CardRow>
        </>
      )}
      {mode === 'admin' && (
        <CardActions>
          <Button size="small" loading={toggling === row.id} disabled={toggling !== null} onClick={() => void handleToggleBinding(row)}>
            {row.status === 1 ? t('ark_monitor.btn_disable', '停用') : t('ark_monitor.btn_enable', '启用')}
          </Button>
          <Popconfirm
            title={t('ark_monitor.confirm_delete_binding', '确认删除该绑定?')}
            onConfirm={() => remove('bindings', row.id)}
          >
            <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
          </Popconfirm>
        </CardActions>
      )}
    </MobileCard>
  );

  const renderTaskCard = (row: ArkTaskRow) => (
    <MobileCard
      title={<Text code style={{ fontSize: 12 }}>{row.task_id}</Text>}
      extra={renderTaskStatus(row.status)}
    >
      <CardRow label={t('ark_monitor.col_endpoint', '接入点')}>{row.endpoint_id}</CardRow>
      <CardRow label={t('common.model', '模型')}>{row.model}</CardRow>
      <CardRow label={t('ark_monitor.col_spec', '规格')}>{`${row.resolution || '-'} / ${row.duration || 0}s`}</CardRow>
      <CardRow label="Token">{row.total_tokens}</CardRow>
      <CardRow label={t('ark_monitor.col_amount_cny', '金额 (CNY)')}>
        <Space size={4}>
          <span>¥{Number(row.split_amount || 0).toFixed(4)}</span>
          <Tag color={row.is_estimated ? 'orange' : 'cyan'} style={{ margin: 0 }}>
            {row.is_estimated ? t('ark_monitor.tag_estimated', '估算中') : t('ark_monitor.tag_reconciled', '账单确认')}
          </Tag>
        </Space>
      </CardRow>
      <CardRow label={t('ark_monitor.col_created_time', '方舟创建时间')}>{row.created_time}</CardRow>
    </MobileCard>
  );

  if (mode === 'user') {
    return (
      <Space className="admin-localized admin-assets admin-ops" direction="vertical" size={16} style={{ width: '100%' }}>
        {failed && <Alert type="error" showIcon title={t('ui_admin.runtime_data_error')} />}
        <Row gutter={isMobile ? [10, 10] : [16, 16]}>
          <Col xs={24} sm={8}>
            <Card>
              <Statistic title={t('ark_monitor.user_org_balance', '组织钱包可用余额 (USD)')} value={orgAvailableUSD === null ? '—' : Number(orgAvailableUSD)} precision={4} prefix={orgAvailableUSD === null ? undefined : '$'} loading={loading} />
            </Card>
          </Col>
          <Col xs={12} sm={8}>
            <Card>
              <Statistic title={t('ark_monitor.user_binding_count', '已绑定接入点数')} value={bindings.length} />
            </Card>
          </Col>
          <Col xs={12} sm={8}>
            <Card>
              <Statistic title={t('ark_monitor.user_task_count', '同步方舟任务数')} value={tasks.length} />
            </Card>
          </Col>
        </Row>
        <Card
          title={t('ark_monitor.user_bindings_title', '我的接入点绑定与熔断状态')}
          extra={
            <Button icon={<ReloadOutlined />} onClick={() => void loadData()} loading={loading}>
              {t('common.refresh', '刷新')}
            </Button>
          }
        >
          {isMobile ? (
            <MobileCardList rowKey="id" dataSource={bindings} loading={loading} pagination={false} renderCard={renderBindingCard} />
          ) : (
            <Table rowKey="id" dataSource={bindings} columns={bindingColumns} pagination={false} loading={loading} scroll={{ x: 'max-content' }} />
          )}
        </Card>
        <Card title={t('ark_monitor.user_tasks_title', '火山方舟视频任务对账明细')}>
          {isMobile ? (
            <MobileCardList rowKey="id" dataSource={tasks} loading={loading} pagination={{ pageSize: 20 }} renderCard={renderTaskCard} />
          ) : (
            <Table rowKey="id" dataSource={tasks} columns={taskColumns} loading={loading} pagination={{ pageSize: 20 }} scroll={{ x: 'max-content' }} />
          )}
        </Card>
      </Space>
    );
  }

  return (
    <Space className="admin-localized admin-assets admin-ops" direction="vertical" size={16} style={{ width: '100%' }}>
      {failed && <Alert type="error" showIcon title={t('ui_admin.runtime_data_error')} />}
      <Card>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <div>
            <Title level={4} style={{ margin: 0 }}>
              {t('ark_monitor.page_title', '火山方舟视频监控与对账熔断')}
            </Title>
            <Text type="secondary">
              {t('ark_monitor.page_desc', '管理火山方舟主账号 AK/SK、接入点 Endpoint 与组织钱包绑定、分账账单 1:1 核销及欠费自动 StopEndpoint 熔断')}
            </Text>
          </div>
          <Space wrap>
            <Button icon={<ReloadOutlined />} onClick={() => void loadData()} loading={loading}>
              {t('common.refresh', '刷新')}
            </Button>
            <Button type="primary" icon={<SyncOutlined />} loading={syncing} onClick={() => void handleSyncNow()}>
              {t('ark_monitor.sync_now', '立即同步对账')}
            </Button>
          </Space>
        </div>
      </Card>

      <Card>
        <AdminSectionTabs label={t('ark_monitor.page_title')}
          items={[
            {
              key: 'accounts',
              label: `${t('ark_monitor.tab_accounts', '主账号凭证')} (${accounts.length})`,
              children: (
                <>
                  <div style={{ marginBottom: 12 }}>
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => setAccountModalOpen(true)} block={isMobile}>
                      {t('ark_monitor.add_account', '新增主账号 AK/SK')}
                    </Button>
                  </div>
                  {isMobile ? (
                    <MobileCardList
                      rowKey="id"
                      loading={loading}
                      dataSource={accounts}
                      pagination={{ pageSize: 20 }}
                      renderCard={(row: ArkAccountRow) => (
                        <MobileCard
                          title={`${row.name} (#${row.id})`}
                          extra={<Tag style={{ margin: 0 }}>{row.region}</Tag>}
                        >
                          <CardRow label={t('ark_monitor.col_volc_account_id', '火山账号 ID')}>{row.volc_account_id || '-'}</CardRow>
                          <CardRow label="AccessKey"><span style={{ wordBreak: 'break-all' }}>{row.access_key}</span></CardRow>
                          <CardRow label="SecretKey">{row.secret_key_mask}</CardRow>
                          {row.remark && <CardRow label={t('common.remark', '备注')}>{row.remark}</CardRow>}
                          <CardActions>
                            <Button
                              size="small"
                              icon={<DollarOutlined />}
                              onClick={() => void handleCheckBalance(row.id, row.name)}
                            >
                              {t('ark_monitor.btn_balance', '余额')}
                            </Button>
                            <Popconfirm
                              title={t('ark_monitor.confirm_delete_account', '确认删除主账号及其绑定?')}
                              onConfirm={() => remove('accounts', row.id)}
                            >
                              <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                            </Popconfirm>
                          </CardActions>
                        </MobileCard>
                      )}
                    />
                  ) : (
                    <Table
                      rowKey="id"
                      loading={loading}
                      dataSource={accounts}
                      pagination={{ pageSize: 20 }}
                      scroll={{ x: 'max-content' }}
                      columns={[
                        { title: 'ID', dataIndex: 'id', width: 70 },
                        { title: t('common.name', '名称'), dataIndex: 'name' },
                        { title: t('ark_monitor.col_volc_account_id', '火山账号 ID'), dataIndex: 'volc_account_id', render: (v: string) => v || '-' },
                        { title: 'AccessKey', dataIndex: 'access_key' },
                        { title: 'SecretKey', dataIndex: 'secret_key_mask' },
                        { title: t('ark_monitor.col_region', '区域'), dataIndex: 'region' },
                        { title: t('common.remark', '备注'), dataIndex: 'remark' },
                        {
                          title: t('common.actions', '操作'),
                          width: 190,
                          render: (_: any, row: ArkAccountRow) => (
                            <Space>
                              <Button
                                size="small"
                                icon={<DollarOutlined />}
                                onClick={() => void handleCheckBalance(row.id, row.name)}
                              >
                                {t('ark_monitor.btn_balance', '余额')}
                              </Button>
                              <Popconfirm
                                title={t('ark_monitor.confirm_delete_account', '确认删除主账号及其绑定?')}
                                onConfirm={() => remove('accounts', row.id)}
                              >
                                <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                              </Popconfirm>
                            </Space>
                          ),
                        },
                      ]}
                    />
                  )}
                </>
              ),
            },
            {
              key: 'bindings',
              label: `${t('ark_monitor.tab_bindings', '接入点绑定')} (${bindings.length})`,
              children: (
                <>
                  <div style={{ marginBottom: 12 }}>
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => setBindingModalOpen(true)} block={isMobile}>
                      {t('ark_monitor.add_binding', '新增接入点绑定')}
                    </Button>
                  </div>
                  {isMobile ? (
                    <MobileCardList rowKey="id" loading={loading} dataSource={bindings} pagination={{ pageSize: 20 }} renderCard={renderBindingCard} />
                  ) : (
                    <Table rowKey="id" loading={loading} dataSource={bindings} columns={bindingColumns} pagination={{ pageSize: 20 }} scroll={{ x: 'max-content' }} />
                  )}
                </>
              ),
            },
            {
              key: 'tasks',
              label: `${t('ark_monitor.tab_tasks', '方舟视频任务')} (${tasks.length})`,
              children: (
                <>
                  <div style={{ display: 'flex', flexDirection: isMobile ? 'column' : 'row', gap: 8, marginBottom: 12 }}>
                    <Input
                      aria-label={t('ark_monitor.filter_endpoint_placeholder')}
                      placeholder={t('ark_monitor.filter_endpoint_placeholder', '按接入点 ep-xxx 过滤')}
                      value={endpointFilter}
                      onChange={(e) => {
                        const next = e.target.value;
                        setEndpointFilter(next);
                        if (!next && endpointFilter) {
                          void loadData('');
                        }
                      }}
                      onPressEnter={() => void loadData()}
                      style={{ width: isMobile ? '100%' : 240 }}
                      allowClear
                    />
                    <Button onClick={() => void loadData()} block={isMobile}>{t('common.search', '查询')}</Button>
                  </div>
                  {isMobile ? (
                    <MobileCardList rowKey="id" loading={loading} dataSource={tasks} pagination={{ pageSize: 20 }} renderCard={renderTaskCard} />
                  ) : (
                    <Table rowKey="id" loading={loading} dataSource={tasks} columns={taskColumns} pagination={{ pageSize: 20 }} scroll={{ x: 'max-content' }} />
                  )}
                </>
              ),
            },
          ]}
        />
      </Card>

      <Modal
        className="admin-dialog"
        confirmLoading={saving}
        title={t('ark_monitor.modal_add_account', '新增火山方舟主账号')}
        open={accountModalOpen}
        onOk={() => accountForm.submit()}
        onCancel={() => { if (!saving) setAccountModalOpen(false); }}
        destroyOnHidden
      >
        <Form form={accountForm} layout="vertical" disabled={saving} clearOnDestroy autoComplete="off"
          onFinish={values => create('accounts', values)} initialValues={{ region: 'cn-beijing' }}>
          <Form.Item name="name" label={t('ark_monitor.field_account_alias', '账号别名')} rules={[{ required: true, whitespace: true }]}>
            <Input placeholder={t('ark_monitor.ph_account_alias', '例如：主账号-华北')} />
          </Form.Item>
          <Form.Item name="volc_account_id" label={t('ark_monitor.field_volc_account_id', '火山官方 AccountID')}>
            <Input placeholder={t('ark_monitor.ph_volc_account_id', '可选，用于标识')} />
          </Form.Item>
          <Form.Item name="access_key" label="AccessKey (AK)" rules={[{ required: true, whitespace: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="secret_key" label="SecretKey (SK)" rules={[{ required: true, whitespace: true }]}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          <Form.Item name="region" label={t('ui_admin.runtime_region')}>
            <Select
              options={[
                { value: 'cn-beijing', label: t('ark_monitor.region_cn', 'cn-beijing (国内)') },
                { value: 'ap-southeast-1', label: t('ark_monitor.region_intl', 'ap-southeast-1 (BytePlus 国际)') },
              ]}
            />
          </Form.Item>
          <Form.Item name="remark" label={t('common.remark', '备注')}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        className="admin-dialog"
        confirmLoading={saving}
        title={t('ark_monitor.modal_add_binding', '新增 Endpoint 接入点绑定')}
        open={bindingModalOpen}
        onOk={() => bindingForm.submit()}
        onCancel={() => { if (!saving) setBindingModalOpen(false); }}
        destroyOnHidden
      >
        <Form form={bindingForm} layout="vertical" disabled={saving} clearOnDestroy autoComplete="off"
          onFinish={values => create('bindings', values)} initialValues={{ org_id: 1 }}>
          <Form.Item name="account_id" label={t('ark_monitor.field_parent_account', '所属主账号')} rules={[{ required: true }]}>
            <Select options={accounts.map((a) => ({ value: a.id, label: `${a.name} (#${a.id})` }))} />
          </Form.Item>
          <Form.Item name="endpoint_id" label={t('ark_monitor.field_endpoint_id', '接入点 Endpoint ID')} rules={[{ required: true, whitespace: true }]}>
            <Input placeholder="ep-2026xxxx-xxxx" />
          </Form.Item>
          <Form.Item name="org_id" label={t('ark_monitor.field_org_id', '关联扣费组织 ID')} rules={[{ required: true }]}>
            <InputNumber precision={0} min={1} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="api_key" label={t('ark_monitor.field_api_key', '方舟静态 Bearer API Key')} rules={[{ required: true, whitespace: true }]}>
            <Input.Password autoComplete="new-password" placeholder={t('ark_monitor.ph_api_key', '用于 ListVideos 拉取任务状态与 token 估算')} />
          </Form.Item>
          <Form.Item name="remark" label={t('common.remark', '备注')}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};

export default ArkMonitorPage;
