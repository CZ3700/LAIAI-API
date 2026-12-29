import React, { useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Dropdown, Modal, Radio, Select, Slider, Switch } from 'antd';
import {
  ArrowUpOutlined,
  AudioOutlined,
  DownOutlined,
  EditOutlined,
  MessageOutlined,
  PictureOutlined,
  PlusOutlined,
  ReloadOutlined,
  ScissorOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import officialVoicesRaw from '../../components/scheme/data/doubaoTts2Voices.json';
import useAuthStore from '../../../../store/auth';
import { useThemeStore } from '../../../../store/theme';
import { usePlayground2026 } from '../context/Playground2026Context';
import ParticleHalo from '../components/ParticleHalo';
import AssetPickerModal from '../components/AssetPickerModal';
import {
  AspectRatioGrid,
  AspectRatioIcon,
  ModelAttributesPanel,
  ModelSettingsPanel,
  ProviderMark,
  VoiceLibraryModal,
  type StudioVoiceItem,
} from '../components/StudioPopovers';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';

type HomeModality = 'image' | 'video' | 'video_extend' | 'tts' | 'audio_gen';

const IMAGE_RATIOS = ['smart', '1:1', '4:3', '3:4', '16:9', '9:16', '3:2', '2:3', '21:9'];
const VIDEO_RATIOS = ['21:9', '16:9', '4:3', '1:1', '3:4', '9:16', 'adaptive'];

const VOICES: StudioVoiceItem[] = (() => {
  const raw: any = officialVoicesRaw;
  const arr = Array.isArray(raw) ? raw : Array.isArray(raw?.voices) ? raw.voices : [];
  return arr
    .map((v: any) => ({
      id: String(v.id || v.voice_type || v.code || ''),
      name: String(v.name || v.label || v.id || ''),
      category: String(v.category || v.scene || '通用'),
      gender: String(v.gender || ''),
      sample_url: String(v.sample_url || v.preview_url || ''),
      tags: Array.isArray(v.tags) ? v.tags : [],
    }))
    .filter((v: StudioVoiceItem) => v.id);
})();

function getGreetingPrefix(): string {
  const h = new Date().getHours();
  if (h < 6) return '夜深了';
  if (h < 12) return '早上好';
  if (h < 14) return '中午好';
  if (h < 18) return '下午好';
  return '傍晚好';
}

const HomeView: React.FC = () => {
  const navigate = useNavigate();
  const { user } = useAuthStore();
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { message } = App.useApp();
  const {
    modelsByType,
    promptPresets,
    setHandoff,
    promptOptimizeEnabled,
    errorMappings,
    favoriteModelMids,
    toggleFavoriteModel,
    prefs,
    updatePrefs,
  } = usePlayground2026();

  const [modality, setModality] = useState<HomeModality>('image');
  const [prompt, setPrompt] = useState('');
  const [optimizing, setOptimizing] = useState(false);
  const [refs, setRefs] = useState<PGAsset[]>([]);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [presetOffset, setPresetOffset] = useState(0);

  // Popover states
  const [modelPopOpen, setModelPopOpen] = useState(false);
  const [paramPopOpen, setParamPopOpen] = useState(false);
  const [voiceModalOpen, setVoiceModalOpen] = useState(false);

  // Per-modality selected models & params
  const [selectedModelByMod, setSelectedModelByMod] = useState<Record<string, string>>({});
  const [imgRatio, setImgRatio] = useState('smart');
  const [imgRes, setImgRes] = useState('1.5K');
  const [imgWatermark, setImgWatermark] = useState(false);
  const [imgFormat, setImgFormat] = useState<'png' | 'jpeg'>('png');
  const [imgBg, setImgBg] = useState<'opaque' | 'transparent'>('opaque');
  const [imgSplit, setImgSplit] = useState(false);
  const [imgPromptExtend, setImgPromptExtend] = useState<'standard' | 'fast'>('standard');

  const [vidRatio, setVidRatio] = useState('16:9');
  const [vidRes, setVidRes] = useState('720p');
  const [vidDuration, setVidDuration] = useState(5);
  const [vidAudio, setVidAudio] = useState(true);
  const [vidWatermark, setVidWatermark] = useState(false);

  const [audFormat, setAudFormat] = useState<'mp3' | 'wav' | 'pcm'>('mp3');
  const [audRate, setAudRate] = useState(24000);
  const [audSpeed, setAudSpeed] = useState(1.0);
  const [audChannels, setAudChannels] = useState(2);
  const [voiceId, setVoiceId] = useState(VOICES[0]?.id || 'zh_female_vv_uranus_bigtts');
  const [playingVoice, setPlayingVoice] = useState<string | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);

  const favVoices = useMemo(() => new Set(prefs.favorite_voices || []), [prefs.favorite_voices]);
  const displayName = user?.nickname || user?.username || (user?.email ? user.email.split('@')[0] : '创作者');

  const modModels = useMemo(() => {
    if (modality === 'image') return modelsByType('image');
    if (modality === 'video' || modality === 'video_extend') return modelsByType('video');
    return modelsByType('audio');
  }, [modality, modelsByType]);

  const activeModel = useMemo(() => {
    const key = modality === 'video_extend' ? 'video' : modality;
    const savedMid = selectedModelByMod[key];
    return modModels.find((m) => m.mid === savedMid) || modModels[0];
  }, [modality, modModels, selectedModelByMod]);

  const selectModel = (mid: string) => {
    const key = modality === 'video_extend' ? 'video' : modality;
    setSelectedModelByMod((prev) => ({ ...prev, [key]: mid }));
  };

  const activeVoice = useMemo(
    () => VOICES.find((v) => v.id === voiceId) || VOICES[0],
    [voiceId],
  );

  const paramSummary = useMemo(() => {
    if (modality === 'image') return `${imgRatio === 'smart' ? '智能' : imgRatio} / ${imgRes}`;
    if (modality === 'video') return `${vidDuration}s / ${vidRatio === 'adaptive' ? '自适应' : vidRatio} / ${vidRes}`;
    if (modality === 'video_extend') return `${vidDuration}s / 自适应 / ${vidRes}`;
    return audFormat.toUpperCase();
  }, [modality, imgRatio, imgRes, vidDuration, vidRatio, vidRes, audFormat]);

  const visiblePresets = useMemo(() => {
    const filtered = promptPresets.filter((p) => {
      if (modality === 'image') return p.modality === 'image';
      if (modality === 'video' || modality === 'video_extend') return p.modality === 'video';
      return p.modality === 'audio';
    });
    const pool = filtered.length > 0 ? filtered : promptPresets;
    if (pool.length <= 3) return pool;
    const start = presetOffset % pool.length;
    return [0, 1, 2].map((i) => pool[(start + i) % pool.length]);
  }, [promptPresets, modality, presetOffset]);

  const toggleFavVoice = (id: string) => {
    const next = new Set(favVoices);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    void updatePrefs({ favorite_voices: Array.from(next) });
  };

  const auditionVoice = (v: StudioVoiceItem) => {
    if (!v.sample_url) {
      message.info(`已选中音色：${v.name}`);
      return;
    }
    if (playingVoice === v.id) {
      audioRef.current?.pause();
      setPlayingVoice(null);
      return;
    }
    if (audioRef.current) audioRef.current.pause();
    const audio = new Audio(v.sample_url);
    audioRef.current = audio;
    setPlayingVoice(v.id);
    audio.onended = () => setPlayingVoice(null);
    audio.onerror = () => setPlayingVoice(null);
    void audio.play().catch(() => setPlayingVoice(null));
  };

  const handleOptimizePrompt = async () => {
    if (!prompt.trim() || optimizing) return;
    setOptimizing(true);
    try {
      const targetModality: 'image' | 'video' | 'audio' =
        modality === 'image' ? 'image' : modality.startsWith('video') ? 'video' : 'audio';
      const res = await pgApi.optimizePrompt({ prompt: prompt.trim(), modality: targetModality });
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

  const handleResetParams = () => {
    if (modality === 'image') {
      setImgRatio('smart');
      setImgRes('1.5K');
      setImgWatermark(false);
      setImgFormat('png');
      setImgBg('opaque');
      setImgSplit(false);
      setImgPromptExtend('standard');
    } else if (modality === 'video' || modality === 'video_extend') {
      setVidRatio('16:9');
      setVidRes('720p');
      setVidDuration(5);
      setVidAudio(true);
      setVidWatermark(false);
    } else {
      setAudFormat(modality === 'tts' ? 'mp3' : 'wav');
      setAudRate(modality === 'tts' ? 24000 : 48000);
      setAudSpeed(1.0);
      setAudChannels(2);
    }
  };

  const renderParamsBody = () => {
    if (modality === 'image') {
      return (
        <>
          <div>
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 8 }}>图片比例</div>
            <AspectRatioGrid options={IMAGE_RATIOS} value={imgRatio} onChange={setImgRatio} />
          </div>
          <div>
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 8 }}>分辨率</div>
            <Radio.Group size="small" value={imgRes} onChange={(e) => setImgRes(e.target.value)} optionType="button" buttonStyle="solid" options={['1K', '1.5K', '2K', '4K']} />
          </div>
          <div style={{ borderTop: '1px solid var(--pg-border)', paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)' }}>更多选项</div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>水印</span>
              <Switch size="small" checked={imgWatermark} onChange={setImgWatermark} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>输出格式</span>
              <Radio.Group size="small" value={imgFormat} onChange={(e) => setImgFormat(e.target.value)} optionType="button" options={[{ label: 'PNG', value: 'png' }, { label: 'JPEG', value: 'jpeg' }]} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>背景</span>
              <Radio.Group size="small" value={imgBg} onChange={(e) => setImgBg(e.target.value)} optionType="button" options={[{ label: '不透明', value: 'opaque' }, { label: '透明', value: 'transparent' }]} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <div>
                <div>自动拆分图层</div>
                <div style={{ fontSize: 11, color: 'var(--pg-text-muted)' }}>把参考图拆成底图 + 透明图层</div>
              </div>
              <Switch size="small" checked={imgSplit} onChange={setImgSplit} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>提示词优化</span>
              <Radio.Group size="small" value={imgPromptExtend} onChange={(e) => setImgPromptExtend(e.target.value)} optionType="button" options={[{ label: '标准', value: 'standard' }, { label: '快速', value: 'fast' }]} />
            </div>
          </div>
        </>
      );
    }

    if (modality === 'video' || modality === 'video_extend') {
      return (
        <>
          <div>
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 8 }}>画面比例</div>
            <AspectRatioGrid options={VIDEO_RATIOS} value={vidRatio} onChange={setVidRatio} />
          </div>
          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5, marginBottom: 4 }}>
              <span style={{ color: 'var(--pg-text-secondary)', fontWeight: 600 }}>视频时长</span>
              <strong style={{ fontVariantNumeric: 'tabular-nums' }}>{vidDuration}s</strong>
            </div>
            <Slider min={4} max={30} value={vidDuration} onChange={setVidDuration} />
          </div>
          <div>
            <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 8 }}>输出分辨率</div>
            <Radio.Group size="small" value={vidRes} onChange={(e) => setVidRes(e.target.value)} optionType="button" buttonStyle="solid" options={['480p', '720p', '1080p']} />
          </div>
          <div style={{ borderTop: '1px solid var(--pg-border)', paddingTop: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>生成音频</span>
              <Switch size="small" checked={vidAudio} onChange={setVidAudio} />
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              <span>水印</span>
              <Switch size="small" checked={vidWatermark} onChange={setVidWatermark} />
            </div>
          </div>
        </>
      );
    }

    return (
      <>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
          <span>输出格式</span>
          <Radio.Group size="small" value={audFormat} onChange={(e) => setAudFormat(e.target.value)} optionType="button" options={[{ label: 'MP3', value: 'mp3' }, { label: 'WAV', value: 'wav' }, { label: 'PCM', value: 'pcm' }]} />
        </div>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
          <span>采样率</span>
          <Select size="small" value={audRate} onChange={setAudRate} style={{ width: 120 }} options={[{ label: '24 kHz', value: 24000 }, { label: '48 kHz', value: 48000 }]} />
        </div>
        {modality === 'tts' ? (
          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12.5, marginBottom: 4 }}>
              <span style={{ color: 'var(--pg-text-secondary)' }}>语速</span>
              <strong style={{ fontVariantNumeric: 'tabular-nums' }}>{audSpeed.toFixed(1)}x</strong>
            </div>
            <Slider min={0.5} max={2.0} step={0.1} value={audSpeed} onChange={setAudSpeed} />
          </div>
        ) : (
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
            <span>声道</span>
            <Select size="small" value={audChannels} onChange={setAudChannels} style={{ width: 140 }} options={[{ label: '单声道 (1)', value: 1 }, { label: '立体声双声道 (2)', value: 2 }]} />
          </div>
        )}
      </>
    );
  };

  const handleSubmit = () => {
    if (!prompt.trim() && refs.length === 0) return;
    if (modality === 'image') {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        ratio: imgRatio,
        resolution: imgRes,
        referenceUrls: refs.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/images');
    } else if (modality === 'video' || modality === 'video_extend') {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        videoMode: modality === 'video_extend' ? 'extend' : refs.length > 0 ? 'image2video' : 'text2video',
        ratio: vidRatio,
        resolution: vidRes,
        duration: vidDuration,
        referenceUrls: refs.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/videos');
    } else {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        audioSubMode: modality === 'tts' ? 'tts' : 'generate',
        voiceId: modality === 'tts' ? voiceId : undefined,
        format: audFormat,
        autoSubmit: true,
      });
      navigate('/playground-2026/audios');
    }
  };

  return (
    <div className="pg26-home">
      <ParticleHalo isLight={isLight} />
      <div className="pg26-home-inner">
        <h1 className="pg26-greeting">
          {getGreetingPrefix()} {displayName}{' '}
          <span className="pg26-greeting-sub">开始创作</span>
        </h1>

        {/* Modality Glass Pill Bar */}
        <div className="pg26-pill-bar">
          <button type="button" className={`pg26-pill-btn ${modality === 'image' ? 'is-active' : ''}`} onClick={() => setModality('image')}>
            <PictureOutlined /> 图片
          </button>
          <button type="button" className={`pg26-pill-btn ${modality === 'video' ? 'is-active' : ''}`} onClick={() => setModality('video')}>
            <VideoCameraOutlined /> 视频
          </button>
          <button
            type="button"
            className={`pg26-pill-btn ${modality === 'video_extend' ? 'is-active' : ''}`}
            onClick={() => setModality('video_extend')}
            style={{ display: window.innerWidth <= 520 ? 'none' : undefined }}
          >
            视频延长
          </button>
          <button
            type="button"
            className={`pg26-pill-btn ${modality === 'tts' ? 'is-active' : ''}`}
            onClick={() => setModality('tts')}
            style={{ display: window.innerWidth <= 520 ? 'none' : undefined }}
          >
            <AudioOutlined /> 语音合成
          </button>
          <Dropdown
            menu={{
              items: [
                { key: 'audio_gen', icon: <AudioOutlined />, label: '音频生成', onClick: () => setModality('audio_gen') },
                { key: 'edit_image', icon: <EditOutlined />, label: '编辑图片', onClick: () => navigate('/playground-2026/images?view=edit') },
                { key: 'edit_video', icon: <ScissorOutlined />, label: '编辑视频', onClick: () => { setHandoff({ videoMode: 'edit' }); navigate('/playground-2026/videos'); } },
                { key: 'video_extend', icon: <VideoCameraOutlined />, label: '视频延长', onClick: () => setModality('video_extend') },
                { key: 'tts', icon: <AudioOutlined />, label: '语音合成', onClick: () => setModality('tts') },
                { key: 'chat', icon: <MessageOutlined />, label: '多轮对话', onClick: () => navigate('/playground-2026/chats') },
              ],
            }}
          >
            <button type="button" className="pg26-pill-btn">
              更多 <DownOutlined style={{ fontSize: 10 }} />
            </button>
          </Dropdown>
        </div>

        {/* Floating Composer Dock */}
        <div className="pg26-composer" style={{ width: '100%' }}>
          {refs.length > 0 && (
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginBottom: 10 }}>
              {refs.map((r) => (
                <div
                  key={r.id}
                  style={{
                    position: 'relative',
                    width: 64,
                    height: 64,
                    borderRadius: 12,
                    overflow: 'hidden',
                    border: '1px solid var(--pg-border-strong)',
                  }}
                >
                  {r.media_type === 'image' ? (
                    <img src={r.file_url} alt={r.file_name} style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                  ) : (
                    <div style={{ width: '100%', height: '100%', display: 'flex', alignItems: 'center', justifyContent: 'center', fontSize: 11 }}>
                      {r.media_type}
                    </div>
                  )}
                  <button
                    type="button"
                    onClick={() => setRefs((prev) => prev.filter((x) => x.id !== r.id))}
                    style={{
                      position: 'absolute',
                      top: 3,
                      right: 3,
                      width: 18,
                      height: 18,
                      borderRadius: '50%',
                      border: 'none',
                      background: 'rgba(0,0,0,0.68)',
                      color: '#fff',
                      fontSize: 11,
                      cursor: 'pointer',
                      lineHeight: '18px',
                      padding: 0,
                    }}
                  >
                    ×
                  </button>
                </div>
              ))}
            </div>
          )}

          <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
            <button
              type="button"
              title="添加参考素材"
              aria-label="添加参考素材"
              className="pg26-circle-btn"
              style={{ marginTop: 2 }}
              onClick={() => setPickerOpen(true)}
            >
              <PlusOutlined />
            </button>
            <textarea
              className="pg26-textarea"
              placeholder={
                modality === 'tts'
                  ? '输入需要合成的文稿内容...'
                  : modality === 'audio_gen'
                    ? '描述你想生成的音效、配乐或氛围...'
                    : '描述你想象中的画面...'
              }
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                  e.preventDefault();
                  handleSubmit();
                }
              }}
            />
          </div>

          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, marginTop: 10 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <button type="button" className="pg26-chip" onClick={() => setModelPopOpen(true)}>
                <ProviderMark name={activeModel?.provider_name} modelId={activeModel?.model_id} size={16} />
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', maxWidth: 185 }}>
                  {activeModel?.name || '选择模型'}
                </span>
                <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
              </button>

              <button type="button" className="pg26-chip" onClick={() => setParamPopOpen(true)}>
                {modality === 'image' && <AspectRatioIcon ratio={imgRatio} size={14} />}
                <span style={{ fontVariantNumeric: 'tabular-nums' }}>{paramSummary}</span>
                <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
              </button>

              {modality === 'tts' && (
                <button type="button" className="pg26-chip" onClick={() => setVoiceModalOpen(true)}>
                  <span>音色: {activeVoice?.name || 'Vivi 2.0'}</span>
                  <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                </button>
              )}

              {promptOptimizeEnabled && (
                <button
                  type="button"
                  className="pg26-chip"
                  disabled={!prompt.trim() || optimizing}
                  onClick={() => void handleOptimizePrompt()}
                  style={{ opacity: !prompt.trim() || optimizing ? 0.5 : 1 }}
                >
                  {optimizing ? '优化中...' : '✨ 优化提示词'}
                </button>
              )}
            </div>

            <button
              type="button"
              className="pg26-circle-submit"
              aria-label="生成"
              title="生成"
              disabled={!prompt.trim() && refs.length === 0}
              onClick={handleSubmit}
            >
              <ArrowUpOutlined />
            </button>
          </div>
        </div>

        {/* Preset Prompt Chips */}
        {visiblePresets.length > 0 && (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, justifyContent: 'center', alignItems: 'center' }}>
            {visiblePresets.map((p) => (
              <button
                key={p.id}
                type="button"
                className="pg26-chip"
                style={{ height: 30, fontSize: 12.5 }}
                onClick={() => setPrompt(p.prompt)}
              >
                {p.label}
              </button>
            ))}
            <button
              type="button"
              className="pg26-circle-btn"
              style={{ width: 30, height: 30 }}
              title="换一组"
              aria-label="换一组"
              onClick={() => setPresetOffset((v) => v + 3)}
            >
              <ReloadOutlined style={{ fontSize: 12 }} />
            </button>
          </div>
        )}
      </div>

      <AssetPickerModal
        open={pickerOpen}
        onClose={() => setPickerOpen(false)}
        mediaFilter={modality === 'image' ? 'image' : modality === 'audio_gen' ? 'audio' : 'all'}
        onConfirm={(selected) => setRefs((prev) => [...prev, ...selected.filter((s) => !prev.some((p) => p.id === s.id))])}
      />

      <Modal
        open={modelPopOpen}
        onCancel={() => setModelPopOpen(false)}
        footer={null}
        closable={false}
        centered
        width="auto"
        className="pg26-modal-bare"
      >
        <ModelSettingsPanel
          models={modModels}
          activeModel={activeModel}
          favoriteMids={favoriteModelMids}
          onSelectModel={selectModel}
          onToggleFavorite={(mid) => void toggleFavoriteModel(mid)}
          onReset={handleResetParams}
          onClose={() => setModelPopOpen(false)}
          renderParams={renderParamsBody}
        />
      </Modal>

      <Modal
        open={paramPopOpen}
        onCancel={() => setParamPopOpen(false)}
        footer={null}
        closable={false}
        centered
        width="auto"
        className="pg26-modal-bare"
      >
        <ModelAttributesPanel
          model={activeModel}
          isFavorite={Boolean(activeModel && favoriteModelMids.has(activeModel.mid))}
          onToggleFavorite={activeModel ? () => void toggleFavoriteModel(activeModel.mid) : undefined}
          onReset={handleResetParams}
          onClose={() => setParamPopOpen(false)}
        >
          {renderParamsBody()}
        </ModelAttributesPanel>
      </Modal>

      <VoiceLibraryModal
        open={voiceModalOpen}
        onClose={() => setVoiceModalOpen(false)}
        voices={VOICES}
        selectedVoiceId={voiceId}
        favoriteVoiceIds={favVoices}
        playingVoiceId={playingVoice}
        onSelectVoice={setVoiceId}
        onToggleFavorite={toggleFavVoice}
        onAudition={auditionVoice}
      />
    </div>
  );
};

export default HomeView;
