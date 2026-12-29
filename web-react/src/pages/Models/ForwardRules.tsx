import { isTextModelType, localizeClassificationName } from '../../utils/language';
import React, { useState, useEffect, useRef } from 'react';
import { Card, Table, Button, Space, Form, Input, Switch, message, Popconfirm, Modal, Tag, Select, Alert, Popover, Grid, Typography, Tooltip, Radio, InputNumber } from 'antd';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import { listPagination, useListPager } from '../../components/ListPagination';
import { SearchOutlined, PlusOutlined, EditOutlined, DeleteOutlined, CodeOutlined, QuestionCircleOutlined, CopyOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useParams } from 'react-router-dom';
import request from '../../utils/request';
import { fetchActivePlugins } from '../../utils/activePlugins';
import useSettingsStore from '../../store/settings';
import { parseForwardConfig } from './modelEditor';
import { applyProtocol, forwardPayload, nextRuleName, routingIssue } from './forwardConfig';
import { cascadeIssue } from './cascadeConfig';
import ForwardFields, { ForwardHelp } from './ForwardFields';
import './forwardRules.css';
import { forwardRulesEditPath, forwardRulesListPath, forwardRulesNewPath } from './modelPaths';

const { TextArea } = Input;
const { Text } = Typography;
const { useBreakpoint } = Grid;

const PRESET_CATEGORIES = ['视频', '图片', '聊天', '音频', '封装', '排序', '向量'] as const;
const categoryKey = (name: string) => isTextModelType(name) ? '聊天' : name;

const extractTargetType = (configJson?: string): string => {
  try {
    const parsed = JSON.parse(configJson || '{}');
    return String(parsed?.target_type || '').trim();
  } catch {
    return '';
  }
};

const AUDIO_PROTOCOL_PRESETS = [
  {
    key: 'volcengine_ark_audio',
    label: 'Seed-Audio 1.5',
    rule_type: 'volcengine',
    config: {
      target_type: 'volcengine_ark_audio',
      auth_type: 'bearer',
      path_rewrites: [
        { old: '/v1/audio/speech', new: '/api/v3/contents/generations' },
        { old: '/api/v3/contents/generations', new: '/api/v3/contents/generations' },
      ],
      path_passthrough: ['/api/v3/contents/generations'],
    },
  },
  {
    key: 'volcengine_audio_gen',
    label: 'Volcengine Audio 1.0',
    rule_type: 'volcengine',
    config: {
      target_type: 'volcengine_audio_gen',
      auth_type: 'volcengine_tts',
      path_rewrites: [{ old: '/v1/audio/speech', new: '/api/v3/tts/create' }],
    },
  },
  {
    key: 'volcengine_tts',
    label: 'Volcengine TTS V3',
    rule_type: 'volcengine',
    config: {
      target_type: 'volcengine_tts',
      auth_type: 'volcengine_tts',
      path_rewrites: [
        { old: '/v1/audio/speech', new: '/api/v3/tts/unidirectional/sse' },
        { old: '/api/v3/tts/unidirectional/sse', new: '/api/v3/tts/unidirectional/sse' },
        { old: '/api/v3/tts/unidirectional', new: '/api/v3/tts/unidirectional' },
      ],
    },
  },
  {
    key: 'openai_audio',
    label: 'OpenAI Audio',
    rule_type: 'openai',
    config: {
      path_rewrite: { old: '/v1/audio/speech', new: '/v1/audio/speech' },
    },
  },
] as const;

interface ForwardRule {
  id: number;
  name: string;
  rule_type: string;
  category: string;
  config_json: string;
  description?: string;
  eid?: string;
  is_active: number;
  is_system?: number;
  sort_order: number;
  created_at: string;
}

