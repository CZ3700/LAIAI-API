import React, { useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Button, Drawer, Empty, Form, Input, Modal, Select, Space, Switch, Tabs, Tag } from 'antd';
import { DeleteOutlined, EditOutlined, MessageOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGSkill } from '../services/pg2026Api';

const parseJSONArr = (raw: string): string[] => {
  try {
    const p = JSON.parse(raw || '[]');
    return Array.isArray(p) ? p.map(String) : [];
  } catch {
    return [];
  }
};

const SkillsView: React.FC = () => {
  const { message } = App.useApp();
  const navigate = useNavigate();
  const { skills, skillCategories, refreshSkills, setHandoff } = usePlayground2026();

  const [sourceTab, setSourceTab] = useState<'all' | 'official' | 'user'>('all');
  const [catFilter, setCatFilter] = useState<string>('all');
  const [search, setSearch] = useState('');
  const [previewSkill, setPreviewSkill] = useState<PGSkill | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<PGSkill | null>(null);
  const [saving, setSaving] = useState(false);
  const [form] = Form.useForm();

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return skills.filter((s) => {
      if (sourceTab === 'official' && s.source !== 'official') return false;
      if (sourceTab === 'user' && s.source !== 'user') return false;
      if (catFilter !== 'all') {
        const applies = parseJSONArr(s.applies_to);
        if (!applies.includes(catFilter)) return false;
      }
      if (q && !s.name.toLowerCase().includes(q) && !s.description.toLowerCase().includes(q) && !s.slug.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
  }, [skills, sourceTab, catFilter, search]);

  const openCreate = () => {
    setEditing(null);
    form.setFieldsValue({
      name: '',
      description: '',
      applies_to: ['chat'],
      trigger_words: '',
      body_md: '',
    });
    setModalOpen(true);
  };

  const openEdit = (sk: PGSkill) => {
    setEditing(sk);
    form.setFieldsValue({
      name: sk.name,
      description: sk.description,
      applies_to: parseJSONArr(sk.applies_to),
      trigger_words: parseJSONArr(sk.trigger_words).join(', '),
      body_md: sk.body_md,
    });
    setModalOpen(true);
  };

  const handleSave = async () => {
    const vals = await form.validateFields();
    setSaving(true);
    try {
      const triggers = String(vals.trigger_words || '')
        .split(/[,，]/)
        .map((s) => s.trim())
        .filter(Boolean);
      const payload = {
        name: vals.name,
        description: vals.description || '',
        applies_to: vals.applies_to || ['chat'],
        trigger_words: triggers,
        body_md: vals.body_md,
      };
      if (editing) {
        await pgApi.updateSkill(editing.id, payload);
        message.success('技能已更新');
      } else {
        await pgApi.createSkill(payload);
        message.success('技能已创建');
      }
      setModalOpen(false);
      await refreshSkills();
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || e?.message || '保存失败');
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (sk: PGSkill) => {
    try {
      await pgApi.deleteSkill(sk.id);
      message.success('技能已删除');
      if (previewSkill?.id === sk.id) setPreviewSkill(null);
      await refreshSkills();
    } catch {
      message.error('删除失败');
    }
  };

  const useInChat = (sk: PGSkill) => {
    setHandoff({ skillId: sk.id });
    navigate('/playground-2026/chats');
  };

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      <div style={{ padding: '12px 18px 0', borderBottom: '1px solid var(--pg-border)' }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
          <div>
            <strong style={{ fontSize: 16 }}>Skills 技能库</strong>
            <div style={{ fontSize: 12.5, opacity: 0.68 }}>预设系统指令模板，可在多轮对话与创作流程中一键挂载</div>
          </div>
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>新建技能</Button>
        </div>

        <Tabs
          activeKey={sourceTab}
          onChange={(k) => setSourceTab(k as any)}
          style={{ marginTop: 6, marginBottom: 0 }}
          items={[
            { key: 'all', label: '全部技能' },
            { key: 'official', label: '官方技能' },
            { key: 'user', label: '我的技能' },
          ]}
        />
      </div>

      <div style={{ padding: '12px 18px', display: 'flex', flexWrap: 'wrap', gap: 8, justifyContent: 'space-between', alignItems: 'center' }}>
        <Space wrap size={6}>
          <button
            className="pg26-chip"
            style={catFilter === 'all' ? { background: 'var(--pg-pill-active)', fontWeight: 600 } : undefined}
            onClick={() => setCatFilter('all')}
          >
            全部
          </button>
          {skillCategories.map((c) => (
            <button
              key={c.id}
              className="pg26-chip"
              style={catFilter === c.id ? { background: 'var(--pg-pill-active)', fontWeight: 600 } : undefined}
              onClick={() => setCatFilter(c.id)}
            >
              {c.name}
            </button>
          ))}
        </Space>
        <Input
          size="small"
          prefix={<SearchOutlined />}
          placeholder="搜索技能..."
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          allowClear
          style={{ width: 220 }}
        />
      </div>

      <div style={{ flex: 1, overflowY: 'auto', padding: '4px 18px 24px' }}>
        {filtered.length === 0 ? (
          <Empty description="暂无匹配技能" style={{ marginTop: 80 }} />
        ) : (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(280px, 1fr))', gap: 14 }}>
            {filtered.map((sk) => {
              const applies = parseJSONArr(sk.applies_to);
              return (
                <div
                  key={sk.id}
                  onClick={() => setPreviewSkill(sk)}
                  style={{
                    padding: 16,
                    borderRadius: 14,
                    background: 'var(--pg-surface)',
                    border: '1px solid var(--pg-border)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 10,
                    cursor: 'pointer',
                  }}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 8 }}>
                    <div style={{ minWidth: 0 }}>
                      <Space size={6} wrap>
                        <strong style={{ fontSize: 15 }}>{sk.name}</strong>
                        <Tag color={sk.source === 'official' ? 'blue' : 'default'} style={{ margin: 0, fontSize: 10.5 }}>
                          {sk.source === 'official' ? '官方' : '自定义'}
                        </Tag>
                      </Space>
                    </div>
                    {sk.source === 'user' && (
                      <div onClick={(e) => e.stopPropagation()}>
                        <Switch
                          size="small"
                          checked={sk.enabled === 1}
                          onChange={async (checked) => {
                            await pgApi.updateSkill(sk.id, { enabled: checked ? 1 : 0 });
                            await refreshSkills();
                          }}
                        />
                      </div>
                    )}
                  </div>
                  <div style={{ fontSize: 13, opacity: 0.78, lineHeight: 1.5, minHeight: 38 }}>
                    {sk.description || '点击查看系统指令详情'}
                  </div>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 6, marginTop: 'auto' }}>
                    <Space size={4} wrap>
                      {applies.map((a) => (
                        <Tag key={a} style={{ margin: 0, fontSize: 11 }}>{a}</Tag>
                      ))}
                    </Space>
                    <Space size={4} onClick={(e) => e.stopPropagation()}>
                      <Button size="small" type="link" icon={<MessageOutlined />} onClick={() => useInChat(sk)}>
                        使用
                      </Button>
                      {sk.source === 'user' && (
                        <>
                          <Button size="small" type="text" icon={<EditOutlined />} onClick={() => openEdit(sk)} />
                          <Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={() => void handleDelete(sk)} />
                        </>
                      )}
                    </Space>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      <Drawer
        title={previewSkill?.name || '技能详情'}
        open={Boolean(previewSkill)}
        onClose={() => setPreviewSkill(null)}
        styles={{ wrapper: { width: 480 } }}
        extra={
          previewSkill && (
            <Button type="primary" size="small" icon={<MessageOutlined />} onClick={() => useInChat(previewSkill)}>
              在对话中使用
            </Button>
          )
        }
      >
        {previewSkill && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <Space wrap size={6}>
              <Tag color={previewSkill.source === 'official' ? 'blue' : 'default'}>
                {previewSkill.source === 'official' ? '官方技能' : '自定义技能'}
              </Tag>
              {parseJSONArr(previewSkill.applies_to).map((a) => <Tag key={a}>{a}</Tag>)}
            </Space>
            {previewSkill.description && <div style={{ fontSize: 13.5, opacity: 0.8 }}>{previewSkill.description}</div>}
            <div>
              <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.65, marginBottom: 6 }}>系统指令正文 (Markdown)</div>
              <pre style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontSize: 12.5, padding: 12, borderRadius: 10, background: 'rgba(128,128,128,0.1)', lineHeight: 1.6 }}>
                {previewSkill.body_md}
              </pre>
            </div>
          </div>
        )}
      </Drawer>

      <Modal
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        title={editing ? '编辑技能' : '新建技能'}
        onOk={() => void handleSave()}
        confirmLoading={saving}
        width={620}
      >
        <Form form={form} layout="vertical">
          <Form.Item name="name" label="技能名称" rules={[{ required: true, message: '请输入技能名称' }]}>
            <Input placeholder="例如：短视频脚本专家" />
          </Form.Item>
          <Form.Item name="description" label="简短描述">
            <Input placeholder="一句话说明这个技能的用途" />
          </Form.Item>
          <Form.Item name="applies_to" label="适用模块">
            <Select
              mode="multiple"
              options={skillCategories.map((c) => ({ label: c.name, value: c.id }))}
            />
          </Form.Item>
          <Form.Item name="trigger_words" label="触发词（逗号分隔，可选）">
            <Input placeholder="例如：脚本, 分镜, 广告" />
          </Form.Item>
          <Form.Item name="body_md" label="系统指令正文 (Markdown)" rules={[{ required: true, message: '请输入系统指令正文' }]}>
            <Input.TextArea rows={7} placeholder="定义助手角色、输出格式与约束规则..." />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
};

export default SkillsView;
