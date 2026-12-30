import type { WFCanvasData, WFEdge, WFNode, WFNodeKind, WFPortModality } from '../services/pg2026Api';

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
export const WF_PORT_TOP_OFFSET = 50;
export const WF_PORT_ROW_HEIGHT = 28;

export const WF_MODALITY_COLOR: Record<WFPortModality, string> = {
  text: '#3b82f6',
  image: '#10b981',
  video: '#8b5cf6',
  audio: '#f59e0b',
  any: '#94a3b8',
};

export const WF_NODE_METAS: Record<WFNodeKind, WFNodeMeta> = {
  prompt: {
    type: 'prompt',
    label: '文本',
    description: '输入提示词或脚本内容',
    accent: '#3b82f6',
    inputs: [],
    outputs: [{ id: 'Prompt', label: '提示词', modality: 'text' }],
    defaultData: () => ({ text: '' }),
  },
  asset: {
    type: 'asset',
    label: '素材',
    description: '从资产库引用图片/视频/音频',
    accent: '#10b981',
    inputs: [],
    outputs: [{ id: 'Image', label: '素材输出', modality: 'any' }],
    defaultData: () => ({ asset_id: null, url: '', name: '', media_type: 'image' }),
  },
  director: {
    type: 'director',
    label: '导演台',
    description: 'LLM 扩写与分镜提示词加工',
    accent: '#06b6d4',
    inputs: [{ id: 'Prompt', label: '提示词', modality: 'text' }],
    outputs: [{ id: 'Prompt', label: '扩写提示词', modality: 'text' }],
    defaultData: () => ({
      model_mid: '',
      skill_id: '',
      system_prompt: '你是一名电影级视觉导演。请将用户的简短描述扩写为画面细节丰富、光影构图明确、可直接用于图像或视频生成的中文提示词。仅返回最终提示词正文。',
      prompt: '',
    }),
  },
  ai_image: {
    type: 'ai_image',
    label: '图片',
    description: '调用文生图/图生图模型',
    accent: '#22c55e',
    inputs: [
      { id: 'Prompt', label: '提示词', modality: 'text' },
      { id: 'Reference Image', label: '参考图', modality: 'image' },
    ],
    outputs: [{ id: 'Image', label: '图片输出', modality: 'image' }],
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
    label: '视频',
    description: '调用文生视频/图生视频模型',
    accent: '#8b5cf6',
    inputs: [
      { id: 'Prompt', label: '提示词', modality: 'text' },
      { id: 'Start Frame', label: '首帧/参考图', modality: 'image' },
    ],
    outputs: [{ id: 'Video', label: '视频输出', modality: 'video' }],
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
    label: '火山画质增强',
    description: '图片超分、抠图或视频增强',
    accent: '#f59e0b',
    inputs: [{ id: 'Input', label: '输入媒体', modality: 'any' }],
    outputs: [{ id: 'Output', label: '增强输出', modality: 'any' }],
    defaultData: () => ({
      mode: 'enhance_image',
      resolution: '2K',
      frame_interp: false,
    }),
  },
  preview: {
    type: 'preview',
    label: '预览',
    description: '展示上游文本/图片/视频结果',
    accent: '#ec4899',
    inputs: [{ id: 'Input', label: '预览输入', modality: 'any' }],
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

export function createsCycle(nodes: WFNode[], edges: WFEdge[], sourceId: string, targetId: string): boolean {
  if (sourceId === targetId) return true;
  const adj = new Map<string, string[]>();
  for (const n of nodes) adj.set(n.id, []);
  for (const e of edges) {
    if (!adj.has(e.source)) adj.set(e.source, []);
    adj.get(e.source)!.push(e.target);
  }
  // Check if sourceId is reachable from targetId
  const queue: string[] = [targetId];
  const visited = new Set<string>([targetId]);
  while (queue.length > 0) {
    const cur = queue.shift()!;
    for (const next of adj.get(cur) || []) {
      if (next === sourceId) return true;
      if (!visited.has(next)) {
        visited.add(next);
        queue.push(next);
      }
    }
  }
  return false;
}

export function canConnect(
  nodes: WFNode[],
  edges: WFEdge[],
  sourceId: string,
  sourceHandle: string,
  targetId: string,
  targetHandle: string,
): { ok: boolean; reason?: string } {
  if (!sourceId || !targetId) return { ok: false, reason: '无效的连接端点' };
  if (sourceId === targetId) return { ok: false, reason: '不能将节点连接到自身' };
  const duplicate = edges.some(
    (e) =>
      e.source === sourceId &&
      e.sourceHandle === sourceHandle &&
      e.target === targetId &&
      e.targetHandle === targetHandle,
  );
  if (duplicate) return { ok: false, reason: '该连线已存在' };

  const srcNode = nodes.find((n) => n.id === sourceId);
  const dstNode = nodes.find((n) => n.id === targetId);
  if (!srcNode || !dstNode) return { ok: false, reason: '节点不存在' };

  const srcMod = resolvePortModality(srcNode, 'out', sourceHandle);
  const dstMod = resolvePortModality(dstNode, 'in', targetHandle);
  if (srcMod !== 'any' && dstMod !== 'any' && srcMod !== dstMod) {
    return { ok: false, reason: `类型不匹配：无法将「${srcMod}」连接到「${dstMod}」` };
  }

  if (createsCycle(nodes, edges, sourceId, targetId)) {
    return { ok: false, reason: '不能形成循环依赖（环路）' };
  }
  return { ok: true };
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
  while (queue.length > 0) {
    const id = queue.shift()!;
    ordered.push(id);
    for (const next of adj.get(id) || []) {
      const deg = (inDegree.get(next) || 0) - 1;
      inDegree.set(next, deg);
      if (deg === 0) queue.push(next);
    }
  }

  if (ordered.length !== activeNodes.length) {
    throw new Error('工作流存在循环依赖，无法执行，请检查节点连线。');
  }
  return ordered;
}

export function collectAncestors(targetId: string, edges: WFEdge[]): Set<string> {
  const result = new Set<string>([targetId]);
  const stack = [targetId];
  while (stack.length > 0) {
    const cur = stack.pop()!;
    for (const e of edges) {
      if (e.target === cur && !result.has(e.source)) {
        result.add(e.source);
        stack.push(e.source);
      }
    }
  }
  return result;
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
  const rowGap = 220;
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

export function parseCanvasData(raw: string | WFCanvasData | undefined | null): WFCanvasData {
  if (!raw) return defaultCanvasData();
  const obj =
    typeof raw === 'string'
      ? (() => {
          try {
            return JSON.parse(raw);
          } catch {
            return null;
          }
        })()
      : raw;
  if (!obj || typeof obj !== 'object') return defaultCanvasData();
  const nodes = Array.isArray(obj.nodes)
    ? obj.nodes.filter((n: any) => n && typeof n.id === 'string' && n.type in WF_NODE_METAS)
    : [];
  const edges = Array.isArray(obj.edges)
    ? obj.edges.filter((e: any) => e && typeof e.id === 'string' && typeof e.source === 'string' && typeof e.target === 'string')
    : [];
  const vp = obj.viewport || {};
  return {
    nodes,
    edges,
    viewport: {
      x: Number.isFinite(vp.x) ? Number(vp.x) : 0,
      y: Number.isFinite(vp.y) ? Number(vp.y) : 0,
      zoom: Number.isFinite(vp.zoom) ? Math.min(1.8, Math.max(0.35, Number(vp.zoom))) : 1,
    },
  };
}

export function serializeCanvasData(data: WFCanvasData): string {
  return JSON.stringify(data);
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
    name: '文生图基础流',
    description: '输入提示词，生成高质量图片并在预览节点实时展示。',
    accent: '#22c55e',
    nodes: [
      {
        id: 'n_prompt_1',
        type: 'prompt',
        label: '画面提示词',
        x: 80,
        y: 160,
        data: { text: '极简北欧风咖啡店室内，晨光透过落地窗洒在原木桌面上，柔和景深，电影感摄影' },
      },
      {
        id: 'n_image_1',
        type: 'ai_image',
        label: '图片生成',
        x: 430,
        y: 140,
        data: { ...WF_NODE_METAS.ai_image.defaultData(), ratio: '16:9', resolution: '1.5K' },
      },
      {
        id: 'n_preview_1',
        type: 'preview',
        label: '成品预览',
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
    name: '导演台扩写 → 图生视频',
    description: '从一句话创意出发，经导演台扩写、出图定帧，再生成动态视频。',
    accent: '#8b5cf6',
    nodes: [
      {
        id: 'n_prompt_1',
        type: 'prompt',
        label: '原始创意',
        x: 60,
        y: 180,
        data: { text: '赛博朋克雨夜东京小巷，一只机械橘猫跃过发光霓虹灯牌' },
      },
      {
        id: 'n_dir_1',
        type: 'director',
        label: '导演台扩写',
        x: 390,
        y: 160,
        data: WF_NODE_METAS.director.defaultData(),
      },
      {
        id: 'n_img_1',
        type: 'ai_image',
        label: '首帧生成',
        x: 720,
        y: 80,
        data: { ...WF_NODE_METAS.ai_image.defaultData(), ratio: '16:9' },
      },
      {
        id: 'n_vid_1',
        type: 'ai_video',
        label: '动态视频',
        x: 1050,
        y: 180,
        data: { ...WF_NODE_METAS.ai_video.defaultData(), duration: 5, ratio: '16:9', resolution: '720p' },
      },
      {
        id: 'n_prev_1',
        type: 'preview',
        label: '视频预览',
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
    name: '素材超清画质增强流',
    description: '引用资产库素材，一键超分/抠图/画质增强并预览对比结果。',
    accent: '#f59e0b',
    nodes: [
      {
        id: 'n_asset_1',
        type: 'asset',
        label: '源素材',
        x: 80,
        y: 160,
        data: WF_NODE_METAS.asset.defaultData(),
      },
      {
        id: 'n_enh_1',
        type: 'volc_enhance',
        label: '画质增强',
        x: 430,
        y: 160,
        data: { mode: 'enhance_image', resolution: '2K', frame_interp: false },
      },
      {
        id: 'n_prev_1',
        type: 'preview',
        label: '增强预览',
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
