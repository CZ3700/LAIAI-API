import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  AimOutlined, CaretRightOutlined, CheckCircleOutlined, CloseCircleOutlined, CloseOutlined, DeleteOutlined,
  EyeOutlined, FileTextOutlined, FolderOpenOutlined, LayoutOutlined, LoadingOutlined, MinusOutlined,
  PictureOutlined, PlusOutlined, RobotOutlined, ThunderboltOutlined, VideoCameraOutlined,
} from '@ant-design/icons';
import { Button } from 'antd';
import type { WFEdge, WFNode, WFNodeKind, WFViewport } from '../services/pg2026Api';
import { Media } from '../library/Media';
import {
  MAX_ZOOM, MIN_ZOOM, WF_MODALITY_COLOR, WF_NODE_METAS, WF_NODE_WIDTH, WF_PORT_ROW_HEIGHT,
  autoLayoutGraph, fitGraph, initialViewport, topologicalSort, getPortOffsetY, resolvePortModality,
} from './workflowGraph';
import { modelFor, type Catalog, type StepOutput, type StepStatus } from './workflowRuntime';
import type { useWorkflowDocument } from './useWorkflowDocument';

type Point = { x: number; y: number };
type Link = { id: string; port: string; start: Point; end?: Point };
type Gesture =
  | { kind: 'link'; from: Point }
  | { kind: 'pan'; from: Point; viewport: WFViewport }
  | { kind: 'move'; from: Point; node: WFNode; moved?: boolean }
  | { kind: 'pinch'; from: Point; distance: number; viewport: WFViewport };

export const icons: Record<WFNodeKind, React.ReactNode> = {
  prompt: <FileTextOutlined />, asset: <FolderOpenOutlined />, director: <RobotOutlined />, ai_image: <PictureOutlined />,
  ai_video: <VideoCameraOutlined />, volc_enhance: <ThunderboltOutlined />, preview: <EyeOutlined />,
};

function curve(a: Point, b: Point) {
  const dx = Math.max(60, Math.abs(b.x - a.x) / 2);
  return `M ${a.x} ${a.y} C ${a.x + dx} ${a.y}, ${b.x - dx} ${b.y}, ${b.x} ${b.y}`;
}

function pinch(points: Map<number, Point>) {
  const [a, b] = [...points.values()];
  return { from: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 }, distance: Math.max(1, Math.hypot(b.x - a.x, b.y - a.y)) };
}

function scaled(view: WFViewport, factor: number, center: Point, destination = center) {
  const zoom = Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, factor * view.zoom));
  return {
    x: destination.x - (center.x - view.x) * zoom / view.zoom,
    y: destination.y - (center.y - view.y) * zoom / view.zoom,
    zoom,
  };
}

interface CanvasProps {
  doc: ReturnType<typeof useWorkflowDocument>;
  canvas: React.RefObject<HTMLDivElement | null>;
  catalog: Catalog;
  selected: string;
  selectedEdge: string;
  status: Record<string, StepStatus>;
  output: Record<string, StepOutput>;
  disabled: boolean;
  select: (id: string, edge?: string) => void;
  run: (id: string) => void;
  connect: (source: string, port: string, target: string, input: string) => void;
  remove: () => void;
  openPalette: () => void;
}

type StepProps = Pick<CanvasProps, 'doc' | 'catalog' | 'status' | 'output' | 'select' | 'openPalette'>;

export function WorkflowSteps({ doc, catalog, status, output, select, openPalette }: StepProps) {
  const { t } = useTranslation('studio');
  const byId = new Map(doc.nodes.map(node => [node.id, node]));
  const ids = topologicalSort(doc.nodes, doc.edges);

  return <div className="pg26-steps">
    <ol aria-label={t('library.steps')}>
      {ids.map((id, index) => {
        const node = byId.get(id)!;
        const meta = WF_NODE_METAS[node.type];
        const result = output[id];
        const state = status[id];
        const title = node.label || t('library.' + meta.label);
        const caption = node.type === 'prompt' ? node.data.text : node.type === 'asset' ? node.data.name
          : node.type === 'preview' ? result?.asset?.file_name : modelFor(node, catalog)?.name;
        const inputs = doc.edges.filter(edge => edge.target === id).map(edge => ids.indexOf(edge.source) + 1);
        return <li key={id}>
          <button type="button" className="pg26-step" onClick={() => select(id)}>
            <span className="pg26-step-index">{String(index + 1).padStart(2, '0')}</span>
            <span className="pg26-step-summary">
              <strong>{title}</strong>
              <span>{result?.text || caption || t('library.' + meta.description)}</span>
              {!!inputs.length && <small>{t('library.input')} · {inputs.map(n => String(n).padStart(2, '0')).join(', ')}</small>}
            </span>
            <span className="pg26-step-state" data-status={state}>
              {state ? t('library.' + state) : icons[node.type]}
            </span>
          </button>
        </li>;
      })}
    </ol>
    <Button block icon={<PlusOutlined />} onClick={openPalette} disabled={Object.values(status).includes('running')}>
      {t('library.addNode')}
    </Button>
  </div>;
}

