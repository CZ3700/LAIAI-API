import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Dropdown } from 'antd';
import {
  ArrowUpOutlined,
  AudioOutlined,
  DownOutlined,
  EditOutlined,
  PictureOutlined,
  PlusOutlined,
  ReloadOutlined,
  ScissorOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import useAuthStore from '../../../../store/auth';
import { useThemeStore } from '../../../../store/theme';
import { usePlayground2026 } from '../context/Playground2026Context';
import ParticleHalo, { ComposerHorizonHalo } from '../components/ParticleHalo';
import AssetPickerModal from '../components/AssetPickerModal';
import {
  AnchoredStudioPopover,
  AspectRatioIcon,
  getVoicesForCatalog,
  ModelAttributesPanel,
  ModelSettingsPanel,
  ProviderMark,
  VoiceAvatar,
  VoiceLibraryModal,
  type StudioVoiceItem,
} from '../components/StudioPopovers';
import { DynamicSchemeParams } from '../components/DynamicSchemeParams';
import {
  filterModelsForHomeMode,
  formatHomeParamSummary,
  HOME_MODE_META,
  initHomeModelValues,
  OVERFLOW_HOME_MODES,
  PRIMARY_HOME_MODES,
  resolveEffectiveParams,
  resolveHomeRefSlots,
  resolveModelVoicePolicy,
  type HomeModality,
  type HomeRefSlotSpec,
} from '../components/homeModeConfig';
import { clampImageModelParams, parseImageSpecialState } from '../../components/scheme/imageSpecialParams';
import { clampParamsToSchemeOptions } from '../../components/scheme/generationParams';
import { pgApi, type PGAsset } from '../services/pg2026Api';

function getGreetingPrefix(): string {
  const h = new Date().getHours();
  if (h < 6) return '夜深了';
  if (h < 12) return '早上好';
  if (h < 14) return '中午好';
  if (h < 18) return '下午好';
  return '傍晚好';
}

function renderSlotIcon(icon: HomeRefSlotSpec['icon']) {
  switch (icon) {
    case 'plus':
      return <PlusOutlined style={{ fontSize: 18 }} />;
    case 'video':
      return <VideoCameraOutlined style={{ fontSize: 18 }} />;
    case 'audio':
      return <AudioOutlined style={{ fontSize: 18 }} />;
    case 'image':
    case 'frame':
    default:
      return <PictureOutlined style={{ fontSize: 18 }} />;
  }
}

const HomeView: React.FC = () => {
  const navigate = useNavigate();
  const { user } = useAuthStore();
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { message } = App.useApp();
  const {
    models,
    promptPresets,
    setHandoff,
    favoriteModelMids,
    toggleFavoriteModel,
    prefs,
    updatePrefs,
  } = usePlayground2026();

  const [modality, setModality] = useState<HomeModality>('image');
  const [prompt, setPrompt] = useState('');
  const [textareaHeight, setTextareaHeight] = useState<number>(64);
  const [presetOffset, setPresetOffset] = useState(0);
  const [listening, setListening] = useState(false);

  // Per-slot reference assets
  const [slotAssets, setSlotAssets] = useState<Record<string, PGAsset[]>>({});
  const [activePickerSlot, setActivePickerSlot] = useState<HomeRefSlotSpec | null>(null);

  // Anchored popover states (no dark backdrop)
  const [modelPopOpen, setModelPopOpen] = useState(false);
  const [paramPopOpen, setParamPopOpen] = useState(false);
  const [voiceModalOpen, setVoiceModalOpen] = useState(false);
  const modelBtnRef = useRef<HTMLButtonElement>(null);
  const paramBtnRef = useRef<HTMLButtonElement>(null);

  // Sliding pill bar indicator refs
  const pillBarRef = useRef<HTMLDivElement>(null);
  const pillRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const [indicator, setIndicator] = useState<{ left: number; width: number }>({ left: 4, width: 72 });

  // Per-mode selected model
  const [selectedModelByMode, setSelectedModelByMode] = useState<Record<string, string>>({});
  // Per-(mode::model.mid) dynamic parameter state
  const [paramsByKey, setParamsByKey] = useState<Record<string, Record<string, any>>>({});
  const [lockedMids, setLockedMids] = useState<Set<string>>(new Set());
  const fetchedConfigMidsRef = useRef<Set<string>>(new Set());

  // Voice state keyed by model.mid
  const [voiceByModel, setVoiceByModel] = useState<Record<string, string>>({});
  const [playingVoice, setPlayingVoice] = useState<string | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const recognitionRef = useRef<any>(null);

  const favVoices = useMemo(() => new Set(prefs.favorite_voices || []), [prefs.favorite_voices]);
  const displayName = user?.nickname || user?.username || (user?.email ? user.email.split('@')[0] : '创作者');
  const modeMeta = HOME_MODE_META[modality];

  const isOverflowActive = (OVERFLOW_HOME_MODES as readonly string[]).includes(modality);

  const modModels = useMemo(() => filterModelsForHomeMode(models, modality), [models, modality]);

  const activeModel = useMemo(() => {
    const savedMid = selectedModelByMode[modality];
    return modModels.find((m) => m.mid === savedMid) || modModels[0];
  }, [modModels, modality, selectedModelByMode]);

  const activeKey = `${modality}::${activeModel?.mid || 'none'}`;

  const effectiveParams = useMemo(
    () => resolveEffectiveParams(modality, activeModel),
    [modality, activeModel],
  );

  const activeValues = useMemo(() => {
    if (!activeModel) return {};
    return paramsByKey[activeKey] ?? initHomeModelValues(modality, activeModel);
  }, [paramsByKey, activeKey, modality, activeModel]);

  const slotConfig = useMemo(
    () => resolveHomeRefSlots(modality, activeModel),
    [modality, activeModel],
  );

  const voicePolicy = useMemo(
    () => resolveModelVoicePolicy(modality, activeModel),
    [modality, activeModel],
  );

  const catalogVoices = useMemo(
    () => getVoicesForCatalog(voicePolicy.catalog),
    [voicePolicy.catalog],
  );

  const activeVoiceId = useMemo(() => {
    if (!activeModel || !voicePolicy.visible) return '';
    if (activeModel.mid in voiceByModel) return voiceByModel[activeModel.mid];
    return voicePolicy.defaultVoiceId || (voicePolicy.optional ? '' : catalogVoices[0]?.id || '');
  }, [activeModel, voicePolicy, voiceByModel, catalogVoices]);

  const activeVoice = useMemo(
    () => (activeVoiceId ? catalogVoices.find((v) => v.id === activeVoiceId) || null : null),
    [activeVoiceId, catalogVoices],
  );

  const paramSummary = useMemo(
    () => formatHomeParamSummary(modality, activeModel, activeValues),
    [modality, activeModel, activeValues],
  );

  // Measure & slide active pill indicator
  const updateIndicator = useCallback(() => {
    const bar = pillBarRef.current;
    const btn = pillRefs.current[modality];
    if (!bar || !btn) return;
    setIndicator({ left: btn.offsetLeft, width: btn.offsetWidth });
  }, [modality]);

  useLayoutEffect(() => {
    updateIndicator();
    const raf = requestAnimationFrame(updateIndicator);
    return () => cancelAnimationFrame(raf);
  }, [updateIndicator, isOverflowActive]);

  useEffect(() => {
    const bar = pillBarRef.current;
    if (!bar || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => updateIndicator());
    ro.observe(bar);
    window.addEventListener('resize', updateIndicator, { passive: true });
    return () => {
      ro.disconnect();
      window.removeEventListener('resize', updateIndicator);
    };
  }, [updateIndicator]);

  // Lazy-fetch user locked config for active model
  useEffect(() => {
    if (!activeModel?.mid) return;
    const mid = activeModel.mid;
    if (fetchedConfigMidsRef.current.has(mid)) return;
    fetchedConfigMidsRef.current.add(mid);
    let cancelled = false;
    pgApi
      .getModelConfig(mid)
      .then((res) => {
        if (cancelled || !res?.param_values || Object.keys(res.param_values).length === 0) return;
        const defaults = initHomeModelValues(modality, activeModel);
        const merged = { ...defaults, ...res.param_values };
        const clamped = activeModel.image_special_params?.enabled
          ? clampImageModelParams(merged, activeModel)
          : clampParamsToSchemeOptions(merged, resolveEffectiveParams(modality, activeModel));
        if (res.is_locked) {
          setLockedMids((prev) => new Set(prev).add(mid));
        }
        setParamsByKey((prev) => {
          const key = `${modality}::${mid}`;
          if (prev[key]) return prev;
          return { ...prev, [key]: clamped };
        });
        if (typeof res.param_values.voice_id === 'string') {
          setVoiceByModel((prev) => (mid in prev ? prev : { ...prev, [mid]: res.param_values.voice_id }));
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [activeModel, modality]);

  // Ensure voiceByModel initializes cleanly on switching models
  useEffect(() => {
    if (!activeModel || !voicePolicy.visible) return;
    if (activeModel.mid in voiceByModel) return;
    const fallback = voicePolicy.defaultVoiceId || (voicePolicy.optional ? '' : catalogVoices[0]?.id || '');
    setVoiceByModel((prev) => ({ ...prev, [activeModel.mid]: fallback }));
  }, [activeModel, voicePolicy, voiceByModel, catalogVoices]);

  // Cleanup speech recognition & audio preview on unmount
  useEffect(() => {
    return () => {
      audioRef.current?.pause();
      try {
        recognitionRef.current?.stop();
      } catch {
        // ignore
      }
    };
  }, []);

  const selectMode = (nextMode: HomeModality) => {
    setModality(nextMode);
    setModelPopOpen(false);
    setParamPopOpen(false);
    setActivePickerSlot(null);
  };

  const selectModel = (mid: string) => {
    setSelectedModelByMode((prev) => ({ ...prev, [modality]: mid }));
  };

  const handleParamChange = (patch: Record<string, any>) => {
    if (!activeModel) return;
    setParamsByKey((prev) => {
      const base = prev[activeKey] ?? initHomeModelValues(modality, activeModel);
      return {
        ...prev,
        [activeKey]: { ...base, ...patch },
      };
    });
  };

  const handleResetParams = () => {
    if (!activeModel) return;
    const defaults = initHomeModelValues(modality, activeModel);
    setParamsByKey((prev) => ({ ...prev, [activeKey]: defaults }));
    setLockedMids((prev) => {
      const next = new Set(prev);
      next.delete(activeModel.mid);
      return next;
    });
    void pgApi.deleteModelConfig(activeModel.mid).catch(() => {});
    message.success('已恢复默认参数');
  };

  const handleSavePreset = async () => {
    if (!activeModel) return;
    try {
      const payload = {
        ...activeValues,
        ...(voicePolicy.visible ? { voice_id: activeVoiceId } : {}),
      };
      await pgApi.putModelConfig(activeModel.mid, payload, 1);
      setLockedMids((prev) => new Set(prev).add(activeModel.mid));
      message.success('已保存并锁定该模型参数预设');
    } catch {
      message.error('保存参数预设失败');
    }
  };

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
    audioRef.current?.pause();
    const audio = new Audio(v.sample_url);
    audioRef.current = audio;
    setPlayingVoice(v.id);
    audio.onended = () => setPlayingVoice(null);
    audio.onerror = () => setPlayingVoice(null);
    void audio.play().catch(() => setPlayingVoice(null));
  };

  const handleVoiceToggle = () => {
    const SpeechRec = (window as any).SpeechRecognition || (window as any).webkitSpeechRecognition;
    if (!SpeechRec) {
      message.info('当前浏览器暂不支持语音听写');
      return;
    }
    if (listening) {
      try {
        recognitionRef.current?.stop();
      } catch {
        // ignore
      }
      setListening(false);
      return;
    }
    try {
      const rec = new SpeechRec();
      rec.lang = 'zh-CN';
      rec.interimResults = false;
      rec.maxAlternatives = 1;
      rec.onresult = (event: any) => {
        const transcript = event?.results?.[0]?.[0]?.transcript || '';
        if (transcript) {
          setPrompt((prev) => (prev ? `${prev} ${transcript}` : transcript));
        }
      };
      rec.onerror = () => setListening(false);
      rec.onend = () => setListening(false);
      recognitionRef.current = rec;
      setListening(true);
      rec.start();
    } catch {
      setListening(false);
      message.info('无法启动语音听写');
    }
  };

  // Drag handle to resize composer textarea height (44px - 240px)
  const handleResizePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    const startY = e.clientY;
    const startH = textareaHeight;
    const onMove = (ev: PointerEvent) => {
      const next = Math.min(240, Math.max(44, Math.round(startH + (ev.clientY - startY))));
      setTextareaHeight(next);
    };
    const onUp = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onUp);
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onUp);
  };

  const visiblePresets = useMemo(() => {
    if (!modeMeta.showPresets || !modeMeta.presetModality) return [];
    const filtered = promptPresets.filter((p) => p.modality === modeMeta.presetModality);
    const pool = filtered.length > 0 ? filtered : promptPresets;
    if (pool.length <= 3) return pool;
    const start = presetOffset % pool.length;
    return [0, 1, 2].map((i) => pool[(start + i) % pool.length]);
  }, [promptPresets, modeMeta, presetOffset]);

  const hasAnyAsset = useMemo(() => {
    return slotConfig.slots.some((slot) => (slotAssets[slot.key] || []).length > 0);
  }, [slotConfig.slots, slotAssets]);

  const handleSubmit = () => {
    if (!prompt.trim() && !hasAnyAsset) return;
    if (modality === 'image' || modality === 'edit_image') {
      const attached = modality === 'edit_image' ? slotAssets.source_image || [] : slotAssets.refs || [];
      let ratio = 'smart';
      let resolution = '1.5K';
      if (activeModel?.image_special_params?.enabled) {
        const st = parseImageSpecialState(activeValues, activeModel.image_special_params);
        ratio = st.ratio === 'auto' ? 'smart' : st.ratio;
        resolution = st.resolution;
      } else if (typeof activeValues.ratio === 'string') {
        ratio = activeValues.ratio;
      }
      setHandoff({
        homeMode: modality,
        prompt,
        modelMid: activeModel?.mid,
        paramValues: activeValues,
        ratio,
        resolution,
        referenceAssets: attached,
        referenceUrls: attached.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/images');
      return;
    }

    if (modality === 'video' || modality === 'video_extend' || modality === 'edit_video') {
      const firstFrame = slotAssets.first_frame?.[0];
      const lastFrame = slotAssets.last_frame?.[0];
      const sourceAsset = slotAssets.source_video?.[0];
      const refList = slotAssets.refs || [];
      let videoMode = 'text2video';
      if (modality === 'video_extend') {
        videoMode = 'extend';
      } else if (modality === 'edit_video') {
        videoMode = 'edit';
      } else if (firstFrame && lastFrame) {
        videoMode = 'first_last_frame';
      } else if (firstFrame) {
        videoMode = 'image2video';
      } else if (refList.length > 0) {
        videoMode = 'reference';
      }
      setHandoff({
        homeMode: modality,
        prompt,
        modelMid: activeModel?.mid,
        videoMode,
        paramValues: activeValues,
        ratio: typeof activeValues.ratio === 'string' ? activeValues.ratio : undefined,
        resolution: typeof activeValues.resolution === 'string' ? activeValues.resolution : undefined,
        duration: typeof activeValues.duration === 'number' ? activeValues.duration : undefined,
        firstFrame,
        lastFrame,
        sourceAsset,
        referenceAssets: refList,
        referenceUrls: refList.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/videos');
      return;
    }

    // tts / audio_gen
    const audRefs = [
      ...(slotAssets.ref_image || []),
      ...(slotAssets.ref_audio || []),
    ];
    setHandoff({
      homeMode: modality,
      prompt,
      modelMid: activeModel?.mid,
      audioSubMode: modality === 'tts' ? 'tts' : 'generate',
      paramValues: activeValues,
      voiceId: activeVoiceId || undefined,
      format: typeof activeValues.response_format === 'string' ? activeValues.response_format : undefined,
      referenceAssets: audRefs,
      autoSubmit: true,
    });
    navigate('/playground-2026/audios');
  };

  const renderParamsContent = () => (
    <DynamicSchemeParams
      model={activeModel}
      effectiveParams={effectiveParams}
      values={activeValues}
      onChange={handleParamChange}
    />
  );

  const preferredPopHeight = modeMeta.composerCompact ? 376 : 428;
  const inlineRefs = slotAssets.refs || [];

  const overflowIcon = (m: HomeModality) => {
    if (m === 'audio_gen') return <AudioOutlined />;
    if (m === 'edit_image') return <EditOutlined />;
    return <ScissorOutlined />;
  };

  const renderSlotCard = (slot: HomeRefSlotSpec) => {
    const items = slotAssets[slot.key] || [];
    const first = items[0];
    return (
      <div
        key={slot.key}
        className={`pg26-home-ref-card ${first ? 'has-asset' : ''}`}
        role="button"
        tabIndex={0}
        onClick={() => setActivePickerSlot(slot)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            setActivePickerSlot(slot);
          }
        }}
      >
        {first ? (
          <>
            {first.media_type === 'image' ? (
              <img src={first.thumbnail_url || first.file_url} alt={first.file_name} className="pg26-home-ref-media" />
            ) : first.media_type === 'video' ? (
              <video src={first.file_url} muted className="pg26-home-ref-media" />
            ) : (
              <div className="pg26-home-ref-audio">
                <AudioOutlined style={{ fontSize: 18 }} />
                <span>{first.file_name || '音频'}</span>
              </div>
            )}
            {items.length > 1 && <span className="pg26-home-ref-count">+{items.length}</span>}
            <span className="pg26-home-ref-tag">{slot.label}</span>
            <button
              type="button"
              className="pg26-home-ref-remove"
              aria-label={`移除${slot.label}`}
              onClick={(e) => {
                e.stopPropagation();
                setSlotAssets((prev) => ({ ...prev, [slot.key]: [] }));
              }}
            >
              ×
            </button>
          </>
        ) : (
          <div className="pg26-home-ref-empty">
            {renderSlotIcon(slot.icon)}
            <span>{slot.label}</span>
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="pg26-home">
      <ParticleHalo isLight={isLight} />
      <div className="pg26-home-inner">
        <h1 className="pg26-greeting">
          {getGreetingPrefix()} {displayName}{' '}
          <span className="pg26-greeting-sub">开始创作</span>
        </h1>

        {/* 7-Mode Sliding Pill Bar */}
        <div className="pg26-pill-bar" ref={pillBarRef}>
          <span
            className="pg26-pill-indicator"
            style={{
              width: indicator.width,
              transform: `translateX(${indicator.left}px)`,
            }}
            aria-hidden="true"
          />
          {PRIMARY_HOME_MODES.map((m) => (
            <button
              key={m}
              ref={(el) => {
                pillRefs.current[m] = el;
              }}
              type="button"
              className={`pg26-pill-btn ${modality === m ? 'is-active' : ''}`}
              onClick={() => selectMode(m)}
            >
              {m === 'image' && <PictureOutlined />}
              {m === 'video' && <VideoCameraOutlined />}
              {m === 'tts' && <AudioOutlined />}
              <span>{HOME_MODE_META[m].label}</span>
            </button>
          ))}

          {isOverflowActive && (
            <button
              ref={(el) => {
                pillRefs.current[modality] = el;
              }}
              type="button"
              className="pg26-pill-btn is-active"
              onClick={() => selectMode(modality)}
            >
              {overflowIcon(modality)}
              <span>{HOME_MODE_META[modality].label}</span>
            </button>
          )}

          <Dropdown
            trigger={['click']}
            menu={{
              items: OVERFLOW_HOME_MODES.map((m) => ({
                key: m,
                icon: overflowIcon(m),
                label: HOME_MODE_META[m].label,
                onClick: () => selectMode(m),
              })),
            }}
          >
            <button type="button" className="pg26-pill-btn">
              <span>更多</span>
              <DownOutlined style={{ fontSize: 10 }} />
            </button>
          </Dropdown>
        </div>

        {/* Floating Composer Dock with Horizon Halo */}
        <div className="pg26-composer-wrap">
          <ComposerHorizonHalo isLight={isLight} />
          <div className="pg26-composer">
            {/* Slot cards for Video / Video Extend / Audio Gen / Edit Image / Edit Video */}
            {slotConfig.style === 'cards' && slotConfig.slots.length > 0 && (
              <div className="pg26-home-ref-cards">
                {slotConfig.slots.map((slot, idx) => {
                  const prevGroup = idx > 0 ? slotConfig.slots[idx - 1].group : slot.group;
                  const needGap = idx > 0 && slot.group !== prevGroup;
                  return (
                    <React.Fragment key={slot.key}>
                      {needGap && <span className="pg26-home-ref-gap" aria-hidden="true" />}
                      {renderSlotCard(slot)}
                    </React.Fragment>
                  );
                })}
              </div>
            )}

            {/* Inline refs strip when image mode has attached assets */}
            {slotConfig.style === 'inline-plus' && inlineRefs.length > 0 && (
              <div className="pg26-inline-refs">
                {inlineRefs.map((r) => (
                  <div key={r.id} className="pg26-inline-ref-thumb">
                    <img src={r.thumbnail_url || r.file_url} alt={r.file_name} />
                    <button
                      type="button"
                      aria-label="移除参考图"
                      onClick={() =>
                        setSlotAssets((prev) => ({
                          ...prev,
                          refs: (prev.refs || []).filter((x) => x.id !== r.id),
                        }))
                      }
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
            )}

            {/* Prompt Input Row */}
            <div className="pg26-composer-input-row">
              {slotConfig.style === 'inline-plus' && (
                <button
                  type="button"
                  title="添加参考素材"
                  aria-label="添加参考素材"
                  className="pg26-circle-btn"
                  style={{ marginTop: 2 }}
                  onClick={() => setActivePickerSlot(slotConfig.slots[0])}
                >
                  <PlusOutlined />
                </button>
              )}
              <textarea
                className="pg26-textarea"
                style={{ height: textareaHeight, minHeight: 44 }}
                placeholder={modeMeta.placeholder}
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

            {/* Bottom Toolbar */}
            <div className="pg26-composer-toolbar">
              <div className="pg26-composer-toolbar-left">
                <button
                  ref={modelBtnRef}
                  type="button"
                  className={`pg26-chip ${modelPopOpen ? 'is-active' : ''}`}
                  onClick={() => {
                    setParamPopOpen(false);
                    setModelPopOpen((v) => !v);
                  }}
                >
                  <ProviderMark name={activeModel?.provider_name} modelId={activeModel?.model_id} size={16} />
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', maxWidth: 200 }}>
                    {activeModel?.name || '选择模型'}
                  </span>
                  <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                </button>

                <button
                  ref={paramBtnRef}
                  type="button"
                  className={`pg26-chip ${paramPopOpen ? 'is-active' : ''}`}
                  onClick={() => {
                    setModelPopOpen(false);
                    setParamPopOpen((v) => !v);
                  }}
                >
                  {paramSummary.ratioIconValue && (modality === 'image' || modality === 'edit_image') && (
                    <AspectRatioIcon ratio={paramSummary.ratioIconValue} size={14} />
                  )}
                  <span style={{ fontVariantNumeric: 'tabular-nums' }}>{paramSummary.text}</span>
                  <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                </button>

                {voicePolicy.visible && (
                  <button
                    type="button"
                    className="pg26-chip"
                    onClick={() => {
                      setModelPopOpen(false);
                      setParamPopOpen(false);
                      setVoiceModalOpen(true);
                    }}
                  >
                    {activeVoice && (
                      <VoiceAvatar name={activeVoice.name} size={18} />
                    )}
                    <span>{activeVoice ? `音色: ${activeVoice.name}` : '不指定音色'}</span>
                    <DownOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                  </button>
                )}
              </div>

              <div className="pg26-composer-toolbar-right">
                <button
                  type="button"
                  className={`pg26-circle-btn ${listening ? 'is-listening' : ''}`}
                  title={listening ? '停止语音输入' : '语音输入'}
                  aria-label="语音输入"
                  onClick={handleVoiceToggle}
                >
                  <AudioOutlined style={{ fontSize: 14 }} />
                </button>
                <button
                  type="button"
                  className="pg26-circle-submit"
                  aria-label="生成"
                  title="生成"
                  disabled={!prompt.trim() && !hasAnyAsset}
                  onClick={handleSubmit}
                >
                  <ArrowUpOutlined />
                </button>
              </div>
            </div>

            {/* Bottom-right height resize handle */}
            <div
              className="pg26-composer-resize"
              role="separator"
              aria-label="Resize"
              title="拖拽调整高度"
              onPointerDown={handleResizePointerDown}
            />
          </div>
        </div>

        {/* Preset Prompt Chips (Only for 图片 / 视频 / 语音合成) */}
        {visiblePresets.length > 0 && (
          <div className="pg26-home-suggests">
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

      {/* Asset Picker Modal for Active Slot */}
      <AssetPickerModal
        open={Boolean(activePickerSlot)}
        onClose={() => setActivePickerSlot(null)}
        title={activePickerSlot ? `选择${activePickerSlot.label}` : '选择素材'}
        mediaFilter={activePickerSlot?.mediaFilter || 'all'}
        multiple={activePickerSlot?.multiple ?? true}
        maxSelect={activePickerSlot?.max ?? 8}
        onConfirm={(selected) => {
          if (!activePickerSlot) return;
          const slotKey = activePickerSlot.key;
          if (!activePickerSlot.multiple) {
            setSlotAssets((prev) => ({ ...prev, [slotKey]: selected.slice(0, 1) }));
          } else {
            setSlotAssets((prev) => {
              const cur = prev[slotKey] || [];
              const merged = [...cur, ...selected.filter((s) => !cur.some((p) => p.id === s.id))];
              return { ...prev, [slotKey]: merged.slice(0, activePickerSlot.max) };
            });
          }
        }}
      />

      {/* Non-modal Anchored Popover: 模型设置 (780px split) */}
      <AnchoredStudioPopover
        open={modelPopOpen}
        anchorRef={modelBtnRef}
        align="left"
        preferredWidth={780}
        preferredHeight={preferredPopHeight}
        onClose={() => setModelPopOpen(false)}
      >
        <ModelSettingsPanel
          models={modModels}
          activeModel={activeModel}
          favoriteMids={favoriteModelMids}
          isLocked={Boolean(activeModel && lockedMids.has(activeModel.mid))}
          compactHeight={preferredPopHeight}
          onSelectModel={selectModel}
          onToggleFavorite={(mid) => void toggleFavoriteModel(mid)}
          onSavePreset={() => void handleSavePreset()}
          onReset={handleResetParams}
          onClose={() => setModelPopOpen(false)}
          renderParams={renderParamsContent}
        />
      </AnchoredStudioPopover>

      {/* Non-modal Anchored Popover: 模型属性 (448px single) */}
      <AnchoredStudioPopover
        open={paramPopOpen}
        anchorRef={paramBtnRef}
        align="center"
        preferredWidth={448}
        preferredHeight={preferredPopHeight}
        onClose={() => setParamPopOpen(false)}
      >
        <ModelAttributesPanel
          model={activeModel}
          isFavorite={Boolean(activeModel && favoriteModelMids.has(activeModel.mid))}
          isLocked={Boolean(activeModel && lockedMids.has(activeModel.mid))}
          compactHeight={preferredPopHeight}
          onToggleFavorite={activeModel ? () => void toggleFavoriteModel(activeModel.mid) : undefined}
          onSavePreset={() => void handleSavePreset()}
          onReset={handleResetParams}
          onClose={() => setParamPopOpen(false)}
        >
          {renderParamsContent()}
        </ModelAttributesPanel>
      </AnchoredStudioPopover>

      {/* Centered Voice Library Modal */}
      <VoiceLibraryModal
        open={voiceModalOpen}
        onClose={() => setVoiceModalOpen(false)}
        voices={catalogVoices}
        selectedVoiceId={activeVoiceId}
        favoriteVoiceIds={favVoices}
        playingVoiceId={playingVoice}
        allowClear={voicePolicy.optional}
        onSelectVoice={(id) => {
          if (activeModel) {
            setVoiceByModel((prev) => ({ ...prev, [activeModel.mid]: id }));
          }
        }}
        onToggleFavorite={toggleFavVoice}
        onAudition={auditionVoice}
      />
    </div>
  );
};

export default HomeView;
