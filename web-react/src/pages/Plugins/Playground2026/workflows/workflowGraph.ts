import type { PGAsset, WFViewport, WFCanvasData, WFEdge, WFNode, WFNodeKind, WFPortModality } from '../services/pg2026Api';

export interface WFPortDef {
  id: string;
  label: string;
  modality: WFPortModality;
}

export interface WFNodeMeta {
  type: WFNodeKind;
  label: string;
  description: string;
  accent: string;
  inputs: WFPortDef[];
  outputs: WFPortDef[];
  defaultData: () => Record<string, any>;
}

export const WF_NODE_WIDTH = 268;
export const WF_HEADER_HEIGHT = 38;
export const WF_PORT_TOP_OFFSET = 48;
export const WF_PORT_ROW_HEIGHT = 28;

export const WF_MODALITY_COLOR: Record<WFPortModality, string> = {
  text: 'var(--pg-accent)',
  image: 'var(--pg-success)',
  video: 'var(--pg-text-secondary)',
  audio: 'var(--pg-warning)',
  any: 'var(--pg-text-muted)',
};

export const WF_NODE_METAS: Record<WFNodeKind, WFNodeMeta> = {
  prompt: {
    type: 'prompt',
    label: 'prompt',
    description: 'promptDesc',
    accent: 'var(--pg-accent)',
    inputs: [],
    outputs: [{ id: 'Prompt', label: 'prompt', modality: 'text' }],
    defaultData: () => ({ text: '' }),
  },
  asset: {
    type: 'asset',
    label: 'asset',
    description: 'assetDesc',
    accent: 'var(--pg-success)',
    inputs: [],
    outputs: [{ id: 'Image', label: 'assetOut', modality: 'any' }],
    defaultData: () => ({ asset_id: null, url: '', name: '', media_type: 'image' }),
  },
  director: {
    type: 'director',
    label: 'director',
    description: 'directorDesc',
    accent: 'var(--pg-text-secondary)',
    inputs: [{ id: 'Prompt', label: 'prompt', modality: 'text' }],
    outputs: [{ id: 'Prompt', label: 'directorOut', modality: 'text' }],
    defaultData: () => ({
      model_mid: '',
      skill_id: '',
      system_prompt: '',
      prompt: '',
    }),
  },
  ai_image: {
    type: 'ai_image',
    label: 'image',
    description: 'imageDesc',
    accent: 'var(--pg-success)',
    inputs: [
      { id: 'Prompt', label: 'prompt', modality: 'text' },
      { id: 'Reference Image', label: 'reference', modality: 'image' },
    ],
    outputs: [{ id: 'Image', label: 'imageOut', modality: 'image' }],
    defaultData: () => ({
      model_mid: '',
      ratio: '16:9',
      resolution: '1.5K',
      n: 1,
      prompt: '',
    }),
  },
  ai_video: {
    type: 'ai_video',
    label: 'video',
    description: 'videoDesc',
    accent: 'var(--pg-text-secondary)',
    inputs: [
      { id: 'Prompt', label: 'prompt', modality: 'text' },
      { id: 'Start Frame', label: 'startFrame', modality: 'image' },
    ],
    outputs: [{ id: 'Video', label: 'videoOut', modality: 'video' }],
    defaultData: () => ({
      model_mid: '',
      mode: 'image2video',
      duration: 5,
      ratio: '16:9',
      resolution: '720p',
      generate_audio: true,
      prompt: '',
    }),
  },
  volc_enhance: {
    type: 'volc_enhance',
    label: 'enhance',
    description: 'enhanceDesc',
    accent: 'var(--pg-warning)',
    inputs: [{ id: 'Input', label: 'input', modality: 'any' }],
    outputs: [{ id: 'Output', label: 'enhanceOut', modality: 'any' }],
    defaultData: () => ({
      mode: 'enhance_image',
      resolution: '2K',
      frame_interp: false,
    }),
  },
  preview: {
    type: 'preview',
    label: 'preview',
    description: 'previewDesc',
    accent: 'var(--pg-accent)',
    inputs: [{ id: 'Input', label: 'previewIn', modality: 'any' }],
    outputs: [],
    defaultData: () => ({}),
  },
};

export const WF_NODE_LIST: WFNodeMeta[] = [
  WF_NODE_METAS.prompt,
  WF_NODE_METAS.asset,
  WF_NODE_METAS.director,
  WF_NODE_METAS.ai_image,
  WF_NODE_METAS.ai_video,
  WF_NODE_METAS.volc_enhance,
  WF_NODE_METAS.preview,
];

