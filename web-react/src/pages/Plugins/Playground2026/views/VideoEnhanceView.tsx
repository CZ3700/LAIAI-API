import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, Empty, Radio, Select, Space, Spin, Switch, Tag, Upload } from 'antd';
import {
  CloudUploadOutlined,
  DeleteOutlined,
  FolderOpenOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';

const VideoEnhanceView: React.FC = () => {
  const { message } = App.useApp();
  const { models, errorMappings, registerPendingTask, assetsVersion, refreshStorageStats } = usePlayground2026();

  const enhanceModels = useMemo(() => {
    const dedicated = models.filter((m) => m.scheme_type === 'video_enhance' || /enhance-video|super/i.test(m.model_id));
    if (dedicated.length > 0) return dedicated;
    return [];
  }, [models]);

  const [modelMid, setModelMid] = useState('');
  const [targetRes, setTargetRes] = useState<'720p' | '1080p' | '2k' | '4k'>('1080p');
  const [interp, setInterp] = useState(false);
  const [queue, setQueue] = useState<PGAsset[]>([]);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [splitPct, setSplitPct] = useState(52);
  const [history, setHistory] = useState<PGAsset[]>([]);
  const [loadingHist, setLoadingHist] = useState(false);
  const draggingRef = useRef(false);
  const stageRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!modelMid && enhanceModels.length > 0) setModelMid(enhanceModels[0].mid);
  }, [enhanceModels, modelMid]);

  const loadHistory = useCallback(async () => {
    setLoadingHist(true);
    try {
      const res = await pgApi.listAssets({ source: 'work', media_type: 'video', per_page: 30 });
      const rows = (res?.data || []).filter((a) => String(a.param_values || '').includes('video_enhance'));
      setHistory(rows);
    } catch {
      setHistory([]);
    } finally {
      setLoadingHist(false);
    }
  }, []);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory, assetsVersion]);

  const handleUploadLocal = async (file: File) => {
    if (queue.length >= 100) {
      message.warning('单批最多添加 100 个视频');
      return false;
    }
    setUploading(true);
    try {
      const created = await pgApi.uploadFile(file, 'video');
      setQueue((prev) => [...prev, created]);
      void refreshStorageStats();
      message.success(`已添加 ${file.name}`);
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '上传失败', errorMappings));
    } finally {
      setUploading(false);
    }
    return false;
  };

  const handleStartEnhance = async () => {
    const active = enhanceModels.find((m) => m.mid === modelMid) || enhanceModels[0];
    if (!active) {
      message.warning('暂无可用超画质模型，请先在后台启用超画质模型通道');
      return;
    }
    if (queue.length === 0) {
      message.warning('请先添加待增强视频');
      return;
    }
    setSubmitting(true);
    try {
      for (const vid of queue) {
        const resp = await pgApi.createVideoEnhanceTask({
          model: active.model_id,
          video_url: vid.file_url,
          resolution: targetRes,
          frame_interpolation: interp,
        });
        const taskId = resp?.task_id || resp?.id || resp?.data?.task_id || '';
        const created = await pgApi.createAssetRecord({
          source_type: 'work',
          media_type: 'video',
          status: taskId ? 'pending' : 'error',
          file_name: `enhanced-${vid.file_name || vid.id}.mp4`,
          prompt: `AI Super 超画质 · ${targetRes}${interp ? ' · 智能插帧' : ''}`,
          model_mid: active.mid,
          model_name: active.name,
          resolution: targetRes,
          upstream_task_id: String(taskId),
          param_values: { mode: 'video_enhance', source_asset_id: vid.id, resolution: targetRes, frame_interpolation: interp },
        });
        if (taskId) registerPendingTask(created);
      }
      setQueue([]);
      message.success('已提交超画质增强任务');
      await loadHistory();
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '超画质任务提交失败', errorMappings));
    } finally {
      setSubmitting(false);
    }
  };

  const updateSplitFromClientX = (clientX: number) => {
    if (!stageRef.current) return;
    const rect = stageRef.current.getBoundingClientRect();
    const pct = Math.min(96, Math.max(4, ((clientX - rect.left) / rect.width) * 100));
    setSplitPct(pct);
  };

  return (
    <div className="pg26-studio-split">
      {/* Left Video Tools Panel */}
      <aside className="pg26-studio-panel">
        <div className="pg26-studio-panel-body">
          <div>
            <Space size={6} align="center">
              <strong style={{ fontSize: 15 }}>AI Super 超画质</strong>
              <Tag color="blue" style={{ margin: 0, fontSize: 10, lineHeight: '16px' }}>NEW</Tag>
            </Space>
            <p style={{ margin: '6px 0 0', fontSize: 12.5, opacity: 0.72, lineHeight: 1.55 }}>
              提高视频分辨率至 720p / 1080p / 2K / 4K，智能插帧提升流畅度与画质细节。
            </p>
          </div>

          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>超画质模型</div>
            <Select
              style={{ width: '100%' }}
              value={modelMid || undefined}
              onChange={setModelMid}
              placeholder="暂无可用超画质模型"
              options={enhanceModels.map((m) => ({ label: m.name, value: m.mid }))}
            />
          </div>

          <div>
            <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>目标分辨率</div>
            <Radio.Group
              value={targetRes}
              onChange={(e) => setTargetRes(e.target.value)}
              optionType="button"
              buttonStyle="solid"
              options={[
                { label: '720p', value: '720p' },
                { label: '1080p', value: '1080p' },
                { label: '2K', value: '2k' },
                { label: '4K', value: '4k' },
              ]}
            />
          </div>

          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
            <span>智能插帧 (60fps 流畅增强)</span>
            <Switch size="small" checked={interp} onChange={setInterp} />
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={{ fontSize: 12, opacity: 0.7 }}>
              待增强视频（{queue.length} / 100）
            </div>
            <div style={{ fontSize: 11.5, opacity: 0.6 }}>
              支持 MP4 / MOV / WEBM / MKV / AVI，单文件 ≤ 2GB，128~4096px（≤4K）
            </div>
            <Space wrap size={8}>
              <Button size="small" icon={<FolderOpenOutlined />} onClick={() => setPickerOpen(true)}>
                从素材库添加
              </Button>
              <Upload accept="video/*" multiple showUploadList={false} beforeUpload={handleUploadLocal}>
                <Button size="small" icon={<CloudUploadOutlined />} loading={uploading}>
                  上传本地视频
                </Button>
              </Upload>
            </Space>

            {queue.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 4 }}>
                {queue.map((q) => (
                  <div
                    key={q.id}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      padding: '6px 10px',
                      borderRadius: 8,
                      background: 'var(--pg-surface)',
                      border: '1px solid var(--pg-border)',
                      fontSize: 12,
                    }}
                  >
                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1 }}>
                      {q.file_name || `视频 #${q.id}`}
                    </span>
                    <button
                      className="pg26-icon-btn-sm"
                      onClick={() => setQueue((prev) => prev.filter((x) => x.id !== q.id))}
                    >
                      <DeleteOutlined style={{ fontSize: 11 }} />
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        <div className="pg26-studio-panel-foot">
          <button
            className="pg26-submit-btn"
            style={{ width: '100%', height: 40 }}
            disabled={submitting || enhanceModels.length === 0 || queue.length === 0}
            onClick={() => void handleStartEnhance()}
          >
            <ThunderboltOutlined /> {submitting ? '提交中...' : '超画质'}
          </button>
        </div>
      </aside>

      {/* Right Stage: Interactive Before/After Comparison Slider + Task Queue */}
      <section className="pg26-studio-stage" style={{ padding: 20, overflowY: 'auto', gap: 18 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <strong style={{ fontSize: 14 }}>前后画质对比演示（拖动中线对比）</strong>
          <Button size="small" icon={<ReloadOutlined />} onClick={loadHistory}>刷新任务</Button>
        </div>

        <div
          ref={stageRef}
          onMouseDown={(e) => { draggingRef.current = true; updateSplitFromClientX(e.clientX); }}
          onMouseMove={(e) => { if (draggingRef.current) updateSplitFromClientX(e.clientX); }}
          onMouseUp={() => { draggingRef.current = false; }}
          onMouseLeave={() => { draggingRef.current = false; }}
          onTouchMove={(e) => { if (e.touches[0]) updateSplitFromClientX(e.touches[0].clientX); }}
          style={{
            position: 'relative',
            width: '100%',
            maxWidth: 820,
            aspectRatio: '16 / 9',
            borderRadius: 16,
            overflow: 'hidden',
            border: '1px solid var(--pg-border-strong)',
            cursor: 'ew-resize',
            userSelect: 'none',
            background: '#0f172a',
          }}
        >
          {/* After (Crisp 4K layer) */}
          <div
            style={{
              position: 'absolute',
              inset: 0,
              background: 'radial-gradient(circle at 65% 38%, #38bdf8 0%, #1d4ed8 38%, #0f172a 85%)',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
            }}
          >
            <svg viewBox="0 0 800 450" style={{ width: '100%', height: '100%' }}>
              <defs>
                <linearGradient id="enhSky" x1="0" y1="0" x2="1" y2="1">
                  <stop offset="0%" stopColor="#0f172a" />
                  <stop offset="55%" stopColor="#1e3a8a" />
                  <stop offset="100%" stopColor="#0ea5e9" />
                </linearGradient>
              </defs>
              <rect width="800" height="450" fill="url(#enhSky)" />
              <circle cx="540" cy="150" r="78" fill="#bae6fd" fillOpacity="0.9" />
              <path d="M0 320 L160 210 L290 290 L440 165 L610 275 L800 185 L800 450 L0 450 Z" fill="#0f172a" fillOpacity="0.88" />
              <path d="M0 365 L190 270 L370 340 L560 235 L800 315 L800 450 L0 450 Z" fill="#020617" />
              <g stroke="#7dd3fc" strokeOpacity="0.45" strokeWidth="1.2">
                <line x1="0" y1="400" x2="800" y2="400" />
                <line x1="0" y1="422" x2="800" y2="422" />
              </g>
            </svg>
            <Tag color="blue" style={{ position: 'absolute', right: 14, top: 14, margin: 0 }}>增强后 · 4K 锐利</Tag>
          </div>

          {/* Before (Low-res blurred layer clipped by splitPct) */}
          <div
            style={{
              position: 'absolute',
              inset: 0,
              clipPath: `inset(0 ${100 - splitPct}% 0 0)`,
              filter: 'blur(3.2px) contrast(0.82) saturate(0.75)',
              background: '#0f172a',
            }}
          >
            <svg viewBox="0 0 800 450" style={{ width: '100%', height: '100%' }}>
              <rect width="800" height="450" fill="#1e293b" />
              <circle cx="540" cy="150" r="78" fill="#94a3b8" fillOpacity="0.65" />
              <path d="M0 320 L160 210 L290 290 L440 165 L610 275 L800 185 L800 450 L0 450 Z" fill="#0f172a" fillOpacity="0.8" />
              <path d="M0 365 L190 270 L370 340 L560 235 L800 315 L800 450 L0 450 Z" fill="#020617" />
            </svg>
            <Tag style={{ position: 'absolute', left: 14, top: 14, margin: 0 }}>增强前 · 480p 原片</Tag>
          </div>

          {/* Divider Handle */}
          <div
            style={{
              position: 'absolute',
              top: 0,
              bottom: 0,
              left: `${splitPct}%`,
              width: 2,
              background: '#ffffff',
              boxShadow: '0 0 12px rgba(255,255,255,0.65)',
              pointerEvents: 'none',
            }}
          >
            <div
              style={{
                position: 'absolute',
                top: '50%',
                left: '50%',
                transform: 'translate(-50%, -50%)',
                width: 28,
                height: 28,
                borderRadius: '50%',
                background: '#ffffff',
                color: '#0f172a',
                fontSize: 12,
                fontWeight: 700,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
              }}
            >
              ↔
            </div>
          </div>
        </div>

        {/* History queue */}
        <div style={{ maxWidth: 820, width: '100%' }}>
          <strong style={{ fontSize: 14, display: 'block', marginBottom: 10 }}>增强任务记录</strong>
          {loadingHist ? (
            <Spin />
          ) : history.length === 0 ? (
            <Empty description="暂无超画质增强任务记录" />
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {history.map((h) => (
                <div
                  key={h.id}
                  style={{
                    padding: 12,
                    borderRadius: 12,
                    background: 'var(--pg-surface)',
                    border: '1px solid var(--pg-border)',
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 10,
                  }}
                >
                  <div style={{ minWidth: 0, flex: 1 }}>
                    <div style={{ fontSize: 13.5, fontWeight: 500 }}>{h.file_name || h.prompt}</div>
                    <Space size={6} style={{ marginTop: 4 }}>
                      <Tag style={{ margin: 0 }}>{h.status === 'pending' ? '增强中' : h.status === 'done' ? '已完成' : '失败'}</Tag>
                      {h.resolution && <Tag color="blue" style={{ margin: 0 }}>{h.resolution}</Tag>}
                    </Space>
                  </div>
                  {h.status === 'done' && h.file_url && (
                    <Button size="small" type="link" href={h.file_url} target="_blank">播放/下载</Button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </section>

      <AssetPickerModal
        open={pickerOpen}
        onClose={() => setPickerOpen(false)}
        mediaFilter="video"
        maxSelect={20}
        onConfirm={(selected) => setQueue((prev) => [...prev, ...selected.filter((s) => !prev.some((x) => x.id === s.id))])}
      />
    </div>
  );
};

export default VideoEnhanceView;
