import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Button, Empty, Input, InputNumber, Popover, Radio, Select, Space, Spin, Switch, Tag, Tooltip } from 'antd';
import {
  ArrowUpOutlined,
  DeleteOutlined,
  EditOutlined,
  HeartFilled,
  HeartOutlined,
  PlusOutlined,
  ReloadOutlined,
  SettingOutlined,
  StarFilled,
  StarOutlined,
} from '@ant-design/icons';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';
import AssetPickerModal from '../components/AssetPickerModal';
import MediaPreviewModal from '../components/MediaPreviewModal';

const RATIOS = ['smart', '1:1', '4:3', '3:4', '16:9', '9:16', '3:2', '2:3', '21:9'];
const RESOLUTIONS = ['1K', '1.5K', '2K', '4K'];

const SIZE_MAP: Record<string, Record<string, string>> = {
  '1K': { '1:1': '1024x1024', '4:3': '1152x864', '3:4': '864x1152', '16:9': '1312x736', '9:16': '736x1312', '3:2': '1248x832', '2:3': '832x1248', '21:9': '1568x672' },
  '1.5K': { '1:1': '1536x1536', '4:3': '1728x1296', '3:4': '1296x1728', '16:9': '1920x1088', '9:16': '1088x1920', '3:2': '1872x1248', '2:3': '1248x1872', '21:9': '2352x1008' },
  '2K': { '1:1': '2048x2048', '4:3': '2304x1728', '3:4': '1728x2304', '16:9': '2848x1600', '9:16': '1600x2848', '3:2': '2496x1664', '2:3': '1664x2496', '21:9': '3136x1344' },
  '4K': { '1:1': '4096x4096', '4:3': '4704x3520', '3:4': '3520x4704', '16:9': '4096x2304', '9:16': '2304x4096', '3:2': '3744x2496', '2:3': '2496x3744', '21:9': '4704x2016' },
};