export function resolvePortModality(node: WFNode | undefined, direction: 'in' | 'out', handleId: string): WFPortModality {
  if (!node) return 'any';
  if (node.type === 'asset' && direction === 'out') {
    const mt = String(node.data?.media_type || '');
    if (mt === 'image' || mt === 'video' || mt === 'audio') return mt;
    return 'any';
  }
  if (node.type === 'volc_enhance') return node.data.mode === 'enhance_video' ? 'video' : 'image';
  const meta = WF_NODE_METAS[node.type];
  if (!meta) return 'any';
  const ports = direction === 'in' ? meta.inputs : meta.outputs;
  const found = ports.find((p) => p.id === handleId);
  return found?.modality || 'any';
}

export function getPortOffsetY(node: WFNode, direction: 'in' | 'out', handleId: string): number {
  const meta = WF_NODE_METAS[node.type];
  const ports = direction === 'in' ? meta?.inputs || [] : meta?.outputs || [];
  const idx = Math.max(0, ports.findIndex((p) => p.id === handleId));
  return WF_PORT_TOP_OFFSET + idx * WF_PORT_ROW_HEIGHT + WF_PORT_ROW_HEIGHT / 2;
}

function linkedNodes(start: string, edges: WFEdge[], reverse = false) {
  const adjacent = new Map<string, string[]>();
  for (const edge of edges) {
    const from = reverse ? edge.target : edge.source;
    if (!adjacent.has(from)) adjacent.set(from, []);
    adjacent.get(from)!.push(reverse ? edge.source : edge.target);
  }
  const found = new Set([start]);
  for (const id of found) {
    for (const next of adjacent.get(id) || []) found.add(next);
  }
  return found;
}

export function createsCycle(_nodes: WFNode[], edges: WFEdge[], sourceId: string, targetId: string): boolean {
  return linkedNodes(targetId, edges).has(sourceId);
}

// A touch picker considers every possible source on each edit. Compute the
// target's descendants and occupied slots once, rather than walking the graph
// again for every candidate port.
function checkConnection(target: WFNode, edges: WFEdge[]) {
  const blocked = linkedNodes(target.id, edges);
  const occupied = new Set<string>();
  const taken = new Set<string>();
  for (const edge of edges) {
    if (edge.target !== target.id) continue;
    occupied.add(edge.targetHandle);
    taken.add(JSON.stringify([edge.source, edge.sourceHandle, edge.targetHandle]));
  }
  return (source: WFNode, output: string, input: string) => {
    if (blocked.has(source.id)) return 'cycle';
    if (taken.has(JSON.stringify([source.id, output, input]))) return 'duplicateEdge';
    if (singleInput(input) && occupied.has(input)) return 'occupied';
    if (!portsMatch(source, output, target, input)) return 'mismatch';
  };
}

export function connectionOptions(nodes: WFNode[], edges: WFEdge[], target: WFNode) {
  const check = checkConnection(target, edges);
  return WF_NODE_METAS[target.type].inputs.flatMap(input =>
    nodes.flatMap(source => WF_NODE_METAS[source.type].outputs
      .filter(output => !check(source, output.id, input.id))
      .map(output => ({ source, output, input }))));
}

export function canConnect(
  nodes: WFNode[],
  edges: WFEdge[],
  sourceId: string,
  sourceHandle: string,
  targetId: string,
  targetHandle: string,
): { ok: boolean; reason?: string } {
  const src = nodes.find((n) => n.id === sourceId);
  const dst = nodes.find((n) => n.id === targetId);
  if (!src || !dst || !hasPorts(src, sourceHandle, dst, targetHandle)) return { ok: false, reason: 'invalidEdge' };
  const reason = checkConnection(dst, edges)(src, sourceHandle, targetHandle);
  return reason ? { ok: false, reason } : { ok: true };
}

function singleInput(handle: string) {
  return handle === 'Input' || handle === 'Start Frame';
}

function hasPorts(src: WFNode, output: string, dst: WFNode, input: string) {
  return WF_NODE_METAS[src.type].outputs.some(p => p.id === output)
    && WF_NODE_METAS[dst.type].inputs.some(p => p.id === input);
}

export function portsMatch(src: WFNode, output: string, dst: WFNode, input: string) {
  const from = resolvePortModality(src, 'out', output);
  const to = resolvePortModality(dst, 'in', input);
  return from === 'any' || to === 'any' || from === to;
}

