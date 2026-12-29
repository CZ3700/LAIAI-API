import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Form,
  Grid,
  Input,
  Modal,
  Popconfirm,
  Select,
  Space,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  ApiOutlined,
  DeleteOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { QueryGuard } from '../../utils/queryGuard';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import { normalizeAssetConfig, savedAssetConfig, type AssetConfigFields, type AssetNamespace } from './adminAssets';
import AdminSectionTabs from './AdminSectionTabs';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

const { Title, Text } = Typography;

interface UarBindingRow {
  id: number;
  rid: string;
  name: string;
  source_type: string;
  channel_config_id: number;
  asset_base_path: string;
  asset_protocol: string;
  volc_ak: string;
  volc_sk_mask: string;
  volc_project_name: string;
  volc_region: string;
  forward_rule_id: number;
  group_id: string;
  is_active: number;
  remark: string;
}

interface ChannelCfgOption {
  id: number;
  name: string;
  provider_type: string;
  base_url: string;
  yid?: string;
}

interface PluginAssetRow {
  id: number;
  org_id: number;
  asset_type: string;
  source: string;
  file_name: string;
  file_url: string;
  asset_id: string;
  meta_fingerprint: string;
  plugin_ns: string;
  created_at: string;
}

const VolcAssetPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [loading, setLoading] = useState(false);
  const [uarBindings, setUarBindings] = useState<UarBindingRow[]>([]);
  const [channelConfigs, setChannelConfigs] = useState<ChannelCfgOption[]>([]);
  const [assets, setAssets] = useState<PluginAssetRow[]>([]);
  const [sourceFilter, setSourceFilter] = useState('');

  const [assetNS, setAssetNS] = useState<AssetNamespace>('asset_manager');
  const [cfgForm] = Form.useForm<AssetConfigFields>();
  const [cfgStatus, setCfgStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [hasSecret, setHasSecret] = useState(false);
  const [cfgDirty, setCfgDirty] = useState(false);
  const [savingConfig, setSavingConfig] = useState(false);
  const [creating, setCreating] = useState(false);
  const [querying, setQuerying] = useState(false);
  const [failed, setFailed] = useState(false);
  const [modal, modalContext] = Modal.useModal();
  const configQuery = useRef(new QueryGuard());
  const listQuery = useRef(new QueryGuard());
  const [generating, setGenerating] = useState<number | null>(null);
  const [moderationOpen, setModerationOpen] = useState(false);
  const [uarForm] = Form.useForm();
  const [uarModalOpen, setUarModalOpen] = useState(false);
  const sourceTypeWatch = Form.useWatch('source_type', uarForm);

  const [modForm] = Form.useForm();
  const [modResult, setModResult] = useState<string>('');

  useAdminFormLanguage(cfgForm, cfgStatus === 'ready');
  useAdminFormLanguage(uarForm, uarModalOpen);
  useAdminFormLanguage(modForm, moderationOpen);

  // Filtering assets and refreshing bindings must not overwrite credential edits.
  const loadConfig = useCallback(async () => {
    const signal = configQuery.current.begin();
    setCfgStatus('loading');
    setHasSecret(false);
    cfgForm.resetFields();
    try {
      const data = await request.get('/assets/admin/config', { params: { ns: assetNS }, signal });
      if (signal.aborted) return;
      const loaded = normalizeAssetConfig(assetNS, data);
      if (!loaded) {
        setCfgStatus('failed');
        return;
      }
      cfgForm.setFieldsValue(loaded.fields);
      setHasSecret(loaded.hasSecret);
      setCfgDirty(false);
      setCfgStatus('ready');
    } catch {
      if (!signal.aborted) setCfgStatus('failed');
    }
  }, [assetNS, cfgForm]);

  useEffect(() => {
    const query = configQuery.current;
    void loadConfig();
    return () => query.dispose();
  }, [loadConfig]);

  const changeNamespace = (next: AssetNamespace) => {
    if (next === assetNS || savingConfig) return;
    const select = () => {
      setCfgDirty(false);
      setCfgStatus('loading');
      setAssetNS(next);
    };
    if (cfgDirty) {
      modal.confirm({ title: t('ui_admin.runtime_reset_namespace'), onOk: select });
    } else {
      select();
    }
  };

  const handleSaveAssetConfig = async (values: AssetConfigFields) => {
    if (savingConfig || cfgStatus !== 'ready') return;
    setSavingConfig(true);
    try {
      const result = await request.put<unknown, { ok: boolean; ns: string }>('/assets/admin/config', { ns: assetNS, ...values });
      const data = await request.get('/assets/admin/config', { params: { ns: assetNS } });
      const loaded = normalizeAssetConfig(assetNS, data);
      if (!loaded || !savedAssetConfig(assetNS, result, values, loaded)) {
        message.error(t('ui_admin.settings_unconfirmed'));
        return;
      }
      cfgForm.setFieldsValue(loaded.fields);
      setCfgDirty(false);
      setHasSecret(loaded.hasSecret);
      // ns is an i18next option. Pass the server's namespace as interpolation data.
      message.success(t('volc_assets.config_saved', { replace: { ns: assetNS } }));
    } catch {
      // Keep the draft on request failure. The interceptor explains the error.
    } finally {
      setSavingConfig(false);
    }
  };

  const loadAll = async () => {
    const signal = listQuery.current.begin();
    setLoading(true);
    try {
      const [uarRes, assetsRes, chCfgRes]: any[] = await Promise.all([
        request.get('/plugins/upstream_asset_relay/bindings', { signal }),
        request.get('/assets/admin/list', { signal, params: sourceFilter ? { source: sourceFilter } : undefined }),
        request.get('/channel-configs', { signal }),
      ]);
      if (signal.aborted) return;
      if ((uarRes?.data !== null && !Array.isArray(uarRes?.data)) || !Array.isArray(assetsRes?.data)) {
        setFailed(true);
        return;
      }
      setFailed(false);
      setUarBindings(uarRes.data ?? []);
      setAssets(assetsRes.data);
      const chRows = Array.isArray(chCfgRes) ? chCfgRes : Array.isArray(chCfgRes?.data) ? chCfgRes.data : [];
      setChannelConfigs(chRows);
    } catch {
      if (!signal.aborted) setFailed(true);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  };

  useEffect(() => {
    const query = listQuery.current;
    void loadAll();
    return () => query.dispose();
  }, [sourceFilter]);

  const handleCreateUarBinding = async (values: Record<string, unknown>) => {
    if (creating) return;
    setCreating(true);
    try {
      const res = await request.post<unknown, { data?: { id: number } }>('/plugins/upstream_asset_relay/bindings', values);
      if (!res?.data?.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(t('volc_assets.binding_created'));
      setUarModalOpen(false);
      await loadAll();
    } catch {
      // Preserve the form on failure. The interceptor displays HTTP errors.
    } finally {
      setCreating(false);
    }
  };

  const handleGenerateRule = async (id: number) => {
    if (generating !== null) return;
    setGenerating(id);
    try {
      const res = await request.post<unknown, { data?: { id: number; eid: string } }>(
        `/plugins/upstream_asset_relay/bindings/${id}/generate-rule`,
      );
      if (!res?.data?.id) {
        message.error(t('ui_admin.runtime_unconfirmed'));
        return;
      }
      message.success(t('volc_assets.rule_generated', { id: res.data.id, eid: res.data.eid || '—' }));
      await loadAll();
    } catch {
      // The request interceptor displays the failure.
    } finally {
      setGenerating(null);
    }
  };

  const remove = async (id: number, kind: 'binding' | 'asset') => {
    const path = kind === 'binding' ? '/plugins/upstream_asset_relay/bindings/' : '/assets/admin/';
    try {
      const res = await request.delete<unknown, { deleted?: number }>(path + id);
      if (res?.deleted !== id) {
        message.error(t('ui_admin.finance_delete_unknown'));
        return;
      }
      message.success(t(kind === 'binding' ? 'volc_assets.binding_deleted' : 'common.success'));
      await loadAll();
    } catch {
      // The request interceptor displays the failure.
    }
  };

  const handleQueryModeration = async (values: Record<string, unknown>) => {
    if (querying) return;
    setQuerying(true);
    setModResult('');
    try {
      const res = await request.post('/assets/admin/moderation-result', values);
      setModResult(JSON.stringify(res, null, 2));
    } catch {
      // The request interceptor displays the failure.
    } finally {
      setQuerying(false);
    }
  };

  return (
    <Space className="admin-localized admin-assets" direction="vertical" size={16} style={{ width: '100%' }}>
      <Card>
        {modalContext}
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <div>
            <Title level={4} style={{ margin: 0 }}>
              {t('volc_assets.page_title', '火山方舟素材转换与代理中心')}
            </Title>
            <Text type="secondary">
              {t('volc_assets.page_desc', '支持 asset_convert（主账号 AK/SK）与 upstream_asset_relay（渠道 Bearer 代理 + /v1/plugin/{rid}/assets）自动将请求媒体 URL 转为 asset://')}
            </Text>
          </div>
          <Button icon={<ReloadOutlined />} onClick={() => {
            void loadAll();
            if (!cfgDirty && !savingConfig) void loadConfig();
          }} loading={loading}>
            {t('common.refresh', '刷新')}
          </Button>
        </div>
      </Card>

      <Card>
        {failed && <Alert type="error" showIcon title={t('ui_admin.runtime_data_error')} />}
        <AdminSectionTabs label={t('volc_assets.page_title')} onChange={key => setModerationOpen(key === 'moderation')}
          items={[
            {
              key: 'uar_bindings',
              label: `${t('volc_assets.tab_bindings', '火山视频转素材ID')} (${uarBindings.length})`,
              children: (
                <>
                  <div style={{ marginBottom: 12 }}>
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => setUarModalOpen(true)} block={isMobile}>
                      {t('volc_assets.add_binding', '新增上游素材绑定')}
                    </Button>
                  </div>
                  {isMobile ? (
                    <MobileCardList
                      rowKey="id"
                      loading={loading}
                      dataSource={uarBindings}
                      pagination={{ pageSize: 20 }}
                      renderCard={(row: UarBindingRow) => (
                        <MobileCard
                          title={`${row.name} (#${row.id})`}
                          extra={
                            row.forward_rule_id > 0 ? (
                              <Tag color="green" style={{ margin: 0 }}>{t('volc_assets.rule_tag', { id: row.forward_rule_id, defaultValue: `规则 #${row.forward_rule_id}` })}</Tag>
                            ) : (
                              <Tag style={{ margin: 0 }}>{t('volc_assets.rule_not_generated', '未生成')}</Tag>
                            )
                          }
                        >
                          <CardRow label={t('volc_assets.col_rid', '代理端点')}>
                            <Text copyable code style={{ fontSize: 11 }}>{`/v1/plugin/${row.rid}/assets`}</Text>
                          </CardRow>
                          <CardRow label={t('volc_assets.col_source_mode', '来源模式')}>
                            {row.source_type === 'volc_account' ? (
                              <Tag color="blue" style={{ margin: 0 }}>{t('volc_assets.source_volc_ak', '直连官方AK')}</Tag>
                            ) : (
                              <Tag color="purple" style={{ margin: 0 }}>{t('volc_assets.source_channel_cfg', { id: row.channel_config_id, defaultValue: `渠道配置 #${row.channel_config_id}` })}</Tag>
                            )}
                          </CardRow>
                          <CardRow label={t('volc_assets.col_protocol', '协议')}>{row.asset_protocol}</CardRow>
                          <CardRow label={t('volc_assets.col_group_id', '素材组 GroupId')}>{row.group_id || t('volc_assets.auto_create', '自动创建')}</CardRow>
                          <CardActions>
                            <Button
                              size="small"
                              type="primary"
                              ghost
                              icon={<ThunderboltOutlined />}
                              loading={generating === row.id} disabled={generating !== null}
                              onClick={() => void handleGenerateRule(row.id)}
                            >
                              {t('volc_assets.btn_generate_rule', '生成规则')}
                            </Button>
                            <Popconfirm
                              title={t('volc_assets.confirm_delete_binding', '确认删除该上游绑定?')}
                              onConfirm={() => remove(row.id, 'binding')}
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
                      dataSource={uarBindings}
                      pagination={{ pageSize: 20 }}
                      scroll={{ x: 'max-content' }}
                      columns={[
                        { title: 'ID', dataIndex: 'id', width: 65 },
                        { title: t('common.name', '名称'), dataIndex: 'name' },
                        {
                          title: t('volc_assets.col_rid', '代理端点 (RID)'),
                          dataIndex: 'rid',
                          render: (v: string) => <Text copyable code>{`/v1/plugin/${v}/assets`}</Text>,
                        },
                        {
                          title: t('volc_assets.col_source_mode', '来源模式'),
                          dataIndex: 'source_type',
                          render: (v: string, r: UarBindingRow) =>
                            v === 'volc_account' ? (
                              <Tag color="blue">{t('volc_assets.source_volc_ak', '直连官方AK')}</Tag>
                            ) : (
                              <Tag color="purple">{t('volc_assets.source_channel_cfg', { id: r.channel_config_id, defaultValue: `渠道配置 #${r.channel_config_id}` })}</Tag>
                            ),
                        },
                        { title: t('volc_assets.col_protocol', '协议'), dataIndex: 'asset_protocol' },
                        { title: t('volc_assets.col_group_id', '素材组 GroupId'), dataIndex: 'group_id', render: (v: string) => v || t('volc_assets.auto_create', '自动创建') },
                        {
                          title: t('volc_assets.col_forward_rule', '生成转发规则'),
                          dataIndex: 'forward_rule_id',
                          render: (v: number) => (v > 0 ? <Tag color="green">{t('volc_assets.rule_tag', { id: v, defaultValue: `规则 #${v}` })}</Tag> : <Tag>{t('volc_assets.rule_not_generated', '未生成')}</Tag>),
                        },
                        {
                          title: t('common.actions', '操作'),
                          width: 210,
                          render: (_: any, row: UarBindingRow) => (
                            <Space>
                              <Button
                                size="small"
                                type="primary"
                                ghost
                                icon={<ThunderboltOutlined />}
                                loading={generating === row.id} disabled={generating !== null}
                                onClick={() => void handleGenerateRule(row.id)}
                              >
                                {t('volc_assets.btn_generate_rule', '生成规则')}
                              </Button>
                              <Popconfirm
                                title={t('volc_assets.confirm_delete_binding', '确认删除该上游绑定?')}
                                onConfirm={() => remove(row.id, 'binding')}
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
              key: 'asset_config',
              forceRender: true,
              label: t('volc_assets.tab_config', '系统素材审核凭证'),
              children: (
                <Space direction="vertical" size={16} style={{ width: '100%', maxWidth: 640 }}>
                  <Alert
                    type="info"
                    showIcon
                    message={t('volc_assets.config_alert', '转发规则开启 asset_convert=true 时使用此凭证调用 CreateAsset / GetAsset，支持标准国内版 (cn-beijing) 与国际版 (ap-southeast-1)。')}
                  />
                  <Space wrap style={{ width: '100%' }}>
                    <Text strong>{t('volc_assets.namespace_label', '命名空间：')}</Text>
                    <Select
                      value={assetNS}
                      aria-label={t('volc_assets.namespace_label')}
                      onChange={changeNamespace}
                      disabled={savingConfig}
                      style={{ width: 260, maxWidth: '100%' }}
                      options={[
                        { value: 'asset_manager', label: t('volc_assets.ns_cn', '国内版 (asset_manager)') },
                        { value: 'asset_manager_intl', label: t('volc_assets.ns_intl', '国际版 (asset_manager_intl)') },
                      ]}
                    />
                  </Space>
                  {cfgStatus === 'failed' && (
                    <Alert type="error" title={t('ui_admin.settings_load_failed')}
                      action={<Button onClick={() => void loadConfig()}>{t('common.refresh')}</Button>} />
                  )}
                  <Form form={cfgForm} layout="vertical" onFinish={handleSaveAssetConfig}
                    autoComplete="off" onValuesChange={() => setCfgDirty(true)}
                    disabled={cfgStatus !== 'ready' || savingConfig}>
                    <Form.Item name="volc_access_key" label="AccessKey ID" rules={[{ required: true, whitespace: true }]}>
                      <Input />
                    </Form.Item>
                    <Form.Item name="volc_secret_key" label={hasSecret ? t('volc_assets.field_secret_key') : 'SecretAccessKey'}
                      rules={[{ required: !hasSecret, whitespace: true, message: t('ui_admin.runtime_secret_required') }]}>
                      <Input.Password autoComplete="new-password" placeholder={t('volc_assets.ph_secret_key', '新建时必填，更新时留空保留原密钥')} />
                    </Form.Item>
                    <Form.Item name="volc_project_name" label={t('volc_assets.field_project_name', '方舟 ProjectName')}>
                      <Input placeholder="default" />
                    </Form.Item>
                    <Form.Item name="volc_region" label={t('volc_assets.field_region', '接入区域 Region')}>
                      <Input placeholder="cn-beijing / ap-southeast-1" />
                    </Form.Item>
                    <Form.Item name="volc_group_id" label={t('volc_assets.field_group_id', '默认素材组 GroupId（留空自动 CreateAssetGroup）')}>
                      <Input />
                    </Form.Item>
                    <Button type="primary" htmlType="submit" loading={savingConfig}>
                      {t('common.save', '保存配置')}
                    </Button>
                  </Form>
                </Space>
              ),
            },
            {
              key: 'asset_cache',
              label: `${t('volc_assets.tab_cache', '素材缓存记录')} (${assets.length})`,
              children: (
                <>
                  <div style={{ marginBottom: 12 }}>
                    <Select
                      allowClear
                      aria-label={t('volc_assets.filter_source_placeholder')}
                      placeholder={t('volc_assets.filter_source_placeholder', '按来源过滤')}
                      style={{ width: isMobile ? '100%' : 240 }}
                      value={sourceFilter || undefined}
                      onChange={(v) => setSourceFilter(v || '')}
                      options={[
                        { value: 'relay_convert', label: t('volc_assets.src_relay_convert', '网关自动转换 (relay_convert)') },
                        { value: 'upstream_relay_convert', label: t('volc_assets.src_upstream_relay', '上游中转转换 (upstream_relay_convert)') },
                        { value: 'api_proxy', label: t('volc_assets.src_api_proxy', 'API 透传创建 (api_proxy)') },
                      ]}
                    />
                  </div>
                  {isMobile ? (
                    <MobileCardList
                      rowKey="id"
                      loading={loading}
                      dataSource={assets}
                      pagination={{ pageSize: 20 }}
                      renderCard={(row: PluginAssetRow) => (
                        <MobileCard
                          title={`#${row.id} · ${row.asset_type}`}
                          extra={<Tag style={{ margin: 0 }}>{row.plugin_ns}</Tag>}
                        >
                          <CardRow label={t('volc_assets.col_org', '组织')}>{row.org_id}</CardRow>
                          <CardRow label={t('volc_assets.col_source', '来源')}>{row.source}</CardRow>
                          <CardRow label={t('volc_assets.col_asset_id', '方舟素材 ID')}>
                            <Text copyable code style={{ fontSize: 11 }}>{`asset://${row.asset_id}`}</Text>
                          </CardRow>
                          <CardRow label={t('volc_assets.col_file_url', '原媒体 URL')}>
                            <span style={{ wordBreak: 'break-all' }}>{row.file_url || '-'}</span>
                          </CardRow>
                          <CardActions>
                            <Popconfirm
                              title={t('volc_assets.confirm_delete_cache', '确认删除缓存记录?')}
                              onConfirm={() => remove(row.id, 'asset')}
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
                      dataSource={assets}
                      pagination={{ pageSize: 20 }}
                      scroll={{ x: 'max-content' }}
                      columns={[
                        { title: 'ID', dataIndex: 'id', width: 65 },
                        { title: t('volc_assets.col_org', '组织'), dataIndex: 'org_id', width: 70 },
                        { title: t('volc_assets.col_ns', '命名空间'), dataIndex: 'plugin_ns', width: 140 },
                        { title: t('volc_assets.col_source', '来源'), dataIndex: 'source', width: 170 },
                        { title: t('common.type', '类型'), dataIndex: 'asset_type', width: 80 },
                        {
                          title: t('volc_assets.col_asset_id', '方舟素材 ID'),
                          dataIndex: 'asset_id',
                          render: (v: string) => <Text copyable code>{`asset://${v}`}</Text>,
                        },
                        { title: t('volc_assets.col_file_url', '原媒体 URL'), dataIndex: 'file_url', ellipsis: true },
                        {
                          title: t('common.actions', '操作'),
                          width: 80,
                          render: (_: any, row: PluginAssetRow) => (
                            <Popconfirm
                              title={t('volc_assets.confirm_delete_cache', '确认删除缓存记录?')}
                              onConfirm={() => remove(row.id, 'asset')}
                            >
                              <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
                            </Popconfirm>
                          ),
                        },
                      ]}
                    />
                  )}
                </>
              ),
            },
            {
              key: 'moderation',
              label: t('volc_assets.tab_moderation', '风控拦截查询'),
              children: (
                <Space direction="vertical" size={16} style={{ width: '100%', maxWidth: 640 }}>
                  <Form
                    form={modForm}
                    disabled={querying}
                    onFinish={handleQueryModeration}
                    onValuesChange={() => setModResult('')}
                    layout="vertical"
                    initialValues={{ ns: 'asset_manager', type: 'asset_id' }}
                  >
                    <Form.Item name="ns" label={t('volc_assets.field_plugin_ns', '插件命名空间')}>
                      <Select
                        options={[
                          { value: 'asset_manager', label: t('volc_assets.ns_cn', '国内版 (asset_manager)') },
                          { value: 'asset_manager_intl', label: t('volc_assets.ns_intl', '国际版 (asset_manager_intl)') },
                        ]}
                      />
                    </Form.Item>
                    <Form.Item name="type" label={t('volc_assets.field_id_type', 'ID 类型')}>
                      <Select
                        options={[
                          { value: 'asset_id', label: 'asset_id' },
                          { value: 'task_id', label: 'task_id' },
                          { value: 'request_id', label: 'request_id' },
                        ]}
                      />
                    </Form.Item>
                    <Form.Item name="id" label={t('volc_assets.field_target_id', '目标 ID')} rules={[{ required: true, whitespace: true }]}>
                      <Input placeholder={t('volc_assets.ph_target_id', '输入 asset-xxxx 或 cgt-xxxx')} />
                    </Form.Item>
                    <Button type="primary" icon={<SearchOutlined />} htmlType="submit" loading={querying}>
                      {t('volc_assets.btn_query_moderation', '查询审核原因 (GetModerationResult)')}
                    </Button>
                  </Form>
                  {modResult && (
                    <pre style={{ padding: 12, borderRadius: 8, background: 'rgba(127,127,127,0.08)', overflow: 'auto' }}>
                      {modResult}
                    </pre>
                  )}
                </Space>
              ),
            },
          ]}
        />
      </Card>

      <Modal
        className="admin-dialog"
        title={t('volc_assets.modal_add_binding', '新增上游素材中转绑定')}
        open={uarModalOpen}
        confirmLoading={creating}
        onOk={() => uarForm.submit()}
        onCancel={() => { if (!creating) setUarModalOpen(false); }}
        destroyOnHidden
      >
        <Form
          form={uarForm}
          clearOnDestroy
          preserve={false}
          disabled={creating}
          onFinish={handleCreateUarBinding}
          autoComplete="off"
          layout="vertical"
          initialValues={{ source_type: 'channel', asset_protocol: 'ark_action', volc_project_name: 'default', volc_region: 'cn-beijing' }}
        >
          <Form.Item name="name" label={t('volc_assets.field_binding_name', '绑定名称')} rules={[{ required: true, whitespace: true }]}>
            <Input placeholder={t('volc_assets.ph_binding_name', '例如：火山转素材主通道')} />
          </Form.Item>
          <Form.Item name="source_type" label={t('volc_assets.field_source_mode', '凭证来源模式')}>
            <Select
              options={[
                { value: 'channel', label: t('volc_assets.opt_channel_cfg', '关联上游渠道配置 (channel_configs Bearer)') },
                { value: 'volc_account', label: t('volc_assets.opt_volc_ak', '直连火山官方账号 (AK/SK)') },
              ]}
            />
          </Form.Item>
          <Form.Item name="asset_protocol" label={t('volc_assets.field_protocol', '素材协议')}>
            <Select
              options={[
                { value: 'ark_action', label: t('volc_assets.proto_ark_action', 'ark_action (火山方舟 CreateAsset)') },
                { value: 'portrait_rest', label: 'portrait_rest (Seedance Portrait REST)' },
                { value: 'tencent_vod', label: t('volc_assets.proto_tencent_vod', 'tencent_vod (腾讯云 VOD 素材)') },
              ]}
            />
          </Form.Item>
          {sourceTypeWatch !== 'volc_account' ? (
            <>
              <Form.Item name="channel_config_id" label={t('volc_assets.field_channel_cfg', '关联上游渠道配置')} rules={[{ required: true }]}>
                <Select
                  showSearch
                  optionFilterProp="label"
                  options={channelConfigs.map((c) => ({
                    value: c.id,
                    label: `${c.yid || `Y${1000 + c.id}`} · ${c.name} (${c.provider_type})`,
                  }))}
                />
              </Form.Item>
              <Form.Item name="asset_base_path" label={t('volc_assets.field_base_path', '素材基础路径（可选）')}>
                <Input placeholder={t('volc_assets.ph_base_path', '留空直接拼接 ?Action=CreateAsset')} />
              </Form.Item>
            </>
          ) : (
            <>
              <Form.Item name="volc_ak" label="Volcengine AccessKey" rules={[{ required: true, whitespace: true }]}>
                <Input />
              </Form.Item>
              <Form.Item name="volc_sk" label="Volcengine SecretKey" rules={[{ required: true, whitespace: true }]}>
                <Input.Password autoComplete="new-password" />
              </Form.Item>
              <Form.Item name="volc_project_name" label={t('ui_admin.runtime_project')}>
                <Input />
              </Form.Item>
              <Form.Item name="volc_region" label={t('ui_admin.runtime_region')}>
                <Input />
              </Form.Item>
            </>
          )}
        </Form>
      </Modal>
    </Space>
  );
};

export default VolcAssetPage;
