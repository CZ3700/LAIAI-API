import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  App,
  Button,
  Drawer,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Radio,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  Tooltip,
} from 'antd';
import {
  AimOutlined,
  ArrowLeftOutlined,
  CaretRightOutlined,
  CheckCircleOutlined,
  CloseCircleOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EyeOutlined,
  FolderOpenOutlined,
  LayoutOutlined,
  LoadingOutlined,
  MinusOutlined,
  NodeIndexOutlined,
  PictureOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  RedoOutlined,
  SaveOutlined,
  StopOutlined,
  ThunderboltOutlined,
  UndoOutlined,
  UploadOutlined,
  VideoCameraOutlined,
  FileTextOutlined,
  RobotOutlined,
} from '@ant-design/icons';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { usePlayground2026 } from '../context/Playground2026Context';
import {
  pgApi,
  translatePGError,
  type PGAsset,
  type PGWorkflow,
  type WFCanvasData,
  type WFEdge,
  type WFNode,
  type WFNodeKind,
  type WFViewport,
} from '../services/pg2026Api';
import {
  WF_MODALITY_COLOR,
  WF_NODE_LIST,
  WF_NODE_METAS,
  WF_NODE_WIDTH,
  WF_HEADER_HEIGHT,
  WF_PORT_ROW_HEIGHT,
  WF_PORT_TOP_OFFSET,
  autoLayoutGraph,
  canConnect,
  collectAncestors,
  getPortOffsetY,
  parseCanvasData,
  resolvePortModality,
  serializeCanvasData,
  topologicalSort,
} from '../workflows/workflowGraph';
import AssetPickerModal from '../components/AssetPickerModal';
import MediaPreviewModal from '../components/MediaPreviewModal';

interface NodeRuntimeOutput {
  modality: 'text' | 'image' | 'video' | 'audio' | 'any';
  text?: string;
  url?: string;
  asset?: PGAsset;
}

type NodeStatus = 'idle' | 'running' | 'done' | 'error';

interface ConnectDrag {
  sourceId: string;
  sourceHandle: string;
  startX: number;
  startY: number;
  curX: number;
  curY: number;
}

function renderNodeIcon(type: WFNodeKind) {
  switch (type) {
    case 'prompt':
      return <FileTextOutlined />;
    case 'asset':
      return <FolderOpenOutlined />;
    case 'director':
      return <RobotOutlined />;
    case 'ai_image':
      return <PictureOutlined />;
    case 'ai_video':
      return <VideoCameraOutlined />;
    case 'volc_enhance':
      return <ThunderboltOutlined />;
    case 'preview':
      return <EyeOutlined />;
  }
}

function makeEdgePath(x1: number, y1: number, x2: number, y2: number): string {
  const dx = Math.max(60, Math.abs(x2 - x1) * 0.5);
  return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
}

function newId(prefix: string): string {
  return `${prefix}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 7)}`;
}

