import React, { useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, ColorPicker, Dropdown, Input, InputNumber, Modal, Radio, Select, Slider, Space, Tag, Tooltip, type MenuProps } from 'antd';
import {
  BgColorsOutlined,
  DeleteOutlined,
  ExpandOutlined,
  FolderOpenOutlined,
  FormatPainterOutlined,
  HighlightOutlined,
  LockOutlined,
  PlusOutlined,
  RedoOutlined,
  SaveOutlined,
  ScissorOutlined,
  SwapOutlined,
  UndoOutlined,
  UnlockOutlined,
  UploadOutlined,
  ZoomInOutlined,
} from '@ant-design/icons';
import { Layers, MessageSquareText, Move, Sparkles, Eraser } from 'lucide-react';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';

type EditorTool =
  | 'move'
  | 'prompt'
  | 'mark'
  | 'fill'
  | 'remove'
  | 'crop_expand'
  | 'upscale'
  | 'interactive'
  | 'split_layers'
  | 'remove_bg';

interface EditorTab {
  id: string;
  title: string;
  width: number;
  height: number;
  bgColor: string;
  imageUrl?: string;
  history: string[]; // dataURL snapshots
  historyIdx: number;
}

const ASPECT_PRESETS: { label: string; w: number; h: number }[] = [
  { label: '1:1', w: 1, h: 1 },
  { label: '4:3', w: 4, h: 3 },
  { label: '3:4', w: 3, h: 4 },
  { label: '16:9', w: 16, h: 9 },
  { label: '9:16', w: 9, h: 16 },
  { label: '3:2', w: 3, h: 2 },
  { label: '2:3', w: 2, h: 3 },
  { label: '5:4', w: 5, h: 4 },
  { label: '4:5', w: 4, h: 5 },
  { label: '21:9', w: 21, h: 9 },
  { label: '9:21', w: 9, h: 21 },
];

const RES_PRESETS: Record<string, number> = {
  '1K': 1024,
  HD: 1280,
  '2K': 2048,
  '4K': 4096,
};

const TOOLS: { key: EditorTool; label: string; icon: React.ReactNode; desc: string }[] = [
  { key: 'move', label: '移动', icon: <Move size={15} />, desc: '平移画布视角' },
  { key: 'prompt', label: '提示', icon: <MessageSquareText size={15} />, desc: '使用提示词编辑图片' },
  { key: 'mark', label: '标记', icon: <HighlightOutlined />, desc: '用画笔、矩形或文本标出要改的区域' },
  { key: 'fill', label: '填充', icon: <FormatPainterOutlined />, desc: '基于标记区域重绘填充' },
  { key: 'remove', label: '移除', icon: <Eraser size={15} />, desc: '智能抹除标记物体' },
  { key: 'crop_expand', label: '裁切并展开', icon: <ScissorOutlined />, desc: '向外扩图或调整画幅' },
  { key: 'upscale', label: '放大', icon: <ExpandOutlined />, desc: '提升图像清晰度与分辨率' },
  { key: 'interactive', label: '交互编辑', icon: <Sparkles size={15} />, desc: '多轮自然语言交互式精修' },
  { key: 'split_layers', label: '拆分图层', icon: <Layers size={15} />, desc: '自动拆分为底图与透明图层' },
  { key: 'remove_bg', label: '移除背景', icon: <BgColorsOutlined />, desc: '一键抠图生成透明背景' },
];

