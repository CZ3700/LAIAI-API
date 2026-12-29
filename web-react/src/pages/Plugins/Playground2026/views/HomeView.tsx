import React, { useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { App, Dropdown, Tooltip } from 'antd';
import {
  ArrowUpOutlined,
  AudioOutlined,
  DownOutlined,
  PictureOutlined,
  PlusOutlined,
  ReloadOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import useAuthStore from '../../../../store/auth';
import { useThemeStore } from '../../../../store/theme';
import { usePlayground2026 } from '../context/Playground2026Context';
import ParticleHalo from '../components/ParticleHalo';
import AssetPickerModal from '../components/AssetPickerModal';
import { pgApi, translatePGError, type PGAsset } from '../services/pg2026Api';

type HomeModality = 'image' | 'video' | 'video_extend' | 'tts' | 'audio_gen';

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
  const { modelsByType, promptPresets, setHandoff, promptOptimizeEnabled, errorMappings } = usePlayground2026();

  const [modality, setModality] = useState<HomeModality>('image');
  const [prompt, setPrompt] = useState('');
  const [optimizing, setOptimizing] = useState(false);
  const [refs, setRefs] = useState<PGAsset[]>([]);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [presetOffset, setPresetOffset] = useState(0);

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

  const displayName = user?.nickname || user?.username || (user?.email ? user.email.split('@')[0] : '创作者');

  const activeModel = useMemo(() => {
    if (modality === 'image') return modelsByType('image')[0];
    if (modality === 'video' || modality === 'video_extend') return modelsByType('video')[0];
    return modelsByType('audio')[0];
  }, [modality, modelsByType]);

  const paramSummary = useMemo(() => {
    if (modality === 'image') return '智能 / 1.5K';
    if (modality === 'video') return '5s / 16:9 / 720p';
    if (modality === 'video_extend') return '5s / 自适应 / 720p';
    if (modality === 'tts') return 'MP3 · 音色: Vivi 2.0';
    return 'MP3 / 24 kHz';
  }, [modality]);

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

  const handleSubmit = () => {
    if (!prompt.trim() && refs.length === 0) return;
    if (modality === 'image') {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        referenceUrls: refs.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/images');
    } else if (modality === 'video' || modality === 'video_extend') {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        videoMode: modality === 'video_extend' ? 'extend' : refs.length > 0 ? 'image2video' : 'text2video',
        referenceUrls: refs.map((r) => r.file_url),
        autoSubmit: true,
      });
      navigate('/playground-2026/videos');
    } else {
      setHandoff({
        prompt,
        modelMid: activeModel?.mid,
        audioSubMode: modality === 'tts' ? 'tts' : 'generate',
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
          {getGreetingPrefix()} {displayName} 开始创作
        </h1>

        {/* Modality Pill Switcher */}
        <div className="pg26-pill-bar">
          <button className={`pg26-pill-btn ${modality === 'image' ? 'is-active' : ''}`} onClick={() => setModality('image')}>
            <PictureOutlined /> 图片
          </button>
          <button className={`pg26-pill-btn ${modality === 'video' ? 'is-active' : ''}`} onClick={() => setModality('video')}>
            <VideoCameraOutlined /> 视频
          </button>
          <button
            className={`pg26-pill-btn ${modality === 'video_extend' ? 'is-active' : ''}`}
            onClick={() => setModality('video_extend')}
            style={{ display: window.innerWidth <= 520 ? 'none' : undefined }}
          >
            视频延长
          </button>
          <button
            className={`pg26-pill-btn ${modality === 'tts' ? 'is-active' : ''}`}
            onClick={() => setModality('tts')}
            style={{ display: window.innerWidth <= 520 ? 'none' : undefined }}
          >
            <AudioOutlined /> 语音合成
          </button>
          <Dropdown
            menu={{
              items: [
                { key: 'audio_gen', label: '音频生成', onClick: () => setModality('audio_gen') },
                { key: 'video_extend', label: '视频延长', onClick: () => setModality('video_extend') },
                { key: 'tts', label: '语音合成', onClick: () => setModality('tts') },
                { key: 'chat', label: '多轮对话', onClick: () => navigate('/playground-2026/chats') },
              ],
            }}
          >
            <button className="pg26-pill-btn">
              更多 <DownOutlined style={{ fontSize: 10 }} />
            </button>
          </Dropdown>
        </div>

        {/* Floating Composer Card */}
        <div className="pg26-composer" style={{ width: '100%' }}>
          {refs.length > 0 && (
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginBottom: 8 }}>
              {refs.map((r) => (
                <div
                  key={r.id}
                  style={{
                    position: 'relative',
                    width: 48,
                    height: 48,
                    borderRadius: 8,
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
                    onClick={() => setRefs((prev) => prev.filter((x) => x.id !== r.id))}
                    style={{
                      position: 'absolute',
                      top: 2,
                      right: 2,
                      width: 16,
                      height: 16,
                      borderRadius: '50%',
                      border: 'none',
                      background: 'rgba(0,0,0,0.65)',
                      color: '#fff',
                      fontSize: 10,
                      cursor: 'pointer',
                      lineHeight: '16px',
                      padding: 0,
                    }}
                  >
                    ×
                  </button>
                </div>
              ))}
            </div>
          )}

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

          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, marginTop: 8 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
              <Tooltip title="添加参考素材">
                <button className="pg26-chip" style={{ width: 30, padding: 0, justifyContent: 'center' }} onClick={() => setPickerOpen(true)}>
                  <PlusOutlined />
                </button>
              </Tooltip>
              <button className="pg26-chip" onClick={() => navigate(modality === 'image' ? '/playground-2026/images' : modality.startsWith('video') ? '/playground-2026/videos' : '/playground-2026/audios')}>
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                  {activeModel?.name || '选择模型'}
                </span>
              </button>
              <span className="pg26-chip" style={{ opacity: 0.85, cursor: 'default' }}>
                {paramSummary}
              </span>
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
            </div>

            <button
              className="pg26-submit-btn"
              disabled={!prompt.trim() && refs.length === 0}
              onClick={handleSubmit}
            >
              <ArrowUpOutlined /> 生成
            </button>
          </div>
        </div>

        {/* Preset Prompt Chips */}
        {visiblePresets.length > 0 && (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, justifyContent: 'center', alignItems: 'center' }}>
            {visiblePresets.map((p) => (
              <button
                key={p.id}
                className="pg26-chip"
                onClick={() => setPrompt(p.prompt)}
              >
                {p.label}
              </button>
            ))}
            <button
              className="pg26-chip"
              style={{ opacity: 0.72 }}
              onClick={() => setPresetOffset((v) => v + 3)}
            >
              <ReloadOutlined style={{ fontSize: 11 }} /> 换一组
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
    </div>
  );
};

export default HomeView;
