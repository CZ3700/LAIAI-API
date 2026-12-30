import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Button, Drawer, Empty, Input, Modal, Popconfirm, Spin } from 'antd';
import {
  ApartmentOutlined, CloseOutlined, DeleteOutlined, DownloadOutlined, FolderOpenOutlined, NodeIndexOutlined, OrderedListOutlined, PartitionOutlined,
  PlayCircleOutlined, PlusOutlined, RedoOutlined, SaveOutlined, StopOutlined, UndoOutlined, UploadOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type WFNode, type WFNodeKind } from '../services/pg2026Api';
import { applyImageSpecialRequestPack } from '../../components/scheme/imageSpecialParams';
import { storeImage } from '../services/studioWorks';
import { mediaError, wasCanceled } from '../services/mediaResults';
import { useWorkflowDocument } from '../workflows/useWorkflowDocument';
import { guardStudioDraft, flushStudioDraft } from '../workflows/draftWriter';
import {
  WF_NODE_LIST, WF_NODE_METAS, WF_NODE_WIDTH, canConnect, nextStepPosition, parseCanvasData, resolveAssetNodes, serializeCanvasData,
} from '../workflows/workflowGraph';
import {
  canAddNode, enhanceModes, executeWorkflow, prepareWorkflow, WorkflowProblem, type Catalog, type StepStatus, type StepOutput,
} from '../workflows/workflowRuntime';
import { icons, WorkflowCanvas, WorkflowSteps } from '../workflows/WorkflowCanvas';
import { WorkflowInspector } from '../workflows/WorkflowInspector';
import AssetPickerModal from '../components/AssetPickerModal';
import MediaPreviewModal from '../components/MediaPreviewModal';
import { useAction } from '../library/hooks';
import { usableSkill } from '../library/libraryModel';
import { AssetThumb } from '../library/Media';

const workflows = '/playground-2026/workflows';
const key = (prefix: string) => prefix + '_' + Math.random().toString(36).slice(2) + Date.now().toString(36);

