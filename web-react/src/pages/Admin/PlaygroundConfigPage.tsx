import React, { useCallback, useEffect, useState } from 'react';
import {
  App,
  Button,
  Card,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tabs,
  Tag,
  Typography,
} from 'antd';
import {
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
  ReloadOutlined,
  SaveOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { pgApi, type PGErrorMapping } from '../Plugins/Playground2026/services/pg2026Api';

const { Title, Text } = Typography;

const PlaygroundConfigPage: React.FC = () => {
  const { message } = App.useApp();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);

  const [models, setModels] = useState<any[]>([]);
  const [modelOverrides, setModelOverrides] = useState<Record<string, any>>({});
  const [schemes, setSchemes] = useState<any[]>([]);
  const [navModules, setNavModules] = useState<any[]>([]);
  const [promptOpt, setPromptOpt] = useState<{ enabled: boolean; model_id: string; system_prompt: string }>({
    enabled: true,
    model_id: '',
    system_prompt: '',
  });
  const [errorMappings, setErrorMappings] = useState<PGErrorMapping[]>([]);
  const [defaultQuotaMB, setDefaultQuotaMB] = useState<number>(100);
  const [grants, setGrants] = useState<any[]>([]);

  // Scheme edit modal
  const [schemeModalOpen, setSchemeModalOpen] = useState(false);
  const [schemeForm, setSchemeForm] = useState({
    id: '',
    name: '',
    type: 'image',
    endpoint: '/v1/images/generations',
    description: '',
    paramsJson: '[]',
  });

  // Space grant modal
  const [grantModalOpen, setGrantModalOpen] = useState(false);
  const [grantQuery, setGrantQuery] = useState('');
  const [grantMB, setGrantMB] = useState<number>(500);
  const [grantRemark, setGrantRemark] = useState('');

  const [modelSearch, setModelSearch] = useState('');

  const loadConfig = useCallback(async () => {
    setLoading(true);
    try {
      const cfg = await pgApi.getAdminConfig();
      setModels(Array.isArray(cfg?.models) ? cfg.models : []);
      setModelOverrides(cfg?.model_overrides || {});
      setSchemes(Array.isArray(cfg?.schemes) ? cfg.schemes : []);
      setNavModules(Array.isArray(cfg?.user_nav_modules) ? cfg.user_nav_modules : []);
      if (cfg?.prompt_optimize) setPromptOpt(cfg.prompt_optimize);
      setErrorMappings(Array.isArray(cfg?.error_mappings) ? cfg.error_mappings : []);
      setDefaultQuotaMB(Number(cfg?.default_quota_mb) || 100);
      setGrants(Array.isArray(cfg?.space_grants) ? cfg.space_grants : []);
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || '加载创作中心配置失败');
    } finally {
      setLoading(false);
    }
  }, [message]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  const patchOverride = (mid: string, patch: Record<string, any>) => {
    setModelOverrides((prev) => ({
      ...prev,
      [mid]: { ...(prev[mid] || {}), ...patch },
    }));
    setModels((prev) => prev.map((m) => (m.mid === mid ? { ...m, ...patch } : m)));
  };

  const handleSaveSection = async (payload: Record<string, any>, label: string) => {
    setSaving(true);
    try {
      await pgApi.saveAdminConfig(payload);
      message.success(`已保存${label}`);
      await loadConfig();
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || `保存${label}失败`);
    } finally {
      setSaving(false);
    }
  };

  const handleSeedOfficial = async (reset: boolean) => {
    setSaving(true);
    try {
      const res = await pgApi.seedOfficialSchemes(reset);
      setSchemes(Array.isArray(res?.data) ? res.data : []);
      message.success(`已${reset ? '重置并' : ''}导入 ${res?.seeded_count || 17} 套官方方案种子`);
    } catch {
      message.error('导入官方方案失败');
    } finally {
      setSaving(false);
    }
  };

  const openNewScheme = () => {
    setSchemeForm({
      id: '',
      name: '',
      type: 'image',
      endpoint: '/v1/images/generations',
      description: '',
      paramsJson: '[]',
    });
    setSchemeModalOpen(true);
  };

  const openEditScheme = (sc: any) => {
    setSchemeForm({
      id: sc.id || '',
      name: sc.name || '',
      type: sc.type || 'image',
      endpoint: sc.endpoint || '/v1/images/generations',
      description: sc.description || '',
      paramsJson: JSON.stringify(sc.params || [], null, 2),
    });
    setSchemeModalOpen(true);
  };

  const handleSaveScheme = async () => {
    let params: any[] = [];
    try {
      params = JSON.parse(schemeForm.paramsJson || '[]');
      if (!Array.isArray(params)) throw new Error('params 必须为 JSON 数组');
    } catch (e: any) {
      message.error(e?.message || 'params JSON 格式错误');
      return;
    }
    try {
      const res = await pgApi.saveScheme({
        id: schemeForm.id,
        name: schemeForm.name,
        type: schemeForm.type,
        endpoint: schemeForm.endpoint,
        description: schemeForm.description,
        params,
      });
      setSchemes(Array.isArray(res?.data) ? res.data : []);
      setSchemeModalOpen(false);
      message.success('体验方案已保存');
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || '保存方案失败');
    }
  };

  const handleAddGrant = async () => {
    if (!grantQuery.trim()) {
      message.warning('请输入用户邮箱 / UID / ID');
      return;
    }
    try {
      const res = await pgApi.upsertSpaceGrant({
        user_query: grantQuery.trim(),
        quota_mb: grantMB,
        remark: grantRemark.trim(),
      });
      setGrants(Array.isArray(res?.data) ? res.data : []);
      setGrantModalOpen(false);
      setGrantQuery('');
      setGrantRemark('');
      message.success('用户空间配额已保存');
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || '保存空间配额失败');
    }
  };

  const filteredModels = models.filter((m) => {
    const q = modelSearch.trim().toLowerCase();
    if (!q) return true;
    return (
      String(m.display_name || '').toLowerCase().includes(q) ||
      String(m.model || '').toLowerCase().includes(q) ||
      String(m.mid || '').toLowerCase().includes(q)
    );
  });

  const chatModelOptions = models
    .filter((m) => {
      const sc = schemes.find((s) => s.id === m.scheme_id);
      return sc?.type === 'chat' || /chat|gpt|claude|gemini|deepseek|qwen|glm|doubao-seed-2/i.test(m.model);
    })
    .map((m) => ({ label: `${m.display_name} (${m.model})`, value: m.model }));

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <div>
          <Title level={4} style={{ margin: 0 }}>创作中心 2026 配置</Title>
          <Text type="secondary">管理创作中心展示模型、17 套官方体验方案 (Schemes)、侧栏模块开关、空间配额与提示词优化。</Text>
        </div>
        <Button icon={<ReloadOutlined />} onClick={() => void loadConfig()} loading={loading}>刷新</Button>
      </div>

      <Card variant="borderless">
        {loading ? (
          <div style={{ display: 'flex', justifyContent: 'center', padding: 60 }}><Spin /></div>
        ) : (
          <Tabs
            items={[
              {
                key: 'models',
                label: `模型配置 (${models.length})`,
                children: (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                      <Input.Search
                        placeholder="搜索模型名 / ID / MID"
                        allowClear
                        value={modelSearch}
                        onChange={(e) => setModelSearch(e.target.value)}
                        style={{ width: 260 }}
                      />
                      <Button
                        type="primary"
                        icon={<SaveOutlined />}
                        loading={saving}
                        onClick={() => void handleSaveSection({ model_overrides: modelOverrides }, '模型配置')}
                      >
                        保存模型配置
                      </Button>
                    </div>
                    <Table
                      rowKey="mid"
                      size="small"
                      dataSource={filteredModels}
                      pagination={{ pageSize: 15 }}
                      scroll={{ x: 760 }}
                      columns={[
                        {
                          title: '模型',
                          dataIndex: 'display_name',
                          render: (_, r) => (
                            <div>
                              <div style={{ fontWeight: 500 }}>{r.display_name}</div>
                              <Text type="secondary" style={{ fontSize: 12 }}>{r.model} · {r.mid}</Text>
                            </div>
                          ),
                        },
                        {
                          title: '展示',
                          width: 80,
                          render: (_, r) => (
                            <Switch
                              size="small"
                              checked={r.enabled !== false}
                              onChange={(v) => patchOverride(r.mid, { enabled: v })}
                            />
                          ),
                        },
                        {
                          title: '默认',
                          width: 72,
                          render: (_, r) => (
                            <Switch
                              size="small"
                              checked={Boolean(r.is_default)}
                              onChange={(v) => patchOverride(r.mid, { is_default: v })}
                            />
                          ),
                        },
                        {
                          title: '绑定体验方案 (Scheme)',
                          width: 240,
                          render: (_, r) => (
                            <Select
                              size="small"
                              style={{ width: '100%' }}
                              value={r.scheme_id}
                              onChange={(v) => patchOverride(r.mid, { scheme_id: v })}
                              options={schemes.map((sc) => ({ label: `${sc.name} (${sc.type})`, value: sc.id }))}
                            />
                          ),
                        },
                        {
                          title: '排序权重',
                          width: 110,
                          render: (_, r) => (
                            <InputNumber
                              size="small"
                              value={r.sort_order}
                              onChange={(v) => patchOverride(r.mid, { sort_order: Number(v) || 0 })}
                              style={{ width: '100%' }}
                            />
                          ),
                        },
                      ]}
                    />
                  </div>
                ),
              },
              {
                key: 'schemes',
                label: `体验方案 (${schemes.length})`,
                children: (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                    <Space wrap>
                      <Button type="primary" icon={<ThunderboltOutlined />} loading={saving} onClick={() => void handleSeedOfficial(false)}>
                        导入 17 套官方方案种子
                      </Button>
                      <Popconfirm title="重置会用官方默认覆盖同名方案，确认继续？" onConfirm={() => void handleSeedOfficial(true)}>
                        <Button>恢复官方默认</Button>
                      </Popconfirm>
                      <Button icon={<PlusOutlined />} onClick={openNewScheme}>新建自定义方案</Button>
                    </Space>
                    <Table
                      rowKey="id"
                      size="small"
                      dataSource={schemes}
                      pagination={{ pageSize: 15 }}
                      scroll={{ x: 760 }}
                      columns={[
                        { title: '方案 ID', dataIndex: 'id', width: 170 },
                        { title: '名称', dataIndex: 'name', width: 210 },
                        {
                          title: '类型',
                          dataIndex: 'type',
                          width: 110,
                          render: (t: string) => <Tag color="blue">{t}</Tag>,
                        },
                        { title: '中继路径', dataIndex: 'endpoint', width: 210 },
                        {
                          title: '参数数',
                          width: 80,
                          render: (_, r) => (Array.isArray(r.params) ? r.params.length : 0),
                        },
                        {
                          title: '操作',
                          width: 120,
                          render: (_, r) => (
                            <Space size={4}>
                              <Button size="small" type="text" icon={<EditOutlined />} onClick={() => openEditScheme(r)} />
                              <Popconfirm title="删除该方案？" onConfirm={async () => {
                                const res = await pgApi.deleteScheme(r.id);
                                setSchemes(Array.isArray(res?.data) ? res.data : []);
                                message.success('方案已删除');
                              }}>
                                <Button size="small" type="text" danger icon={<DeleteOutlined />} />
                              </Popconfirm>
                            </Space>
                          ),
                        },
                      ]}
                    />
                  </div>
                ),
              },
              {
                key: 'nav_quota',
                label: '导航与空间配额',
                children: (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
                    <div>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
                        <strong style={{ fontSize: 14 }}>侧栏导航模块配置</strong>
                        <Button
                          type="primary"
                          size="small"
                          icon={<SaveOutlined />}
                          loading={saving}
                          onClick={() => void handleSaveSection({ user_nav_modules: navModules, default_quota_mb: defaultQuotaMB }, '导航与配额')}
                        >
                          保存设置
                        </Button>
                      </div>
                      <Table
                        rowKey="id"
                        size="small"
                        pagination={false}
                        dataSource={navModules}
                        columns={[
                          { title: '模块标识', dataIndex: 'id', width: 150 },
                          {
                            title: '启用',
                            width: 90,
                            render: (_, r, idx) => (
                              <Switch
                                size="small"
                                checked={Boolean(r.enabled)}
                                onChange={(v) => setNavModules((prev) => prev.map((it, i) => (i === idx ? { ...it, enabled: v } : it)))}
                              />
                            ),
                          },
                          {
                            title: '简体中文显示名称',
                            render: (_, r, idx) => (
                              <Input
                                size="small"
                                value={r.title}
                                style={{ maxWidth: 260 }}
                                onChange={(e) => setNavModules((prev) => prev.map((it, i) => (i === idx ? { ...it, title: e.target.value } : it)))}
                              />
                            ),
                          },
                        ]}
                      />
                    </div>

                    <div style={{ borderTop: '1px solid rgba(128,128,128,0.18)', paddingTop: 16 }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10, marginBottom: 10 }}>
                        <Space>
                          <strong>默认存储空间上限：</strong>
                          <InputNumber min={10} max={102400} value={defaultQuotaMB} onChange={(v) => setDefaultQuotaMB(Number(v) || 100)} suffix="MB" style={{ width: 140 }} />
                        </Space>
                        <Button icon={<PlusOutlined />} onClick={() => setGrantModalOpen(true)}>新增用户配额覆盖</Button>
                      </div>
                      <Table
                        rowKey="user_id"
                        size="small"
                        dataSource={grants}
                        pagination={false}
                        locale={{ emptyText: '暂无单独配额覆盖（所有用户均使用默认上限）' }}
                        columns={[
                          { title: '用户', render: (_, r) => `${r.name || r.email || r.user_id} (${r.user_uid || r.user_id})` },
                          { title: '配额 (MB)', dataIndex: 'quota_mb', width: 120 },
                          { title: '备注', dataIndex: 'remark' },
                          {
                            title: '操作',
                            width: 80,
                            render: (_, r) => (
                              <Popconfirm title="移除该用户配额覆盖？" onConfirm={async () => {
                                await pgApi.deleteSpaceGrant(r.user_id);
                                setGrants((prev) => prev.filter((x) => x.user_id !== r.user_id));
                                message.success('已移除覆盖');
                              }}>
                                <Button size="small" type="text" danger icon={<DeleteOutlined />} />
                              </Popconfirm>
                            ),
                          },
                        ]}
                      />
                    </div>
                  </div>
                ),
              },
              {
                key: 'opt_err',
                label: '提示词优化与错误映射',
                children: (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                      <Space>
                        <strong>启用提示词优化</strong>
                        <Switch checked={promptOpt.enabled} onChange={(v) => setPromptOpt((p) => ({ ...p, enabled: v }))} />
                      </Space>
                      <Button
                        type="primary"
                        icon={<SaveOutlined />}
                        loading={saving}
                        onClick={() => void handleSaveSection({ prompt_optimize: promptOpt, error_mappings: errorMappings }, '提示词优化与错误映射')}
                      >
                        保存配置
                      </Button>
                    </div>
                    <div>
                      <div style={{ fontSize: 12.5, opacity: 0.75, marginBottom: 6 }}>默认优化文本模型（留空自动取首个可用对话模型）</div>
                      <Select
                        allowClear
                        style={{ width: 340 }}
                        placeholder="自动选择首个可用对话模型"
                        value={promptOpt.model_id || undefined}
                        onChange={(v) => setPromptOpt((p) => ({ ...p, model_id: v || '' }))}
                        options={chatModelOptions}
                      />
                    </div>
                    <div>
                      <div style={{ fontSize: 12.5, opacity: 0.75, marginBottom: 6 }}>系统提示词指令</div>
                      <Input.TextArea
                        rows={4}
                        value={promptOpt.system_prompt}
                        onChange={(e) => setPromptOpt((p) => ({ ...p, system_prompt: e.target.value }))}
                      />
                    </div>

                    <div style={{ borderTop: '1px solid rgba(128,128,128,0.18)', paddingTop: 14 }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
                        <strong>错误码友好映射</strong>
                        <Button size="small" icon={<PlusOutlined />} onClick={() => setErrorMappings((prev) => [...prev, { pattern: '', message: '' }])}>
                          新增规则
                        </Button>
                      </div>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                        {errorMappings.map((em, idx) => (
                          <div key={idx} style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                            <Input
                              size="small"
                              placeholder="匹配关键词 (如 rate_limit)"
                              value={em.pattern}
                              style={{ width: 220 }}
                              onChange={(e) => setErrorMappings((prev) => prev.map((it, i) => (i === idx ? { ...it, pattern: e.target.value } : it)))}
                            />
                            <Input
                              size="small"
                              placeholder="面向用户的中文友好提示"
                              value={em.message}
                              style={{ flex: 1, minWidth: 240 }}
                              onChange={(e) => setErrorMappings((prev) => prev.map((it, i) => (i === idx ? { ...it, message: e.target.value } : it)))}
                            />
                            <Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={() => setErrorMappings((prev) => prev.filter((_, i) => i !== idx))} />
                          </div>
                        ))}
                      </div>
                    </div>
                  </div>
                ),
              },
            ]}
          />
        )}
      </Card>

      <Modal open={schemeModalOpen} onCancel={() => setSchemeModalOpen(false)} title="编辑体验方案" onOk={() => void handleSaveScheme()} width={640}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <Input prefix={<span style={{ opacity: 0.6, fontSize: 12, marginRight: 4 }}>ID</span>} value={schemeForm.id} onChange={(e) => setSchemeForm((s) => ({ ...s, id: e.target.value }))} placeholder="例如：custom_image_v1" />
          <Input prefix={<span style={{ opacity: 0.6, fontSize: 12, marginRight: 4 }}>名称</span>} value={schemeForm.name} onChange={(e) => setSchemeForm((s) => ({ ...s, name: e.target.value }))} />
          <Select value={schemeForm.type} onChange={(v) => setSchemeForm((s) => ({ ...s, type: v }))} options={[
            { label: '图片 (image)', value: 'image' },
            { label: '视频 (video)', value: 'video' },
            { label: '视频超画质 (video_enhance)', value: 'video_enhance' },
            { label: '音频 (audio)', value: 'audio' },
            { label: '聊天 (chat)', value: 'chat' },
          ]} />
          <Input prefix={<span style={{ opacity: 0.6, fontSize: 12, marginRight: 4 }}>路径</span>} value={schemeForm.endpoint} onChange={(e) => setSchemeForm((s) => ({ ...s, endpoint: e.target.value }))} />
          <Input prefix={<span style={{ opacity: 0.6, fontSize: 12, marginRight: 4 }}>简介</span>} value={schemeForm.description} onChange={(e) => setSchemeForm((s) => ({ ...s, description: e.target.value }))} />
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>参数定义 JSON (params[])</div>
            <Input.TextArea rows={8} value={schemeForm.paramsJson} onChange={(e) => setSchemeForm((s) => ({ ...s, paramsJson: e.target.value }))} style={{ fontFamily: 'monospace', fontSize: 12 }} />
          </div>
        </div>
      </Modal>

      <Modal open={grantModalOpen} onCancel={() => setGrantModalOpen(false)} title="用户空间配额覆盖" onOk={() => void handleAddGrant()}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <Input placeholder="用户邮箱 / UID / 用户ID" value={grantQuery} onChange={(e) => setGrantQuery(e.target.value)} />
          <InputNumber min={10} max={102400} value={grantMB} onChange={(v) => setGrantMB(Number(v) || 100)} suffix="MB" style={{ width: '100%' }} />
          <Input placeholder="备注（可选）" value={grantRemark} onChange={(e) => setGrantRemark(e.target.value)} />
        </div>
      </Modal>
    </div>
  );
};

export default PlaygroundConfigPage;