export function topologicalSort(nodes: WFNode[], edges: WFEdge[], subsetIds?: Set<string>): string[] {
  const activeNodes = subsetIds ? nodes.filter((n) => subsetIds.has(n.id)) : nodes;
  const activeSet = new Set(activeNodes.map((n) => n.id));
  const inDegree = new Map<string, number>();
  const adj = new Map<string, string[]>();

  for (const n of activeNodes) {
    inDegree.set(n.id, 0);
    adj.set(n.id, []);
  }
  for (const e of edges) {
    if (!activeSet.has(e.source) || !activeSet.has(e.target)) continue;
    adj.get(e.source)!.push(e.target);
    inDegree.set(e.target, (inDegree.get(e.target) || 0) + 1);
  }

  const queue: string[] = [];
  for (const n of activeNodes) {
    if ((inDegree.get(n.id) || 0) === 0) queue.push(n.id);
  }

  const ordered: string[] = [];
  for (let cursor = 0; cursor < queue.length; cursor++) {
    const id = queue[cursor];
    ordered.push(id);
    for (const next of adj.get(id) || []) {
      const deg = (inDegree.get(next) || 0) - 1;
      inDegree.set(next, deg);
      if (deg === 0) queue.push(next);
    }
  }

  if (ordered.length !== activeNodes.length) {
    throw new Error('cycle');
  }
  return ordered;
}

export function collectAncestors(targetId: string, edges: WFEdge[]): Set<string> {
  return linkedNodes(targetId, edges, true);
}

export function autoLayoutGraph(nodes: WFNode[], edges: WFEdge[]): WFNode[] {
  if (nodes.length === 0) return nodes;
  const order = (() => {
    try {
      return topologicalSort(nodes, edges);
    } catch {
      return nodes.map((n) => n.id);
    }
  })();

  const levelMap = new Map<string, number>();
  for (const id of order) {
    let maxParent = -1;
    for (const e of edges) {
      if (e.target === id && levelMap.has(e.source)) {
        maxParent = Math.max(maxParent, levelMap.get(e.source)!);
      }
    }
    levelMap.set(id, maxParent + 1);
  }

  const layers = new Map<number, string[]>();
  for (const id of order) {
    const lv = levelMap.get(id) || 0;
    if (!layers.has(lv)) layers.set(lv, []);
    layers.get(lv)!.push(id);
  }

  const nodeById = new Map(nodes.map((n) => [n.id, n]));
  const colGap = 350;
  const rowGap = 260;
  const laidOut: WFNode[] = [];

  for (const [lv, ids] of Array.from(layers.entries()).sort((a, b) => a[0] - b[0])) {
    const startY = Math.max(80, 260 - ((ids.length - 1) * rowGap) / 2);
    ids.forEach((id, idx) => {
      const orig = nodeById.get(id);
      if (orig) {
        laidOut.push({
          ...orig,
          x: 80 + lv * colGap,
          y: Math.round(startY + idx * rowGap),
        });
      }
    });
  }
  return laidOut;
}

export function defaultCanvasData(): WFCanvasData {
  return {
    nodes: [],
    edges: [],
    viewport: { x: 0, y: 0, zoom: 1 },
  };
}

export const MIN_ZOOM = 0.05;
export const MAX_ZOOM = 1.8;
export const MAX_CANVAS_BYTES = 2 * 1024 * 1024;

// Step editing has no visible canvas center. Append beyond the rightmost
// node so an edit on the phone never rearranges the desktop graph.
export function nextStepPosition(nodes: WFNode[]) {
  if (!nodes.length) return { x: 64, y: 96 };
  const right = nodes.reduce((a, b) => a.x > b.x ? a : b);
  return { x: right.x + WF_NODE_WIDTH + 64, y: right.y };
}

export function fitGraph(nodes: WFNode[], width: number, height: number): WFViewport {
  if (!nodes.length || !width || !height) return defaultCanvasData().viewport;
  const left = Math.min(...nodes.map(n => n.x));
  const top = Math.min(...nodes.map(n => n.y));
  const right = Math.max(...nodes.map(n => n.x)) + WF_NODE_WIDTH;
  const bottom = Math.max(...nodes.map(n => n.y)) + 232;
  // Leave the bottom control strip unobstructed.
  const zoom = Math.min(1, Math.max(MIN_ZOOM,
    Math.min((width - 40) / (right - left), (height - 90) / (bottom - top))));
  return { x: (width - (left + right) * zoom) / 2, y: (height - 50 - (top + bottom) * zoom) / 2, zoom };
}