export function WorkflowCanvas({
  doc, canvas, catalog, selected, selectedEdge, status, output, disabled, select, run, connect, remove, openPalette,
}: CanvasProps) {
  const { t } = useTranslation('studio');
  const { nodes, edges, viewport, current } = doc;
  const byId = new Map(nodes.map(n => [n.id, n]));
  const [link, setLink] = useState<Link | null>(null);
  const gesture = useRef<Gesture | null>(null);
  const touches = useRef(new Map<number, Point>());
  const editRef = useRef(doc.edit);
  editRef.current = doc.edit;

  function fit(layout = nodes) {
    const rect = canvas.current?.getBoundingClientRect();
    if (rect?.width && rect.height) doc.edit({ viewport: fitGraph(layout, rect.width, rect.height) }, false);
  }

  function zoom(factor: number) {
    if (!canvas.current) return;
    const { clientWidth, clientHeight } = canvas.current;
    doc.edit({ viewport: scaled(viewport, factor, { x: clientWidth / 2, y: clientHeight / 2 }) }, false);
  }

  useLayoutEffect(() => {
    const area = canvas.current;
    if (doc.needsFit && area?.clientWidth && area.clientHeight) {
      doc.fitted(initialViewport(nodes, viewport, area.clientWidth, area.clientHeight));
    }
  }, [doc.needsFit, canvas]);

  useEffect(() => {
    const area = canvas.current;
    if (!area) return;
    const wheel = (event: WheelEvent) => {
      event.preventDefault();
      const rect = area.getBoundingClientRect();
      const center = { x: event.clientX - rect.left, y: event.clientY - rect.top };
      const delta = Math.max(-100, Math.min(100, event.deltaY * (event.deltaMode ? 18 : 1)));
      editRef.current({ viewport: scaled(current.current.viewport, Math.exp(-delta / 450), center) }, false);
    };
    area.addEventListener('wheel', wheel, { passive: false });
    return () => area.removeEventListener('wheel', wheel);
  }, [canvas, current]);

  const local = (e: React.PointerEvent) => {
    const rect = canvas.current!.getBoundingClientRect();
    return { x: e.clientX - rect.left, y: e.clientY - rect.top };
  };
  const beginLink = (node: WFNode, port: string) => {
    setLink({ id: node.id, port, start: { x: node.x + WF_NODE_WIDTH, y: node.y + getPortOffsetY(node, 'out', port) } });
  };
  const endLink = (target: string, port: string) => {
    if (link) connect(link.id, link.port, target, port);
    else select(target);
    setLink(null);
  };

  function down(e: React.PointerEvent<HTMLDivElement>) {
    if (e.button !== 0) return;
    const target = e.target as HTMLElement;
    if (target.closest('button:not([data-output]), [data-edge], video, audio')) return;
    const at = local(e);
    e.currentTarget.setPointerCapture(e.pointerId);
    touches.current.set(e.pointerId, at);
    if (touches.current.size > 1) {
      if (gesture.current?.kind === 'move' && gesture.current.moved) doc.checkpoint();
      setLink(null);
      gesture.current = { kind: 'pinch', ...pinch(touches.current), viewport };
      return;
    }
    const node = byId.get(target.closest<HTMLElement>('[data-node]')?.dataset.node || '');
    const out = target.closest<HTMLElement>('[data-output]')?.dataset.output;
    if (node && out && !disabled) {
      gesture.current = { kind: 'link', from: at };
      beginLink(node, out);
    } else if (node) {
      gesture.current = { kind: 'move', from: at, node };
    } else {
      gesture.current = { kind: 'pan', from: at, viewport };
      select('');
    }
  }

  function move(e: React.PointerEvent<HTMLDivElement>) {
    const action = gesture.current;
    if (!action || !touches.current.has(e.pointerId)) return;
    const at = local(e);
    touches.current.set(e.pointerId, at);
    const dx = at.x - action.from.x;
    const dy = at.y - action.from.y;
    if (action.kind === 'pinch') {
      if (touches.current.size < 2) return;
      const { distance, from } = pinch(touches.current);
      doc.edit({ viewport: scaled(action.viewport, distance / action.distance, action.from, from) }, false);
    } else if (action.kind === 'pan') {
      const view = action.viewport;
      doc.edit({ viewport: { ...view, x: view.x + dx, y: view.y + dy } }, false);
    } else if (action.kind === 'move' && !disabled && (action.moved || Math.hypot(dx, dy) > 5)) {
      action.moved = true;
      setLink(null);
      doc.edit({ nodes: current.current.nodes.map(node => node.id === action.node.id
        ? { ...node, x: Math.round(action.node.x + dx / viewport.zoom), y: Math.round(action.node.y + dy / viewport.zoom) } : node) }, false);
    } else if (action.kind === 'link') {
      setLink(prev => prev && { ...prev, end: { x: (at.x - viewport.x) / viewport.zoom, y: (at.y - viewport.y) / viewport.zoom } });
    }
  }

  function up(e: React.PointerEvent<HTMLDivElement>) {
    const action = gesture.current;
    if (!action || !touches.current.delete(e.pointerId)) return;
    if (touches.current.size) return;
    gesture.current = null;
    if (e.type === 'pointercancel') {
      if (action.kind === 'move' && action.moved) doc.checkpoint();
      setLink(null);
      return;
    }
    if (action.kind === 'move') {
      if (action.moved) doc.checkpoint();
      else { select(action.node.id); setLink(null); }
      return;
    }
    const at = local(e);
    const moved = Math.hypot(at.x - action.from.x, at.y - action.from.y) > 6;
    if (action.kind === 'link') {
      // Touch implicitly captures events on the source; hit-test the actual
      // end point, and keep tap-to-tap linking available across panning.
      const input = document.elementFromPoint(e.clientX, e.clientY)?.closest<HTMLElement>('[data-input]');
      const target = input?.closest<HTMLElement>('[data-node]')?.dataset.node;
      if (target && input?.dataset.input) endLink(target, input.dataset.input);
      else if (moved) setLink(null);
      else setLink(previous => previous && { ...previous, end: undefined });
    } else if (action.kind === 'pan' && !moved) setLink(null);
  }

  function edgeShape(edge: WFEdge) {
    const src = byId.get(edge.source);
    const dst = byId.get(edge.target);
    if (!src || !dst) return null;
    const selected = selectedEdge === edge.id;
    const active = status[src.id] === 'running' || status[dst.id] === 'running';
    const d = curve(
      { x: src.x + WF_NODE_WIDTH, y: src.y + getPortOffsetY(src, 'out', edge.sourceHandle) },
      { x: dst.x, y: dst.y + getPortOffsetY(dst, 'in', edge.targetHandle) },
    );
    const color = WF_MODALITY_COLOR[resolvePortModality(src, 'out', edge.sourceHandle)];
    return (
      <g key={edge.id} data-edge={edge.id}>
        <path d={d} fill="none" stroke="transparent" strokeWidth={18} vectorEffect="non-scaling-stroke"
          style={{ cursor: 'pointer', pointerEvents: 'stroke' }} onClick={() => select('', edge.id)} />
        <path d={d} fill="none" pointerEvents="none" stroke={selected ? 'var(--pg-accent)' : color}
          strokeWidth={selected ? 3 : 1.6} vectorEffect="non-scaling-stroke"
          className={active ? 'pg26-wf-edge-anim' : undefined} strokeDasharray={active ? '6 5' : undefined} />
      </g>
    );
  }

  function renderNode(node: WFNode) {
    const meta = WF_NODE_METAS[node.type];
    const title = node.label || t('library.' + meta.label);
    const state = status[node.id];
    const result = output[node.id];
    const source = node.type === 'asset' ? node.data : result;
    const type = node.type === 'asset' ? node.data.media_type : result?.modality;
    const model = modelFor(node, catalog);
    const caption = node.type === 'asset' ? t('library.needAsset') : node.type === 'prompt'
      ? node.data.text || t('library.needPrompt') : node.type === 'preview'
        ? t('library.previewDesc') : model?.name || t('library.noModel');
    return (
      <div key={node.id} data-node={node.id}
        className={`pg26-wf-node ${selected === node.id ? 'is-selected' : ''} ${state === 'running' ? 'is-running' : ''}`}
        style={{ top: node.y, left: node.x, width: WF_NODE_WIDTH }} role="group" aria-label={title}
        tabIndex={0} onKeyDown={e => { if (e.target === e.currentTarget && e.key === 'Enter') select(node.id); }}>
        <div className="pg26-wf-node-head">
          <span style={{ color: meta.accent }}>{icons[node.type]}</span>
          <span className="pg26-wf-node-title">{title}</span>
          {state === 'running' && <LoadingOutlined />}
          {state === 'done' && <CheckCircleOutlined style={{ color: 'var(--pg-success)' }} />}
          {state === 'error' && <CloseCircleOutlined style={{ color: 'var(--pg-danger)' }} />}
          <button type="button" className="pg26-icon-btn-sm" disabled={disabled}
            title={t('library.runTo')} aria-label={t('library.runTo')} onClick={() => run(node.id)}>
            <CaretRightOutlined />
          </button>
        </div>
        <div className="pg26-wf-ports">
          {(['in', 'out'] as const).map(side => (
            <div key={side} className={'pg26-wf-port-col is-' + side}>
              {(side === 'in' ? meta.inputs : meta.outputs).map(port => {
                const color = WF_MODALITY_COLOR[resolvePortModality(node, side, port.id)];
                const input = side === 'in';
                return (
                  <button key={port.id} type="button" disabled={disabled}
                    className={'pg26-wf-port-row is-' + side} style={{ height: WF_PORT_ROW_HEIGHT }}
                    data-input={input ? port.id : undefined} data-output={!input ? port.id : undefined}
                    aria-pressed={input ? undefined : link?.id === node.id && link.port === port.id}
                    onClick={e => {
                      if (input) endLink(node.id, port.id);
                      else if (!e.detail) beginLink(node, port.id);
                    }}>
                    <span className={'pg26-wf-handle is-' + side} style={{ borderColor: color, background: input ? undefined : color }} />
                    <span className="pg26-wf-port-label">{t('library.' + port.label)}</span>
                  </button>
                );
              })}
            </div>
          ))}
        </div>
        <div className="pg26-wf-node-body">
          {source?.url && type !== 'audio'
            ? <div className="pg26-lib-stage"><Media type={type} src={source.url} label={title} /></div>
            : <span className="pg26-wf-node-snippet">{node.data.name || result?.text || (type === 'audio' ? t('library.audio') : caption)}</span>}
        </div>
      </div>
    );
  }

  const grid = Math.max(9, Math.round(24 * viewport.zoom));
  return (
    <div className="pg26-wf-canvas" ref={canvas}
      style={{ backgroundPosition: `${viewport.x}px ${viewport.y}px`, backgroundSize: `${grid}px ${grid}px` }}
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      <div className="pg26-wf-stage-bg" style={{ transform: `translate(${viewport.x}px, ${viewport.y}px) scale(${viewport.zoom})` }}>
        <svg width="1" height="1" className="pg26-wf-edges-svg">
          {edges.map(edgeShape)}
          {link?.end && <path d={curve(link.start, link.end)} pointerEvents="none" fill="none"
            stroke="var(--pg-accent)" strokeWidth={2} strokeDasharray="6 5" />}
        </svg>
        {nodes.map(renderNode)}
      </div>
      {!nodes.length && <Button className="pg26-lib-empty" onClick={openPalette} icon={<PlusOutlined />}>{t('library.addNode')}</Button>}
      {link && !link.end && (
        <Button className="pg26-lib-linking" icon={<CloseOutlined />} onClick={() => setLink(null)}>{t('library.pickInput')}</Button>
      )}
      <div className="pg26-wf-controls">
        <Button type="text" title={t('library.zoomOut')} aria-label={t('library.zoomOut')} icon={<MinusOutlined />} onClick={() => zoom(1 / 1.2)} />
        <button type="button" className="pg26-lib-zoom" onClick={() => zoom(1 / viewport.zoom)}>{Math.round(100 * viewport.zoom)}%</button>
        <Button type="text" title={t('library.zoomIn')} aria-label={t('library.zoomIn')} icon={<PlusOutlined />} onClick={() => zoom(1.2)} />
        <Button type="text" title={t('library.fit')} aria-label={t('library.fit')} icon={<AimOutlined />} onClick={() => fit()} />
        <Button type="text" title={t('library.layout')} aria-label={t('library.layout')} disabled={disabled || !nodes.length}
          icon={<LayoutOutlined />} onClick={() => {
            const next = autoLayoutGraph(doc.current.current.nodes, edges);
            doc.edit({ nodes: next }); fit(next);
          }} />
        {selectedEdge && <Button type="text" aria-label={t('library.delete')} danger disabled={disabled} icon={<DeleteOutlined />} onClick={remove} />}
      </div>
    </div>
  );
}
