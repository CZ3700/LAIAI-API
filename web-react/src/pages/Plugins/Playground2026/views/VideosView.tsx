import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { App, Button, Empty, Radio, Segmented, Select, Slider, Space, Spin, Switch, Tag } from 'antd';
import {
  DeleteOutlined,
  HeartFilled,
  HeartOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';
import MediaPreviewModal from '../components/MediaPreviewModal';

type VideoMode = 'reference' | 'text2video' | 'image2video' | 'first_last_frame' | 'edit' | 'extend';

const VIDEO_MODES: { value: VideoMode; label: string }[] = [
  { value: 'reference', label: '参考生视频' },
  { value: 'text2video', label: '文生视频' },
  { value: 'image2video', label: '图生视频' },
  { value: 'first_last_frame', label: '首尾帧生视频' },
  { value: 'edit', label: '编辑视频' },
  { value: 'extend', label: '延长视频' },
];

const VIDEO_RATIOS = ['21:9', '16:9', '4:3', '1:1', '3:4', '9:16', 'adaptive'];

const VideosView: React.FC = () => {
  const { message } = App.useApp();
  const {
    modelsByType,
    consumeHandoff,
    assetsVersion,
    registerPendingTask,
    refreshStorageStats,
    promptOptimizeEnabled,
    errorMappings,
  } = usePlayground2026();
  const videoModels = useMemo(() => modelsByType('video'), [modelsByType]);

  const [mode, setMode] = useState<VideoMode>('reference');
  const [modelMid, setModelMid] = useState('');
  const [prompt, setPrompt] = useState('');
  const [optimizing, setOptimizing] = useState(false);
  const [duration, setDuration] = useState(5);
  const [ratio, setRatio] = useState('16:9');
  const [resolution, setResolution] = useState('720p');
  const [watermark, setWatermark] = useState(false);
  const [returnLastFrame, setReturnLastFrame] = useState(false);
  const [generateAudio, setGenerateAudio] = useState(true);

  const [refAssets, setRefAssets] = useState<PGAsset[]>([]);
  const [firstFrame, setFirstFrame] = useState<PGAsset | null>(null);
  const [lastFrame, setLastFrame] = useState<PGAsset | null>(null);
  const [pickerTarget, setPickerTarget] = useState<null | 'ref' | 'first' | 'last'>(null);

  const [stageTab, setStageTab] = useState<'stage' | 'gallery'>('stage');
  const [items, setItems] = useState<PGAsset[]>([]);
  const [loading, setLoading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [preview, setPreview] = useState<PGAsset | null>(null);

  const activeModel = useMemo(
    () => videoModels.find((m) => m.mid === modelMid) || videoModels[0],
    [videoModels, modelMid],
  );

  useEffect(() => {
    if (!modelMid && videoModels.length > 0) setModelMid(videoModels[0].mid);
  }, [videoModels, modelMid]);

  const loadVideos = useCallback(async () => {
    setLoading(true);
    try {
      const res = await pgApi.listAssets({ source: 'work', media_type: 'video', per_page: 50 });
      setItems(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadVideos();
  }, [loadVideos, assetsVersion]);

  const handleSubmit = async (overridePrompt?: string, overrideRefs?: string[]) => {
    if (!activeModel) {
      message.warning('当前暂无可用的视频模型');
      return;
    }
    const finalPrompt = (overridePrompt ?? prompt).trim();
    if (!finalPrompt && mode === 'text2video') {
      message.warning('请输入视频提示词');
      return;
    }
    setSubmitting(true);
    try {
      const body: Record<string, any> = {
        model: activeModel.model_id,
        prompt: finalPrompt,
        duration,
        ratio,
        resolution,
        watermark,
        return_last_frame: returnLastFrame,
        generate_audio: generateAudio,
      };

      const imgs: string[] = [];
      const vids: string[] = [];
      const auds: string[] = [];

      if (mode === 'first_last_frame') {
        if (firstFrame) imgs.push(firstFrame.file_url);
        if (lastFrame) body.last_frame_image = lastFrame.file_url;
      } else if (overrideRefs && overrideRefs.length > 0) {
        imgs.push(...overrideRefs);
      } else {
        for (const a of refAssets) {
          if (a.media_type === 'video') vids.push(a.file_url);
          else if (a.media_type === 'audio') auds.push(a.file_url);
          else imgs.push(a.file_url);
        }
      }
      if (imgs.length > 0) body.images = imgs;
      if (vids.length > 0) body.videos = vids;
      if (auds.length > 0) body.audios = auds;

      const resp = await pgApi.createVideoTask(body);
      const taskId = resp?.task_id || resp?.id || resp?.data?.task_id || '';
      if (!taskId) {
        throw new Error('上游未返回异步任务 ID');
      }

      const created = await pgApi.createAssetRecord({
        source_type: 'work',
        media_type: 'video',
        status: 'pending',
        prompt: finalPrompt,
        model_mid: activeModel.mid,
        model_name: activeModel.name,
        aspect_ratio: ratio,
        resolution,
        duration_seconds: duration,
        upstream_task_id: String(taskId),
        param_values: { mode, duration, ratio, resolution, watermark, return_last_frame: returnLastFrame, generate_audio: generateAudio },
      });
      registerPendingTask(created);
      setItems((prev) => [created, ...prev]);
      message.success('已提交视频生成任务，完成后将自动展示');
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '提交视频任务失败', errorMappings));
    } finally {
      setSubmitting(false);
    }
  };

  const handleOptimizePrompt = async () => {
    if (!prompt.trim() || optimizing) return;
    setOptimizing(true);
    try {
      const res = await pgApi.optimizePrompt({ prompt: prompt.trim(), modality: 'video' });
      if (res?.optimized_prompt) {
        setPrompt(res.optimized_prompt);
        message.success('提示词已优化');
      }
    } catch (e: any) {
      message.error(translatePGError(e?.response?.data?.error?.message || e?.message || '提示词优化失败', errorMappings));
    } finally {
      setOptimizing(false);
    }
  };

  useEffect(() => {
    const h = consumeHandoff();
    if (!h) return;
    if (h.videoMode && VIDEO_MODES.some((m) => m.value === h.videoMode)) {
      setMode(h.videoMode as VideoMode);
    }
    if (h.modelMid) setModelMid(h.modelMid);
    if (h.prompt) setPrompt(h.prompt);
    if (h.autoSubmit && h.prompt && videoModels.length > 0) {
      void handleSubmit(h.prompt, h.referenceUrls);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [videoModels.length]);

  const insertRefTag = (idx: number) => {
    setPrompt((prev) => `${prev}${prev && !prev.endsWith(' ') ? ' ' : ''}@参考${idx + 1} `);
  };

  return (
    <div className="pg26-studio-split">
      {/* Left Video Tools Panel */}
      <aside className="pg26-studio-panel">
        <div className="pg26-studio-panel-body">
          <div>
            <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.7, marginBottom: 6 }}>视频工具</div>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, 1fr)', gap: 6 }}>
              {VIDEO_MODES.map((vm) => (
                <Button
                  key={vm.value}
                  size="small"
                  type={mode === vm.value ? 'primary' : 'default'}
                  onClick={() => setMode(vm.value)}
                >
                  {vm.label}
                </Button>
              ))}
            </div>
          </div>

          <div>
            <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.7, marginBottom: 6 }}>视频模型</div>
            <Select
              style={{ width: '100%' }}
              value={activeModel?.mid}
              onChange={setModelMid}
              placeholder="暂无可用视频模型"
              options={videoModels.map((m) => ({ label: m.name, value: m.mid }))}
            />
          </div>

          {/* Reference slots */}
          {mode !== 'text2video' && (
            <div>
              <div style={{ fontSize: 12, fontWeight: 600, opacity: 0.7, marginBottom: 6 }}>
                {mode === 'first_last_frame' ? '首尾帧' : '@参考素材（点击编号插入提示词）'}
              </div>
              {mode === 'first_last_frame' ? (
                <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
                  <div
                    onClick={() => setPickerTarget('first')}
                    style={{ height: 96, borderRadius: 10, border: '1px dashed var(--pg-border-strong)', display: 'flex', alignItems: 'center', justifyContent: 'center', cursor: 'pointer', overflow: 'hidden' }}
                  >
                    {firstFrame ? <img src={firstFrame.file_url} alt="首帧" style={{ width: '100%', height: '100%', objectFit: 'cover' }} /> : <span style={{ fontSize: 12, opacity: 0.7 }}>+ 选择首帧</span>}
                  </div>
                  <div
                    onClick={() => setPickerTarget('last')}
                    style={{ height: 96, borderRadius: 10, border: '1px dashed var(--pg-border-strong)', display: 'flex', alignItems: 'center', justifyContent: 'center', cursor: 'pointer', overflow: 'hidden' }}
                  >
                    {lastFrame ? <img src={lastFrame.file_url} alt="尾帧" style={{ width: '100%', height: '100%', objectFit: 'cover' }} /> : <span style={{ fontSize: 12, opacity: 0.7 }}>+ 选择尾帧</span>}
                  </div>
                </div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    {refAssets.map((a, idx) => (
                      <div key={a.id} style={{ position: 'relative', width: 64, height: 64, borderRadius: 8, overflow: 'hidden', border: '1px solid var(--pg-border-strong)' }}>
                        {a.media_type === 'image' ? (
                          <img src={a.file_url} alt={a.file_name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                        ) : (
                          <div style={{ width: '100%', height: '100%', display: 'flex', alignItems: 'center', justifyContent: 'center', fontSize: 11 }}>{a.media_type}</div>
                        )}
                        <Tag
                          color="blue"
                          style={{ position: 'absolute', left: 2, bottom: 2, margin: 0, fontSize: 10, lineHeight: '14px', padding: '0 4px', cursor: 'pointer' }}
                          onClick={() => insertRefTag(idx)}
                        >
                          @{idx + 1}
                        </Tag>
                        <button
                          onClick={() => setRefAssets((prev) => prev.filter((x) => x.id !== a.id))}
                          style={{ position: 'absolute', top: 1, right: 1, width: 15, height: 15, borderRadius: '50%', border: 'none', background: 'rgba(0,0,0,0.65)', color: '#fff', fontSize: 10, cursor: 'pointer', lineHeight: '15px', padding: 0 }}
                        >
                          ×
                        </button>
                      </div>
                    ))}
                    <button
                      onClick={() => setPickerTarget('ref')}
                      style={{ width: 64, height: 64, borderRadius: 8, border: '1px dashed var(--pg-border-strong)', background: 'transparent', color: 'var(--pg-text-secondary)', cursor: 'pointer', display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: 2, fontSize: 11 }}
                    >
                      <PlusOutlined /> 添加
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}

          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ fontSize: 12, fontWeight: 600, opacity: 0.7 }}>提示词</span>
              {promptOptimizeEnabled && (
                <button
                  className="pg26-chip"
                  style={{ height: 24, fontSize: 11.5, padding: '0 8px', opacity: !prompt.trim() || optimizing ? 0.5 : 1 }}
                  disabled={!prompt.trim() || optimizing}
                  onClick={() => void handleOptimizePrompt()}
                >
                  {optimizing ? '优化中...' : '✨ 优化提示词'}
                </button>
              )}
            </div>
            <textarea
              className="pg26-textarea"
              placeholder="描述镜头运动、场景、动作与氛围..."
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              style={{ border: '1px solid var(--pg-border-strong)', borderRadius: 10, padding: 10, minHeight: 92, background: 'var(--pg-surface)' }}
            />
          </div>

          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, opacity: 0.75, marginBottom: 4 }}>
              <span>视频时长</span>
              <strong>{duration}s</strong>
            </div>
            <Slider min={4} max={30} value={duration} onChange={setDuration} />
          </div>

          <div>
            <div style={{ fontSize: 12, opacity: 0.75, marginBottom: 6 }}>画面比例</div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
              {VIDEO_RATIOS.map((r) => (
                <Button key={r} size="small" type={ratio === r ? 'primary' : 'default'} onClick={() => setRatio(r)}>
                  {r === 'adaptive' ? '自适应' : r}
                </Button>
              ))}
            </div>
          </div>

          <div>
            <div style={{ fontSize: 12, opacity: 0.75, marginBottom: 6 }}>输出分辨率</div>
            <Radio.Group
              size="small"
              value={resolution}
              onChange={(e) => setResolution(e.target.value)}
              optionType="button"
              buttonStyle="solid"
              options={['480p', '720p', '1080p']}
            />
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5 }}>
              <span>生成音频</span>
              <Switch size="small" checked={generateAudio} onChange={setGenerateAudio} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5 }}>
              <span>返回最后一帧</span>
              <Switch size="small" checked={returnLastFrame} onChange={setReturnLastFrame} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5 }}>
              <span>水印</span>
              <Switch size="small" checked={watermark} onChange={setWatermark} />
            </div>
          </div>
        </div>

        <div className="pg26-studio-panel-foot">
          <button
            className="pg26-submit-btn"
            style={{ width: '100%', height: 40 }}
            disabled={submitting || !activeModel}
            onClick={() => void handleSubmit()}
          >
            <VideoCameraOutlined /> {submitting ? '提交中...' : '视频AI生成'}
          </button>
        </div>
      </aside>

      {/* Right Stage */}
      <section className="pg26-studio-stage">
        <div style={{ padding: '10px 18px', borderBottom: '1px solid var(--pg-border)', display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <Segmented
            value={stageTab}
            onChange={(v) => setStageTab(v as any)}
            options={[
              { label: '创作舞台', value: 'stage' },
              { label: '作品画廊', value: 'gallery' },
            ]}
          />
          <Button size="small" icon={<ReloadOutlined />} onClick={loadVideos}>刷新</Button>
        </div>

        <div style={{ flex: 1, overflowY: 'auto', padding: 18 }}>
          {loading ? (
            <div style={{ display: 'flex', justifyContent: 'center', padding: 80 }}><Spin /></div>
          ) : items.length === 0 ? (
            <Empty
              description={
                <span>
                  还没有生成视频<br />
                  <span style={{ opacity: 0.65, fontSize: 12.5 }}>在左侧选择视频工具与模型参数，输入提示词开始生成。</span>
                </span>
              }
              style={{ marginTop: 90 }}
            />
          ) : (
            <div className={stageTab === 'stage' ? '' : 'pg26-gallery'} style={stageTab === 'stage' ? { display: 'flex', flexDirection: 'column', gap: 14, maxWidth: 860, margin: '0 auto' } : undefined}>
              {items.map((v) => (
                <div key={v.id} className="pg26-asset-card" onClick={() => v.status === 'done' && setPreview(v)}>
                  <div className="pg26-asset-thumb" style={stageTab === 'stage' ? { aspectRatio: '16 / 9' } : undefined}>
                    {v.status === 'pending' && <Spin tip="任务排队/生成中..." />}
                    {v.status === 'error' && (
                      <div style={{ padding: 16, textAlign: 'center', color: 'var(--pg-danger)', fontSize: 12.5 }}>
                        生成失败：{v.error_message || '未知错误'}
                      </div>
                    )}
                    {v.status === 'done' && v.file_url && (
                      <>
                        <video src={v.file_url} muted controls={stageTab === 'stage'} style={{ width: '100%', height: '100%', objectFit: 'contain', background: '#000' }} />
                        {stageTab === 'gallery' && <PlayCircleOutlined style={{ position: 'absolute', fontSize: 32, color: 'rgba(255,255,255,0.88)' }} />}
                      </>
                    )}
                  </div>
                  <div style={{ padding: '10px 12px', display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div style={{ fontSize: 13, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{v.prompt || '未命名视频'}</div>
                      <Space size={4} style={{ marginTop: 4 }}>
                        <Tag style={{ margin: 0, fontSize: 11 }}>{v.status === 'pending' ? '生成中' : v.status === 'done' ? '已完成' : '失败'}</Tag>
                        {v.resolution && <Tag style={{ margin: 0, fontSize: 11 }}>{v.resolution}</Tag>}
                        {v.duration_seconds > 0 && <Tag style={{ margin: 0, fontSize: 11 }}>{v.duration_seconds}s</Tag>}
                      </Space>
                    </div>
                    <Space size={4} onClick={(e) => e.stopPropagation()}>
                      <button
                        className="pg26-icon-btn-sm"
                        onClick={async () => {
                          await pgApi.toggleFavorite(v.id);
                          await loadVideos();
                        }}
                      >
                        {v.is_favorite ? <HeartFilled style={{ color: '#ef4444' }} /> : <HeartOutlined />}
                      </button>
                      <button
                        className="pg26-icon-btn-sm"
                        onClick={async () => {
                          await pgApi.deleteAsset(v.id);
                          void refreshStorageStats();
                          await loadVideos();
                        }}
                      >
                        <DeleteOutlined />
                      </button>
                    </Space>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </section>

      <AssetPickerModal
        open={Boolean(pickerTarget)}
        onClose={() => setPickerTarget(null)}
        mediaFilter={pickerTarget === 'ref' ? 'all' : 'image'}
        multiple={pickerTarget === 'ref'}
        maxSelect={pickerTarget === 'ref' ? 9 : 1}
        onConfirm={(selected) => {
          if (pickerTarget === 'first') setFirstFrame(selected[0] || null);
          else if (pickerTarget === 'last') setLastFrame(selected[0] || null);
          else setRefAssets((prev) => [...prev, ...selected.filter((s) => !prev.some((p) => p.id === s.id))]);
        }}
      />
      <MediaPreviewModal asset={preview} onClose={() => setPreview(null)} onChanged={loadVideos} onReuse={(a) => setPrompt(a.prompt || '')} />
    </div>
  );
};

export default VideosView;
