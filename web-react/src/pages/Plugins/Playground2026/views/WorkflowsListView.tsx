import React, { useCallback, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Button, Input, Modal, Popconfirm } from 'antd';
import {
  CopyOutlined, DeleteOutlined, EditOutlined, PlusOutlined,
  PushpinFilled, PushpinOutlined, SearchOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { pgApi, type PGWorkflow } from '../services/pg2026Api';
import { useMediaUrl } from '../media/useMediaUrl';
import { WORKFLOW_TEMPLATES, defaultCanvasData, type WFTemplate } from '../workflows/workflowGraph';
import { PageEnd, useAction, useLibraryPage } from '../library/hooks';
import { usePlayground2026 } from '../context/Playground2026Context';
import { templateEnabled } from '../workflows/workflowRuntime';

function Cover({ src }: { src: string }) {
  const url = useMediaUrl(src);
  const [failed, setFailed] = useState(false);
  return (
    <span className="pg26-lib-cover">
      {url && !failed ? <img src={url} loading="lazy" alt="" onError={() => setFailed(true)} /> : (
        <svg viewBox="0 0 280 110" fill="none" stroke="currentColor" aria-hidden="true">
          <path d="M50 55 C 90 55, 100 30, 140 30 S 182 55, 230 55" strokeOpacity=".6" strokeDasharray="3 3" />
          <path d="M50 55 C 90 55, 100 80, 140 80 S 182 55, 230 55" strokeOpacity=".6" />
          {[[48, 55], [140, 30], [140, 80], [232, 55]].map(([x, y], index) => (
            <circle key={index} cx={x} cy={y} r={index === 1 ? 7 : 5} fill={index === 1 ? 'var(--pg-accent)' : 'var(--pg-bg-elev)'} />
          ))}
        </svg>
      )}
    </span>
  );
}

const WorkflowsListView: React.FC = () => {
  const { t } = useTranslation('studio');
  const navigate = useNavigate();
  const { navModules } = usePlayground2026();
  const templates = WORKFLOW_TEMPLATES.filter(template => templateEnabled(template,
    id => navModules.some(m => m.id === id && m.enabled)));
  const { busy, run } = useAction();
  const [search, setSearch] = useState('');
  const [pinned, setPinned] = useState(false);
  const [editing, setEditing] = useState<PGWorkflow | null>(null);
  const [version, setVersion] = useState(0);
  const load = useCallback((page: number, signal: AbortSignal) => pgApi.listWorkflows({
    q: search.trim() || undefined, pinned: pinned ? 1 : undefined, page, per_page: 24,
  }, signal), [pinned, search, version]);
  const result = useLibraryPage(load);
  const open = (id: number) => navigate('/playground-2026/workflows/' + id);
  const reload = () => setVersion(v => v + 1);

  const create = (template?: WFTemplate) => run(async () => {
    const canvas = defaultCanvasData();
    if (template) {
      canvas.nodes = template.nodes.map(({ label, ...node }) => {
        if (node.type === 'prompt') return { ...node, data: { text: t('library.' + node.data.text) } };
        if (node.type === 'director') return { ...node, data: { ...node.data, system_prompt: t('library.system') } };
        return node;
      });
      canvas.edges = template.edges;
    }
    const workflow = await pgApi.createWorkflow({
      name: template ? t('library.' + template.name) : t('library.untitled'),
      description: template && t('library.' + template.description),
      canvas_data: canvas,
    });
    open(workflow.id);
  });

  const rename = () => run(async () => {
    if (!editing?.name.trim()) return;
    await pgApi.updateWorkflow(editing.id, { name: editing.name.trim(), description: editing.description.trim() });
    setEditing(null);
    reload();
  });

  function actions(wf: PGWorkflow) {
    const pin = t(wf.is_pinned ? 'library.unpin' : 'library.pin');
    return (
      <div className="pg26-lib-actions">
        <Button type="text" title={pin} aria-label={pin} disabled={busy}
          icon={wf.is_pinned ? <PushpinFilled className="pg26-lib-accent" /> : <PushpinOutlined />}
          onClick={() => run(async () => {
            await pgApi.updateWorkflow(wf.id, { is_pinned: wf.is_pinned ? 0 : 1 });
            reload();
          })} />
        <Button type="text" title={t('library.edit')} aria-label={t('library.edit')} disabled={busy}
          icon={<EditOutlined />} onClick={() => setEditing(wf)} />
        <Button type="text" title={t('library.duplicate')} aria-label={t('library.duplicate')} disabled={busy}
          icon={<CopyOutlined />} onClick={() => run(async () => {
            const copy = await pgApi.duplicateWorkflow(wf.id);
            open(copy.id);
          })} />
        <Popconfirm title={t('library.deleteWorkflow', { name: wf.name })} okText={t('library.delete')}
          cancelText={t('library.cancel')} okButtonProps={{ danger: true }}
          onConfirm={() => run(async () => { await pgApi.deleteWorkflow(wf.id); reload(); })}>
          <Button type="text" title={t('library.delete')} aria-label={t('library.delete')} danger disabled={busy} icon={<DeleteOutlined />} />
        </Popconfirm>
      </div>
    );
  }

  return (
    <section className="pg26-lib">
      <header className="pg26-lib-head">
        <h2>{t('library.workflows')} <small>{result.total}</small></h2>
        <Button type="primary" icon={<PlusOutlined />} onClick={() => create()} disabled={busy}>{t('library.newWorkflow')}</Button>
      </header>
      <div className="pg26-lib-tools">
        <div className="pg26-lib-filters">
          <button type="button" aria-pressed={!pinned} onClick={() => setPinned(false)}>{t('library.all')}</button>
          <button type="button" aria-pressed={pinned} onClick={() => setPinned(true)}>{t('library.pinned')}</button>
        </div>
        <Input prefix={<SearchOutlined />} value={search} allowClear onChange={e => setSearch(e.target.value)} placeholder={t('library.search')} />
      </div>
      <div className="pg26-lib-scroll" key={Number(pinned) + search}>
        {!!templates.length && !pinned && !search.trim() && (
          <details open={!result.total} className="pg26-lib-templates">
            <summary>{t('library.templates')}</summary>
            <div>
              {templates.map((template, index) => (
                <button type="button" key={template.key} disabled={busy} onClick={() => create(template)}>
                  <small>0{index + 1}</small>
                  <strong>{t('library.' + template.name)}</strong>
                  <span>{t('library.' + template.description)}</span>
                </button>
              ))}
            </div>
          </details>
        )}
        <div className="pg26-lib-grid">
          {result.items.map(wf => (
            <article className="pg26-lib-card" key={wf.id}>
              <button type="button" className="pg26-lib-copy" onClick={() => open(wf.id)}>
                <Cover src={wf.cover_url} />
                <strong>{wf.name}</strong>
                {wf.description && <span>{wf.description}</span>}
              </button>
              <footer>
                <small className="pg26-lib-note">
                  {t('library.stats', { nodes: wf.node_count, edges: wf.edge_count, assets: wf.asset_count })}
                </small>
                {actions(wf)}
              </footer>
            </article>
          ))}
        </div>
        <PageEnd {...result} empty={!result.items.length} />
      </div>
      <Modal rootClassName="pg26-theme-scope" open={!!editing} title={t('library.editWorkflow')} onCancel={() => { if (!busy) setEditing(null); }}
        okText={t('library.save')} cancelText={t('library.cancel')} onOk={rename} confirmLoading={busy}
        okButtonProps={{ disabled: !editing?.name.trim() }}>
        {editing && <div className="pg26-lib-fields">
          <label>{t('library.name')}
            <Input value={editing.name} onChange={e => setEditing({ ...editing, name: e.target.value })} maxLength={200} />
          </label>
          <label>{t('library.description')}
            <Input.TextArea rows={3} value={editing.description} maxLength={2000}
              onChange={e => setEditing({ ...editing, description: e.target.value })} />
          </label>
        </div>}
      </Modal>
    </section>
  );
};

export default WorkflowsListView;
