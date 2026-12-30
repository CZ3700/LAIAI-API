import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, Empty, Popover, Radio, Segmented, Select, Slider, Space, Spin, Tabs, Tag } from 'antd';
import {
  AudioOutlined,
  DeleteOutlined,
  ReloadOutlined,
  RightOutlined,
  SoundOutlined,
} from '@ant-design/icons';
import officialVoicesRaw from '../../components/scheme/data/doubaoTts2Voices.json';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';
import {
  ModelPickerCompactPanel,
  ProviderMark,
  VoiceAvatar,
  VoiceLibraryBrowser,
  type StudioVoiceItem,
} from '../components/StudioPopovers';

interface VoiceItem extends StudioVoiceItem {}

const VOICES: VoiceItem[] = (() => {
  const raw: any = officialVoicesRaw;
  const arr = Array.isArray(raw) ? raw : Array.isArray(raw?.voices) ? raw.voices : [];
  return arr.map((v: any) => ({
    id: String(v.id || v.voice_type || v.code || ''),
    name: String(v.name || v.label || v.id || ''),
    category: String(v.category || v.scene || '通用'),
    gender: String(v.gender || ''),
    sample_url: String(v.sample_url || v.preview_url || ''),
    tags: Array.isArray(v.tags) ? v.tags : [],
  })).filter((v: VoiceItem) => v.id);
})();

const AUDIO_STYLES = ['电影配乐', '环境雨声', '温暖木吉他', '科技感电子', '轻快播客'];