const ImageEditorView: React.FC = () => {
  const { message } = App.useApp();
  const { modelsByType, errorMappings, consumeHandoff, refreshStorageStats, bumpAssetsVersion } = usePlayground2026();
  const imageModels = useMemo(() => modelsByType('image'), [modelsByType]);

  const [tabs, setTabs] = useState<EditorTab[]>([]);
  const [activeTabId, setActiveTabId] = useState<string>('');
  const [tool, setTool] = useState<EditorTool>('prompt');
  const [zoom, setZoom] = useState<number>(100);
  const [brushSize, setBrushSize] = useState<number>(22);
  const [markColor, setMarkColor] = useState<string>('#3b82f6');
  const [markShape, setMarkShape] = useState<'brush' | 'rect'>('brush');
  const [editPrompt, setEditPrompt] = useState('');
  const [modelMid, setModelMid] = useState('');
  const [processing, setProcessing] = useState(false);
  const [saving, setSaving] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [newCanvasOpen, setNewCanvasOpen] = useState(false);

  // New Canvas dialog state
  const [ncRes, setNcRes] = useState<'1K' | 'HD' | '2K' | '4K'>('1K');
  const [ncOrient, setNcOrient] = useState<'landscape' | 'portrait'>('landscape');
  const [ncRatio, setNcRatio] = useState<string>('1:1');
  const [ncW, setNcW] = useState<number>(1024);
  const [ncH, setNcH] = useState<number>(1024);
  const [ncLock, setNcLock] = useState<boolean>(true);
  const [ncBg, setNcBg] = useState<'white' | 'black' | 'transparent' | 'custom'>('white');
  const [ncCustomColor, setNcCustomColor] = useState<string>('#1e293b');

  const fileInputRef = useRef<HTMLInputElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const drawingRef = useRef<{ active: boolean; startX: number; startY: number; snapshot?: ImageData }>({
    active: false,
    startX: 0,
    startY: 0,
  });

  const activeTab = useMemo(() => tabs.find((t) => t.id === activeTabId) || null, [tabs, activeTabId]);
  const activeModel = useMemo(
    () => imageModels.find((m) => m.mid === modelMid) || imageModels[0],
    [imageModels, modelMid],
  );

  useEffect(() => {
    if (!modelMid && imageModels.length > 0) setModelMid(imageModels[0].mid);
  }, [imageModels, modelMid]);

  useEffect(() => {
    const h = consumeHandoff();
    if (h?.editImageUrl) {
      openImageInTab(h.editImageUrl, '引用图片');
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Recompute dimensions when New Canvas preset changes
  useEffect(() => {
    if (ncRatio === 'custom') return;
    const p = ASPECT_PRESETS.find((x) => x.label === ncRatio);
    if (!p) return;
    const base = RES_PRESETS[ncRes] || 1024;
    let rw = p.w;
    let rh = p.h;
    if ((ncOrient === 'landscape' && rh > rw) || (ncOrient === 'portrait' && rw > rh)) {
      [rw, rh] = [rh, rw];
    }
    const scale = base / Math.max(rw, rh);
    setNcW(Math.max(64, Math.min(4096, Math.round((rw * scale) / 8) * 8)));
    setNcH(Math.max(64, Math.min(4096, Math.round((rh * scale) / 8) * 8)));
  }, [ncRes, ncOrient, ncRatio]);

  // Render active tab snapshot onto canvas
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || !activeTab) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    canvas.width = activeTab.width;
    canvas.height = activeTab.height;

    const currentSnap = activeTab.history[activeTab.historyIdx];
    if (currentSnap) {
      const img = new Image();
      img.crossOrigin = 'anonymous';
      img.onload = () => {
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      };
      img.src = currentSnap;
    } else if (activeTab.imageUrl) {
      const img = new Image();
      img.crossOrigin = 'anonymous';
      img.onload = () => {
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      };
      img.src = activeTab.imageUrl;
    } else {
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      if (activeTab.bgColor !== 'transparent') {
        ctx.fillStyle = activeTab.bgColor;
        ctx.fillRect(0, 0, canvas.width, canvas.height);
      }
    }
  }, [activeTab]);

  const pushSnapshot = (tabId: string, dataUrl: string) => {
    setTabs((prev) =>
      prev.map((t) => {
        if (t.id !== tabId) return t;
        const trimmed = t.history.slice(0, t.historyIdx + 1);
        trimmed.push(dataUrl);
        if (trimmed.length > 25) trimmed.shift();
        return { ...t, history: trimmed, historyIdx: trimmed.length - 1 };
      }),
    );
  };

  const openImageInTab = (url: string, title: string, w = 1024, h = 1024) => {
    const id = `tab_${Date.now()}`;
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => {
      const nw = img.naturalWidth || w;
      const nh = img.naturalHeight || h;
      setTabs((prev) => [...prev, { id, title, width: nw, height: nh, bgColor: 'transparent', imageUrl: url, history: [], historyIdx: -1 }]);
      setActiveTabId(id);
      const fit = Math.min(100, Math.round((Math.min(720 / nw, 460 / nh)) * 100));
      setZoom(Math.max(25, fit));
    };
    img.onerror = () => {
      setTabs((prev) => [...prev, { id, title, width: w, height: h, bgColor: 'transparent', imageUrl: url, history: [], historyIdx: -1 }]);
      setActiveTabId(id);
    };
    img.src = url;
  };

  const handleCreateCanvas = () => {
    const bgColor = ncBg === 'white' ? '#ffffff' : ncBg === 'black' ? '#000000' : ncBg === 'transparent' ? 'transparent' : ncCustomColor;
    const id = `tab_${Date.now()}`;
    setTabs((prev) => [...prev, { id, title: `画布 ${ncW}×${ncH}`, width: ncW, height: ncH, bgColor, history: [], historyIdx: -1 }]);
    setActiveTabId(id);
    const fit = Math.min(100, Math.round((Math.min(720 / ncW, 460 / ncH)) * 100));
    setZoom(Math.max(20, fit));
    setNewCanvasOpen(false);
  };

  const handleLocalFile = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    const url = URL.createObjectURL(file);
    openImageInTab(url, file.name);
  };

  const handleUndo = () => {
    if (!activeTab || activeTab.historyIdx < 0) return;
    setTabs((prev) => prev.map((t) => (t.id === activeTab.id ? { ...t, historyIdx: t.historyIdx - 1 } : t)));
  };

  const handleRedo = () => {
    if (!activeTab || activeTab.historyIdx >= activeTab.history.length - 1) return;
    setTabs((prev) => prev.map((t) => (t.id === activeTab.id ? { ...t, historyIdx: t.historyIdx + 1 } : t)));
  };

  const getCanvasPoint = (e: React.MouseEvent<HTMLCanvasElement>) => {
    const canvas = canvasRef.current!;
    const rect = canvas.getBoundingClientRect();
    return {
      x: ((e.clientX - rect.left) / rect.width) * canvas.width,
      y: ((e.clientY - rect.top) / rect.height) * canvas.height,
    };
  };

  const onCanvasMouseDown = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (!activeTab || !canvasRef.current) return;
    if (tool !== 'mark' && tool !== 'fill' && tool !== 'remove') return;
    const ctx = canvasRef.current.getContext('2d');
    if (!ctx) return;
    const { x, y } = getCanvasPoint(e);
    drawingRef.current = {
      active: true,
      startX: x,
      startY: y,
      snapshot: markShape === 'rect' ? ctx.getImageData(0, 0, canvasRef.current.width, canvasRef.current.height) : undefined,
    };
    if (markShape === 'brush') {
      ctx.beginPath();
      ctx.moveTo(x, y);
      ctx.strokeStyle = tool === 'remove' ? 'rgba(239,68,68,0.65)' : markColor;
      ctx.lineWidth = brushSize;
      ctx.lineCap = 'round';
      ctx.lineJoin = 'round';
    }
  };

  const onCanvasMouseMove = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (!drawingRef.current.active || !canvasRef.current) return;
    const ctx = canvasRef.current.getContext('2d');
    if (!ctx) return;
    const { x, y } = getCanvasPoint(e);
    if (markShape === 'brush') {
      ctx.lineTo(x, y);
      ctx.stroke();
    } else if (drawingRef.current.snapshot) {
      ctx.putImageData(drawingRef.current.snapshot, 0, 0);
      ctx.strokeStyle = tool === 'remove' ? '#ef4444' : markColor;
      ctx.lineWidth = Math.max(2, brushSize / 6);
      ctx.strokeRect(
        drawingRef.current.startX,
        drawingRef.current.startY,
        x - drawingRef.current.startX,
        y - drawingRef.current.startY,
      );
    }
  };

  const onCanvasMouseUp = () => {
    if (!drawingRef.current.active || !canvasRef.current || !activeTab) return;
    drawingRef.current.active = false;
    try {
      pushSnapshot(activeTab.id, canvasRef.current.toDataURL('image/png'));
    } catch {
      // tainted cross-origin canvas
    }
  };

  const handleSaveToAssets = async () => {
    if (!canvasRef.current || !activeTab) return;
    setSaving(true);
    try {
      const blob = await new Promise<Blob | null>((resolve) => canvasRef.current!.toBlob(resolve, 'image/png'));
      if (!blob) throw new Error('无法导出画布图像');
      const file = new File([blob], `${activeTab.title.replace(/\s+/g, '-')}.png`, { type: 'image/png' });
      await pgApi.uploadFile(file, 'image');
      void refreshStorageStats();
      bumpAssetsVersion();
      message.success('已保存至资产素材库');
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '保存失败', errorMappings));
    } finally {
      setSaving(false);
    }
  };

  const handleRunAITool = async () => {
    if (!activeTab) return;
    if (!activeModel) {
      message.warning('当前暂无可用的图片模型');
      return;
    }
    setProcessing(true);
    try {
      let srcUrl = activeTab.imageUrl || '';
      if (!srcUrl && canvasRef.current) {
        srcUrl = canvasRef.current.toDataURL('image/png');
      }
      let resp: any;
      if (tool === 'upscale') {
        resp = await pgApi.enhanceImage({ model: activeModel.model_id, image: srcUrl });
      } else if (tool === 'remove_bg') {
        resp = await pgApi.removeImageBackground({ model: activeModel.model_id, image: srcUrl });
      } else {
        const promptText = editPrompt.trim() || (tool === 'split_layers' ? 'Split into layers' : tool === 'remove' ? 'Remove marked objects seamlessly' : 'Enhance and refine image');
        resp = await pgApi.generateImages({
          model: activeModel.model_id,
          prompt: promptText,
          ...(srcUrl ? { image: srcUrl } : {}),
          ...(tool === 'split_layers' ? { auto_split_layers: true } : {}),
          output_format: 'png',
        });
      }
      const entry = Array.isArray(resp?.data) ? resp.data[0] : resp;
      const outUrl = entry?.url || (entry?.b64_json ? `data:image/png;base64,${entry.b64_json}` : '');
      if (!outUrl) throw new Error('未返回编辑后的图片');
      pushSnapshot(activeTab.id, outUrl);
      setTabs((prev) => prev.map((t) => (t.id === activeTab.id ? { ...t, imageUrl: outUrl } : t)));
      message.success('AI 编辑已完成');
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || 'AI 编辑失败', errorMappings));
    } finally {
      setProcessing(false);
    }
  };

  const fileMenuItems: MenuProps['items'] = [
    { key: 'new', label: '新建画布', onClick: () => setNewCanvasOpen(true) },
    { key: 'import_local', label: '导入本地图片', onClick: () => fileInputRef.current?.click() },
    { key: 'import_asset', label: '导入素材库图片', onClick: () => setPickerOpen(true) },
    { type: 'divider' },
    { key: 'save', label: '保存至资产素材库', disabled: !activeTab, onClick: () => void handleSaveToAssets() },
  ];

  const zoomMenuItems: MenuProps['items'] = [
    { key: 'in', label: '放大', onClick: () => setZoom((z) => Math.min(250, z + 25)) },
    { key: 'out', label: '缩小', onClick: () => setZoom((z) => Math.max(25, z - 25)) },
    { key: '100', label: '100%', onClick: () => setZoom(100) },
    { key: '200', label: '200%', onClick: () => setZoom(200) },
    { key: 'fit', label: '适应屏幕', onClick: () => setZoom(75) },
  ];

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      <input ref={fileInputRef} type="file" accept="image/*" style={{ display: 'none' }} onChange={handleLocalFile} />

      {/* Top Toolbar */}
      <div style={{ height: 46, padding: '0 14px', borderBottom: '1px solid var(--pg-border)', background: 'var(--pg-bg-elev)', display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, overflowX: 'auto' }}>
        <Space size={6}>
          <Dropdown menu={{ items: fileMenuItems }}>
            <Button size="small">文件</Button>
          </Dropdown>
          <Button size="small" icon={<SaveOutlined />} disabled={!activeTab} loading={saving} onClick={() => void handleSaveToAssets()}>保存</Button>
          <Button size="small" icon={<UndoOutlined />} disabled={!activeTab || activeTab.historyIdx < 0} onClick={handleUndo} />
          <Button size="small" icon={<RedoOutlined />} disabled={!activeTab || activeTab.historyIdx >= (activeTab?.history.length || 0) - 1} onClick={handleRedo} />
          <Tooltip title="新建画布标签页">
            <Button size="small" icon={<PlusOutlined />} onClick={() => setNewCanvasOpen(true)} />
          </Tooltip>
        </Space>

        <Space size={4} style={{ flex: 1, justifyContent: 'center', overflow: 'hidden' }}>
          {tabs.map((tb) => (
            <Tag
              key={tb.id}
              closable
              color={tb.id === activeTabId ? 'blue' : undefined}
              onClick={() => setActiveTabId(tb.id)}
              onClose={(e) => {
                e.preventDefault();
                setTabs((prev) => {
                  const next = prev.filter((x) => x.id !== tb.id);
                  if (activeTabId === tb.id) setActiveTabId(next[next.length - 1]?.id || '');
                  return next;
                });
              }}
              style={{ cursor: 'pointer', margin: 0 }}
            >
              {tb.title}
            </Tag>
          ))}
        </Space>

        <Space size={6}>
          <Dropdown menu={{ items: zoomMenuItems }}>
            <Button size="small" icon={<ZoomInOutlined />}>{zoom}%</Button>
          </Dropdown>
          <Button size="small" onClick={() => setZoom(75)}>适应屏幕</Button>
        </Space>
      </div>

      {/* Main Workspace */}
      <div style={{ flex: 1, minHeight: 0, display: 'flex', overflow: 'hidden' }}>
        {/* Left 10-Tool Dock */}
        <aside style={{ width: 82, borderRight: '1px solid var(--pg-border)', background: 'var(--pg-bg-elev)', overflowY: 'auto', padding: '10px 6px', display: 'flex', flexDirection: 'column', gap: 4 }}>
          {TOOLS.map((tl) => (
            <Tooltip key={tl.key} title={tl.desc} placement="right">
              <button
                onClick={() => setTool(tl.key)}
                style={{
                  border: tool === tl.key ? '1px solid var(--pg-accent)' : '1px solid transparent',
                  background: tool === tl.key ? 'var(--pg-accent-soft)' : 'transparent',
                  color: tool === tl.key ? 'var(--pg-accent)' : 'var(--pg-text-secondary)',
                  borderRadius: 10,
                  padding: '8px 4px',
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'center',
                  gap: 4,
                  fontSize: 11,
                  cursor: 'pointer',
                  lineHeight: 1.2,
                }}
              >
                {tl.icon}
                <span>{tl.label}</span>
              </button>
            </Tooltip>
          ))}
        </aside>

        {/* Center Canvas or Entry Cards */}
        <section style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column', background: 'var(--pg-bg)', overflow: 'hidden' }}>
          <div style={{ flex: 1, overflow: 'auto', display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 24 }}>
            {!activeTab ? (
              <div style={{ width: '100%', maxWidth: 760 }}>
                <div style={{ textAlign: 'center', marginBottom: 24 }}>
                  <h2 style={{ margin: 0, fontSize: 22, fontWeight: 600 }}>编辑图片</h2>
                  <p style={{ margin: '6px 0 0', opacity: 0.68, fontSize: 13.5 }}>导入图片或创建空白画布，使用 AI 工具进行精修、抠图、放大与拆分图层</p>
                </div>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: 14 }}>
                  {[
                    { title: '本地图片', desc: '从设备选择图片开始编辑', icon: <UploadOutlined style={{ fontSize: 22 }} />, onClick: () => fileInputRef.current?.click() },
                    { title: '在线素材', desc: '从资产素材库、作品或收藏夹导入', icon: <FolderOpenOutlined style={{ fontSize: 22 }} />, onClick: () => setPickerOpen(true) },
                    { title: '新建画布', desc: '从标记开始，或生成新图像', icon: <PlusOutlined style={{ fontSize: 22 }} />, onClick: () => setNewCanvasOpen(true) },
                    { title: '提示', desc: '使用提示词编辑图片', icon: <MessageSquareText size={22} />, onClick: () => { setTool('prompt'); setNewCanvasOpen(true); } },
                    { title: '标记', desc: '用文本、笔画或区域标出要改的位置', icon: <HighlightOutlined style={{ fontSize: 22 }} />, onClick: () => { setTool('mark'); setNewCanvasOpen(true); } },
                    { title: '放大', desc: '提升图像质量与清晰度', icon: <ExpandOutlined style={{ fontSize: 22 }} />, onClick: () => { setTool('upscale'); setPickerOpen(true); } },
                  ].map((card) => (
                    <div
                      key={card.title}
                      onClick={card.onClick}
                      style={{
                        padding: 20,
                        borderRadius: 14,
                        background: 'var(--pg-surface)',
                        border: '1px solid var(--pg-border)',
                        cursor: 'pointer',
                        display: 'flex',
                        flexDirection: 'column',
                        gap: 8,
                        transition: 'border-color 150ms ease',
                      }}
                    >
                      <span style={{ color: 'var(--pg-accent)' }}>{card.icon}</span>
                      <strong style={{ fontSize: 15 }}>{card.title}</strong>
                      <span style={{ fontSize: 12.5, opacity: 0.7 }}>{card.desc}</span>
                    </div>
                  ))}
                </div>
              </div>
            ) : (
              <canvas
                ref={canvasRef}
                onMouseDown={onCanvasMouseDown}
                onMouseMove={onCanvasMouseMove}
                onMouseUp={onCanvasMouseUp}
                onMouseLeave={onCanvasMouseUp}
                style={{
                  width: `${Math.round((activeTab.width * zoom) / 100)}px`,
                  maxWidth: '100%',
                  height: 'auto',
                  boxShadow: 'var(--pg-shadow-card)',
                  borderRadius: 6,
                  cursor: tool === 'mark' || tool === 'fill' || tool === 'remove' ? 'crosshair' : 'default',
                  backgroundImage: activeTab.bgColor === 'transparent'
                    ? 'linear-gradient(45deg, #444 25%, transparent 25%), linear-gradient(-45deg, #444 25%, transparent 25%), linear-gradient(45deg, transparent 75%, #444 75%), linear-gradient(-45deg, transparent 75%, #444 75%)'
                    : undefined,
                  backgroundSize: '16px 16px',
                  backgroundPosition: '0 0, 0 8px, 8px -8px, -8px 0px',
                }}
              />
            )}
          </div>

          {/* Contextual Tool Bar */}
          {activeTab && (
            <div style={{ padding: '10px 16px', borderTop: '1px solid var(--pg-border)', background: 'var(--pg-bg-elev)', display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
              <Space wrap size={8}>
                <Tag color="blue" style={{ margin: 0 }}>{TOOLS.find((x) => x.key === tool)?.label}</Tag>
                {(tool === 'mark' || tool === 'fill' || tool === 'remove') && (
                  <>
                    <Radio.Group size="small" value={markShape} onChange={(e) => setMarkShape(e.target.value)} options={[{ label: '画笔', value: 'brush' }, { label: '框选', value: 'rect' }]} optionType="button" />
                    <Slider min={4} max={80} value={brushSize} onChange={setBrushSize} style={{ width: 90, margin: 0 }} />
                    {tool !== 'remove' && <ColorPicker size="small" value={markColor} onChange={(_, hex) => setMarkColor(hex)} />}
                  </>
                )}
                {!['move', 'upscale', 'remove_bg'].includes(tool) && (
                  <Input
                    size="small"
                    placeholder="描述修改内容..."
                    value={editPrompt}
                    onChange={(e) => setEditPrompt(e.target.value)}
                    style={{ width: 240 }}
                    onPressEnter={() => void handleRunAITool()}
                  />
                )}
                <Select
                  size="small"
                  style={{ width: 170 }}
                  value={activeModel?.mid}
                  onChange={setModelMid}
                  options={imageModels.map((m) => ({ label: m.name, value: m.mid }))}
                  placeholder="选择图片模型"
                />
              </Space>

              <Space size={8}>
                {activeTab.historyIdx >= 0 && (
                  <Button size="small" icon={<DeleteOutlined />} onClick={() => setTabs((prev) => prev.map((t) => (t.id === activeTab.id ? { ...t, history: [], historyIdx: -1 } : t)))}>
                    清空标记
                  </Button>
                )}
                <Button type="primary" size="small" loading={processing} onClick={() => void handleRunAITool()}>
                  执行 {TOOLS.find((x) => x.key === tool)?.label}
                </Button>
              </Space>
            </div>
          )}
        </section>
      </div>

      {/* New Canvas Dialog */}
      <Modal
        open={newCanvasOpen}
        onCancel={() => setNewCanvasOpen(false)}
        title="新建画布"
        okText="创建画布"
        cancelText="取消"
        onOk={handleCreateCanvas}
        width={540}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>分辨率预设</div>
            <Radio.Group value={ncRes} onChange={(e) => setNcRes(e.target.value)} optionType="button" buttonStyle="solid" options={['1K', 'HD', '2K', '4K']} />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>方向</div>
            <Radio.Group value={ncOrient} onChange={(e) => setNcOrient(e.target.value)} optionType="button" options={[{ label: '横版', value: 'landscape' }, { label: '竖版', value: 'portrait' }]} />
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>画面比例</div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
              {ASPECT_PRESETS.map((p) => (
                <Button key={p.label} size="small" type={ncRatio === p.label ? 'primary' : 'default'} onClick={() => setNcRatio(p.label)}>
                  {p.label}
                </Button>
              ))}
              <Button size="small" type={ncRatio === 'custom' ? 'primary' : 'default'} onClick={() => setNcRatio('custom')}>自定义</Button>
            </div>
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>像素尺寸 (64 - 4096 px)</div>
            <Space size={8} wrap>
              <InputNumber min={64} max={4096} value={ncW} onChange={(v) => {
                if (!v) return;
                if (ncLock && ncW > 0) setNcH(Math.max(64, Math.min(4096, Math.round((v * ncH) / ncW))));
                setNcW(v);
              }} prefix="W" style={{ width: 130 }} />
              <Button size="small" icon={<SwapOutlined />} onClick={() => { setNcW(ncH); setNcH(ncW); }} />
              <InputNumber min={64} max={4096} value={ncH} onChange={(v) => {
                if (!v) return;
                if (ncLock && ncH > 0) setNcW(Math.max(64, Math.min(4096, Math.round((v * ncW) / ncH))));
                setNcH(v);
              }} prefix="H" style={{ width: 130 }} />
              <Button size="small" icon={ncLock ? <LockOutlined /> : <UnlockOutlined />} onClick={() => setNcLock((v) => !v)} />
            </Space>
          </div>
          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>画布背景</div>
            <Space>
              <Radio.Group value={ncBg} onChange={(e) => setNcBg(e.target.value)} optionType="button" options={[
                { label: '白色', value: 'white' },
                { label: '黑色', value: 'black' },
                { label: '透明', value: 'transparent' },
                { label: '自定义', value: 'custom' },
              ]} />
              {ncBg === 'custom' && <ColorPicker value={ncCustomColor} onChange={(_, hex) => setNcCustomColor(hex)} />}
            </Space>
          </div>
        </div>
      </Modal>

      <AssetPickerModal
        open={pickerOpen}
        onClose={() => setPickerOpen(false)}
        mediaFilter="image"
        multiple={false}
        onConfirm={(selected: PGAsset[]) => {
          if (selected[0]?.file_url) openImageInTab(selected[0].file_url, selected[0].file_name || '素材图片');
        }}
      />
    </div>
  );
};

export default ImageEditorView;