const ForwardRules: React.FC = () => {
  const { t, i18n } = useTranslation();
  const label = (key: string) => t('models.forward_' + key);
  const [saving, setSaving] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [saveError, setSaveError] = useState('');
  const requestSeq = useRef(0);
  const categoryLabel = (name?: string) => localizeClassificationName({ name: name || 'chat' }, i18n.language, t);
  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || 'admin';
  const navigate = useNavigate();
  const location = useLocation();
  const { id: routeParamId } = useParams<{ id?: string }>();
  const normalizedPath = location.pathname.replace(/\/$/, '');
  const isNewRoute = /\/forward-rules\/new$/.test(normalizedPath);
  const isEditRoute = /\/forward-rules\/edit\/[^/]+$/.test(normalizedPath);
  const routeEditId = isEditRoute ? routeParamId : undefined;
  const isEditorOpen = isNewRoute || isEditRoute;
  const [items, setItems] = useState<ForwardRule[]>([]);
  const [loading, setLoading] = useState(true);
  const [copyingId, setCopyingId] = useState<number | null>(null);
  const [isConfigModalVisible, setIsConfigModalVisible] = useState(false);
  const [editingItem, setEditingItem] = useState<ForwardRule | null>(null);
  const [currentConfig, setCurrentConfig] = useState<string>('');
  const [searchQuery, setSearchQuery] = useState('');
  const [categoryFilter, setCategoryFilter] = useState('all');
  const [ruleTypeFilter, setRuleTypeFilter] = useState('all');
  const { page: currentPage, pageSize, setPage: setCurrentPage, onChange } = useListPager();
  // 动态获取的模型分类类型列表（从 model_types 接口获取，保持与后台一致）
  const [modelTypes, setModelTypes] = useState<{ id: number; name: string }[]>([]);
  const [hasVolcEnhance, setHasVolcEnhance] = useState(false);
  const [enhancePluginsReady, setEnhancePluginsReady] = useState(false);
  const [form] = Form.useForm();
  const category = Form.useWatch('category', form);
  const catVal = Array.isArray(category) ? category[0] : category;
  const isVideoCategory = /视频|^videos?$/i.test(catVal);
  const isImageCategory = /图片|图像|^images?$/i.test(catVal);
  const isAudioCategory = /音频|语音|^(audio|speech|tts)$/i.test(catVal);
  const mobile = !useBreakpoint().md;
  const newFormReadyRef = useRef(false);
  const hydratedEditIdRef = useRef<string | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [searchQuery, categoryFilter, ruleTypeFilter]);

  const uniqueCategories = Array.from(new Set([
    ...PRESET_CATEGORIES,
    ...modelTypes.map(t => categoryKey(t.name)),
    ...items.map(i => categoryKey(i.category)),
  ]))
    .filter(name => Boolean(name && (hasVolcEnhance || name !== '封装' || items.some(row => row.category === name))))
    .sort((a, b) => {
      const ia = PRESET_CATEGORIES.indexOf(a as any);
      const ib = PRESET_CATEGORIES.indexOf(b as any);
      return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib) || a.localeCompare(b);
    });
  const uniqueTypes = Array.from(new Set(items.map(i => i.rule_type).filter(Boolean)));

  const filteredItems = items.filter(item => {
    let matchQuery = true;
    if (searchQuery) {
      const lowerQuery = searchQuery.toLowerCase();
      matchQuery = Boolean(
        (item.name && item.name.toLowerCase().includes(lowerQuery)) ||
        (item.eid && String(item.eid).toLowerCase().includes(lowerQuery)) ||
        (item.config_json && item.config_json.toLowerCase().includes(lowerQuery)) ||
        (item.description && item.description.toLowerCase().includes(lowerQuery))
      );
    }
    const matchCategory = categoryFilter === 'all' || categoryKey(item.category) === categoryFilter;
    const matchType = ruleTypeFilter === 'all' || item.rule_type === ruleTypeFilter;
    return matchQuery && matchCategory && matchType;
  });

  const fetchItems = async () => {
    const seq = ++requestSeq.current;
    setLoading(true);
    setLoadFailed(false);
    try {
      const rows = await request.get<ForwardRule[], ForwardRule[]>('/forward-rules');
      if (!Array.isArray(rows)) throw new Error('Invalid forwarding rules');
      if (seq === requestSeq.current) setItems(rows);
    } catch {
      if (seq === requestSeq.current) setLoadFailed(true);
    } finally {
      if (seq === requestSeq.current) setLoading(false);
    }
  };

  useEffect(() => {
    void fetchItems();
    // 动态加载模型分类类型（用于新增/编辑弹窗的分类选择）
    (request.get('/model-types') as any).then((types: any[]) => {
      setModelTypes(types.filter((t: any) => t.is_active === 1));
    }).catch(() => { });
    fetchActivePlugins().then((res) => {
      const active = res?.active_plugins || [];
      setHasVolcEnhance(active.some((p: any) => p.name === 'volcengine_enhance'));
    }).catch(() => {}).finally(() => setEnhancePluginsReady(true));
  }, []);

  const handleAdd = () => {
    navigate(forwardRulesNewPath(adminPath));
  };

  const initNewForwardForm = () => {
    setEditingItem(null);
    form.resetFields();
    form.setFieldsValue({ category: '视频', is_active: true, config_json: '{}', sort_order: 0 });
    setSaveError('');
  };

  const hydrateForwardEditor = (item: ForwardRule) => {
    setEditingItem(item);
    form.resetFields();
    form.setFieldsValue({ ...item, category: item.category || '视频', is_active: item.is_active === 1,
      config_json: item.config_json?.trim() || '{}' });
    setSaveError('');
  };

  const applyAudioPreset = (preset: typeof AUDIO_PROTOCOL_PRESETS[number]) => {
    const draft = parseForwardConfig(form.getFieldValue('config_json'));
    if (!draft) {
      void form.validateFields(['config_json']).catch(() => form.scrollToField('config_json', { focus: true }));
      return;
    }
    form.setFieldsValue({
      rule_type: preset.rule_type,
      config_json: JSON.stringify(applyProtocol(draft, preset.config), null, 2),
    });
    setSaveError('');
  };

  const handleEdit = (item: ForwardRule) => {
    navigate(forwardRulesEditPath(adminPath, item.id));
  };

  const handleCloseEditor = () => {
    navigate(forwardRulesListPath(adminPath));
  };

  useEffect(() => {
    if (!isNewRoute) {
      newFormReadyRef.current = false;
      return;
    }
    if (newFormReadyRef.current) return;
    newFormReadyRef.current = true;
    initNewForwardForm();
  }, [isNewRoute]);

  useEffect(() => {
    if (!routeEditId) {
      hydratedEditIdRef.current = null;
      return;
    }
    if (loading || loadFailed || !enhancePluginsReady) return;
    if (hydratedEditIdRef.current === routeEditId) return;
    const target = items.find((item) => String(item.id) === String(routeEditId));
    if (target) {
      hydratedEditIdRef.current = routeEditId;
      hydrateForwardEditor(target);
    } else if (hydratedEditIdRef.current !== `missing:${routeEditId}`) {
      hydratedEditIdRef.current = `missing:${routeEditId}`;
      message.error(label('missing'));
      handleCloseEditor();
    }
  }, [routeEditId, items, loading, loadFailed, enhancePluginsReady]);

  const handleDelete = async (id: number) => {
    try {
      await request.delete(`/forward-rules/${id}`);
      message.success(t('common.success'));
      void fetchItems();
    } catch {
      // The request handler displays the reason, including active bindings.
    }
  };

  const handleCopy = async (record: ForwardRule) => {
    if (copyingId !== null) return;
    try {
      setCopyingId(record.id);
      const newName = nextRuleName(record.name, items.map(item => item.name), label('suffix'));
      await request.post('/forward-rules', {
        name: newName,
        rule_type: record.rule_type,
        category: record.category,
        description: record.description,
        config_json: record.config_json,
        is_active: record.is_active,
        sort_order: record.sort_order,
      });
      message.success(t('common.copy_success', '复制成功'));
      fetchItems();
    } catch (e) {
      message.error(t('common.action_failed'));
    } finally {
      setCopyingId(null);
    }
  };

  const handleSave = async (values: any) => {
    if (saving || (isEditRoute && hydratedEditIdRef.current !== routeEditId)) return;
    const configObj = parseForwardConfig(values.config_json);
    if (!configObj) {
      form.setFields([{ name: 'config_json', errors: [label('invalid')] }]);
      form.scrollToField('config_json', { focus: true });
      return;
    }
    setSaving(true);
    setSaveError('');
    try {
      const payload = forwardPayload(values, configObj);

      if (editingItem) {
        await request.put(`/forward-rules/${editingItem.id}`, payload);
      } else {
        await request.post('/forward-rules', payload);
      }
      message.success(t('common.success'));
      handleCloseEditor();
      void fetchItems();
    } catch {
      setSaveError(t('common.action_failed'));
    } finally {
      setSaving(false);
    }
  };

  const viewConfigJson = (jsonStr: string) => {
    try {
      const formatted = JSON.stringify(JSON.parse(jsonStr), null, 2);
      setCurrentConfig(formatted);
    } catch (e) {
      setCurrentConfig(jsonStr);
    }
    setIsConfigModalVisible(true);
  };

  const columns = [
    {
      title: 'EID',
      dataIndex: 'eid',
      key: 'eid',
      width: 120,
      render: (text: string) => <Tag color="blue">{text || '-'}</Tag>
    },
    {
      title: label('name'),
      dataIndex: 'name',
      key: 'name',
      width: 200,
      render: (text: string) => <Text strong>{text}</Text>
    },
    {
      title: label('source'),
      dataIndex: 'is_system',
      key: 'is_system',
      width: 100,
      render: (is_system: number) => is_system === 1 ? <Tag color="blue">{label('preset')}</Tag> : <Tag color="default">{label('custom')}</Tag>
    },
    {
      title: label('mode'),
      dataIndex: 'rule_type',
      key: 'rule_type',
      width: 210,
      render: (text: string, record: ForwardRule) => {
        const targetType = extractTargetType(record.config_json);
        return (
          <Space size={[4, 4]} wrap>
            <Tag color="purple" style={{ margin: 0 }}>{text}</Tag>
            {targetType && targetType !== text && (
              <Tag color="cyan" style={{ margin: 0, fontFamily: 'monospace', fontSize: 11 }}>{targetType}</Tag>
            )}
          </Space>
        );
      }
    },
    {
      title: t('models.category_label'),
      dataIndex: 'category',
      key: 'category',
      width: 100,
      render: (text: string) => {
        const colorMap: Record<string, string> = {
          '聊天': 'blue', '图片': 'magenta', '视频': 'volcano',
          '语音': 'green', '音频': 'green', '向量': 'geekblue', '排序': 'gold',
        };
        return <Tag color={colorMap[text] || 'cyan'}>{categoryLabel(text)}</Tag>;
      }
    },
    {
      title: label('description'),
      dataIndex: 'description',
      key: 'description',
      ellipsis: true,
    },
    {
      title: t('models.sort_order'),
      dataIndex: 'sort_order',
      key: 'sort_order',
      width: 90,
      sorter: (a: ForwardRule, b: ForwardRule) => (a.sort_order || 0) - (b.sort_order || 0),
      render: (text: number) => <Text>{text || 0}</Text>
    },
    {
      title: label('config'),
      key: 'config',
      render: (_: any, record: ForwardRule) => (
        <Button size="small" type="dashed" icon={<CodeOutlined />} onClick={() => viewConfigJson(record.config_json)}>
          {t('common.view')} JSON
        </Button>
      ),
      width: 150,
    },
    {
      title: t('common.status'),
      dataIndex: 'is_active',
      key: 'is_active',
      render: (active: number) => {
        const isActive = active === 1;
        return (
          <span style={{
            display: 'inline-flex', alignItems: 'center', gap: 4,
            padding: '2px 6px', borderRadius: 4, fontSize: 12,
            background: isActive ? 'rgba(128,128,128,0.06)' : 'transparent',
            color: isActive ? 'var(--ui-success)' : 'var(--ui-muted)',
            border: isActive ? '1px solid rgba(128,128,128,0.15)' : '1px dashed rgba(128,128,128,0.3)'
          }}>
            <span style={{ width: 6, height: 6, borderRadius: '50%', background: isActive ? 'var(--ui-success)' : 'transparent', border: isActive ? 'none' : '1px solid #8c8c8c' }} />
            {isActive ? t('common.active') : t('common.disabled')}
          </span>
        );
      },
      width: 100,
    },
    {
      title: t('common.actions'),
      key: 'actions',
      render: (_: any, record: ForwardRule) => (
        <Space>
          <Button aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} size="small" />
          <Tooltip title={t('common.copy', '复制规则')}>
            <Button
              aria-label={t('common.copy')} icon={<CopyOutlined />}
              onClick={() => handleCopy(record)}
              size="small"
              loading={copyingId === record.id}
            />
          </Tooltip>
          {record.is_system === 1 ? (
            <Tooltip title={label('fixed')}>
              <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} disabled size="small" />
            </Tooltip>
          ) : (
            <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
              <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} danger size="small" />
            </Popconfirm>
          )}
        </Space>
      ),
      width: 136,
    },
  ];

  const maxPage = Math.max(1, Math.ceil(filteredItems.length / pageSize));
  useEffect(() => {
    if (!loading && enhancePluginsReady && currentPage > maxPage) setCurrentPage(maxPage);
  }, [currentPage, maxPage, loading, enhancePluginsReady, setCurrentPage]);

  const paginationConfig = listPagination({
    current: currentPage,
    pageSize,
    onChange,
  });

  return (
    <>
      <Card className="forward-list" variant="borderless">
        <div className="forward-toolbar">
          <div className="forward-heading">
            <Typography.Title level={4}>{label('title')}</Typography.Title>
            <Popover
              content={<ForwardHelp />}
              title={label('help')}
              trigger={['click']}
              placement="bottomLeft"
              styles={{ content: { maxWidth: 'min(520px, 84vw)', maxHeight: '70dvh', overflow: 'auto' } }}
            >
              <Button type="text" aria-label={label('help')} icon={<QuestionCircleOutlined />} />
            </Popover>
          </div>
          <Button type="primary" icon={<PlusOutlined />} onClick={handleAdd}>
            {mobile ? t('common.add') : label('new')}
          </Button>
        </div>
        <div className="forward-filters">
          <Input
            aria-label={t('models.search_name_or_eid')}
            placeholder={t('models.search_name_or_eid')}
            prefix={<SearchOutlined />}
            allowClear value={searchQuery}
            onChange={e => setSearchQuery(e.target.value)}
          />
          <Select
            aria-label={t('models.category_label')}
            value={categoryFilter} onChange={setCategoryFilter}
            options={[{ value: 'all', label: label('allCategories') },
              ...uniqueCategories.map(key => ({ value: key, label: categoryLabel(key) }))]}
          />
          <Select
            aria-label={label('mode')}
            value={ruleTypeFilter} onChange={setRuleTypeFilter}
            options={[{ value: 'all', label: label('allModes') },
              ...uniqueTypes.map(value => ({ value, label: value }))]}
          />
        </div>
        {loadFailed ? (
          <Alert type="error" message={t('common.action_failed')}
            action={<Button onClick={fetchItems}>{t('common.try_again')}</Button>} />
        ) : mobile ? (
          <MobileCardList
            paginationMode="local"
            dataSource={filteredItems}
            loading={loading}
            rowKey="id"
            pagination={paginationConfig}
            renderCard={(record: any) => {
              const mobileColorMap: Record<string, string> = {
                '聊天': 'blue', '图片': 'magenta', '视频': 'volcano',
                '语音': 'green', '音频': 'green', '向量': 'geekblue', '排序': 'gold',
              };
              const categoryColor = mobileColorMap[record.category] || 'cyan';
              return (
                <MobileCard
                  title={<Space><Text strong>{record.name}</Text></Space>}
                  extra={(() => {
                    const isActive = record.is_active === 1;
                    return (
                      <span style={{
                        display: 'inline-flex', alignItems: 'center', gap: 4,
                        padding: '2px 6px', borderRadius: 4, fontSize: 12,
                        background: isActive ? 'rgba(128,128,128,0.06)' : 'transparent',
                        color: isActive ? 'var(--ui-success)' : 'var(--ui-muted)',
                        border: isActive ? '1px solid rgba(128,128,128,0.15)' : '1px dashed rgba(128,128,128,0.3)'
                      }}>
                        <span style={{ width: 6, height: 6, borderRadius: '50%', background: isActive ? 'var(--ui-success)' : 'transparent', border: isActive ? 'none' : '1px solid #8c8c8c' }} />
                        {isActive ? t('common.active') : t('common.disabled')}
                      </span>
                    );
                  })()}
                >
                  <CardRow label={'EID'}><Tag color="blue">{record.eid || '-'}</Tag></CardRow>
                  <CardRow label={label('source')}>{record.is_system === 1 ? <Tag color="blue">{label('preset')}</Tag> : <Tag color="default">{label('custom')}</Tag>}</CardRow>
                  <CardRow label={label('mode')}>
                    <Space size={[4, 4]} wrap>
                      <Tag color="purple" style={{ margin: 0 }}>{record.rule_type}</Tag>
                      {(() => {
                        const tt = extractTargetType(record.config_json);
                        return tt && tt !== record.rule_type
                          ? <Tag color="cyan" style={{ margin: 0, fontFamily: 'monospace', fontSize: 11 }}>{tt}</Tag>
                          : null;
                      })()}
                    </Space>
                  </CardRow>
                  <CardRow label={t('models.category_label')}><Tag color={categoryColor}>{categoryLabel(record.category)}</Tag></CardRow>
                  <CardRow label={t('models.sort_order')}><Text>{record.sort_order || 0}</Text></CardRow>
                  {record.description && <CardRow label={label('description')}><Text type="secondary" style={{ fontSize: 12 }}>{record.description}</Text></CardRow>}
                  <CardActions>
                    <Button size="small" type="dashed" icon={<CodeOutlined />} onClick={() => viewConfigJson(record.config_json)}>JSON</Button>
                    <Button size="small" aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
                    <Tooltip title={t('common.copy', '复制规则')}>
                      <Button
                        size="small"
                        aria-label={t('common.copy')} icon={<CopyOutlined />}
                        onClick={() => handleCopy(record)}
                        loading={copyingId === record.id}
                      />
                    </Tooltip>
                    {record.is_system === 1 ? (
                      <Tooltip title={label('fixed')}>
                        <Button size="small" aria-label={t('common.delete')} icon={<DeleteOutlined />} disabled />
                      </Tooltip>
                    ) : (
                      <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
                        <Button size="small" aria-label={t('common.delete')} icon={<DeleteOutlined />} danger />
                      </Popconfirm>
                    )}
                  </CardActions>
                </MobileCard>
              );
            }}
          />
        ) : (
          <Table
            dataSource={filteredItems}
            columns={columns}
            rowKey="id"
            loading={loading}
            pagination={paginationConfig}
            size="middle"
            scroll={{ x: 1300 }}
          />
        )}
      </Card>

      <Modal
        title={editingItem ? label('edit') : label('new')}
        open={isEditorOpen && (!isEditRoute || (!loadFailed && !!editingItem && String(editingItem.id) === routeEditId))}
        onCancel={() => { if (!saving) handleCloseEditor(); }}
        onOk={() => form.submit()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        confirmLoading={saving}
        cancelButtonProps={{ disabled: saving }}
        className="forward-editor"
        width={780}
        centered
        mask={{ closable: false }}
      >
        <Form form={form} layout="vertical" onFinish={handleSave}
          scrollToFirstError={{ focus: true, block: 'center' }}
          disabled={saving}
          onValuesChange={() => setSaveError('')}>
          <Form.Item name="name" label={label('name')} rules={[{ required: true, whitespace: true }]}>
            <Input autoComplete="off" />
          </Form.Item>

          <Form.Item name="rule_type" label={label('mode')} rules={[{ required: true, whitespace: true }]}>
            <Input placeholder="openai, anthropic, gemini, volcengine…" autoComplete="off" />
          </Form.Item>

          <Form.Item name="category" label={t('models.category_label')} rules={[{ required: true }]} initialValue="视频">
            <Radio.Group options={uniqueCategories.map(key => ({
              value: key === '聊天' && isTextModelType(catVal) ? catVal : key,
              label: categoryLabel(key),
            }))} />
          </Form.Item>

          <Form.Item name="description" label={label('description')}>
            <TextArea autoSize={{ minRows: 2, maxRows: 5 }} />
          </Form.Item>

          <Form.Item name="sort_order" label={t('models.sort_order')} initialValue={0} tooltip={t('models.sort_order_hint')}>
            <InputNumber min={0} precision={0} style={{ width: '100%' }} />
          </Form.Item>

            {isAudioCategory && (
              <Form.Item label={label('audio')}>
                <Space wrap size={[8, 8]}>
                  {AUDIO_PROTOCOL_PRESETS.map(preset => (
                    <Button key={preset.key} onClick={() => applyAudioPreset(preset)}>
                      {preset.label}
                    </Button>
                  ))}
                </Space>
              </Form.Item>
            )}

            <Form.Item name="config_json" validateTrigger="onBlur" rules={[{
              validator: async (_, raw) => {
                const config = parseForwardConfig(raw);
                if (!config) throw new Error(label('invalid'));
                const field = routingIssue(config) || cascadeIssue(config);
                if (field) throw new Error(t('ui_models.config_error', { field }));
              },
            }]}>
              <ForwardFields key={routeEditId || 'new'} video={isVideoCategory} image={isImageCategory}
                showCascade={hasVolcEnhance} mobile={mobile} />
            </Form.Item>

          <Form.Item name="is_active" label={t('common.status')} valuePropName="checked">
            <Switch />
          </Form.Item>
          {saveError && <Alert type="error" message={saveError} />}
        </Form>
      </Modal>

      <Modal
        title={label('config')}
        open={isConfigModalVisible}
        footer={null}
        onCancel={() => setIsConfigModalVisible(false)}
        width={650}
      >
        <pre className="forward-config">
          {currentConfig}
        </pre>
      </Modal>

    </>
  );
};

export default ForwardRules;
