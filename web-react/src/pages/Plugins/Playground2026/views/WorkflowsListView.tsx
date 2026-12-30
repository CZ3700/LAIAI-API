import React, { useCallback, useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  App,
  Button,
  Dropdown,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Segmented,
  Space,
  Spin,
  Tag,
  Tooltip,
  type MenuProps,
} from 'antd';
import {
  ApartmentOutlined,
  CopyOutlined,
  DeleteOutlined,
  EditOutlined,
  PlusOutlined,
  PushpinFilled,
  PushpinOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import { pgApi, type PGWorkflow } from '../services/pg2026Api';
import { WORKFLOW_TEMPLATES, defaultCanvasData, type WFTemplate } from '../workflows/workflowGraph';

const WorkflowsListView: React.FC = () => {
  const navigate = useNavigate();
  const { message } = App.useApp();

  const [loading, setLoading] = useState(true);
  const [items, setItems] = useState<PGWorkflow[]>([]);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState<'all' | 'pinned'>('all');
  const [creating, setCreating] = useState(false);

  const [renameTarget, setRenameTarget] = useState<PGWorkflow | null>(null);
  const [renameVal, setRenameVal] = useState('');
  const [renameDesc, setRenameDesc] = useState('');

  const loadWorkflows = useCallback(async () => {
    setLoading(true);
    try {
      const res = await pgApi.listWorkflows({
        q: search.trim() || undefined,
        pinned: filter === 'pinned' ? 1 : undefined,
        per_page: 60,
      });
      setItems(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, [search, filter]);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      void loadWorkflows();
    }, 120);
    return () => window.clearTimeout(timer);
  }, [loadWorkflows]);

  const handleCreateBlank = async () => {
    if (creating) return;
    setCreating(true);
    try {
      const wf = await pgApi.createWorkflow({
        name: '未命名工作流',
        canvas_data: defaultCanvasData(),
      });
      navigate(`/playground-2026/workflows/${wf.id}`);
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || e?.message || '创建工作流失败');
    } finally {
      setCreating(false);
    }
  };

  const handleCreateFromTemplate = async (tpl: WFTemplate) => {
    if (creating) return;
    setCreating(true);
    try {
      const wf = await pgApi.createWorkflow({
        name: tpl.name,
        description: tpl.description,
        canvas_data: {
          nodes: tpl.nodes,
          edges: tpl.edges,
          viewport: { x: 0, y: 0, zoom: 0.9 },
        },
      });
      message.success(`已从模板「${tpl.name}」创建工作流`);
      navigate(`/playground-2026/workflows/${wf.id}`);
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || e?.message || '创建工作流失败');
    } finally {
      setCreating(false);
    }
  };

  const handleTogglePin = async (wf: PGWorkflow) => {
    try {
      await pgApi.updateWorkflow(wf.id, { is_pinned: wf.is_pinned ? 0 : 1 });
      await loadWorkflows();
    } catch {
      message.error('操作失败');
    }
  };

  const handleDuplicate = async (wf: PGWorkflow) => {
    try {
      await pgApi.duplicateWorkflow(wf.id);
      message.success('已复制工作流副本');
      await loadWorkflows();
    } catch {
      message.error('复制失败');
    }
  };

  const handleDelete = async (wf: PGWorkflow) => {
    try {
      await pgApi.deleteWorkflow(wf.id);
      message.success('已删除工作流');
      await loadWorkflows();
    } catch {
      message.error('删除失败');
    }
  };

  const handleRenameSubmit = async () => {
    if (!renameTarget) return;
    try {
      await pgApi.updateWorkflow(renameTarget.id, {
        name: renameVal.trim() || '未命名工作流',
        description: renameDesc.trim(),
      });
      setRenameTarget(null);
      message.success('已更新工作流信息');
      await loadWorkflows();
    } catch {
      message.error('更新失败');
    }
  };

  const templateMenuItems: MenuProps['items'] = WORKFLOW_TEMPLATES.map((tpl) => ({
    key: tpl.key,
    label: (
      <div>
        <div style={{ fontWeight: 600 }}>{tpl.name}</div>
        <div style={{ fontSize: 12, opacity: 0.65 }}>{tpl.description}</div>
      </div>
    ),
    onClick: () => void handleCreateFromTemplate(tpl),
  }));

  return (
    <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', padding: '20px 22px 32px' }}>
      <div style={{ maxWidth: 1280, margin: '0 auto', display: 'flex', flexDirection: 'column', gap: 20 }}>
        {/* Header Bar */}
        <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'center', gap: 12 }}>
          <div>
            <h2 style={{ margin: 0, fontSize: 20, fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
              <ApartmentOutlined style={{ color: 'var(--pg-accent)' }} />
              工作流 Workflows
            </h2>
            <div style={{ fontSize: 13, color: 'var(--pg-text-muted)', marginTop: 4 }}>
              可视化编排文本、素材、导演台、图片、视频与画质增强节点，一键运行并自动归档产出。
            </div>
          </div>

          <Space wrap size={8}>
            <Dropdown menu={{ items: templateMenuItems }} trigger={['click']}>
              <Button disabled={creating}>从模板创建</Button>
            </Dropdown>
            <Button type="primary" icon={<PlusOutlined />} loading={creating} onClick={() => void handleCreateBlank()}>
              新建空白工作流
            </Button>
          </Space>
        </div>

        {/* Starter Templates Strip */}
        <section>
          <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 10 }}>
            快速起步模板
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(260px, 1fr))', gap: 12 }}>
            {WORKFLOW_TEMPLATES.map((tpl) => (
              <div
                key={tpl.key}
                className="pg26-wf-template-card"
                onClick={() => void handleCreateFromTemplate(tpl)}
              >
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                  <strong style={{ fontSize: 14 }}>{tpl.name}</strong>
                  <Tag style={{ margin: 0, borderColor: tpl.accent, color: tpl.accent, background: 'transparent' }}>
                    {tpl.nodes.length} 节点
                  </Tag>
                </div>
                <div style={{ fontSize: 12.5, color: 'var(--pg-text-muted)', lineHeight: 1.5, marginTop: 6 }}>
                  {tpl.description}
                </div>
                <div style={{ display: 'flex', gap: 6, marginTop: 10, alignItems: 'center', fontSize: 11.5, color: 'var(--pg-text-secondary)' }}>
                  <span>{tpl.edges.length} 条连线</span>
                  <span>·</span>
                  <span style={{ color: 'var(--pg-accent)' }}>点击创建 →</span>
                </div>
              </div>
            ))}
          </div>
        </section>

        {/* Toolbar */}
        <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: 'center', gap: 10 }}>
          <Segmented
            value={filter}
            onChange={(v) => setFilter(v as 'all' | 'pinned')}
            options={[
              { label: '全部工作流', value: 'all' },
              { label: '已置顶', value: 'pinned' },
            ]}
          />
          <Input
            allowClear
            prefix={<SearchOutlined style={{ opacity: 0.5 }} />}
            placeholder="搜索工作流名称或简介..."
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            style={{ width: 240, maxWidth: '100%' }}
          />
        </div>

        {/* User Workflows Grid */}
        {loading ? (
          <div style={{ display: 'flex', justifyContent: 'center', padding: 64 }}>
            <Spin />
          </div>
        ) : items.length === 0 ? (
          <div style={{ padding: '48px 0' }}>
            <Empty
              description={
                <span>
                  {filter === 'pinned' ? '暂无已置顶工作流' : search ? '未找到匹配的工作流' : '还没有创建任何工作流'}
                  <br />
                  <span style={{ fontSize: 12.5, opacity: 0.65 }}>点击上方模板或「新建空白工作流」开始搭建你的第一条自动化流程。</span>
                </span>
              }
            >
              <Button type="primary" icon={<PlusOutlined />} onClick={() => void handleCreateBlank()}>
                新建空白工作流
              </Button>
            </Empty>
          </div>
        ) : (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(268px, 1fr))', gap: 14 }}>
            {items.map((wf) => (
              <div key={wf.id} className="pg26-wf-card" onClick={() => navigate(`/playground-2026/workflows/${wf.id}`)}>
                <div className="pg26-wf-cover">
                  {wf.cover_url ? (
                    <img src={wf.cover_url} alt={wf.name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                  ) : (
                    <svg width="100%" height="100%" viewBox="0 0 280 130" fill="none" aria-hidden="true">
                      <path d="M55 65 C 100 65, 100 40, 140 40 C 180 40, 180 65, 225 65" stroke="currentColor" strokeOpacity="0.35" strokeWidth="2" strokeDasharray="4 4" />
                      <path d="M55 65 C 100 65, 100 92, 140 92 C 180 92, 180 65, 225 65" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2" />
                      <rect x="26" y="49" width="44" height="32" rx="7" fill="currentColor" fillOpacity="0.12" stroke="currentColor" strokeOpacity="0.35" />
                      <rect x="118" y="24" width="44" height="32" rx="7" fill="#3b82f6" fillOpacity="0.22" stroke="#3b82f6" strokeOpacity="0.6" />
                      <rect x="118" y="76" width="44" height="32" rx="7" fill="#10b981" fillOpacity="0.2" stroke="#10b981" strokeOpacity="0.55" />
                      <rect x="210" y="49" width="44" height="32" rx="7" fill="#8b5cf6" fillOpacity="0.22" stroke="#8b5cf6" strokeOpacity="0.6" />
                    </svg>
                  )}
                  {wf.is_pinned === 1 && (
                    <Tag color="blue" style={{ position: 'absolute', top: 8, left: 8, margin: 0 }}>
                      <PushpinFilled /> 置顶
                    </Tag>
                  )}
                </div>

                <div style={{ padding: 12, display: 'flex', flexDirection: 'column', gap: 6, flex: 1 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 8 }}>
                    <strong style={{ fontSize: 14.5, lineHeight: 1.35, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {wf.name}
                    </strong>
                  </div>
                  <div style={{ fontSize: 12, color: 'var(--pg-text-muted)', minHeight: 18, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {wf.description || '点击打开画布继续编排'}
                  </div>

                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: 'auto', paddingTop: 6 }}>
                    <Space size={6} style={{ fontSize: 11.5, color: 'var(--pg-text-secondary)' }}>
                      <span>{wf.node_count} 节点</span>
                      <span>·</span>
                      <span>{wf.edge_count} 连线</span>
                      {wf.asset_count > 0 && (
                        <>
                          <span>·</span>
                          <span>{wf.asset_count} 产出</span>
                        </>
                      )}
                    </Space>

                    <Space size={2} onClick={(e) => e.stopPropagation()}>
                      <Tooltip title={wf.is_pinned ? '取消置顶' : '置顶'}>
                        <button className="pg26-icon-btn-sm" onClick={() => void handleTogglePin(wf)}>
                          {wf.is_pinned ? <PushpinFilled style={{ color: 'var(--pg-accent)' }} /> : <PushpinOutlined />}
                        </button>
                      </Tooltip>
                      <Tooltip title="重命名">
                        <button
                          className="pg26-icon-btn-sm"
                          onClick={() => {
                            setRenameTarget(wf);
                            setRenameVal(wf.name);
                            setRenameDesc(wf.description || '');
                          }}
                        >
                          <EditOutlined />
                        </button>
                      </Tooltip>
                      <Tooltip title="复制副本">
                        <button className="pg26-icon-btn-sm" onClick={() => void handleDuplicate(wf)}>
                          <CopyOutlined />
                        </button>
                      </Tooltip>
                      <Popconfirm
                        title="确认删除该工作流？"
                        description="删除后将无法在列表中恢复。"
                        onConfirm={() => void handleDelete(wf)}
                      >
                        <Tooltip title="删除">
                          <button className="pg26-icon-btn-sm" style={{ color: 'var(--pg-danger)' }}>
                            <DeleteOutlined />
                          </button>
                        </Tooltip>
                      </Popconfirm>
                    </Space>
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      <Modal
        open={Boolean(renameTarget)}
        title="编辑工作流信息"
        onCancel={() => setRenameTarget(null)}
        onOk={() => void handleRenameSubmit()}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>名称</div>
            <Input value={renameVal} onChange={(e) => setRenameVal(e.target.value)} maxLength={200} />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>简介（可选）</div>
            <Input.TextArea rows={3} value={renameDesc} onChange={(e) => setRenameDesc(e.target.value)} maxLength={2000} />
          </div>
        </div>
      </Modal>
    </div>
  );
};

export default WorkflowsListView;