export function initialViewport(nodes: WFNode[], view: WFViewport, width: number, height: number) {
  const visible = nodes.some(node => {
    const x = view.x + (node.x + WF_NODE_WIDTH / 2) * view.zoom;
    const y = view.y + (node.y + WF_HEADER_HEIGHT / 2) * view.zoom;
    return x > 0 && x < width && y > 0 && y < height - 48;
  });
  return visible && (view.x !== 0 || view.y !== 0) ? view : fitGraph(nodes, width, height);
}

function validId(id: unknown): id is string {
  return typeof id === 'string' && id.trim() !== '' && !Object.hasOwn(Object.prototype, id);
}

// Do not silently drop unsupported nodes or edges. A partial import would be
// saved over the user's original canvas by the editor's automatic save.
export function parseCanvasData(raw: string | WFCanvasData): WFCanvasData {
  const source = typeof raw === 'string' ? raw : JSON.stringify(raw);
  if (new TextEncoder().encode(source).length > MAX_CANVAS_BYTES) throw new Error('canvasLimit');
  const obj = JSON.parse(source);
  if (!Array.isArray(obj?.nodes) || !Array.isArray(obj?.edges)) throw new Error('invalidCanvas');
  const nodes: WFNode[] = obj.nodes;
  const edges: WFEdge[] = obj.edges;
  const byId = new Map<string, WFNode>();
  for (const n of nodes) {
    if (!validId(n?.id) || byId.has(n.id) || typeof n.type !== 'string' || !Object.hasOwn(WF_NODE_METAS, n.type)
      || !Number.isFinite(n.x) || !Number.isFinite(n.y) || (n.label != null && typeof n.label !== 'string')
      || !n.data || typeof n.data !== 'object' || Array.isArray(n.data)
      || Object.values(n.data).some(value => value !== null && typeof value === 'object')) {
      throw new Error('invalidCanvas');
    }
    byId.set(n.id, n);
  }
  const ids = new Set<string>();
  const slots = new Set<string>();
  for (const e of edges) {
    const src = byId.get(e?.source);
    const dst = byId.get(e?.target);
    if (!validId(e?.id) || ids.has(e.id) || !src || !dst || !hasPorts(src, e.sourceHandle, dst, e.targetHandle)) {
      throw new Error('invalidCanvas');
    }
    const slot = JSON.stringify(singleInput(e.targetHandle)
      ? [e.target, e.targetHandle] : [e.source, e.sourceHandle, e.target, e.targetHandle]);
    if (slots.has(slot)) throw new Error('occupied');
    ids.add(e.id);
    slots.add(slot);
  }
  topologicalSort(nodes, edges);
  const vp = obj.viewport || {};
  return { nodes, edges, viewport: {
    x: Number.isFinite(vp.x) ? vp.x : 0,
    y: Number.isFinite(vp.y) ? vp.y : 0,
    zoom: Number.isFinite(vp.zoom) ? Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, vp.zoom)) : 1,
  } };
}

// Legacy picker nodes held a file id and a transient URL without creating a
// workflow link. Only a saved, owned workflow can nominate ids for migration.
export function legacyAssetIds(nodes: WFNode[], linked: PGAsset[]) {
  const ids = new Set<number>();
  const linkedIds = new Set(linked.map(asset => asset.id));
  for (const { type, data } of nodes) {
    if (type === 'asset' && data.url && Number.isSafeInteger(data.asset_id) && data.asset_id > 0
      && !linkedIds.has(data.asset_id)) ids.add(data.asset_id);
  }
  return [...ids];
}

// Resolve fresh per-user URLs from the authenticated workflow endpoint. Never
// send arbitrary URLs from an imported canvas on to generation providers.
export function resolveAssetNodes(nodes: WFNode[], assets: PGAsset[]) {
  const byId = new Map(assets.filter(a => a.status === 'done' && a.file_url).map(a => [a.id, a]));
  return nodes.map(n => {
    if (n.type !== 'asset') return n;
    const asset = byId.get(n.data.asset_id);
    return { ...n, data: { ...n.data, url: asset?.file_url || '',
      media_type: asset?.media_type || n.data.media_type || 'image' } };
  });
}

export function canvasForSave(canvas: WFCanvasData): WFCanvasData {
  return { nodes: resolveAssetNodes(canvas.nodes, []), edges: canvas.edges, viewport: canvas.viewport };
}