const ImagesView: React.FC = () => {
  const navigate = useNavigate();
  const { message } = App.useApp();
  const {
    modelsByType,
    favoriteModelMids,
    toggleFavoriteModel,
    consumeHandoff,
    assetsVersion,
    bumpAssetsVersion,
    refreshStorageStats,
    promptOptimizeEnabled,
    errorMappings,
  } = usePlayground2026();

  const imageModels = useMemo(() => modelsByType('image'), [modelsByType]);
  const [modelMid, setModelMid] = useState<string>('');
  const [onlyFavModels, setOnlyFavModels] = useState(false);
  const [modelSearch, setModelSearch] = useState('');
  const [scope, setScope] = useState<'session' | 'work' | 'upload' | 'favorites'>('work');
  const [items, setItems] = useState<PGAsset[]>([]);
  const [loading, setLoading] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [optimizing, setOptimizing] = useState(false);
  const [prompt, setPrompt] = useState('');
  const [refs, setRefs] = useState<PGAsset[]>([]);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [preview, setPreview] = useState<PGAsset | null>(null);

  // Scheme params
  const [ratio, setRatio] = useState('smart');
  const [resolution, setResolution] = useState('1.5K');
  const [customW, setCustomW] = useState<number | null>(null);
  const [customH, setCustomH] = useState<number | null>(null);
  const [nCount, setNCount] = useState(1);
  const [watermark, setWatermark] = useState(false);
  const [outputFormat, setOutputFormat] = useState<'png' | 'jpeg'>('png');
  const [background, setBackground] = useState<'opaque' | 'transparent'>('opaque');
  const [autoSplitLayers, setAutoSplitLayers] = useState(false);
  const [promptExtend, setPromptExtend] = useState<'standard' | 'fast'>('standard');

  const activeModel = useMemo(
    () => imageModels.find((m) => m.mid === modelMid) || imageModels[0],
    [imageModels, modelMid],
  );

  useEffect(() => {
    if (!modelMid && imageModels.length > 0) {
      setModelMid(imageModels[0].mid);
    }
  }, [imageModels, modelMid]);

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase();
    return imageModels.filter((m) => {
      if (onlyFavModels && !favoriteModelMids.has(m.mid)) return false;
      if (q && !m.name.toLowerCase().includes(q) && !m.model_id.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [imageModels, onlyFavModels, favoriteModelMids, modelSearch]);

  const loadAssets = useCallback(async () => {
    if (scope === 'session') return;
    setLoading(true);
    try {
      const res = await pgApi.listAssets({
        source: scope,
        media_type: 'image',
        per_page: 60,
      });
      setItems(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, [scope]);

  useEffect(() => {
    void loadAssets();
  }, [loadAssets, assetsVersion]);

  const resolveSize = (): string | undefined => {
    if (customW && customH) return `${customW}x${customH}`;
    if (ratio === 'smart') return activeModel?.image_special_params?.smart_size || undefined;
    return SIZE_MAP[resolution]?.[ratio] || SIZE_MAP['1K']?.[ratio] || undefined;
  };

  const handleGenerate = async (overridePrompt?: string, overrideRefUrls?: string[]) => {
    const finalPrompt = (overridePrompt ?? prompt).trim();
    if (!activeModel) {
      message.warning('当前暂无可用的图片模型');
      return;
    }
    if (!finalPrompt && !autoSplitLayers && refs.length === 0 && !(overrideRefUrls && overrideRefUrls.length > 0)) {
      message.warning('请输入提示词');
      return;
    }
    setSubmitting(true);
    const size = resolveSize();
    const refUrls = overrideRefUrls ?? refs.map((r) => r.file_url);
    const batchId = `batch_${Date.now()}`;
    const placeholder = await pgApi
      .createAssetRecord({
        source_type: 'work',
        media_type: 'image',
        status: 'pending',
        prompt: finalPrompt,
        model_mid: activeModel.mid,
        model_name: activeModel.name,
        aspect_ratio: ratio === 'smart' ? '智能' : ratio,
        resolution,
        batch_id: batchId,
        param_values: { ratio, resolution, size, n: nCount, watermark, output_format: outputFormat, background, auto_split_layers: autoSplitLayers, prompt_extend: promptExtend, reference_urls: refUrls },
      })
      .catch(() => null);

    if (placeholder) {
      setItems((prev) => [placeholder, ...prev]);
    }

    try {
      const payload: Record<string, any> = {
        model: activeModel.model_id,
        prompt: finalPrompt || 'Split into layers',
        n: nCount,
        watermark,
        output_format: outputFormat,
        background,
        prompt_extend: promptExtend,
      };
      if (size) payload.size = size;
      if (refUrls.length > 0) payload.image = refUrls.length === 1 ? refUrls[0] : refUrls;
      if (autoSplitLayers) payload.auto_split_layers = true;

      const resp = await pgApi.generateImages(payload);
      const dataList: any[] = Array.isArray(resp?.data) ? resp.data : resp?.url ? [{ url: resp.url }] : [];
      if (dataList.length === 0) {
        throw new Error('上游未返回图片结果');
      }

      for (let i = 0; i < dataList.length; i++) {
        const entry = dataList[i];
        const rawUrl = entry.url || (entry.b64_json ? `data:image/${outputFormat};base64,${entry.b64_json}` : '');
        if (!rawUrl) continue;
        const targetAsset = i === 0 && placeholder
          ? placeholder
          : await pgApi.createAssetRecord({
              source_type: 'work',
              media_type: 'image',
              status: 'pending',
              prompt: finalPrompt,
              model_mid: activeModel.mid,
              model_name: activeModel.name,
              aspect_ratio: ratio === 'smart' ? '智能' : ratio,
              resolution,
              batch_id: batchId,
            });
        let finalUrl = rawUrl;
        let finalSize = 0;
        if (rawUrl.startsWith('http://') || rawUrl.startsWith('https://')) {
          const p = await pgApi.persistAsset({ asset_id: targetAsset.id, source_url: rawUrl, media_type: 'image' }).catch(() => null);
          if (p?.persisted && p.file_url) {
            finalUrl = p.file_url;
            finalSize = p.file_size || 0;
          }
        }
        await pgApi.patchAssetRecord(targetAsset.id, {
          status: 'done',
          file_url: finalUrl,
          file_size: finalSize,
          file_name: `${activeModel.model_id}-${targetAsset.id}.${outputFormat}`,
        });
      }
      setPrompt('');
      message.success(`成功生成 ${dataList.length} 张图片`);
      void refreshStorageStats();
      bumpAssetsVersion();
      await loadAssets();
    } catch (e: any) {
      const rawMsg = e?.response?.data?.error?.message || e?.message || '图片生成失败';
      const msg = translatePGError(rawMsg, errorMappings);
      if (placeholder) {
        await pgApi.patchAssetRecord(placeholder.id, { status: 'error', error_message: msg }).catch(() => {});
      }
      message.error(msg);
      await loadAssets();
    } finally {
      setSubmitting(false);
    }
  };

  const handleOptimizePrompt = async () => {
    if (!prompt.trim() || optimizing) return;
    setOptimizing(true);
    try {
      const res = await pgApi.optimizePrompt({ prompt: prompt.trim(), modality: 'image' });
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
    if (h.modelMid) setModelMid(h.modelMid);
    if (h.prompt) setPrompt(h.prompt);
    if (h.autoSubmit && h.prompt && imageModels.length > 0) {
      void handleGenerate(h.prompt, h.referenceUrls);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [imageModels.length]);

  const handleResetParams = () => {
    setRatio('smart');
    setResolution('1.5K');
    setCustomW(null);
    setCustomH(null);
    setNCount(1);
    setWatermark(false);
    setOutputFormat('png');
    setBackground('opaque');
    setAutoSplitLayers(false);
    setPromptExtend('standard');
  };

  const handleSavePreset = async () => {
    if (!activeModel) return;
    await pgApi.putModelConfig(activeModel.mid, {
      ratio,
      resolution,
      n: nCount,
      watermark,
      output_format: outputFormat,
      background,
      auto_split_layers: autoSplitLayers,
      prompt_extend: promptExtend,
    });
    message.success('已保存为该模型默认预设');
  };

  const modelPopover = (
    <div style={{ width: 290, display: 'flex', flexDirection: 'column', gap: 10 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <strong style={{ fontSize: 13 }}>模型设置</strong>
        <Space size={6}>
          <span style={{ fontSize: 12, opacity: 0.7 }}>默认展示我的收藏</span>
          <Switch size="small" checked={onlyFavModels} onChange={setOnlyFavModels} />
        </Space>
      </div>
      <Input size="small" placeholder="搜索模型..." value={modelSearch} onChange={(e) => setModelSearch(e.target.value)} allowClear />
      <div style={{ maxHeight: 280, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 4 }}>
        {filteredModels.length === 0 ? (
          <div style={{ fontSize: 12, opacity: 0.6, padding: 16, textAlign: 'center' }}>暂无匹配模型</div>
        ) : (
          filteredModels.map((m) => (
            <div
              key={m.mid}
              className={`pg26-nav-item ${activeModel?.mid === m.mid ? 'is-active' : ''}`}
              onClick={() => setModelMid(m.mid)}
              style={{ height: 34 }}
            >
              <span className="pg26-nav-label" style={{ fontSize: 12.5 }}>{m.name}</span>
              <button
                className="pg26-icon-btn-sm"
                onClick={(e) => {
                  e.stopPropagation();
                  void toggleFavoriteModel(m.mid);
                }}
              >
                {favoriteModelMids.has(m.mid) ? <StarFilled style={{ color: '#f59e0b' }} /> : <StarOutlined />}
              </button>
            </div>
          ))
        )}
      </div>
    </div>
  );

  const paramsPopover = (
    <div style={{ width: 320, display: 'flex', flexDirection: 'column', gap: 12 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <strong style={{ fontSize: 13 }}>模型属性</strong>
        <Space size={4}>
          <Button size="small" type="text" onClick={handleResetParams}>重置</Button>
          <Button size="small" type="link" onClick={handleSavePreset}>保存预设</Button>
        </Space>
      </div>

      <div>
        <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>图片比例</div>
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(5, 1fr)', gap: 4 }}>
          {RATIOS.map((r) => (
            <Button
              key={r}
              size="small"
              type={ratio === r ? 'primary' : 'default'}
              onClick={() => {
                setRatio(r);
                setCustomW(null);
                setCustomH(null);
              }}
              style={{ padding: '0 4px', fontSize: 11.5 }}
            >
              {r === 'smart' ? '智能' : r}
            </Button>
          ))}
        </div>
      </div>

      <div>
        <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>分辨率</div>
        <Radio.Group
          size="small"
          value={resolution}
          onChange={(e) => setResolution(e.target.value)}
          optionType="button"
          buttonStyle="solid"
          options={RESOLUTIONS.map((r) => ({ label: r, value: r }))}
        />
      </div>

      <div>
        <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>图片尺寸 (自定义 W × H)</div>
        <Space size={6}>
          <InputNumber size="small" min={256} max={4096} step={16} placeholder="宽" value={customW} onChange={setCustomW} />
          <span>×</span>
          <InputNumber size="small" min={256} max={4096} step={16} placeholder="高" value={customH} onChange={setCustomH} />
        </Space>
      </div>

      <div style={{ borderTop: '1px solid rgba(128,128,128,0.18)', paddingTop: 10, display: 'flex', flexDirection: 'column', gap: 8 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>生成数量</span>
          <Radio.Group size="small" value={nCount} onChange={(e) => setNCount(e.target.value)} options={[1, 2, 4]} optionType="button" />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>输出格式</span>
          <Radio.Group size="small" value={outputFormat} onChange={(e) => setOutputFormat(e.target.value)} options={[{ label: 'PNG', value: 'png' }, { label: 'JPEG', value: 'jpeg' }]} optionType="button" />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>背景</span>
          <Radio.Group size="small" value={background} onChange={(e) => setBackground(e.target.value)} options={[{ label: '不透明', value: 'opaque' }, { label: '透明', value: 'transparent' }]} optionType="button" />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>提示词优化</span>
          <Radio.Group size="small" value={promptExtend} onChange={(e) => setPromptExtend(e.target.value)} options={[{ label: '标准', value: 'standard' }, { label: '快速', value: 'fast' }]} optionType="button" />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>水印</span>
          <Switch size="small" checked={watermark} onChange={setWatermark} />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
          <span>自动拆分图层</span>
          <Switch size="small" checked={autoSplitLayers} onChange={setAutoSplitLayers} />
        </div>
      </div>
    </div>
  );

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      {/* Top scope bar */}
      <div style={{ padding: '10px 18px', borderBottom: '1px solid var(--pg-border)', display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10 }}>
        <Select
          value={scope}
          onChange={setScope}
          style={{ width: 170 }}
          options={[
            { label: '所有图片作品', value: 'work' },
            { label: '本次制作', value: 'session' },
            { label: '资产素材库', value: 'upload' },
            { label: '收藏夹', value: 'favorites' },
          ]}
        />
        <Space size={8}>
          <Button size="small" icon={<EditOutlined />} onClick={() => navigate('/playground-2026/images?view=edit')}>
            编辑图片
          </Button>
          <Button size="small" icon={<ReloadOutlined />} onClick={loadAssets}>刷新</Button>
        </Space>
      </div>

      {/* Stage / Gallery */}
      <div style={{ flex: 1, overflowY: 'auto', padding: 18 }}>
        {loading ? (
          <div style={{ display: 'flex', justifyContent: 'center', padding: 80 }}><Spin /></div>
        ) : items.length === 0 ? (
          <Empty
            description={
              <span>
                还没有生成图片<br />
                <span style={{ opacity: 0.65, fontSize: 12.5 }}>在底部选择图片模型与方案参数，输入提示词后点击生成。</span>
              </span>
            }
            style={{ marginTop: 90 }}
          />
        ) : (
          <div className="pg26-gallery">
            {items.map((a) => (
              <div key={a.id} className="pg26-asset-card" onClick={() => a.status === 'done' && setPreview(a)}>
                <div className="pg26-asset-thumb">
                  {a.status === 'pending' && <Spin tip="生成中..." />}
                  {a.status === 'error' && (
                    <div style={{ padding: 12, textAlign: 'center', color: 'var(--pg-danger)', fontSize: 12 }}>
                      生成失败：{a.error_message || '未知错误'}
                    </div>
                  )}
                  {a.status === 'done' && a.file_url && (
                    <img src={a.thumbnail_url || a.file_url} alt={a.prompt || a.file_name} loading="lazy" />
                  )}
                  {a.status === 'done' && (
                    <div className="pg26-asset-overlay">
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                        <Tag style={{ margin: 0, fontSize: 11 }}>{a.aspect_ratio || '1:1'}</Tag>
                        <Space size={4} onClick={(e) => e.stopPropagation()}>
                          <button
                            className="pg26-icon-btn-sm"
                            style={{ background: 'rgba(0,0,0,0.55)', color: '#fff' }}
                            onClick={async () => {
                              await pgApi.toggleFavorite(a.id);
                              await loadAssets();
                            }}
                          >
                            {a.is_favorite ? <HeartFilled style={{ color: '#ef4444' }} /> : <HeartOutlined />}
                          </button>
                          <button
                            className="pg26-icon-btn-sm"
                            style={{ background: 'rgba(0,0,0,0.55)', color: '#fff' }}
                            onClick={async () => {
                              await pgApi.deleteAsset(a.id);
                              void refreshStorageStats();
                              await loadAssets();
                            }}
                          >
                            <DeleteOutlined />
                          </button>
                        </Space>
                      </div>
                      <div style={{ color: '#fff', fontSize: 11.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {a.prompt || a.file_name}
                      </div>
                    </div>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Bottom Docked Composer */}
      <div style={{ padding: '10px 18px 16px', borderTop: '1px solid var(--pg-border)', background: 'var(--pg-bg-elev)' }}>
        <div className="pg26-composer" style={{ maxWidth: 960, margin: '0 auto' }}>
          {refs.length > 0 && (
            <div style={{ display: 'flex', gap: 8, marginBottom: 8, flexWrap: 'wrap' }}>
              {refs.map((r) => (
                <div key={r.id} style={{ position: 'relative', width: 46, height: 46, borderRadius: 8, overflow: 'hidden', border: '1px solid var(--pg-border-strong)' }}>
                  <img src={r.file_url} alt={r.file_name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                  <button
                    onClick={() => setRefs((prev) => prev.filter((x) => x.id !== r.id))}
                    style={{ position: 'absolute', top: 1, right: 1, width: 15, height: 15, borderRadius: '50%', border: 'none', background: 'rgba(0,0,0,0.65)', color: '#fff', fontSize: 10, cursor: 'pointer', lineHeight: '15px', padding: 0 }}
                  >
                    ×
                  </button>
                </div>
              ))}
            </div>
          )}

          <textarea
            className="pg26-textarea"
            placeholder="输入画面描述，支持添加参考图进行编辑或融合..."
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            style={{ minHeight: 46 }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                void handleGenerate();
              }
            }}
          />

          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8, marginTop: 6 }}>
            <Space wrap size={6}>
              <Tooltip title="上传参考图">
                <button className="pg26-chip" style={{ width: 30, padding: 0, justifyContent: 'center' }} onClick={() => setPickerOpen(true)}>
                  <PlusOutlined />
                </button>
              </Tooltip>
              <Popover trigger="click" placement="topLeft" content={modelPopover}>
                <button className="pg26-chip">
                  <span>{activeModel?.name || '暂无图片模型'}</span>
                </button>
              </Popover>
              <Popover trigger="click" placement="topLeft" content={paramsPopover}>
                <button className="pg26-chip">
                  <SettingOutlined style={{ fontSize: 11 }} />
                  <span>{ratio === 'smart' ? '智能' : ratio} | {resolution}</span>
                </button>
              </Popover>
              <button
                className="pg26-chip"
                onClick={() => setAutoSplitLayers((v) => !v)}
                style={autoSplitLayers ? { borderColor: 'var(--pg-accent)', color: 'var(--pg-accent)' } : undefined}
              >
                自动拆分图层
              </button>
              {promptOptimizeEnabled && (
                <button
                  className="pg26-chip"
                  disabled={!prompt.trim() || optimizing}
                  onClick={() => void handleOptimizePrompt()}
                  style={{ opacity: !prompt.trim() || optimizing ? 0.5 : 1 }}
                >
                  {optimizing ? '优化中...' : '✨ 优化提示词'}
                </button>
              )}
            </Space>

            <button
              className="pg26-submit-btn"
              disabled={submitting || (!prompt.trim() && !autoSplitLayers && refs.length === 0)}
              onClick={() => void handleGenerate()}
            >
              <ArrowUpOutlined /> {submitting ? '生成中...' : '生成'}
            </button>
          </div>
        </div>
      </div>

      <AssetPickerModal
        open={pickerOpen}
        onClose={() => setPickerOpen(false)}
        mediaFilter="image"
        maxSelect={activeModel?.max_reference_images || 8}
        onConfirm={(selected) => setRefs((prev) => [...prev, ...selected.filter((s) => !prev.some((p) => p.id === s.id))])}
      />
      <MediaPreviewModal
        asset={preview}
        onClose={() => setPreview(null)}
        onChanged={loadAssets}
        onReuse={(a) => setPrompt(a.prompt || '')}
      />
    </div>
  );
};

export default ImagesView;
