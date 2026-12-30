import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent } from 'react';
import { Button, ColorPicker, InputNumber, Modal, Popconfirm, Radio, Space, Spin } from 'antd';
import {
  CloseOutlined, DownloadOutlined, FolderOpenOutlined, LockOutlined,
  PlusOutlined, RedoOutlined, SaveOutlined, SwapOutlined, UndoOutlined,
  UnlockOutlined, UploadOutlined,
} from '@ant-design/icons';
import {
  Move, MessageSquareText, Highlighter, Brush, Eraser, Crop, Maximize,
  Sparkles, Layers, Scissors, Scan,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import AssetPickerModal from '../components/AssetPickerModal';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi } from '../services/pg2026Api';
import { imageTool } from '../services/mediaPayload';
import { isRelayContentUrl, mediaError, readImageResults, wasCanceled } from '../services/mediaResults';
import { ModelField } from '../media/Controls';
import {
  appendFrame, editorModels, exportName, fileUrl, imageFrame, makeImage, paint, toPng,
  type EditorTool, type CanvasTab, type Frame, type Mark,
} from '../media/editor';
import { useIncoming, useStudioModel } from '../media/useStudioModel';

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


const TOOLS = {
  move: Move, prompt: MessageSquareText, mark: Highlighter, fill: Brush, erase: Eraser,
  crop_expand: Crop, upscale: Maximize, interactive: Sparkles, split_layers: Layers, remove_bg: Scissors,
};

type Drag = { id: number; point: [number, number]; mark?: Mark };

function coords(e: PointerEvent<HTMLCanvasElement>): [number, number] {
  const rect = e.currentTarget.getBoundingClientRect();
  return [
    (e.clientX - rect.left) * e.currentTarget.width / rect.width,
    (e.clientY - rect.top) * e.currentTarget.height / rect.height,
  ];
}

async function decodeImage(input: string | Blob, signal: AbortSignal) {
  if (typeof input === 'string' && isRelayContentUrl(input)) input = await pgApi.getMediaBlob(input, signal);
  const source = typeof input === 'string' ? input : URL.createObjectURL(input);
  try {
    const img = await makeImage(source);
    signal.throwIfAborted();
    return imageFrame(img);
  } finally {
    if (typeof input !== 'string') URL.revokeObjectURL(source);
  }
}

// Keep the selected tool and canvas visible without moving the surrounding page.
function useVisibleSelection<T extends HTMLElement>(key: string | number | undefined) {
  const selected = useRef<T>(null);
  useLayoutEffect(() => {
    const item = selected.current;
    const strip = item?.parentElement;
    if (!item || !strip) return;
    const reveal = () => {
      const { left, right, top, bottom } = item.getBoundingClientRect();
      const box = strip.getBoundingClientRect();
      if (left < box.left || right > box.right) strip.scrollLeft += (left + right - box.left - box.right) / 2;
      if (top < box.top || bottom > box.bottom) strip.scrollTop += (top + bottom - box.top - box.bottom) / 2;
    };
    const observer = new ResizeObserver(reveal);
    observer.observe(strip);
    observer.observe(item);
    reveal();
    return () => observer.disconnect();
  }, [key]);
  return selected;
}