export function serializeCanvasData(data: WFCanvasData): string {
  return JSON.stringify(canvasForSave(data));
}

export interface WFTemplate {
  key: string;
  name: string;
  description: string;
  accent: string;
  nodes: WFNode[];
  edges: WFEdge[];
}

export const WORKFLOW_TEMPLATES: WFTemplate[] = [
  {
    key: 'text-to-image-basic',
    name: 'templateImage',
    description: 'templateImageDesc',
    accent: 'var(--pg-success)',
    nodes: [
      {
        id: 'n_prompt_1',
        type: 'prompt',
        label: 'prompt',
        x: 80,
        y: 160,
        data: { text: 'coffeePrompt' },
      },
      {
        id: 'n_image_1',
        type: 'ai_image',
        label: 'image',
        x: 430,
        y: 140,
        data: { ...WF_NODE_METAS.ai_image.defaultData(), ratio: '16:9', resolution: '1.5K' },
      },
      {
        id: 'n_preview_1',
        type: 'preview',
        label: 'preview',
        x: 780,
        y: 160,
        data: {},
      },
    ],
    edges: [
      { id: 'e_1', source: 'n_prompt_1', sourceHandle: 'Prompt', target: 'n_image_1', targetHandle: 'Prompt' },
      { id: 'e_2', source: 'n_image_1', sourceHandle: 'Image', target: 'n_preview_1', targetHandle: 'Input' },
    ],
  },
  {
    key: 'director-to-video',
    name: 'templateVideo',
    description: 'templateVideoDesc',
    accent: 'var(--pg-text-secondary)',
    nodes: [
      {
        id: 'n_prompt_1',
        type: 'prompt',
        label: 'prompt',
        x: 60,
        y: 180,
        data: { text: 'catPrompt' },
      },
      {
        id: 'n_dir_1',
        type: 'director',
        label: 'director',
        x: 390,
        y: 160,
        data: WF_NODE_METAS.director.defaultData(),
      },
      {
        id: 'n_img_1',
        type: 'ai_image',
        label: 'image',
        x: 720,
        y: 80,
        data: { ...WF_NODE_METAS.ai_image.defaultData(), ratio: '16:9' },
      },
      {
        id: 'n_vid_1',
        type: 'ai_video',
        label: 'video',
        x: 1050,
        y: 180,
        data: { ...WF_NODE_METAS.ai_video.defaultData(), duration: 5, ratio: '16:9', resolution: '720p' },
      },
      {
        id: 'n_prev_1',
        type: 'preview',
        label: 'preview',
        x: 1380,
        y: 200,
        data: {},
      },
    ],
    edges: [
      { id: 'e_1', source: 'n_prompt_1', sourceHandle: 'Prompt', target: 'n_dir_1', targetHandle: 'Prompt' },
      { id: 'e_2', source: 'n_dir_1', sourceHandle: 'Prompt', target: 'n_img_1', targetHandle: 'Prompt' },
      { id: 'e_3', source: 'n_dir_1', sourceHandle: 'Prompt', target: 'n_vid_1', targetHandle: 'Prompt' },
      { id: 'e_4', source: 'n_img_1', sourceHandle: 'Image', target: 'n_vid_1', targetHandle: 'Start Frame' },
      { id: 'e_5', source: 'n_vid_1', sourceHandle: 'Video', target: 'n_prev_1', targetHandle: 'Input' },
    ],
  },
  {
    key: 'asset-super-enhance',
    name: 'templateEnhance',
    description: 'templateEnhanceDesc',
    accent: 'var(--pg-warning)',
    nodes: [
      {
        id: 'n_asset_1',
        type: 'asset',
        label: 'asset',
        x: 80,
        y: 160,
        data: WF_NODE_METAS.asset.defaultData(),
      },
      {
        id: 'n_enh_1',
        type: 'volc_enhance',
        label: 'enhance',
        x: 430,
        y: 160,
        data: { mode: 'enhance_image', resolution: '2K', frame_interp: false },
      },
      {
        id: 'n_prev_1',
        type: 'preview',
        label: 'preview',
        x: 780,
        y: 160,
        data: {},
      },
    ],
    edges: [
      { id: 'e_1', source: 'n_asset_1', sourceHandle: 'Image', target: 'n_enh_1', targetHandle: 'Input' },
      { id: 'e_2', source: 'n_enh_1', sourceHandle: 'Output', target: 'n_prev_1', targetHandle: 'Input' },
    ],
  },
];