const WorkflowEditorView: React.FC<{ workflowId: number }> = ({ workflowId }) => {
  const navigate = useNavigate();
  const { message } = App.useApp();
  const { modelsByType, skills, promptOptimizeEnabled, errorMappings, refreshStorageStats, bumpAssetsVersion } =
    usePlayground2026();

  const chatModels = useMemo(() => modelsByType('chat'), [modelsByType]);
  const imageModels = useMemo(() => modelsByType('image'), [modelsByType]);
  const videoModels = useMemo(() => modelsByType('video'), [modelsByType]);

  const [isMobile, setIsMobile] = useState(() => window.innerWidth <= 960);
  const [loading, setLoading] = useState(true);
  const [workflow, setWorkflow] = useState<PGWorkflow | null>(null);
  const [title, setTitle] = useState('未命名工作流');
  const [attachedAssets, setAttachedAssets] = useState<PGAsset[]>([]);

  const [nodes, setNodes] = useState<WFNode[]>([]);
  const [edges, setEdges] = useState<WFEdge[]>([]);
  const [viewport, setViewport] = useState<WFViewport>({ x: 0, y: 0, zoom: 1 });

  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  const [selectedEdgeId, setSelectedEdgeId] = useState<string | null>(null);

  const [saveState, setSaveState] = useState<'saved' | 'dirty' | 'saving' | 'error'>('saved');
  const [paletteOpen, setPaletteOpen] = useState(() => window.innerWidth > 960);
  const [assetsDrawerOpen, setAssetsDrawerOpen] = useState(false);
  const [ioModalOpen, setIoModalOpen] = useState(false);
  const [ioText, setIoText] = useState('');
  const [assetPickerNodeId, setAssetPickerNodeId] = useState<string | null>(null);
  const [previewAsset, setPreviewAsset] = useState<PGAsset | null>(null);

  // Execution state
  const [running, setRunning] = useState(false);
  const [nodeStatus, setNodeStatus] = useState<Record<string, NodeStatus>>({});
  const [nodeOutputs, setNodeOutputs] = useState<Record<string, NodeRuntimeOutput>>({});
  const [nodeErrors, setNodeErrors] = useState<Record<string, string>>({});
  const abortRef = useRef<AbortController | null>(null);

  // Undo / Redo history (nodes + edges snapshots)
  const historyRef = useRef<{ stack: Array<{ nodes: WFNode[]; edges: WFEdge[] }>; index: number }>({
    stack: [],
    index: -1,
  });
  const [histFlags, setHistFlags] = useState({ canUndo: false, canRedo: false });

  // Pointer interaction refs
  const canvasRef = useRef<HTMLDivElement>(null);
  const panRef = useRef<{ startClientX: number; startClientY: number; startX: number; startY: number } | null>(null);
  const nodeDragRef = useRef<{ nodeId: string; startClientX: number; startClientY: number; origX: number; origY: number } | null>(null);
  const [connectDrag, setConnectDrag] = useState<ConnectDrag | null>(null);
  const hydratedRef = useRef(false);
  const autoSaveTimerRef = useRef<number | null>(null);

  const latestRef = useRef({ nodes, edges, viewport, title, workflow });
  latestRef.current = { nodes, edges, viewport, title, workflow };

  useEffect(() => {
    const onResize = () => setIsMobile(window.innerWidth <= 960);
    window.addEventListener('resize', onResize, { passive: true });
    return () => window.removeEventListener('resize', onResize);
  }, []);

  const syncHistFlags = () => {
    const h = historyRef.current;
    setHistFlags({ canUndo: h.index > 0, canRedo: h.index < h.stack.length - 1 });
  };

  const pushHistory = useCallback((nextNodes: WFNode[], nextEdges: WFEdge[]) => {
    const h = historyRef.current;
    const snap = {
      nodes: JSON.parse(JSON.stringify(nextNodes)) as WFNode[],
      edges: JSON.parse(JSON.stringify(nextEdges)) as WFEdge[],
    };
    h.stack = h.stack.slice(0, h.index + 1);
    h.stack.push(snap);
    if (h.stack.length > 30) {
      h.stack.shift();
    } else {
      h.index += 1;
    }
    syncHistFlags();
  }, []);

  const markDirty = useCallback(() => {
    if (!hydratedRef.current) return;
    setSaveState('dirty');
  }, []);

  const loadWorkflow = useCallback(async () => {
    setLoading(true);
    hydratedRef.current = false;
    try {
      const res = await pgApi.getWorkflow(workflowId);
      const wf = res.workflow;
      const parsed = parseCanvasData(wf.canvas_data);
      setWorkflow(wf);
      setTitle(wf.name || '未命名工作流');
      setAttachedAssets(Array.isArray(res.assets) ? res.assets : []);
      setNodes(parsed.nodes);
      setEdges(parsed.edges);
      setViewport(parsed.viewport);
      setSelectedNodeId(null);
      setSelectedEdgeId(null);
      setNodeStatus({});
      setNodeOutputs({});
      setNodeErrors({});
      historyRef.current = {
        stack: [
          {
            nodes: JSON.parse(JSON.stringify(parsed.nodes)),
            edges: JSON.parse(JSON.stringify(parsed.edges)),
          },
        ],
        index: 0,
      };
      syncHistFlags();
      setSaveState('saved');
      window.setTimeout(() => {
        hydratedRef.current = true;
      }, 50);
    } catch (e: any) {
      message.error(e?.response?.data?.error?.message || '加载工作流失败');
      navigate('/playground-2026/workflows');
    } finally {
      setLoading(false);
    }
  }, [workflowId, message, navigate]);

  useEffect(() => {
    void loadWorkflow();
  }, [loadWorkflow]);

  const handleSave = useCallback(
    async (silent = false) => {
      const snap = latestRef.current;
      if (!snap.workflow) return;
      if (autoSaveTimerRef.current) {
        window.clearTimeout(autoSaveTimerRef.current);
        autoSaveTimerRef.current = null;
      }
      setSaveState('saving');
      try {
        const canvas: WFCanvasData = {
          nodes: snap.nodes,
          edges: snap.edges,
          viewport: snap.viewport,
        };
        const updated = await pgApi.updateWorkflow(snap.workflow.id, {
          name: snap.title.trim() || '未命名工作流',
          canvas_data: serializeCanvasData(canvas),
        });
        setWorkflow(updated);
        setSaveState('saved');
        if (!silent) message.success('工作流已保存');
      } catch (e: any) {
        setSaveState('error');
        if (!silent) message.error(e?.response?.data?.error?.message || '保存失败');
      }
    },
    [message],
  );

  // Debounced auto-save
  useEffect(() => {
    if (!hydratedRef.current || saveState !== 'dirty') return;
    if (autoSaveTimerRef.current) window.clearTimeout(autoSaveTimerRef.current);
    autoSaveTimerRef.current = window.setTimeout(() => {
      void handleSave(true);
    }, 1500);
    return () => {
      if (autoSaveTimerRef.current) window.clearTimeout(autoSaveTimerRef.current);
    };
  }, [nodes, edges, title, saveState, handleSave]);

  const handleUndo = useCallback(() => {
    const h = historyRef.current;
    if (h.index <= 0) return;
    h.index -= 1;
    const snap = h.stack[h.index];
    setNodes(JSON.parse(JSON.stringify(snap.nodes)));
    setEdges(JSON.parse(JSON.stringify(snap.edges)));
    syncHistFlags();
    markDirty();
  }, [markDirty]);

  const handleRedo = useCallback(() => {
    const h = historyRef.current;
    if (h.index >= h.stack.length - 1) return;
    h.index += 1;
    const snap = h.stack[h.index];
    setNodes(JSON.parse(JSON.stringify(snap.nodes)));
    setEdges(JSON.parse(JSON.stringify(snap.edges)));
    syncHistFlags();
    markDirty();
  }, [markDirty]);

  const handleDeleteSelected = useCallback(() => {
    if (selectedEdgeId) {
      const nextEdges = edges.filter((e) => e.id !== selectedEdgeId);
      setEdges(nextEdges);
      setSelectedEdgeId(null);
      pushHistory(nodes, nextEdges);
      markDirty();
      return;
    }
    if (selectedNodeId) {
      const nextNodes = nodes.filter((n) => n.id !== selectedNodeId);
      const nextEdges = edges.filter((e) => e.source !== selectedNodeId && e.target !== selectedNodeId);
      setNodes(nextNodes);
      setEdges(nextEdges);
      setSelectedNodeId(null);
      pushHistory(nextNodes, nextEdges);
      markDirty();
    }
  }, [selectedEdgeId, selectedNodeId, nodes, edges, pushHistory, markDirty]);

  // Global keyboard shortcuts (guarded against inputs/textareas)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const inEditable =
        target instanceof HTMLInputElement ||
        target instanceof HTMLTextAreaElement ||
        Boolean(target?.isContentEditable);

      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        void handleSave(false);
        return;
      }
      if (inEditable) return;

      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z') {
        e.preventDefault();
        if (e.shiftKey) handleRedo();
        else handleUndo();
        return;
      }
      if (e.key === 'Delete' || e.key === 'Backspace') {
        if (selectedNodeId || selectedEdgeId) {
          e.preventDefault();
          handleDeleteSelected();
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [handleSave, handleUndo, handleRedo, handleDeleteSelected, selectedNodeId, selectedEdgeId]);

  const toCanvasCoords = useCallback((clientX: number, clientY: number) => {
    const rect = canvasRef.current?.getBoundingClientRect();
    if (!rect) return { x: 0, y: 0 };
    const vp = latestRef.current.viewport;
    return {
      x: (clientX - rect.left - vp.x) / vp.zoom,
      y: (clientY - rect.top - vp.y) / vp.zoom,
    };
  }, []);

  const addNode = (type: WFNodeKind) => {
    const meta = WF_NODE_METAS[type];
    const rect = canvasRef.current?.getBoundingClientRect();
    const center = rect
      ? toCanvasCoords(rect.left + rect.width / 2, rect.top + rect.height / 2)
      : { x: 300, y: 200 };
    const offset = (nodes.length % 5) * 26;
    const node: WFNode = {
      id: newId('n'),
      type,
      label: meta.label,
      x: Math.round(center.x - WF_NODE_WIDTH / 2 + offset),
      y: Math.round(center.y - 70 + offset),
      data: meta.defaultData(),
    };
    const nextNodes = [...nodes, node];
    setNodes(nextNodes);
    setSelectedNodeId(node.id);
    setSelectedEdgeId(null);
    pushHistory(nextNodes, edges);
    markDirty();
    if (isMobile) setPaletteOpen(false);
  };

  const updateNodeData = (nodeId: string, patch: Record<string, any>) => {
    setNodes((prev) => prev.map((n) => (n.id === nodeId ? { ...n, data: { ...n.data, ...patch } } : n)));
    markDirty();
  };

  const updateNodeLabel = (nodeId: string, label: string) => {
    setNodes((prev) => prev.map((n) => (n.id === nodeId ? { ...n, label } : n)));
    markDirty();
  };

  const handleFitView = useCallback(() => {
    const rect = canvasRef.current?.getBoundingClientRect();
    if (!rect || nodes.length === 0) {
      setViewport({ x: 0, y: 0, zoom: 1 });
      return;
    }
    let minX = Infinity;
    let minY = Infinity;
    let maxX = -Infinity;
    let maxY = -Infinity;
    for (const n of nodes) {
      minX = Math.min(minX, n.x);
      minY = Math.min(minY, n.y);
      maxX = Math.max(maxX, n.x + WF_NODE_WIDTH);
      maxY = Math.max(maxY, n.y + 180);
    }
    const pad = 72;
    const bw = Math.max(200, maxX - minX + pad * 2);
    const bh = Math.max(200, maxY - minY + pad * 2);
    const zoom = Math.min(1.2, Math.max(0.38, Math.min(rect.width / bw, rect.height / bh)));
    const cx = (minX + maxX) / 2;
    const cy = (minY + maxY) / 2;
    setViewport({
      x: Math.round(rect.width / 2 - cx * zoom),
      y: Math.round(rect.height / 2 - cy * zoom),
      zoom,
    });
  }, [nodes]);

  const handleAutoLayout = () => {
    const nextNodes = autoLayoutGraph(nodes, edges);
    setNodes(nextNodes);
    pushHistory(nextNodes, edges);
    markDirty();
    window.requestAnimationFrame(() => handleFitView());
    message.success('已自动排版');
  };

  const handleWheel = (e: React.WheelEvent) => {
    if (!canvasRef.current) return;
    if (e.ctrlKey || e.metaKey || Math.abs(e.deltaY) > 0) {
      e.preventDefault();
      const rect = canvasRef.current.getBoundingClientRect();
      const mx = e.clientX - rect.left;
      const my = e.clientY - rect.top;
      setViewport((prev) => {
        const factor = e.deltaY < 0 ? 1.08 : 0.92;
        const nextZoom = Math.min(1.8, Math.max(0.35, Number((prev.zoom * factor).toFixed(3))));
        const worldX = (mx - prev.x) / prev.zoom;
        const worldY = (my - prev.y) / prev.zoom;
        return {
          x: Math.round(mx - worldX * nextZoom),
          y: Math.round(my - worldY * nextZoom),
          zoom: nextZoom,
        };
      });
    }
  };

  // Global pointermove / pointerup for panning, node dragging & connection dragging
  useEffect(() => {
    const onPointerMove = (e: PointerEvent) => {
      const pan = panRef.current;
      if (pan) {
        const nextX = Math.round(pan.startX + (e.clientX - pan.startClientX));
        const nextY = Math.round(pan.startY + (e.clientY - pan.startClientY));
        setViewport((prev) => ({
          ...prev,
          x: nextX,
          y: nextY,
        }));
        return;
      }
      const drag = nodeDragRef.current;
      if (drag) {
        const zoom = latestRef.current.viewport.zoom || 1;
        const dx = (e.clientX - drag.startClientX) / zoom;
        const dy = (e.clientY - drag.startClientY) / zoom;
        const nextX = Math.round(drag.origX + dx);
        const nextY = Math.round(drag.origY + dy);
        const nid = drag.nodeId;
        setNodes((prev) => prev.map((n) => (n.id === nid ? { ...n, x: nextX, y: nextY } : n)));
        return;
      }
      const clientX = e.clientX;
      const clientY = e.clientY;
      setConnectDrag((prev) => {
        if (!prev) return null;
        const pos = toCanvasCoords(clientX, clientY);
        return { ...prev, curX: pos.x, curY: pos.y };
      });
    };

    const onPointerUp = () => {
      if (panRef.current) {
        panRef.current = null;
      }
      if (nodeDragRef.current) {
        nodeDragRef.current = null;
        pushHistory(latestRef.current.nodes, latestRef.current.edges);
        markDirty();
      }
      setConnectDrag(null);
    };

    window.addEventListener('pointermove', onPointerMove);
    window.addEventListener('pointerup', onPointerUp);
    window.addEventListener('pointercancel', onPointerUp);
    return () => {
      window.removeEventListener('pointermove', onPointerMove);
      window.removeEventListener('pointerup', onPointerUp);
      window.removeEventListener('pointercancel', onPointerUp);
    };
  }, [toCanvasCoords, pushHistory, markDirty]);

  const finishConnectOnInput = (targetId: string, targetHandle: string) => {
    if (!connectDrag) return;
    const check = canConnect(nodes, edges, connectDrag.sourceId, connectDrag.sourceHandle, targetId, targetHandle);
    if (!check.ok) {
      message.warning(check.reason || '无法连接这两个端口');
      setConnectDrag(null);
      return;
    }
    const newEdge: WFEdge = {
      id: newId('e'),
      source: connectDrag.sourceId,
      sourceHandle: connectDrag.sourceHandle,
      target: targetId,
      targetHandle,
    };
    const nextEdges = [...edges, newEdge];
    setEdges(nextEdges);
    setSelectedEdgeId(newEdge.id);
    setSelectedNodeId(null);
    setConnectDrag(null);
    pushHistory(nodes, nextEdges);
    markDirty();
  };

  // DAG Execution Engine
  const executeGraph = async (targetNodeId?: string) => {
    if (running) return;
    const subset = targetNodeId ? collectAncestors(targetNodeId, edges) : undefined;
    let order: string[];
    try {
      order = topologicalSort(nodes, edges, subset);
    } catch (e: any) {
      message.error(e?.message || '工作流拓扑排序失败');
      return;
    }
    if (order.length === 0) {
      message.warning('画布中暂无可执行节点');
      return;
    }

    const controller = new AbortController();
    abortRef.current = controller;
    setRunning(true);

    const nextStatus: Record<string, NodeStatus> = { ...nodeStatus };
    const nextErrors: Record<string, string> = { ...nodeErrors };
    const runtimeMap: Record<string, NodeRuntimeOutput> = { ...nodeOutputs };
    for (const id of order) {
      nextStatus[id] = 'idle';
      delete nextErrors[id];
    }
    setNodeStatus({ ...nextStatus });
    setNodeErrors({ ...nextErrors });

    const nodeById = new Map(nodes.map((n) => [n.id, n]));
    const incomingOf = (nid: string, handle?: string) =>
      edges
        .filter((e) => e.target === nid && (!handle || e.targetHandle === handle))
        .map((e) => runtimeMap[e.source])
        .filter(Boolean);

    const recordAndAttachAsset = async (assetPayload: Omit<Partial<PGAsset>, 'param_values'> & { param_values?: any }) => {
      const created = await pgApi.createAssetRecord(assetPayload);
      if (workflow) {
        await pgApi.attachWorkflowAssets(workflow.id, [created.id]).catch(() => {});
        setAttachedAssets((prev) => [created, ...prev.filter((a) => a.id !== created.id)]);
        if (!workflow.cover_url && created.file_url && created.media_type === 'image') {
          await pgApi.updateWorkflow(workflow.id, { cover_url: created.file_url }).catch(() => {});
          setWorkflow((prev) => (prev ? { ...prev, cover_url: created.file_url } : prev));
        }
      }
      bumpAssetsVersion();
      void refreshStorageStats();
      return created;
    };

    try {
      for (const nid of order) {
        if (controller.signal.aborted) throw new Error('已中止运行');
        const node = nodeById.get(nid);
        if (!node) continue;

        nextStatus[nid] = 'running';
        setNodeStatus({ ...nextStatus });

        try {
          let out: NodeRuntimeOutput;

          if (node.type === 'prompt') {
            out = { modality: 'text', text: String(node.data?.text || '') };
          } else if (node.type === 'asset') {
            const url = String(node.data?.url || '');
            const mt = (node.data?.media_type as 'image' | 'video' | 'audio') || 'image';
            if (!url) throw new Error('请先在素材节点选择资产');
            out = { modality: mt, url };
          } else if (node.type === 'preview') {
            const incoming = incomingOf(nid, 'Input')[0] || incomingOf(nid)[0];
            out = incoming || { modality: 'any', text: '' };
          } else if (node.type === 'director') {
            const inText = incomingOf(nid, 'Prompt')
              .map((x) => x.text || '')
              .filter(Boolean)
              .join('\n');
            const userPrompt = inText || String(node.data?.prompt || '').trim();
            if (!userPrompt) throw new Error('导演台节点缺少输入提示词');
            const model = chatModels.find((m) => m.mid === node.data?.model_mid) || chatModels[0];
            if (!model) throw new Error('当前暂无可用聊天模型');
            const activeSkill = skills.find((s) => s.id === node.data?.skill_id);
            const sysText = activeSkill?.body_md || String(node.data?.system_prompt || '');
            let acc = '';
            await pgApi.streamChat(
              {
                model: model.model_id,
                messages: [
                  ...(sysText ? [{ role: 'system', content: sysText }] : []),
                  { role: 'user', content: userPrompt },
                ],
                temperature: 0.7,
              },
              controller.signal,
              (d) => {
                if (d.content) acc += d.content;
              },
            );
            out = { modality: 'text', text: acc.trim() || userPrompt };
          } else if (node.type === 'ai_image') {
            const inPrompt = incomingOf(nid, 'Prompt')
              .map((x) => x.text || '')
              .filter(Boolean)
              .join('\n');
            const finalPrompt = (inPrompt || String(node.data?.prompt || '')).trim();
            if (!finalPrompt) throw new Error('图片节点缺少提示词');
            const refUrls = incomingOf(nid, 'Reference Image')
              .map((x) => x.url || '')
              .filter(Boolean);
            const model = imageModels.find((m) => m.mid === node.data?.model_mid) || imageModels[0];
            if (!model) throw new Error('当前暂无可用图片模型');
            const resp = await pgApi.generateImages({
              model: model.model_id,
              prompt: finalPrompt,
              n: Number(node.data?.n) || 1,
              ...(refUrls.length > 0 ? { image: refUrls.length === 1 ? refUrls[0] : refUrls } : {}),
            });
            const rawUrl = resp?.data?.[0]?.url || (resp?.data?.[0]?.b64_json ? `data:image/png;base64,${resp.data[0].b64_json}` : '') || resp?.url || '';
            if (!rawUrl) throw new Error('上游未返回图片 URL');
            const saved = await recordAndAttachAsset({
              source_type: 'work',
              media_type: 'image',
              status: 'done',
              prompt: finalPrompt,
              model_mid: model.mid,
              model_name: model.name,
              aspect_ratio: String(node.data?.ratio || '16:9'),
              resolution: String(node.data?.resolution || '1.5K'),
              file_url: rawUrl,
              file_name: `${model.model_id}-wf.png`,
            });
            if (rawUrl.startsWith('http://') || rawUrl.startsWith('https://')) {
              const p = await pgApi.persistAsset({ asset_id: saved.id, source_url: rawUrl, media_type: 'image' }).catch(() => null);
              if (p?.persisted && p.file_url) {
                saved.file_url = p.file_url;
                await pgApi.patchAssetRecord(saved.id, { file_url: p.file_url, file_size: p.file_size || 0 }).catch(() => {});
              }
            }
            out = { modality: 'image', url: saved.file_url, asset: saved };
          } else if (node.type === 'ai_video') {
            const inPrompt = incomingOf(nid, 'Prompt')
              .map((x) => x.text || '')
              .filter(Boolean)
              .join('\n');
            const finalPrompt = (inPrompt || String(node.data?.prompt || '')).trim();
            const startFrame = incomingOf(nid, 'Start Frame')[0]?.url || '';
            const model = videoModels.find((m) => m.mid === node.data?.model_mid) || videoModels[0];
            if (!model) throw new Error('当前暂无可用视频模型');
            if (!finalPrompt && !startFrame) throw new Error('视频节点缺少提示词或首帧');
            const taskResp = await pgApi.createVideoTask({
              model: model.model_id,
              prompt: finalPrompt,
              duration: Number(node.data?.duration) || 5,
              ratio: String(node.data?.ratio || '16:9'),
              resolution: String(node.data?.resolution || '720p'),
              generate_audio: Boolean(node.data?.generate_audio),
              ...(startFrame ? { images: [startFrame] } : {}),
            });
            const taskId = String(taskResp?.task_id || taskResp?.id || taskResp?.data?.task_id || '');
            if (!taskId) throw new Error('上游未返回视频任务 ID');

            let videoUrl = '';
            for (let attempt = 0; attempt < 90; attempt++) {
              if (controller.signal.aborted) throw new Error('已中止运行');
              await new Promise((r) => window.setTimeout(r, 4000));
              const st = await pgApi.getTaskStatus(taskId);
              const statusStr = String(st?.status || st?.data?.status || '').toLowerCase();
              if (['completed', 'succeeded', 'success', 'done'].includes(statusStr)) {
                videoUrl = st?.video_url || st?.url || st?.output?.url || st?.data?.video_url || st?.result?.video_url || '';
                break;
              }
              if (['failed', 'error', 'cancelled'].includes(statusStr)) {
                throw new Error(st?.error || st?.message || '视频生成任务失败');
              }
            }
            if (!videoUrl) throw new Error('视频任务超时或未返回地址');
            const saved = await recordAndAttachAsset({
              source_type: 'work',
              media_type: 'video',
              status: 'done',
              prompt: finalPrompt,
              model_mid: model.mid,
              model_name: model.name,
              duration_seconds: Number(node.data?.duration) || 5,
              aspect_ratio: String(node.data?.ratio || '16:9'),
              resolution: String(node.data?.resolution || '720p'),
              upstream_task_id: taskId,
              file_url: videoUrl,
              file_name: `${model.model_id}-wf.mp4`,
            });
            out = { modality: 'video', url: saved.file_url, asset: saved };
          } else {
            // volc_enhance
            const incoming = incomingOf(nid, 'Input')[0];
            if (!incoming?.url) throw new Error('画质增强节点缺少输入媒体 URL');
            const mode = String(node.data?.mode || 'enhance_image');
            if (mode === 'remove_bg') {
              const resp = await pgApi.removeImageBackground({ image: incoming.url });
              const outUrl = resp?.url || resp?.data?.[0]?.url || '';
              if (!outUrl) throw new Error('抠图未返回结果 URL');
              out = { modality: 'image', url: outUrl };
            } else if (mode === 'enhance_video') {
              const resp = await pgApi.createVideoEnhanceTask({
                video_url: incoming.url,
                resolution: String(node.data?.resolution || '2K'),
                frame_interp: Boolean(node.data?.frame_interp),
              });
              out = { modality: 'video', url: resp?.video_url || resp?.url || incoming.url, text: resp?.task_id ? `任务已提交：${resp.task_id}` : undefined };
            } else {
              const resp = await pgApi.enhanceImage({ image: incoming.url, resolution: String(node.data?.resolution || '2K') });
              const outUrl = resp?.url || resp?.data?.[0]?.url || '';
              if (!outUrl) throw new Error('图片增强未返回结果 URL');
              out = { modality: 'image', url: outUrl };
            }
          }

          runtimeMap[nid] = out;
          nextStatus[nid] = 'done';
          setNodeOutputs({ ...runtimeMap });
          setNodeStatus({ ...nextStatus });
        } catch (err: any) {
          const friendly = translatePGError(
            err?.response?.data?.error?.message || err?.message || '节点执行失败',
            errorMappings,
          );
          nextStatus[nid] = 'error';
          nextErrors[nid] = friendly;
          setNodeStatus({ ...nextStatus });
          setNodeErrors({ ...nextErrors });
          message.error(`节点「${node.label || WF_NODE_METAS[node.type].label}」失败：${friendly}`);
          break;
        }
      }
      if (!controller.signal.aborted && Object.values(nextErrors).length === 0) {
        message.success('工作流运行完成');
      }
    } catch (e: any) {
      if (e?.message !== '已中止运行') {
        message.error(e?.message || '运行异常');
      }
    } finally {
      setRunning(false);
      abortRef.current = null;
    }
  };

  const selectedNode = useMemo(() => nodes.find((n) => n.id === selectedNodeId) || null, [nodes, selectedNodeId]);

  const handleOpenIoModal = () => {
    setIoText(JSON.stringify({ nodes, edges, viewport }, null, 2));
    setIoModalOpen(true);
  };

  const handleImportIoJson = () => {
    const parsed = parseCanvasData(ioText);
    setNodes(parsed.nodes);
    setEdges(parsed.edges);
    setViewport(parsed.viewport);
    pushHistory(parsed.nodes, parsed.edges);
    markDirty();
    setIoModalOpen(false);
    message.success(`已导入 ${parsed.nodes.length} 个节点、${parsed.edges.length} 条连线`);
  };

  const handleExportDownload = () => {
    const blob = new Blob([JSON.stringify({ name: title, nodes, edges, viewport }, null, 2)], {
      type: 'application/json;charset=utf-8',
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${title || 'workflow'}.json`;
    a.click();
    URL.revokeObjectURL(url);
  };

  const handleOptimizeNodePrompt = async (node: WFNode) => {
    const raw = String(node.data?.text || node.data?.prompt || '').trim();
    if (!raw) return;
    try {
      const modality = node.type === 'ai_video' ? 'video' : 'image';
      const res = await pgApi.optimizePrompt({ prompt: raw, modality });
      if (res?.optimized_prompt) {
        updateNodeData(node.id, node.type === 'prompt' ? { text: res.optimized_prompt } : { prompt: res.optimized_prompt });
        message.success('提示词已优化');
      }
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '优化失败', errorMappings));
    }
  };

  const inspectorBody = selectedNode ? (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
        <Tag style={{ margin: 0, borderColor: WF_NODE_METAS[selectedNode.type].accent, color: WF_NODE_METAS[selectedNode.type].accent, background: 'transparent' }}>
          {WF_NODE_METAS[selectedNode.type].label}
        </Tag>
        <Space size={4}>
          <Button
            size="small"
            icon={<CaretRightOutlined />}
            disabled={running}
            onClick={() => void executeGraph(selectedNode.id)}
          >
            仅运行至此
          </Button>
          <Popconfirm title="删除该节点及相连连线？" onConfirm={handleDeleteSelected}>
            <Button size="small" danger icon={<DeleteOutlined />} />
          </Popconfirm>
        </Space>
      </div>

      <div>
        <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>节点标题</div>
        <Input
          size="small"
          value={selectedNode.label ?? WF_NODE_METAS[selectedNode.type].label}
          onChange={(e) => updateNodeLabel(selectedNode.id, e.target.value)}
        />
      </div>

      {selectedNode.type === 'prompt' && (
        <div>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
            <span style={{ fontSize: 12, opacity: 0.7 }}>提示词文本</span>
            {promptOptimizeEnabled && (
              <Button size="small" type="link" style={{ padding: 0, height: 'auto' }} onClick={() => void handleOptimizeNodePrompt(selectedNode)}>
                ✨ 优化提示词
              </Button>
            )}
          </div>
          <Input.TextArea
            rows={6}
            placeholder="输入画面描述、脚本或指令..."
            value={String(selectedNode.data?.text || '')}
            onChange={(e) => updateNodeData(selectedNode.id, { text: e.target.value })}
          />
        </div>
      )}

      {selectedNode.type === 'asset' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <Button icon={<FolderOpenOutlined />} onClick={() => setAssetPickerNodeId(selectedNode.id)}>
            从资产素材库选择
          </Button>
          {selectedNode.data?.url && (
            <div style={{ borderRadius: 8, overflow: 'hidden', border: '1px solid var(--pg-border)' }}>
              {selectedNode.data.media_type === 'video' ? (
                <video src={selectedNode.data.url} controls style={{ width: '100%', maxHeight: 180, background: '#000' }} />
              ) : selectedNode.data.media_type === 'audio' ? (
                <audio src={selectedNode.data.url} controls style={{ width: '100%', padding: 8 }} />
              ) : (
                <img src={selectedNode.data.url} alt={selectedNode.data.name || '素材'} style={{ width: '100%', maxHeight: 180, objectFit: 'cover' }} />
              )}
              <div style={{ padding: '6px 8px', fontSize: 12, opacity: 0.75 }}>{selectedNode.data.name || '已选素材'}</div>
            </div>
          )}
        </div>
      )}

      {selectedNode.type === 'director' && (
        <>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>对话模型</div>
            <Select
              style={{ width: '100%' }}
              value={selectedNode.data?.model_mid || chatModels[0]?.mid}
              onChange={(v) => updateNodeData(selectedNode.id, { model_mid: v })}
              options={chatModels.map((m) => ({ label: m.name, value: m.mid }))}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>引用技能预设（可选）</div>
            <Select
              allowClear
              style={{ width: '100%' }}
              placeholder="使用下方自定义指令"
              value={selectedNode.data?.skill_id || undefined}
              onChange={(v) => updateNodeData(selectedNode.id, { skill_id: v || '' })}
              options={skills.filter((s) => s.enabled !== 0).map((s) => ({ label: s.name, value: s.id }))}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>导演系统指令</div>
            <Input.TextArea
              rows={5}
              value={String(selectedNode.data?.system_prompt || '')}
              onChange={(e) => updateNodeData(selectedNode.id, { system_prompt: e.target.value })}
            />
          </div>
        </>
      )}

      {selectedNode.type === 'ai_image' && (
        <>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>图片模型</div>
            <Select
              style={{ width: '100%' }}
              value={selectedNode.data?.model_mid || imageModels[0]?.mid}
              onChange={(v) => updateNodeData(selectedNode.id, { model_mid: v })}
              options={imageModels.map((m) => ({ label: m.name, value: m.mid }))}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>画面比例</div>
            <Select
              style={{ width: '100%' }}
              value={String(selectedNode.data?.ratio || '16:9')}
              onChange={(v) => updateNodeData(selectedNode.id, { ratio: v })}
              options={['smart', '1:1', '16:9', '9:16', '4:3', '3:4'].map((r) => ({ label: r === 'smart' ? '智能' : r, value: r }))}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>分辨率</div>
            <Radio.Group
              size="small"
              optionType="button"
              value={String(selectedNode.data?.resolution || '1.5K')}
              onChange={(e) => updateNodeData(selectedNode.id, { resolution: e.target.value })}
              options={['1K', '1.5K', '2K', '4K']}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>兜底提示词（未连线时生效）</div>
            <Input.TextArea
              rows={3}
              value={String(selectedNode.data?.prompt || '')}
              onChange={(e) => updateNodeData(selectedNode.id, { prompt: e.target.value })}
            />
          </div>
        </>
      )}

      {selectedNode.type === 'ai_video' && (
        <>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>视频模型</div>
            <Select
              style={{ width: '100%' }}
              value={selectedNode.data?.model_mid || videoModels[0]?.mid}
              onChange={(v) => updateNodeData(selectedNode.id, { model_mid: v })}
              options={videoModels.map((m) => ({ label: m.name, value: m.mid }))}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>生成模式</div>
            <Select
              style={{ width: '100%' }}
              value={String(selectedNode.data?.mode || 'image2video')}
              onChange={(v) => updateNodeData(selectedNode.id, { mode: v })}
              options={[
                { label: '图生视频', value: 'image2video' },
                { label: '文生视频', value: 'text2video' },
                { label: '参考生视频', value: 'reference' },
              ]}
            />
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
            <div>
              <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>时长</div>
              <Select
                style={{ width: '100%' }}
                value={Number(selectedNode.data?.duration) || 5}
                onChange={(v) => updateNodeData(selectedNode.id, { duration: v })}
                options={[5, 8, 10].map((s) => ({ label: `${s}s`, value: s }))}
              />
            </div>
            <div>
              <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>比例</div>
              <Select
                style={{ width: '100%' }}
                value={String(selectedNode.data?.ratio || '16:9')}
                onChange={(v) => updateNodeData(selectedNode.id, { ratio: v })}
                options={['16:9', '9:16', '1:1'].map((r) => ({ label: r, value: r }))}
              />
            </div>
          </div>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
            <span>生成音频</span>
            <Switch size="small" checked={Boolean(selectedNode.data?.generate_audio)} onChange={(v) => updateNodeData(selectedNode.id, { generate_audio: v })} />
          </div>
        </>
      )}

      {selectedNode.type === 'volc_enhance' && (
        <>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>增强模式</div>
            <Select
              style={{ width: '100%' }}
              value={String(selectedNode.data?.mode || 'enhance_image')}
              onChange={(v) => updateNodeData(selectedNode.id, { mode: v })}
              options={[
                { label: '图片超分增强', value: 'enhance_image' },
                { label: '智能抠图去背景', value: 'remove_bg' },
                { label: '视频超画质增强', value: 'enhance_video' },
              ]}
            />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>目标分辨率</div>
            <Radio.Group
              size="small"
              optionType="button"
              value={String(selectedNode.data?.resolution || '2K')}
              onChange={(e) => updateNodeData(selectedNode.id, { resolution: e.target.value })}
              options={['1080p', '2K', '4K']}
            />
          </div>
          {selectedNode.data?.mode === 'enhance_video' && (
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
              <span>智能插帧</span>
              <Switch size="small" checked={Boolean(selectedNode.data?.frame_interp)} onChange={(v) => updateNodeData(selectedNode.id, { frame_interp: v })} />
            </div>
          )}
        </>
      )}

      {/* Live Output / Error Box */}
      {(nodeOutputs[selectedNode.id] || nodeErrors[selectedNode.id]) && (
        <div style={{ borderTop: '1px solid var(--pg-border)', paddingTop: 12 }}>
          <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.75, marginBottom: 6 }}>执行输出</div>
          {nodeErrors[selectedNode.id] && (
            <div style={{ padding: 10, borderRadius: 8, background: 'rgba(239,68,68,0.12)', color: 'var(--pg-danger)', fontSize: 12 }}>
              {nodeErrors[selectedNode.id]}
            </div>
          )}
          {nodeOutputs[selectedNode.id]?.url && (
            <div style={{ borderRadius: 8, overflow: 'hidden', border: '1px solid var(--pg-border)' }}>
              {nodeOutputs[selectedNode.id].modality === 'video' ? (
                <video src={nodeOutputs[selectedNode.id].url} controls style={{ width: '100%', maxHeight: 200, background: '#000' }} />
              ) : nodeOutputs[selectedNode.id].modality === 'audio' ? (
                <audio src={nodeOutputs[selectedNode.id].url} controls style={{ width: '100%' }} />
              ) : (
                <img
                  src={nodeOutputs[selectedNode.id].url}
                  alt="output"
                  style={{ width: '100%', maxHeight: 200, objectFit: 'cover', cursor: 'pointer' }}
                  onClick={() => {
                    const asset = nodeOutputs[selectedNode.id]?.asset;
                    if (asset) setPreviewAsset(asset);
                  }}
                />
              )}
            </div>
          )}
          {nodeOutputs[selectedNode.id]?.text && (
            <div style={{ marginTop: 6, padding: 10, borderRadius: 8, background: 'var(--pg-surface)', border: '1px solid var(--pg-border)', fontSize: 12.5, maxHeight: 220, overflowY: 'auto' }}>
              <ReactMarkdown remarkPlugins={[remarkGfm]}>{nodeOutputs[selectedNode.id].text!}</ReactMarkdown>
            </div>
          )}
        </div>
      )}
    </div>
  ) : null;

  if (loading) {
    return (
      <div style={{ flex: 1, display: 'flex', justifyContent: 'center', alignItems: 'center' }}>
        <Spin />
      </div>
    );
  }

  return (
    <div className="pg26-wf-editor">
      {/* Top Toolbar */}
      <div className="pg26-wf-toolbar">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0, flex: 1 }}>
          <Tooltip title="返回工作流列表">
            <Button size="small" icon={<ArrowLeftOutlined />} onClick={() => navigate('/playground-2026/workflows')} />
          </Tooltip>
          <Input
            size="small"
            variant="borderless"
            value={title}
            onChange={(e) => {
              setTitle(e.target.value);
              markDirty();
            }}
            style={{ fontWeight: 600, fontSize: 14, maxWidth: 240, padding: '2px 6px' }}
          />
          <Tag
            style={{ margin: 0, fontSize: 11 }}
            color={saveState === 'saved' ? 'success' : saveState === 'error' ? 'error' : 'processing'}
          >
            {saveState === 'saved' ? '已保存' : saveState === 'saving' ? '保存中...' : saveState === 'error' ? '保存失败' : '未保存'}
          </Tag>
        </div>

        <Space size={6} wrap>
          <Tooltip title="节点库">
            <Button size="small" icon={<NodeIndexOutlined />} onClick={() => setPaletteOpen((v) => !v)}>
              节点
            </Button>
          </Tooltip>
          <Tooltip title="撤销 (Ctrl+Z)">
            <Button size="small" icon={<UndoOutlined />} disabled={!histFlags.canUndo} onClick={handleUndo} />
          </Tooltip>
          <Tooltip title="重做 (Ctrl+Shift+Z)">
            <Button size="small" icon={<RedoOutlined />} disabled={!histFlags.canRedo} onClick={handleRedo} />
          </Tooltip>
          <Tooltip title="导入/导出 JSON">
            <Button size="small" icon={<UploadOutlined />} onClick={handleOpenIoModal} />
          </Tooltip>
          <Button size="small" icon={<FolderOpenOutlined />} onClick={() => setAssetsDrawerOpen(true)}>
            产出 ({attachedAssets.length})
          </Button>
          <Button size="small" icon={<SaveOutlined />} loading={saveState === 'saving'} onClick={() => void handleSave(false)}>
            保存
          </Button>
          {running ? (
            <Button size="small" danger type="primary" icon={<StopOutlined />} onClick={() => abortRef.current?.abort()}>
              停止
            </Button>
          ) : (
            <Button size="small" type="primary" icon={<PlayCircleOutlined />} onClick={() => void executeGraph()}>
              运行工作流
            </Button>
          )}
        </Space>
      </div>

      {/* Main Editor Body */}
      <div className="pg26-wf-body">
        {/* Left Node Palette */}
        {paletteOpen && !isMobile && (
          <aside className="pg26-wf-palette">
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 8 }}>
              点击添加到画布
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {WF_NODE_LIST.map((meta) => (
                <button key={meta.type} className="pg26-wf-palette-item" onClick={() => addNode(meta.type)}>
                  <span className="pg26-wf-palette-icon" style={{ background: `${meta.accent}22`, color: meta.accent }}>
                    {renderNodeIcon(meta.type)}
                  </span>
                  <div style={{ textAlign: 'left', minWidth: 0 }}>
                    <div style={{ fontSize: 13, fontWeight: 600 }}>{meta.label}</div>
                    <div style={{ fontSize: 11, opacity: 0.62, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                      {meta.description}
                    </div>
                  </div>
                </button>
              ))}
            </div>
          </aside>
        )}

        {/* Infinite Canvas */}
        <div
          ref={canvasRef}
          className="pg26-wf-canvas"
          style={{
            backgroundSize: `${24 * viewport.zoom}px ${24 * viewport.zoom}px`,
            backgroundPosition: `${viewport.x}px ${viewport.y}px`,
          }}
          onWheel={handleWheel}
          onPointerDown={(e) => {
            if (e.target === e.currentTarget || (e.target as HTMLElement).classList.contains('pg26-wf-stage-bg')) {
              setSelectedNodeId(null);
              setSelectedEdgeId(null);
              panRef.current = {
                startClientX: e.clientX,
                startClientY: e.clientY,
                startX: viewport.x,
                startY: viewport.y,
              };
            }
          }}
        >
          <div
            className="pg26-wf-stage-bg"
            style={{
              position: 'absolute',
              inset: 0,
              transform: `translate(${viewport.x}px, ${viewport.y}px) scale(${viewport.zoom})`,
              transformOrigin: '0 0',
            }}
          >
            {/* SVG Edges Layer */}
            <svg className="pg26-wf-edges-svg" width="1" height="1" style={{ overflow: 'visible', position: 'absolute', top: 0, left: 0 }}>
              <defs>
                <marker id="pg26-wf-arrow" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
                  <path d="M0,1 L7,4 L0,7 Z" fill="#64748b" />
                </marker>
                <marker id="pg26-wf-arrow-active" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
                  <path d="M0,1 L7,4 L0,7 Z" fill="#3b82f6" />
                </marker>
              </defs>
              {edges.map((edge) => {
                const src = nodes.find((n) => n.id === edge.source);
                const dst = nodes.find((n) => n.id === edge.target);
                if (!src || !dst) return null;
                const x1 = src.x + WF_NODE_WIDTH;
                const y1 = src.y + getPortOffsetY(src, 'out', edge.sourceHandle);
                const x2 = dst.x;
                const y2 = dst.y + getPortOffsetY(dst, 'in', edge.targetHandle);
                const d = makeEdgePath(x1, y1, x2, y2);
                const isSelected = selectedEdgeId === edge.id;
                const isFlowing = running && (nodeStatus[src.id] === 'running' || nodeStatus[dst.id] === 'running');
                const strokeColor = isSelected ? '#ef4444' : isFlowing ? '#3b82f6' : WF_MODALITY_COLOR[resolvePortModality(src, 'out', edge.sourceHandle)];
                return (
                  <g key={edge.id}>
                    <path
                      d={d}
                      fill="none"
                      stroke="transparent"
                      strokeWidth={14}
                      style={{ cursor: 'pointer', pointerEvents: 'stroke' }}
                      onClick={(e) => {
                        e.stopPropagation();
                        setSelectedEdgeId(edge.id);
                        setSelectedNodeId(null);
                      }}
                    />
                    <path
                      d={d}
                      fill="none"
                      stroke={strokeColor}
                      strokeWidth={isSelected ? 3 : 2.2}
                      strokeDasharray={isFlowing ? '6 5' : undefined}
                      className={isFlowing ? 'pg26-wf-edge-anim' : undefined}
                      markerEnd={isSelected ? 'url(#pg26-wf-arrow-active)' : 'url(#pg26-wf-arrow)'}
                    />
                  </g>
                );
              })}

              {connectDrag && (
                <path
                  d={makeEdgePath(connectDrag.startX, connectDrag.startY, connectDrag.curX, connectDrag.curY)}
                  fill="none"
                  stroke="#3b82f6"
                  strokeWidth={2.2}
                  strokeDasharray="6 4"
                />
              )}
            </svg>

            {/* Nodes Layer */}
            {nodes.map((node) => {
              const meta = WF_NODE_METAS[node.type];
              const isSelected = selectedNodeId === node.id;
              const status = nodeStatus[node.id] || 'idle';
              const out = nodeOutputs[node.id];
              const errMsg = nodeErrors[node.id];
              const portRows = Math.max(meta.inputs.length, meta.outputs.length);

              return (
                <div
                  key={node.id}
                  className={`pg26-wf-node ${isSelected ? 'is-selected' : ''} ${status === 'running' ? 'is-running' : ''}`}
                  style={{ left: node.x, top: node.y, width: WF_NODE_WIDTH }}
                  onPointerDown={(e) => {
                    e.stopPropagation();
                    setSelectedNodeId(node.id);
                    setSelectedEdgeId(null);
                  }}
                >
                  {/* Node Header (Drag Handle) */}
                  <div
                    className="pg26-wf-node-head"
                    style={{ borderTop: `3px solid ${meta.accent}` }}
                    onPointerDown={(e) => {
                      e.stopPropagation();
                      setSelectedNodeId(node.id);
                      setSelectedEdgeId(null);
                      nodeDragRef.current = {
                        nodeId: node.id,
                        startClientX: e.clientX,
                        startClientY: e.clientY,
                        origX: node.x,
                        origY: node.y,
                      };
                    }}
                  >
                    <span style={{ color: meta.accent, display: 'inline-flex' }}>{renderNodeIcon(node.type)}</span>
                    <span className="pg26-wf-node-title">{node.label || meta.label}</span>
                    {status === 'running' && <LoadingOutlined style={{ color: '#3b82f6', fontSize: 12 }} />}
                    {status === 'done' && <CheckCircleOutlined style={{ color: '#22c55e', fontSize: 12 }} />}
                    {status === 'error' && <CloseCircleOutlined style={{ color: '#ef4444', fontSize: 12 }} />}
                    <button
                      className="pg26-icon-btn-sm"
                      title="仅运行此节点"
                      onPointerDown={(e) => e.stopPropagation()}
                      onClick={(e) => {
                        e.stopPropagation();
                        void executeGraph(node.id);
                      }}
                    >
                      <CaretRightOutlined style={{ fontSize: 11 }} />
                    </button>
                  </div>

                  {/* Ports Row Area */}
                  <div
                    className="pg26-wf-ports"
                    style={{ minHeight: Math.max(36, portRows * WF_PORT_ROW_HEIGHT + 8), paddingTop: Math.max(0, WF_PORT_TOP_OFFSET - WF_HEADER_HEIGHT) }}
                  >
                    <div className="pg26-wf-port-col">
                      {meta.inputs.map((port) => {
                        const mod = resolvePortModality(node, 'in', port.id);
                        return (
                          <div key={port.id} className="pg26-wf-port-row is-in" style={{ height: WF_PORT_ROW_HEIGHT }}>
                            <span
                              className="pg26-wf-handle is-in"
                              style={{ borderColor: WF_MODALITY_COLOR[mod] }}
                              title={`接收：${port.label}`}
                              onPointerUp={(e) => {
                                e.stopPropagation();
                                finishConnectOnInput(node.id, port.id);
                              }}
                            />
                            <span className="pg26-wf-port-label">{port.label}</span>
                          </div>
                        );
                      })}
                    </div>
                    <div className="pg26-wf-port-col is-out">
                      {meta.outputs.map((port) => {
                        const mod = resolvePortModality(node, 'out', port.id);
                        return (
                          <div key={port.id} className="pg26-wf-port-row is-out" style={{ height: WF_PORT_ROW_HEIGHT }}>
                            <span className="pg26-wf-port-label">{port.label}</span>
                            <span
                              className="pg26-wf-handle is-out"
                              style={{ background: WF_MODALITY_COLOR[mod], borderColor: WF_MODALITY_COLOR[mod] }}
                              title={`拖出连线：${port.label}`}
                              onPointerDown={(e) => {
                                e.stopPropagation();
                                const x = node.x + WF_NODE_WIDTH;
                                const y = node.y + getPortOffsetY(node, 'out', port.id);
                                setConnectDrag({
                                  sourceId: node.id,
                                  sourceHandle: port.id,
                                  startX: x,
                                  startY: y,
                                  curX: x,
                                  curY: y,
                                });
                              }}
                            />
                          </div>
                        );
                      })}
                    </div>
                  </div>

                  {/* Compact Node Body Preview */}
                  <div className="pg26-wf-node-body">
                    {node.type === 'prompt' && (
                      <div className="pg26-wf-node-snippet">
                        {String(node.data?.text || '').trim() || '点击右侧面板填写提示词...'}
                      </div>
                    )}
                    {node.type === 'asset' &&
                      (node.data?.url ? (
                        node.data.media_type === 'image' ? (
                          <img src={node.data.url} alt="" className="pg26-wf-node-thumb" />
                        ) : (
                          <div className="pg26-wf-node-snippet">{node.data.name || node.data.media_type}</div>
                        )
                      ) : (
                        <div className="pg26-wf-node-snippet">未选择素材</div>
                      ))}
                    {node.type === 'director' && (
                      <div className="pg26-wf-node-snippet">
                        {chatModels.find((m) => m.mid === node.data?.model_mid)?.name || chatModels[0]?.name || '默认对话模型'}
                      </div>
                    )}
                    {node.type === 'ai_image' && (
                      <div className="pg26-wf-node-snippet">
                        {(imageModels.find((m) => m.mid === node.data?.model_mid)?.name || imageModels[0]?.name || '默认图片模型')} · {node.data?.ratio || '16:9'}
                      </div>
                    )}
                    {node.type === 'ai_video' && (
                      <div className="pg26-wf-node-snippet">
                        {(videoModels.find((m) => m.mid === node.data?.model_mid)?.name || videoModels[0]?.name || '默认视频模型')} · {node.data?.duration || 5}s
                      </div>
                    )}
                    {node.type === 'volc_enhance' && (
                      <div className="pg26-wf-node-snippet">
                        {node.data?.mode === 'remove_bg' ? '智能抠图' : node.data?.mode === 'enhance_video' ? '视频增强' : '图片超分'} · {node.data?.resolution || '2K'}
                      </div>
                    )}
                    {out?.url && node.type !== 'asset' && (
                      out.modality === 'video' ? (
                        <video src={out.url} muted controls className="pg26-wf-node-thumb" />
                      ) : (
                        <img src={out.url} alt="" className="pg26-wf-node-thumb" />
                      )
                    )}
                    {node.type === 'preview' && !out?.url && (
                      <div className="pg26-wf-node-snippet" style={{ whiteSpace: 'pre-wrap' }}>
                        {out?.text || '运行后将在此预览上游结果'}
                      </div>
                    )}
                    {errMsg && (
                      <div style={{ fontSize: 11, color: 'var(--pg-danger)', marginTop: 4 }}>{errMsg}</div>
                    )}
                  </div>
                </div>
              );
            })}
          </div>

          {nodes.length === 0 && (
            <div style={{ position: 'absolute', inset: 0, display: 'flex', alignItems: 'center', justifyContent: 'center', pointerEvents: 'none' }}>
              <Empty description="画布为空，点击左侧节点库开始添加节点" />
            </div>
          )}

          {/* Floating Bottom Canvas Controls */}
          <div className="pg26-wf-controls" onPointerDown={(e) => e.stopPropagation()}>
            <Tooltip title="缩小">
              <button className="pg26-icon-btn-sm" onClick={() => setViewport((v) => ({ ...v, zoom: Math.max(0.35, Number((v.zoom - 0.1).toFixed(2))) }))}>
                <MinusOutlined />
              </button>
            </Tooltip>
            <span style={{ fontSize: 12, minWidth: 42, textAlign: 'center' }}>{Math.round(viewport.zoom * 100)}%</span>
            <Tooltip title="放大">
              <button className="pg26-icon-btn-sm" onClick={() => setViewport((v) => ({ ...v, zoom: Math.min(1.8, Number((v.zoom + 0.1).toFixed(2))) }))}>
                <PlusOutlined />
              </button>
            </Tooltip>
            <Tooltip title="适应画布">
              <button className="pg26-icon-btn-sm" onClick={handleFitView}>
                <AimOutlined />
              </button>
            </Tooltip>
            <Tooltip title="自动排版">
              <button className="pg26-icon-btn-sm" onClick={handleAutoLayout}>
                <LayoutOutlined />
              </button>
            </Tooltip>
            {selectedEdgeId && (
              <Tooltip title="删除选中连线">
                <button className="pg26-icon-btn-sm" style={{ color: 'var(--pg-danger)' }} onClick={handleDeleteSelected}>
                  <DeleteOutlined />
                </button>
              </Tooltip>
            )}
          </div>
        </div>

        {/* Right Inspector (Desktop) */}
        {!isMobile && selectedNode && (
          <aside className="pg26-wf-inspector">
            <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 12 }}>节点属性</div>
            {inspectorBody}
          </aside>
        )}
      </div>

      {/* Mobile Palette Drawer */}
      <Drawer
        title="添加节点"
        placement="left"
        open={isMobile && paletteOpen}
        onClose={() => setPaletteOpen(false)}
        styles={{ wrapper: { width: 280 } }}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {WF_NODE_LIST.map((meta) => (
            <button key={meta.type} className="pg26-wf-palette-item" onClick={() => addNode(meta.type)}>
              <span className="pg26-wf-palette-icon" style={{ background: `${meta.accent}22`, color: meta.accent }}>
                {renderNodeIcon(meta.type)}
              </span>
              <div style={{ textAlign: 'left' }}>
                <div style={{ fontSize: 13, fontWeight: 600 }}>{meta.label}</div>
                <div style={{ fontSize: 11, opacity: 0.65 }}>{meta.description}</div>
              </div>
            </button>
          ))}
        </div>
      </Drawer>

      {/* Mobile Inspector Drawer */}
      <Drawer
        title="节点属性"
        placement="right"
        open={isMobile && Boolean(selectedNode)}
        onClose={() => setSelectedNodeId(null)}
        styles={{ wrapper: { width: 320 } }}
      >
        {inspectorBody}
      </Drawer>

      {/* Attached Assets Drawer */}
      <Drawer
        title={`关联产出资产 (${attachedAssets.length})`}
        open={assetsDrawerOpen}
        onClose={() => setAssetsDrawerOpen(false)}
        styles={{ wrapper: { width: 360 } }}
      >
        {attachedAssets.length === 0 ? (
          <Empty description="暂无关联产出，运行图片/视频节点后将自动归档至此。" />
        ) : (
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 10 }}>
            {attachedAssets.map((a) => (
              <div key={a.id} className="pg26-asset-card" onClick={() => setPreviewAsset(a)}>
                <div className="pg26-asset-thumb">
                  {a.media_type === 'video' ? (
                    <video src={a.file_url} muted style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                  ) : (
                    <img src={a.thumbnail_url || a.file_url} alt={a.file_name} />
                  )}
                </div>
                <div style={{ padding: '4px 6px', fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {a.prompt || a.file_name}
                </div>
              </div>
            ))}
          </div>
        )}
      </Drawer>

      {/* Import / Export JSON Modal */}
      <Modal
        open={ioModalOpen}
        title="导入 / 导出工作流 JSON"
        onCancel={() => setIoModalOpen(false)}
        footer={[
          <Button key="dl" icon={<DownloadOutlined />} onClick={handleExportDownload}>
            下载 JSON
          </Button>,
          <Button key="cancel" onClick={() => setIoModalOpen(false)}>
            关闭
          </Button>,
          <Button key="import" type="primary" onClick={handleImportIoJson}>
            覆盖导入
          </Button>,
        ]}
        width={640}
      >
        <Input.TextArea
          rows={14}
          value={ioText}
          onChange={(e) => setIoText(e.target.value)}
          style={{ fontFamily: 'monospace', fontSize: 12 }}
        />
      </Modal>

      <AssetPickerModal
        open={Boolean(assetPickerNodeId)}
        onClose={() => setAssetPickerNodeId(null)}
        multiple={false}
        mediaFilter="all"
        onConfirm={(selected) => {
          const picked = selected[0];
          if (picked && assetPickerNodeId) {
            updateNodeData(assetPickerNodeId, {
              asset_id: picked.id,
              url: picked.file_url,
              name: picked.file_name || picked.media_type,
              media_type: picked.media_type,
            });
          }
          setAssetPickerNodeId(null);
        }}
      />

      <MediaPreviewModal
        asset={previewAsset}
        onClose={() => setPreviewAsset(null)}
        onChanged={async () => {
          if (workflow) {
            const res = await pgApi.listWorkflowAssets(workflow.id).catch(() => ({ data: [] }));
            setAttachedAssets(Array.isArray(res?.data) ? res.data : []);
          }
        }}
      />
    </div>
  );
};

export default WorkflowEditorView;