export default function ImageEditorView() {
  const { t } = useTranslation('studio');
  const { modelsByType, getSessionSignal, errorMappings, bumpAssetsVersion, refreshStorageStats, storageConfigured } = usePlayground2026();
  const [tabs, setTabs] = useState<CanvasTab[]>([]);
  const [current, setCurrent] = useState(0);
  const [tool, setTool] = useState<EditorTool>('prompt');
  const [zoom, setZoom] = useState(1);
  const [autoFit, setAutoFit] = useState(true);
  const [shape, setShape] = useState<Mark['shape']>('brush');
  const [color, setColor] = useState('#be552e');
  const [width, setWidth] = useState(36);
  const [prompt, setPrompt] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [picker, setPicker] = useState(false);
  const [newCanvasOpen, setNewCanvasOpen] = useState(false);
  const [resize, setResize] = useState(false);
  const lock = useRef(false);
  const nextId = useRef(0);
  const canvas = useRef<HTMLCanvasElement>(null);
  const port = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const drag = useRef<Drag | null>(null);
  const tab = tabs.find(item => item.id === current) || tabs[0];
  const frame = tab?.history[tab.index];
  const activeTool = useVisibleSelection<HTMLButtonElement>(tool);
  const activeTab = useVisibleSelection<HTMLDivElement>(tab?.id);
  const drawing = ['fill', 'erase', 'mark'].includes(tool);
  const ai = !['move', 'mark', 'crop_expand'].includes(tool);
  const needText = ['fill', 'prompt', 'interactive'].includes(tool);
  const models = useMemo(() => editorModels(modelsByType('image'), tool), [modelsByType, tool]);

  const [ncRes, setNcRes] = useState<'1K' | 'HD' | '2K' | '4K'>('1K');
  const [ncOrient, setNcOrient] = useState<'landscape' | 'portrait'>('landscape');
  const [ncRatio, setNcRatio] = useState<string>('1:1');
  const [ncW, setNcW] = useState<number>(1024);
  const [ncH, setNcH] = useState<number>(1024);
  const [ncLock, setNcLock] = useState<boolean>(true);
  const [ncBg, setNcBg] = useState<'white' | 'black' | 'transparent' | 'custom'>('white');
  const [ncCustomColor, setNcCustomColor] = useState<string>('#1e293b');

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


  function add(frame: Frame, title = '') {
    const id = ++nextId.current;
    setTabs(prev => [...prev, { id, title, history: [frame], index: 0 }]);
    setCurrent(id);
    setAutoFit(true);
  }
  function push(frame: Frame) {
    setTabs(prev => prev.map(item => item.id === tab.id ? appendFrame(item, frame) : item));
    if (frame.width !== tab.history[tab.index].width || frame.height !== tab.history[tab.index].height) setAutoFit(true);
    setNotice('');
  }
  function jump(offset: number) {
    setTabs(prev => prev.map(item => item.id === tab.id ? { ...item, index: item.index + offset } : item));
    setNotice('');
  }
  async function perform(action: (signal: AbortSignal) => Promise<void>, fallback: string) {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await action(getSessionSignal());
    } catch (e) {
      if (!wasCanceled(e)) setError(mediaError(e, fallback, errorMappings));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  function checkSize(frame: Frame) {
    if (frame.width * frame.height > 16_777_216 || Math.max(frame.width, frame.height) > 8192) throw new Error(t('media.tooLarge'));
    return frame;
  }
  function openImage(data: string | File, name?: string) {
    void perform(async signal => add(checkSize(await decodeImage(data, signal)), name), t('media.loadFailed'));
  }

  const incoming = useIncoming(h => {
    if (h.modelMid) {
      const target = modelsByType('image').find(model => model.mid === h.modelMid);
      const kind = target && imageTool(target);
      setTool(kind === 'enhance' ? 'upscale' : kind === 'remove_bg' ? 'remove_bg' : 'prompt');
    }
    const url = h.editImageUrl || h.sourceAsset?.file_url;
    if (url) openImage(url, h.sourceAsset?.file_name);
    if (h.prompt != null) setPrompt(h.prompt);
  });
  const selection = useStudioModel(models, 'image', incoming);
  const { model, missing } = selection;
  const canRun = ai && frame && model && !missing && (!needText || !!prompt.trim()) && (!drawing || frame.marks.length > 0);

  useLayoutEffect(() => {
    drag.current = null;
    if (canvas.current && frame) paint(canvas.current, frame, 'marks');
  }, [frame, tool]);
  useEffect(() => {
    const node = port.current;
    if (!frame || !node || !autoFit) return;
    const fit = () => {
      const factor = Math.min((node.clientWidth - 32) / frame.width, (node.clientHeight - 32) / frame.height, 1);
      setZoom(Math.max(.01, factor));
    };
    fit();
    const observer = new ResizeObserver(fit);
    observer.observe(node);
    return () => observer.disconnect();
  }, [frame, autoFit]);

  function createDialog(resizing = false) {
    setResize(resizing);
    if (resizing && frame) {
      setNcRatio('custom');
      setNcW(Math.max(64, Math.min(4096, frame.width)));
      setNcH(Math.max(64, Math.min(4096, frame.height)));
      setNcBg('transparent');
    }
    setNewCanvasOpen(true);
  }
  function handleCreateCanvas() {
    const background = ncBg === 'custom' ? ncCustomColor : ncBg;
    const next: Frame = { source: null, width: ncW, height: ncH, background, marks: [] };
    setNewCanvasOpen(false);
    if (!resize || !frame) return add(next);
    void perform(async signal => {
      const copy = document.createElement('canvas');
      const out = document.createElement('canvas');
      paint(copy, frame, 'image');
      paint(out, next, 'image');
      const x = Math.floor((ncW - frame.width) / 2);
      const y = Math.floor((ncH - frame.height) / 2);
      out.getContext('2d')!.drawImage(copy, x, y);
      const resized = await decodeImage(await toPng(out), signal);
      resized.marks = frame.marks.map(mark => ({ ...mark, points: mark.points.map(([px, py]) => [px + x, py + y]) }));
      push(resized);
    }, t('media.actionFailed'));
  }

  function start(e: PointerEvent<HTMLCanvasElement>) {
    if (busy || !frame || !e.isPrimary || e.button !== 0 || (!drawing && tool !== 'move')) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    const mark: Mark | undefined = drawing ? { points: [coords(e)], shape, width, color } : undefined;
    drag.current = { id: e.pointerId, point: [e.clientX, e.clientY], mark };
    if (mark) paint(e.currentTarget, frame, 'marks', mark);
  }
  function move(e: PointerEvent<HTMLCanvasElement>) {
    const d = drag.current;
    if (!d || e.pointerId !== d.id) return;
    if (d.mark) {
      const point = coords(e);
      if (d.mark.shape === 'rect') d.mark.points[1] = point;
      else d.mark.points.push(point);
      paint(e.currentTarget, frame, 'marks', d.mark);
    } else {
      port.current?.scrollBy(d.point[0] - e.clientX, d.point[1] - e.clientY);
      d.point = [e.clientX, e.clientY];
    }
  }
  function finish(e: PointerEvent<HTMLCanvasElement>) {
    const d = drag.current;
    if (!d || d.id !== e.pointerId) return;
    drag.current = null;
    if (!d.mark) return;
    const [from, to] = d.mark.points;
    const empty = d.mark.shape === 'rect' && (!to || from[0] === to[0] || from[1] === to[1]);
    if (e.type !== 'pointerup' || empty) paint(e.currentTarget, frame, 'marks');
    else push({ ...frame, marks: [...frame.marks, d.mark] });
  }

  function save(library: boolean) {
    if (!frame || !canvas.current) return;
    const output = canvas.current;
    void perform(async signal => {
      const png = await toPng(output);
      const filename = exportName(tab, frame);
      signal.throwIfAborted();
      if (library) {
        await pgApi.uploadFile(new File([png], filename, { type: 'image/png' }), 'image', signal);
        setNotice(t('media.savedAsset'));
        bumpAssetsVersion();
        void refreshStorageStats();
      } else {
        const link = document.createElement('a');
        link.href = URL.createObjectURL(png);
        link.download = filename;
        link.click();
        setTimeout(() => URL.revokeObjectURL(link.href), 1000);
      }
    }, t('media.saveFailed'));
  }
  function run() {
    if (!canRun || !model || !frame) return;
    void perform(async signal => {
      const original = document.createElement('canvas');
      paint(original, frame, 'image');
      const source = await toPng(original);
      let response: unknown;
      const text = tool === 'erase' ? t('media.erasePrompt') : tool === 'split_layers' ? t('media.splitInstruction') : prompt.trim();
      if (drawing || model.endpoint?.endsWith('/edits')) {
        const form = new FormData();
        form.set('model', model.model_id);
        form.set('prompt', text);
        form.set('image', source, 'source.png');
        let bytes = source.size;
        if (drawing) {
          paint(original, frame, 'mask');
          const mask = await toPng(original);
          bytes += mask.size;
          form.set('mask', mask, 'mask.png');
        }
        if (tool === 'split_layers') form.set('auto_split_layers', 'true');
        if (bytes > 10_000_000) throw new Error(t('media.tooLarge'));
        response = await pgApi.editImages(form, signal);
      } else {
        const body = { model: model.model_id, image: await fileUrl(source) };
        if (body.image.length > 10_000_000) throw new Error(t('media.tooLarge'));
        if (tool === 'upscale') response = await pgApi.enhanceImage(body, signal);
        else if (tool === 'remove_bg') response = await pgApi.removeImageBackground(body, signal);
        else response = await pgApi.generateImages({ ...body, prompt: text, ...(tool === 'split_layers' ? { auto_split_layers: true } : {}) }, signal);
      }
      const urls = readImageResults(response);
      if (!urls.length) throw new Error(mediaError(response, t('media.noResult')));
      const layers = await Promise.all(urls.map(async url => checkSize(await decodeImage(url, signal))));
      push(layers[0]);
      for (const layer of layers.slice(1)) add(layer);
      if (tool === 'interactive') setPrompt('');
    }, t('media.generateFailed'));
  }

  return <div className="pgm-layout pgm-editor">
    <input ref={input} type="file" hidden accept="image/png,image/jpeg,image/webp,image/gif" onChange={e => {
      const file = e.target.files?.[0];
      if (file) openImage(file, file.name);
      e.target.value = '';
    }} />
    <header className="pgm-editor-bar">
      <h2>{t('media.editor')}</h2>
      <div className="pgm-actions">
        <Button type="text" disabled={busy} aria-label={t('media.newCanvas')} title={t('media.newCanvas')}
          icon={<PlusOutlined />} onClick={() => createDialog()}><span>{t('media.newCanvas')}</span></Button>
        <Button type="text" disabled={busy} aria-label={t('media.openImage')} title={t('media.openImage')}
          icon={<UploadOutlined />} onClick={() => input.current?.click()}><span>{t('media.openImage')}</span></Button>
        <Button type="text" disabled={busy} aria-label={t('media.library')} title={t('media.library')}
          icon={<FolderOpenOutlined />} onClick={() => setPicker(true)}><span>{t('media.library')}</span></Button>
      </div>
      <div className="pgm-actions">
        <Button type="text" disabled={busy || !tab || tab.index === 0} aria-label={t('media.undo')} title={t('media.undo')}
          icon={<UndoOutlined />} onClick={() => jump(-1)} />
        <Button type="text" disabled={busy || !tab || tab.index === tab.history.length - 1} aria-label={t('media.redo')}
          title={t('media.redo')} icon={<RedoOutlined />} onClick={() => jump(1)} />
        <Button type="text" disabled={busy || !tab} aria-label={t('media.download')} title={t('media.download')}
          icon={<DownloadOutlined />} onClick={() => save(false)} />
        {storageConfigured && <Button disabled={busy || !tab} aria-label={t('media.saveAsset')} title={t('media.saveAsset')}
          icon={<SaveOutlined />} onClick={() => save(true)}><span>{t('media.save')}</span></Button>}
      </div>
    </header>
    <div className="pgm-editor-main">
      <div className="pgm-tools">
        {Object.entries(TOOLS).map(([id, Icon]) => {
          const key = id as EditorTool;
          return <button type="button" key={id} ref={tool === key ? activeTool : null}
            aria-pressed={tool === key} disabled={busy || (!frame && key === 'crop_expand')}
            onClick={() => {
              setError('');
              if (key === 'crop_expand') return createDialog(true);
              if (tool !== key && !editorModels(modelsByType('image'), key).some(m => m.mid === model?.mid)) selection.select('');
              setTool(key);
            }}><Icon size={16} strokeWidth={1.6} />{t('media.' + id)}</button>;
        })}
      </div>
      <div className="pgm-desk">
        {tabs.length > 0 && <div className="pgm-tabs">
          {tabs.map(item => {
            const title = item.title || t('media.canvas') + ' ' + item.id;
            return <div key={item.id} ref={tab === item ? activeTab : null} data-active={tab === item}>
              <button type="button" disabled={busy} aria-pressed={tab === item} title={title} onClick={() => {
                setCurrent(item.id);
                setAutoFit(true);
                setNotice('');
                setError('');
              }}>{title}</button>
              <Popconfirm title={t('media.closeConfirm')} disabled={busy} okText={t('media.closeCanvas')} cancelText={t('media.keep')}
                onConfirm={() => {
                  setTabs(prev => prev.filter(other => other.id !== item.id));
                  if (item === tab) setAutoFit(true);
                }}>
                <Button type="text" size="small" icon={<CloseOutlined />} disabled={busy}
                  aria-label={t('media.closeCanvas') + ' · ' + title} />
              </Popconfirm>
            </div>;
          })}
        </div>}
        <div className="pgm-port" ref={port}>
          {frame ? <canvas ref={canvas} aria-label={t('media.canvas')}
            style={{
              width: frame.width * zoom, height: frame.height * zoom,
              cursor: drawing ? 'crosshair' : tool === 'move' ? 'grab' : 'default',
              touchAction: drawing || tool === 'move' ? 'none' : 'auto'
            }}
            onPointerDown={start} onPointerMove={move} onPointerUp={finish}
            onPointerCancel={finish} onLostPointerCapture={finish} />
            : <div className="pgm-empty">
              <h3>{t('media.openImage')}</h3>
              <Space wrap>
                <Button disabled={busy} onClick={() => createDialog()}>{t('media.newCanvas')}</Button>
                <Button type="primary" disabled={busy} icon={<UploadOutlined />} onClick={() => input.current?.click()}>{t('media.openImage')}</Button>
                <Button disabled={busy} onClick={() => setPicker(true)}>{t('media.library')}</Button>
              </Space>
            </div>}
        </div>
        {frame && <div className="pgm-scale">
          <span>{frame.width} × {frame.height}</span>
          <input type="range" min={1} max={400} value={Math.round(zoom * 100)} aria-label={t('media.zoom')}
            onChange={e => { setAutoFit(false); setZoom(Number(e.target.value) / 100); }} />
          <span>{Math.round(zoom * 100)}%</span>
          <Button type="text" size="small" aria-label={t('media.fit')} title={t('media.fit')} icon={<Scan size={15} />}
            onClick={() => setAutoFit(true)} />
        </div>}
        {busy && <div className="pgm-working"><Spin /></div>}
      </div>
    </div>
    <div className="pgm-editor-bottom">
      {error && <p className="pgm-warning" role="alert">{error}</p>}
      {notice && <p className="pgm-hint" role="status">{notice}</p>}
      {drawing && <div className="pgm-paint">
        <Radio.Group disabled={busy} optionType="button" value={shape} onChange={e => setShape(e.target.value)} options={[
          { value: 'brush', label: t('media.brush') }, { value: 'rect', label: t('media.rect') },
        ]} />
        {shape === 'brush' && <input aria-label={t('media.width')} type="range" min={1} max={180}
          disabled={busy} value={width} onChange={e => setWidth(Number(e.target.value))} />}
        <input type="color" value={color} disabled={busy} aria-label={t('media.color')} onChange={e => setColor(e.target.value)} />
        <Button type="text" disabled={busy || !frame?.marks.length} onClick={() => push({ ...frame, marks: [] })}>{t('media.clear')}</Button>
        {ai && !frame?.marks.length && <span className="pgm-hint">{t('media.maskHint')}</span>}
      </div>}
      {ai && <div className="pgm-editor-run">
        <ModelField selection={selection} disabled={busy} />
        {needText && <textarea className="pgm-input" rows={1} value={prompt} disabled={busy} aria-label={t('media.prompt')}
          onChange={e => setPrompt(e.target.value)} placeholder={t('media.editHint')} />}
        <Button type="primary" disabled={!canRun || busy} onClick={run}>{t('media.apply')}</Button>
      </div>}
    </div>
    <AssetPickerModal open={picker} onClose={() => setPicker(false)} mediaFilter="image" multiple={false} maxSelect={1}
      onConfirm={selected => {
        setPicker(false);
        const asset = selected[0];
        if (asset?.file_url) openImage(asset.file_url, asset.file_name);
      }} />
    {/* New Canvas Dialog */}
    <Modal
      open={newCanvasOpen}
      onCancel={() => setNewCanvasOpen(false)}
      title={resize ? t('media.crop_expand') : t('media.newCanvas')}
      okText={resize ? t('media.resize') : t('media.createCanvas')}
      cancelText={t('media.keep')}
      onOk={handleCreateCanvas}
      okButtonProps={{ disabled: ncW < 64 || ncW > 4096 || ncH < 64 || ncH > 4096 }}
      width={540}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
        <div>
          <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>{t('media.resolution')}</div>
          <Radio.Group value={ncRes} onChange={(e) => setNcRes(e.target.value)} optionType="button" buttonStyle="solid" options={['1K', 'HD', '2K', '4K']} />
        </div>
        <div>
          <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>{t('media.orientation')}</div>
          <Radio.Group value={ncOrient} onChange={(e) => setNcOrient(e.target.value)} optionType="button" options={[{ label: t('media.landscape'), value: 'landscape' }, { label: t('media.portrait'), value: 'portrait' }]} />
        </div>
        <div>
          <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>{t('media.aspect')}</div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {ASPECT_PRESETS.map((p) => (
              <Button key={p.label} size="small" type={ncRatio === p.label ? 'primary' : 'default'} onClick={() => { setNcRatio(p.label); setNcOrient(p.w >= p.h ? 'landscape' : 'portrait'); }}>
                {p.label}
              </Button>
            ))}
            <Button size="small" type={ncRatio === 'custom' ? 'primary' : 'default'} onClick={() => setNcRatio('custom')}>{t('media.custom')}</Button>
          </div>
        </div>
        <div>
          <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>{t('media.pixelSize')}</div>
          <Space size={8} wrap>
            <InputNumber precision={0} min={64} max={4096} value={ncW} onChange={(v) => {
              if (!v) return;
              setNcRatio('custom');
              if (ncLock && ncW > 0) setNcH(Math.max(64, Math.min(4096, Math.round((v * ncH) / ncW))));
              setNcW(v);
            }} aria-label={t('media.width')} prefix="W" style={{ width: 130 }} />
            <Button aria-label={t('media.swap')} size="small" icon={<SwapOutlined />} onClick={() => { setNcRatio('custom'); setNcW(ncH); setNcH(ncW); }} />
            <InputNumber precision={0} min={64} max={4096} value={ncH} onChange={(v) => {
              if (!v) return;
              setNcRatio('custom');
              if (ncLock && ncH > 0) setNcW(Math.max(64, Math.min(4096, Math.round((v * ncW) / ncH))));
              setNcH(v);
            }} aria-label={t('media.height')} prefix="H" style={{ width: 130 }} />
            <Button aria-label={t('media.lockAspect')} aria-pressed={ncLock} size="small" icon={ncLock ? <LockOutlined /> : <UnlockOutlined />} onClick={() => setNcLock((v) => !v)} />
          </Space>
        </div>
        <div>
          <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>{t('media.background')}</div>
          <Space wrap>
            <Radio.Group value={ncBg} onChange={(e) => setNcBg(e.target.value)} optionType="button" style={{ display: 'flex', flexWrap: 'wrap' }} options={[
              { label: t('media.white'), value: 'white' },
              { label: t('media.black'), value: 'black' },
              { label: t('media.transparent'), value: 'transparent' },
              { label: t('media.custom'), value: 'custom' },
            ]} />
            {ncBg === 'custom' && <ColorPicker value={ncCustomColor} onChange={(_, hex) => setNcCustomColor(hex)} />}
          </Space>
        </div>
      </div>
    </Modal>


  </div>;
}