const AudiosView: React.FC = () => {
  const { message } = App.useApp();
  const { modelsByType, favoriteModelMids, toggleFavoriteModel, prefs, updatePrefs, consumeHandoff, assetsVersion, bumpAssetsVersion, refreshStorageStats, errorMappings } = usePlayground2026();
  const audioModels = useMemo(() => modelsByType('audio'), [modelsByType]);

  const [topTab, setTopTab] = useState<'create' | 'history'>('create');
  const [subMode, setSubMode] = useState<'tts' | 'generate'>('tts');
  const [modelMid, setModelMid] = useState('');
  const [modelPopOpen, setModelPopOpen] = useState(false);
  const [text, setText] = useState('');
  const [styleTags, setStyleTags] = useState<string[]>([]);
  const [voiceId, setVoiceId] = useState(VOICES[0]?.id || 'zh_female_vv_uranus_bigtts');
  const [lastError, setLastError] = useState('');
  const [speed, setSpeed] = useState(1.0);
  const [format, setFormat] = useState<'mp3' | 'wav' | 'pcm'>('mp3');
  const [sampleRate, setSampleRate] = useState<number>(24000);
  const [channels, setChannels] = useState<number>(1);
  const [submitting, setSubmitting] = useState(false);
  const [items, setItems] = useState<PGAsset[]>([]);
  const [loading, setLoading] = useState(false);
  const [playingVoice, setPlayingVoice] = useState<string | null>(null);
  const [latestAudioUrl, setLatestAudioUrl] = useState<string>('');
  const previewAudioRef = useRef<HTMLAudioElement | null>(null);

  const favVoices = useMemo(() => new Set(prefs.favorite_voices || []), [prefs.favorite_voices]);

  const activeModel = useMemo(
    () => audioModels.find((m) => m.mid === modelMid) || audioModels[0],
    [audioModels, modelMid],
  );

  useEffect(() => {
    if (!modelMid && audioModels.length > 0) setModelMid(audioModels[0].mid);
  }, [audioModels, modelMid]);

  const activeVoice = useMemo(
    () => VOICES.find((v) => v.id === voiceId) || VOICES[0],
    [voiceId],
  );

  const loadHistory = useCallback(async () => {
    setLoading(true);
    try {
      const res = await pgApi.listAssets({ source: 'work', media_type: 'audio', per_page: 50 });
      setItems(Array.isArray(res?.data) ? res.data : []);
    } catch {
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadHistory();
  }, [loadHistory, assetsVersion]);

  const toggleFavVoice = (id: string) => {
    const next = new Set(favVoices);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    void updatePrefs({ favorite_voices: Array.from(next) });
  };

  const auditionVoice = (v: VoiceItem) => {
    if (!v.sample_url) {
      message.info(`已选中音色：${v.name}`);
      return;
    }
    if (playingVoice === v.id) {
      previewAudioRef.current?.pause();
      setPlayingVoice(null);
      return;
    }
    if (previewAudioRef.current) previewAudioRef.current.pause();
    const audio = new Audio(v.sample_url);
    previewAudioRef.current = audio;
    setPlayingVoice(v.id);
    audio.onended = () => setPlayingVoice(null);
    audio.onerror = () => setPlayingVoice(null);
    void audio.play().catch(() => setPlayingVoice(null));
  };

  const handleGenerate = async (overrideText?: string) => {
    if (!activeModel) {
      message.warning('当前暂无可用的音频模型');
      return;
    }
    const content = (overrideText ?? text).trim();
    if (!content) {
      message.warning(subMode === 'tts' ? '请输入合成文稿' : '请输入音频描述');
      return;
    }
    setSubmitting(true);
    setLastError('');
    try {
      const finalPrompt = subMode === 'generate' && styleTags.length > 0
        ? `${content}（风格：${styleTags.join('、')}）`
        : content;
      const body: Record<string, any> = {
        model: activeModel.model_id,
        input: finalPrompt,
        voice: voiceId,
        response_format: format,
        speed,
        sample_rate: sampleRate,
        ...(subMode === 'generate' ? { channels } : {}),
      };
      const blob = await pgApi.generateAudioBlob(body, subMode === 'tts' ? 'speech' : 'generations');
      const localUrl = URL.createObjectURL(blob);
      setLatestAudioUrl(localUrl);

      // Persist audio to objectstore if configured
      let finalUrl = localUrl;
      let fileSize = blob.size;
      const fileName = `audio-${Date.now()}.${format}`;
      const file = new File([blob], fileName, { type: blob.type || `audio/${format}` });
      try {
        const uploaded = await pgApi.uploadFile(file, 'audio');
        finalUrl = uploaded.file_url;
        fileSize = uploaded.file_size;
        await pgApi.patchAssetRecord(uploaded.id, {
          prompt: finalPrompt,
          model_mid: activeModel.mid,
          model_name: activeModel.name,
        });
      } catch {
        // Fallback record when storage isn't configured yet
        await pgApi.createAssetRecord({
          source_type: 'work',
          media_type: 'audio',
          status: 'done',
          file_name: fileName,
          file_size: fileSize,
          file_url: localUrl,
          prompt: finalPrompt,
          model_mid: activeModel.mid,
          model_name: activeModel.name,
        }).catch(() => {});
      }
      setLatestAudioUrl(finalUrl);
      bumpAssetsVersion();
      void refreshStorageStats();
      await loadHistory();
      message.success('音频生成完成');
    } catch (e: any) {
      const errMsg = translatePGError(e?.message || '音频生成失败', errorMappings);
      setLastError(errMsg);
      message.error(errMsg);
    } finally {
      setSubmitting(false);
    }
  };

  useEffect(() => {
    const h = consumeHandoff();
    if (!h) return;
    if (h.audioSubMode) setSubMode(h.audioSubMode);
    if (h.modelMid) setModelMid(h.modelMid);
    if (h.voiceId !== undefined) setVoiceId(h.voiceId);
    if (h.format && ['mp3', 'wav', 'pcm'].includes(h.format)) setFormat(h.format as 'mp3' | 'wav' | 'pcm');
    const pv = h.paramValues;
    if (pv) {
      if (typeof pv.speed === 'number') setSpeed(pv.speed);
      if (typeof pv.sample_rate === 'number') setSampleRate(pv.sample_rate);
      if (typeof pv.channels === 'number') setChannels(pv.channels);
      if (pv.response_format === 'mp3' || pv.response_format === 'wav' || pv.response_format === 'pcm') {
        setFormat(pv.response_format);
      }
    }
    if (h.prompt) setText(h.prompt);
    if (h.autoSubmit && h.prompt && audioModels.length > 0) {
      void handleGenerate(h.prompt);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [audioModels.length]);

  const handleSavePreset = async () => {
    if (!activeModel) return;
    await pgApi.putModelConfig(activeModel.mid, { voice_id: voiceId, speed, format, sample_rate: sampleRate, channels });
    message.success('已保存音频参数预设');
  };

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
      <div style={{ padding: '0 18px', borderBottom: '1px solid var(--pg-border)' }}>
        <Tabs
          activeKey={topTab}
          onChange={(k) => setTopTab(k as any)}
          style={{ marginBottom: 0 }}
          items={[
            { key: 'create', label: 'AI 音频创作' },
            { key: 'history', label: '创作历史' },
          ]}
        />
      </div>

      {topTab === 'history' ? (
        <div style={{ flex: 1, overflowY: 'auto', padding: 18 }}>
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 12 }}>
            <Button size="small" icon={<ReloadOutlined />} onClick={loadHistory}>刷新</Button>
          </div>
          {loading ? (
            <div style={{ display: 'flex', justifyContent: 'center', padding: 80 }}><Spin /></div>
          ) : items.length === 0 ? (
            <Empty
              description={
                <span>
                  还没有生成音频<br />
                  <span style={{ opacity: 0.65, fontSize: 12.5 }}>在左侧选择音频模型与音色，输入文稿后点击生成。</span>
                </span>
              }
            >
              <Button type="primary" onClick={() => setTopTab('create')}>返回音频创作主页</Button>
            </Empty>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10, maxWidth: 820, margin: '0 auto' }}>
              {items.map((a) => (
                <div key={a.id} style={{ padding: 14, borderRadius: 12, background: 'var(--pg-surface)', border: '1px solid var(--pg-border)', display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                    <Space size={6} wrap>
                      <SoundOutlined />
                      <strong style={{ fontSize: 13 }}>{a.model_name || '音频作品'}</strong>
                      <Tag style={{ margin: 0, fontSize: 11 }}>{a.file_name || 'audio'}</Tag>
                    </Space>
                    <Button
                      size="small"
                      type="text"
                      danger
                      icon={<DeleteOutlined />}
                      onClick={async () => {
                        await pgApi.deleteAsset(a.id);
                        void refreshStorageStats();
                        await loadHistory();
                      }}
                    />
                  </div>
                  {a.prompt && <div style={{ fontSize: 12.5, opacity: 0.8 }}>{a.prompt}</div>}
                  {a.file_url && <audio src={a.file_url} controls style={{ width: '100%' }} />}
                </div>
              ))}
            </div>
          )}
        </div>
      ) : (
        <div className="pg26-studio-split">
          <aside className="pg26-studio-panel">
            <div className="pg26-studio-panel-body">
              <Segmented
                block
                value={subMode}
                onChange={(v) => setSubMode(v as any)}
                options={[
                  { label: '语音合成', value: 'tts' },
                  { label: '音频生成', value: 'generate' },
                ]}
              />

              <div>
                <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--pg-text-secondary)', marginBottom: 6 }}>音频模型</div>
                <Popover
                  open={modelPopOpen}
                  onOpenChange={setModelPopOpen}
                  trigger="click"
                  placement="rightTop"
                  arrow={false}
                  classNames={{ root: 'pg26-pop-reset' }}
                  content={
                    <ModelPickerCompactPanel
                      title="选择音频模型"
                      models={audioModels}
                      activeModel={activeModel}
                      favoriteMids={favoriteModelMids}
                      onSelectModel={setModelMid}
                      onToggleFavorite={(mid) => void toggleFavoriteModel(mid)}
                      onClose={() => setModelPopOpen(false)}
                    />
                  }
                >
                  <button type="button" className="pg26-model-row-btn">
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                      <ProviderMark name={activeModel?.provider_name} modelId={activeModel?.model_id} size={20} />
                      <span style={{ fontSize: 13, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {activeModel?.name || '暂无可用音频模型'}
                      </span>
                    </span>
                    <RightOutlined style={{ fontSize: 10, opacity: 0.6 }} />
                  </button>
                </Popover>
              </div>

              {subMode === 'tts' && activeVoice && (
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: 10,
                    padding: '8px 10px',
                    borderRadius: 12,
                    background: 'var(--pg-surface)',
                    border: '1px solid var(--pg-border)',
                  }}
                >
                  <VoiceAvatar
                    name={activeVoice.name}
                    size={34}
                    playing={playingVoice === activeVoice.id}
                    onClick={() => auditionVoice(activeVoice)}
                  />
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div style={{ fontSize: 11, color: 'var(--pg-text-muted)' }}>当前音色</div>
                    <div style={{ fontSize: 13, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {activeVoice.name}
                    </div>
                  </div>
                </div>
              )}

              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, opacity: 0.7, marginBottom: 6 }}>
                  <span>{subMode === 'tts' ? '合成文稿' : '声音描述'}</span>
                  <span>{text.length} 字</span>
                </div>
                <textarea
                  className="pg26-textarea"
                  placeholder={subMode === 'tts' ? '输入要合成的文本内容...' : '描述想要的音效、音乐或环境声音...'}
                  value={text}
                  onChange={(e) => setText(e.target.value)}
                  style={{ border: '1px solid var(--pg-border-strong)', borderRadius: 10, padding: 10, minHeight: 110, background: 'var(--pg-surface)' }}
                />
              </div>

              {subMode === 'generate' && (
                <div>
                  <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>声音细节风格</div>
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                    {AUDIO_STYLES.map((st) => {
                      const active = styleTags.includes(st);
                      return (
                        <button
                          key={st}
                          className="pg26-chip"
                          style={active ? { borderColor: 'var(--pg-accent)', color: 'var(--pg-accent)' } : undefined}
                          onClick={() => setStyleTags((prev) => (active ? prev.filter((x) => x !== st) : [...prev, st]))}
                        >
                          {st}
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              <div style={{ display: 'flex', flexDirection: 'column', gap: 10, borderTop: '1px solid var(--pg-border)', paddingTop: 10 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                  <span style={{ fontSize: 12, fontWeight: 600, opacity: 0.75 }}>高级设置</span>
                  <Button size="small" type="link" onClick={handleSavePreset}>保存参数预设</Button>
                </div>
                {subMode === 'tts' && (
                  <div>
                    <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 12, opacity: 0.75 }}>
                      <span>语速</span>
                      <strong>{speed.toFixed(1)}x</strong>
                    </div>
                    <Slider min={0.5} max={2.0} step={0.1} value={speed} onChange={setSpeed} />
                  </div>
                )}
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
                  <span>输出格式</span>
                  <Radio.Group size="small" value={format} onChange={(e) => setFormat(e.target.value)} options={[{ label: 'MP3', value: 'mp3' }, { label: 'WAV', value: 'wav' }, { label: 'PCM', value: 'pcm' }]} optionType="button" />
                </div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
                  <span>采样率</span>
                  <Select size="small" value={sampleRate} onChange={setSampleRate} style={{ width: 110 }} options={[{ label: '24 kHz', value: 24000 }, { label: '48 kHz', value: 48000 }]} />
                </div>
                {subMode === 'generate' && (
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 12.5 }}>
                    <span>声道</span>
                    <Select size="small" value={channels} onChange={setChannels} style={{ width: 130 }} options={[{ label: '单声道 (1)', value: 1 }, { label: '立体声 (2)', value: 2 }]} />
                  </div>
                )}
              </div>
            </div>

            <div className="pg26-studio-panel-foot">
              <button
                className="pg26-submit-btn"
                style={{ width: '100%', height: 40 }}
                disabled={submitting || !activeModel || !text.trim()}
                onClick={() => void handleGenerate()}
              >
                <AudioOutlined /> {submitting ? '生成中...' : '生成音频'}
              </button>
            </div>
          </aside>

          {/* Right pane: Voice library & player */}
          <section className="pg26-studio-stage" style={{ padding: 18, overflowY: 'auto', gap: 16 }}>
            {lastError && (
              <div
                role="alert"
                style={{
                  padding: '10px 14px',
                  borderRadius: 10,
                  background: 'rgba(239, 68, 68, 0.12)',
                  border: '1px solid rgba(239, 68, 68, 0.35)',
                  color: 'var(--pg-danger)',
                  fontSize: 13,
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  gap: 10,
                }}
              >
                <span>{lastError}</span>
                <button
                  type="button"
                  onClick={() => setLastError('')}
                  style={{ border: 'none', background: 'transparent', color: 'inherit', cursor: 'pointer', fontSize: 16, lineHeight: 1 }}
                >
                  ×
                </button>
              </div>
            )}
            {latestAudioUrl && (
              <div style={{ padding: 14, borderRadius: 14, background: 'var(--pg-surface)', border: '1px solid var(--pg-border-strong)' }}>
                <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 8 }}>最新生成预览</div>
                <audio src={latestAudioUrl} controls style={{ width: '100%' }} />
              </div>
            )}

            {subMode === 'tts' && (
              <VoiceLibraryBrowser
                voices={VOICES}
                selectedVoiceId={voiceId}
                favoriteVoiceIds={favVoices}
                playingVoiceId={playingVoice}
                onSelectVoice={setVoiceId}
                onToggleFavorite={toggleFavVoice}
                onAudition={auditionVoice}
              />
            )}
          </section>
        </div>
      )}
    </div>
  );
};

export default AudiosView;