const WorkflowEditorView: React.FC<{ workflowId: number }> = ({ workflowId }) => {
  const { t } = useTranslation('studio');
  const navigate = useNavigate();
  const { message, modal } = App.useApp();
  const { busy, run } = useAction();
  const doc = useWorkflowDocument(workflowId);
  const { nodes, edges, assets, viewport } = doc;
  const {
    models, navModules, skills, errorMappings, storageConfigured, refreshStorageStats,
    bumpAssetsVersion, assetsVersion, registerPendingTask, getSessionSignal,
  } = usePlayground2026();
  const catalog = useMemo<Catalog>(() => ({
    models, skills: skills.filter(usableSkill), enabled: id => navModules.some(m => m.id === id && m.enabled),
  }), [models, navModules, skills]);

  const area = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLDivElement>(null);
  const [narrow, setNarrow] = useState(() => window.innerWidth < 1100);
  const [compact, setCompact] = useState(() => window.innerWidth < 680);
  const [showCanvas, setShowCanvas] = useState(false);
  const steps = compact && !showCanvas;
  const [palette, setPalette] = useState(() => window.innerWidth >= 1100);
  const [library, setLibrary] = useState(false);
  const [picker, setPicker] = useState<{ node?: string } | null>(null);
  const [preview, setPreview] = useState<PGAsset | null>(null);
  const [json, setJson] = useState<string | null>(null);
  const [importError, setImportError] = useState('');
  const [selected, setSelected] = useState('');
  const [selectedEdge, setSelectedEdge] = useState('');
  const selectedNode = nodes.find(n => n.id === selected);
  const [status, setStatus] = useState<Record<string, StepStatus>>({});
  const [output, setOutput] = useState<Record<string, StepOutput>>({});
  const [failure, setFailure] = useState({ id: '', text: '' });
  const [running, setRunning] = useState(false);
  const execution = useRef<AbortController | null>(null);
  const alive = useRef(false);

  const select = (id: string, edge = '') => {
    setSelected(id);
    setSelectedEdge(edge);
  };
  const resetOutputs = () => {
    setStatus({});
    setOutput({});
    setFailure({ id: '', text: '' });
  };

  useLayoutEffect(() => {
    const root = area.current;
    if (!root) return;
    let previous: boolean;
    const adjust = () => {
      setCompact(root.clientWidth < 680);
      const mobile = root.clientWidth < 940;
      if (previous === mobile) return;
      previous = mobile;
      setNarrow(mobile);
      setPalette(!mobile);
    };
    adjust();
    const observer = new ResizeObserver(adjust);
    observer.observe(root);
    return () => observer.disconnect();
  }, [doc.loaded]);

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
      execution.current?.abort();
    };
  }, []);

  useEffect(() => {
    if (!running) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [running]);

  useEffect(() => guardStudioDraft(async () => {
    if (execution.current && !(await modal.confirm({
      title: t('library.leaveRun'), content: t('library.stopHint'),
      okText: t('library.stop'), cancelText: t('library.cancel'),
    }))) return false;
    if (!(await doc.save())) return false;
    execution.current?.abort();
    return true;
  }), [doc.save, t, modal]);

  useEffect(() => {
    if (!doc.loaded || !library || running) return;
    let current = true;
    void doc.refreshAssets().catch(() => {
      if (current) message.error(t('library.loadFailed'));
    });
    return () => { current = false; };
  }, [doc.loaded, library, doc.refreshAssets, running, assetsVersion, t, message]);

  async function back() {
    if (await flushStudioDraft()) navigate(workflows);
  }

  function add(type: WFNodeKind) {
    if (running) return;
    const meta = WF_NODE_METAS[type];
    const { x, y } = canvas.current ? {
      x: (canvas.current.clientWidth / 2 - viewport.x) / viewport.zoom - WF_NODE_WIDTH / 2,
      y: (canvas.current.clientHeight / 2 - viewport.y) / viewport.zoom - 96,
    } : nextStepPosition(nodes);
    let offset = 0;
    while (nodes.some(n => Math.abs(n.x - x - offset) < 16 && Math.abs(n.y - y - offset) < 16)) offset += 28;
    const data = meta.defaultData();
    if (type === 'director') data.system_prompt = t('library.system');
    if (type === 'volc_enhance') data.mode = enhanceModes(catalog.enabled)[0];
    const node: WFNode = { id: key('node'), type, x: Math.round(x + offset), y: Math.round(y + offset), data };
    doc.edit({ nodes: [...doc.current.current.nodes, node] });
    select(node.id);
    if (narrow) setPalette(false);
  }

  function change(id: string, patch: Partial<WFNode>) {
    doc.edit({ nodes: doc.current.current.nodes.map(n => n.id === id ? { ...n, ...patch } : n) });
    resetOutputs();
  }

  function unlink(edge: string) {
    doc.edit({ edges: edges.filter(e => e.id !== edge) });
    setSelectedEdge('');
    resetOutputs();
  }

  function remove() {
    if (running) return;
    if (selectedEdge) unlink(selectedEdge);
    else if (selectedNode) {
      doc.edit({
        nodes: doc.current.current.nodes.filter(n => n.id !== selected),
        edges: edges.filter(e => e.source !== selected && e.target !== selected),
      });
      select('');
      resetOutputs();
    }
  }

  function connect(source: string, sourceHandle: string, target: string, targetHandle: string) {
    if (running) return;
    const result = canConnect(nodes, edges, source, sourceHandle, target, targetHandle);
    if (!result.ok) {
      message.warning(t('library.' + result.reason));
      return;
    }
    const edge = { id: key('edge'), source, sourceHandle, target, targetHandle };
    doc.edit({ edges: [...edges, edge] });
    if (!selected) select('', edge.id);
    resetOutputs();
  }

  function history(delta: number) {
    if (running) return;
    doc.moveHistory(delta);
    select('');
    resetOutputs();
  }

  const save = useCallback(async () => {
    if (await doc.save(true)) message.success(t('library.saved'));
  }, [doc.save, message, t]);

  useEffect(() => {
    if (!doc.loaded || json !== null || library || picker) return;
    const keyboard = (event: KeyboardEvent) => {
      const target = event.target as HTMLElement;
      if (event.defaultPrevented || target?.closest('[role=dialog], [role=menu], [role=listbox]')) return;
      const command = event.metaKey || event.ctrlKey;
      if (command && event.key.toLowerCase() === 's') {
        event.preventDefault();
        void save();
        return;
      }
      if (target?.closest('input,textarea,select,[contenteditable=true]') || running) return;
      if (command && event.key.toLowerCase() === 'z') {
        event.preventDefault();
        history(event.shiftKey ? 1 : -1);
      }
      if ((event.key === 'Backspace' || event.key === 'Delete') && (selectedNode || selectedEdge)) {
        event.preventDefault();
        if (event.repeat) return;
        if (selectedNode) modal.confirm({
          title: t('library.deleteNode'), okText: t('library.delete'), cancelText: t('library.cancel'),
          okButtonProps: { danger: true }, onOk: remove,
        });
        else remove();
      }
    };
    window.addEventListener('keydown', keyboard);
    return () => window.removeEventListener('keydown', keyboard);
  });

  async function execute(target?: string) {
    if (execution.current || busy) return;
    const controller = new AbortController();
    execution.current = controller;
    setRunning(true);
    resetOutputs();
    let active = '';
    const session = getSessionSignal();
    const stop = () => controller.abort();
    session.addEventListener('abort', stop, { once: true });
    try {
      session.throwIfAborted();
      const latest = nodes.some(n => n.type === 'asset') ? await doc.prepareAssets() : assets;
      const steps = prepareWorkflow({ nodes: resolveAssetNodes(nodes, latest), edges }, catalog, target);
      if (!steps.length || !alive.current || controller.signal.aborted) return;
      const billable = steps.filter(step => step.model);
      if (billable.length && !(await modal.confirm({
        title: t('library.confirmRun', { number: billable.length }),
        content: [...new Set(billable.map(s => s.model?.name || s.model?.model_id))].join(' · '),
        okText: t('library.run'), cancelText: t('library.cancel'),
      }))) return;
      if (controller.signal.aborted || !(await doc.save())) return;
      if (narrow) select('');
      const warnings = new Set<string>();
      await executeWorkflow(steps, {
        api: pgApi, controller, session, workflowId, storageConfigured,
        packImage: applyImageSpecialRequestPack, storeInline: storeImage,
        onState(id, state, result) {
          active = id;
          setStatus(prev => ({ ...prev, [id]: state }));
          if (result) setOutput(prev => ({ ...prev, [id]: result }));
        },
        onAsset(asset) {
          if (session.aborted) return;
          doc.addOutput(asset);
          bumpAssetsVersion();
          void refreshStorageStats();
        },
        onPending(asset) { if (!session.aborted) registerPendingTask(asset); },
        onWarning(code) {
          if (!warnings.has(code)) message.warning(t('library.' + code));
          warnings.add(code);
        },
      });
      message.success(t('library.finished'));
    } catch (error) {
      if (controller.signal.aborted || wasCanceled(error)) {
        if (alive.current) message.info(t('library.stopHint'));
        setStatus(prev => Object.fromEntries(Object.entries(prev).filter(([, value]) => value !== 'running')));
      } else {
        const id = error instanceof WorkflowProblem ? error.nodeId : active;
        const text = error instanceof WorkflowProblem ? t('library.' + error.message)
          : mediaError(error, t('library.actionFailed'), errorMappings);
        if (id) {
          setStatus(prev => ({ ...prev, [id]: 'error' }));
          setFailure({ id, text });
          select(id);
        } else {
          message.error(text);
        }
      }
    } finally {
      session.removeEventListener('abort', stop);
      execution.current = null;
      setRunning(false);
    }
  }

  async function importCanvas() {
    if (json === null || running) return;
    try {
      const next = parseCanvasData(json);
      if (nodes.length && !(await modal.confirm({
        title: t('library.replace'), okText: t('library.import'), cancelText: t('library.cancel'),
      }))) return;
      doc.edit(next);
      resetOutputs();
      select('');
      setJson(null);
    } catch (err) {
      const reason = err instanceof Error && ['canvasLimit', 'cycle', 'occupied'].includes(err.message)
        ? err.message : 'invalidCanvas';
      setImportError(t('library.' + reason));
    }
  }

  function download() {
    const anchor = document.createElement('a');
    anchor.href = URL.createObjectURL(new Blob([json || ''], { type: 'application/json' }));
    anchor.download = (doc.title || t('library.untitled')) + '.json';
    anchor.click();
    window.setTimeout(() => URL.revokeObjectURL(anchor.href), 1000);
  }

  const insertAssets = async (selected: PGAsset[]) => {
    await doc.attach(selected.map(a => a.id));
    if (picker?.node && selected[0]) {
      const asset = selected[0];
      change(picker.node, {
        data: { asset_id: asset.id, url: '', name: asset.file_name, media_type: asset.media_type },
      });
    }
  };

  if (doc.loadError) return (
    <div className="pg26-lib-end" role="alert">
      {t('library.' + doc.loadError)}
      <Button onClick={doc.retry}>{t('library.retry')}</Button>
      <Button onClick={back}>{t('library.workflows')}</Button>
    </div>
  );
  if (!doc.loaded) return <div className="pg26-lib-end"><Spin /></div>;

  const paletteItems = (
    <div className="pg26-lib-fields">
      {WF_NODE_LIST.filter(meta => canAddNode(meta.type, catalog.enabled)).map(meta => (
        <button key={meta.type} type="button" className="pg26-wf-palette-item" disabled={running} onClick={() => add(meta.type)}>
          <span className="pg26-wf-palette-icon" style={{ color: meta.accent }}>{icons[meta.type]}</span>
          <span><strong>{t('library.' + meta.label)}</strong><small>{t('library.' + meta.description)}</small></span>
        </button>
      ))}
    </div>
  );

  const inspector = selectedNode && (
    <WorkflowInspector
      key={selectedNode.id} node={selectedNode} nodes={nodes} edges={edges} catalog={catalog}
      disabled={running} output={output[selected]} error={failure.id === selected ? failure.text : undefined}
      run={() => void execute(selected)} pick={() => setPicker({ node: selected })}
      edit={patch => change(selected, patch)} remove={remove} connect={connect} unlink={unlink}
    />
  );

  const drawerWidth = { wrapper: { width: 'min(420px, 100vw)' } };
  return (
    <div className="pg26-wf-editor" ref={area}>
      <div className="pg26-wf-toolbar">
        <div className="pg26-lib-titlebar">
          <Button type="text" title={t('library.workflows')} aria-label={t('library.workflows')} icon={<ApartmentOutlined />} onClick={back} />
          <Input variant="borderless" aria-label={t('library.name')} maxLength={200} value={doc.title} placeholder={t('library.untitled')}
            onChange={e => doc.edit({ title: e.target.value }, false)}
            onBlur={() => {
              const title = doc.title.trim() || t('library.untitled');
              if (title !== doc.title) doc.edit({ title }, false);
            }} />
          <span role="status" className={doc.state === 'error' ? 'pg26-lib-error' : 'pg26-lib-note'}>
            {t('library.' + doc.state)}
          </span>
        </div>
        <div className="pg26-lib-actions">
          <Button aria-label={t('library.addNode')} title={t('library.addNode')} icon={<NodeIndexOutlined />}
            aria-expanded={palette} onClick={() => setPalette(v => !v)}>{!narrow && t('library.nodes')}</Button>
          <Button aria-label={t('library.undo')} title={t('library.undo')} icon={<UndoOutlined />} disabled={!doc.canUndo || running} onClick={() => history(-1)} />
          <Button aria-label={t('library.redo')} title={t('library.redo')} icon={<RedoOutlined />} disabled={!doc.canRedo || running} onClick={() => history(1)} />
          <Button title={t('library.json')} aria-label={t('library.json')} icon={<UploadOutlined />} disabled={running}
            onClick={() => { setImportError(''); setJson(serializeCanvasData(doc.current.current)); }} />
          <Button title={t('library.linked')} aria-label={t('library.linked')} icon={<FolderOpenOutlined />} onClick={() => setLibrary(true)}>
            {!narrow && t('library.linked') + ' (' + assets.length + ')'}
          </Button>
          <Button title={t('library.save')} aria-label={t('library.save')} icon={<SaveOutlined />} loading={doc.state === 'saving'} onClick={save}>
            {!narrow && t('library.save')}
          </Button>
          {running ? (
            <Button danger type="primary" title={t('library.stopHint')} aria-label={t('library.stop')}
              icon={<StopOutlined />} onClick={() => execution.current?.abort()}>{!narrow && t('library.stop')}</Button>
          ) : (
            <Button type="primary" title={t('library.run')} aria-label={t('library.run')} icon={<PlayCircleOutlined />}
              disabled={!nodes.length || busy} onClick={() => void execute()}>{!narrow && t('library.run')}</Button>
          )}
        </div>
      </div>
      {compact && <div className="pg26-wf-switch" role="group" aria-label={t('library.editWorkflow')}>
        <button type="button" aria-pressed={steps} onClick={() => { select(''); setShowCanvas(false); }}>
          <OrderedListOutlined /> {t('library.steps')} <small>{nodes.length}</small>
        </button>
        <button type="button" aria-pressed={!steps} onClick={() => { select(''); setShowCanvas(true); }}>
          <PartitionOutlined /> {t('library.canvas')}
        </button>
      </div>}
      <div className="pg26-wf-body">
        {!narrow && palette && <aside className="pg26-wf-palette">{paletteItems}</aside>}
        {steps ? <WorkflowSteps doc={doc} catalog={catalog} status={status} output={output}
          select={select} openPalette={() => setPalette(true)} /> :
        <WorkflowCanvas doc={doc} canvas={canvas} selected={selected} selectedEdge={selectedEdge} select={select}
          catalog={catalog} status={status} output={output} disabled={running} run={id => void execute(id)}
          connect={connect} remove={remove} openPalette={() => setPalette(true)} />}
        {!narrow && inspector && (
          <aside className="pg26-wf-inspector">
            <div className="pg26-lib-head">
              <strong>{t('library.properties')}</strong>
              <Button type="text" onClick={() => select('')} icon={<CloseOutlined />} aria-label={t('library.close')} />
            </div>
            {inspector}
          </aside>
        )}
      </div>
      <Drawer rootClassName="pg26-theme-scope" title={t('library.addNode')} open={narrow && palette} onClose={() => setPalette(false)} styles={drawerWidth}>
        {narrow && paletteItems}
      </Drawer>
      <Drawer rootClassName="pg26-theme-scope" title={t('library.properties')} open={narrow && !!inspector} onClose={() => select('')} styles={drawerWidth}>
        {narrow && inspector}
      </Drawer>
      <Drawer rootClassName="pg26-theme-scope" title={t('library.linked') + ' (' + assets.length + ')'} open={library} styles={drawerWidth}
        onClose={() => setLibrary(false)}>
        <div className="pg26-lib-fields">
          <Button icon={<PlusOutlined />} disabled={busy || running} onClick={() => setPicker({})}>{t('library.pick')}</Button>
          {!assets.length && <Empty description={t('library.noResults')} />}
          {assets.map(asset => (
            <div className="pg26-lib-edge" key={asset.id}>
              <button type="button" className="pg26-lib-linked" onClick={() => setPreview(asset)}>
                <AssetThumb asset={asset} /><span className="pg26-lib-truncate">{asset.file_name || asset.prompt || '#' + asset.id}</span>
              </button>
              <Popconfirm title={t('library.detachConfirm')} okText={t('library.unlink')} cancelText={t('library.cancel')}
                onConfirm={() => run(() => doc.detach(asset.id))}>
                <Button type="text" title={t('library.unlink')} aria-label={t('library.unlink')} disabled={busy || running} icon={<DeleteOutlined />} />
              </Popconfirm>
            </div>
          ))}
        </div>
      </Drawer>
      <Modal rootClassName="pg26-theme-scope" title={t('library.json')} open={json !== null} onCancel={() => setJson(null)}
        footer={<div className="pg26-lib-actions">
          <Button icon={<DownloadOutlined />} onClick={download}>{t('library.download')}</Button>
          <Button onClick={() => setJson(null)}>{t('library.close')}</Button>
          <Button type="primary" onClick={importCanvas}>{t('library.import')}</Button>
        </div>}>
        <Input.TextArea className="pg26-lib-json" rows={12} value={json || ''}
          onChange={e => { setImportError(''); setJson(e.target.value); }} />
        {importError && <div className="pg26-lib-error" role="alert">{importError}</div>}
      </Modal>
      <AssetPickerModal open={!!picker} multiple={!picker?.node} onClose={() => setPicker(null)} onConfirm={insertAssets} />
      <MediaPreviewModal asset={preview} allowDelete={!running} onClose={() => setPreview(null)} />
    </div>
  );
};

export default WorkflowEditorView;
