import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { App, Button, Input, Modal, Radio, Slider, Space } from 'antd';
import officialVoicesRaw from '../../components/scheme/data/doubaoTts2Voices.json';
import {
  CheckOutlined,
  CloseOutlined,
  CopyOutlined,
  LockOutlined,
  MinusOutlined,
  PauseOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  StarFilled,
  StarOutlined,
  HeartFilled,
  HeartOutlined,
  CaretRightOutlined,
} from '@ant-design/icons';
import { useThemeStore } from '../../../../store/theme';
import type { PlaygroundModel } from '../../components/scheme/types';

const PROVIDER_PALETTE: Array<{ test: RegExp; label: string; bg: string; fg: string }> = [
  { test: /doubao|seed|ark|bytedance|volc|artsdance/i, label: 'D', bg: 'linear-gradient(135deg, #2563eb, #06b6d4)', fg: '#fff' },
  { test: /openai|gpt|sora|dall/i, label: 'O', bg: 'linear-gradient(135deg, #10a37f, #047857)', fg: '#fff' },
  { test: /gemini|google|veo|imagen/i, label: 'G', bg: 'linear-gradient(135deg, #4f46e5, #0ea5e9)', fg: '#fff' },
  { test: /qwen|dashscope|wan|ali/i, label: 'Q', bg: 'linear-gradient(135deg, #7c3aed, #6366f1)', fg: '#fff' },
  { test: /deepseek/i, label: 'DS', bg: 'linear-gradient(135deg, #2563eb, #1d4ed8)', fg: '#fff' },
  { test: /kimi|moonshot/i, label: 'K', bg: 'linear-gradient(135deg, #0f172a, #475569)', fg: '#fff' },
  { test: /glm|zhipu|chatglm/i, label: 'Z', bg: 'linear-gradient(135deg, #0284c7, #2563eb)', fg: '#fff' },
  { test: /kling|kuaishou/i, label: 'KL', bg: 'linear-gradient(135deg, #16a34a, #0ea5e9)', fg: '#fff' },
  { test: /midjourney|mj/i, label: 'MJ', bg: 'linear-gradient(135deg, #334155, #0f172a)', fg: '#fff' },
  { test: /claude|anthropic/i, label: 'C', bg: 'linear-gradient(135deg, #d97706, #b45309)', fg: '#fff' },
  { test: /minimax|hailuo/i, label: 'M', bg: 'linear-gradient(135deg, #e11d48, #f97316)', fg: '#fff' },
];

export const ProviderMark: React.FC<{ name?: string; modelId?: string; size?: number }> = ({
  name = '',
  modelId = '',
  size = 20,
}) => {
  const hay = `${name} ${modelId}`;
  const found = PROVIDER_PALETTE.find((p) => p.test.test(hay));
  const label = found?.label || (name || modelId || 'M').slice(0, 1).toUpperCase();
  const bg = found?.bg || 'linear-gradient(135deg, #3b82f6, #6366f1)';
  return (
    <span
      style={{
        width: size,
        height: size,
        borderRadius: Math.max(5, Math.round(size * 0.28)),
        background: bg,
        color: '#fff',
        fontSize: label.length > 1 ? Math.max(8, Math.round(size * 0.42)) : Math.max(10, Math.round(size * 0.52)),
        fontWeight: 700,
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        flexShrink: 0,
        letterSpacing: '-0.02em',
      }}
      aria-hidden="true"
    >
      {label}
    </span>
  );
};

export const AspectRatioIcon: React.FC<{ ratio: string; size?: number }> = ({ ratio, size = 18 }) => {
  const r = String(ratio || '').toLowerCase();
  if (r === 'smart' || r === '智能') {
    return (
      <svg width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <rect x="3" y="4" width="14" height="12" rx="2.5" stroke="currentColor" strokeWidth="1.5" strokeDasharray="3 2" />
        <path d="M10 6.5L10.8 9.2L13.5 10L10.8 10.8L10 13.5L9.2 10.8L6.5 10L9.2 9.2L10 6.5Z" fill="currentColor" opacity="0.85" />
      </svg>
    );
  }
  if (r === 'adaptive' || r === '自适应') {
    return (
      <svg width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <rect x="3" y="4" width="14" height="12" rx="2.5" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.5 2.5" />
      </svg>
    );
  }
  const m = r.match(/^(\d+(?:\.\d+)?):(\d+(?:\.\d+)?)$/);
  if (!m) {
    return (
      <svg width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
        <rect x="4" y="4" width="12" height="12" rx="2" stroke="currentColor" strokeWidth="1.5" />
      </svg>
    );
  }
  const rw = Number(m[1]) || 1;
  const rh = Number(m[2]) || 1;
  const maxDim = 15;
  let w = maxDim;
  let h = maxDim;
  if (rw >= rh) {
    h = Math.max(6, Math.round((maxDim * rh) / rw));
  } else {
    w = Math.max(6, Math.round((maxDim * rw) / rh));
  }
  const x = (20 - w) / 2;
  const y = (20 - h) / 2;
  return (
    <svg width={size} height={size} viewBox="0 0 20 20" fill="none" aria-hidden="true">
      <rect x={x} y={y} width={w} height={h} rx="2" stroke="currentColor" strokeWidth="1.5" />
    </svg>
  );
};

export const AspectRatioGrid: React.FC<{
  options: string[];
  value: string;
  onChange: (ratio: string) => void;
}> = ({ options, value, onChange }) => (
  <div className="pg26-ratio-grid">
    {options.map((opt) => {
      const label = opt === 'smart' ? '智能' : opt === 'adaptive' ? '自适应' : opt;
      return (
        <button
          key={opt}
          type="button"
          className={`pg26-ratio-card ${value === opt ? 'is-active' : ''}`}
          onClick={() => onChange(opt)}
        >
          <AspectRatioIcon ratio={opt} size={18} />
          <span>{label}</span>
        </button>
      );
    })}
  </div>
);

export interface AnchoredStudioPopoverProps {
  open: boolean;
  anchorRef: React.RefObject<HTMLElement | null>;
  align?: 'left' | 'center';
  preferredWidth: number;
  preferredHeight: number;
  onClose: () => void;
  children: React.ReactNode;
}

export const AnchoredStudioPopover: React.FC<AnchoredStudioPopoverProps> = ({
  open,
  anchorRef,
  align = 'left',
  preferredWidth,
  preferredHeight,
  onClose,
  children,
}) => {
  const popRef = useRef<HTMLDivElement>(null);
  const [coords, setCoords] = useState<{ left: number; bottom: number; width: number; maxHeight: number } | null>(null);

  useLayoutEffect(() => {
    if (!open) {
      setCoords(null);
      return;
    }
    const update = () => {
      const anchor = anchorRef.current;
      if (!anchor) return;
      const rect = anchor.getBoundingClientRect();
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const width = Math.min(preferredWidth, Math.max(280, vw - 24));
      const desiredLeft = align === 'center' ? rect.left + rect.width / 2 - width / 2 : rect.left;
      const left = Math.min(Math.max(12, desiredLeft), Math.max(12, vw - width - 12));
      const bottom = Math.max(12, vh - rect.top + 10);
      const maxHeight = Math.min(preferredHeight, Math.max(240, rect.top - 24));
      setCoords({ left, bottom, width, maxHeight });
    };
    update();
    window.addEventListener('resize', update, { passive: true });
    window.addEventListener('scroll', update, true);
    return () => {
      window.removeEventListener('resize', update);
      window.removeEventListener('scroll', update, true);
    };
  }, [open, anchorRef, align, preferredWidth, preferredHeight]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      if (popRef.current?.contains(target)) return;
      if (anchorRef.current?.contains(target)) return;
      if (target.closest('.ant-select-dropdown, .ant-dropdown, .ant-modal-root, .ant-picker-dropdown')) return;
      onClose();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open, anchorRef, onClose]);

  if (!open || !coords) return null;

  return createPortal(
    <div
      ref={popRef}
      className="pg26-msp-portal"
      style={{
        position: 'fixed',
        left: coords.left,
        bottom: coords.bottom,
        width: coords.width,
        maxHeight: coords.maxHeight,
        zIndex: 1050,
        display: 'flex',
        flexDirection: 'column',
      }}
    >
      {children}
    </div>,
    document.body,
  );
};

interface ModelSettingsPanelProps {
  title?: string;
  models: PlaygroundModel[];
  activeModel?: PlaygroundModel;
  favoriteMids: Set<string>;
  onSelectModel: (mid: string) => void;
  onToggleFavorite: (mid: string) => void;
  onClose?: () => void;
  onReset?: () => void;
  onSavePreset?: () => void;
  isLocked?: boolean;
  compactHeight?: number;
  renderParams: () => React.ReactNode;
}

export const ModelSettingsPanel: React.FC<ModelSettingsPanelProps> = ({
  title = '模型设置',
  models,
  activeModel,
  favoriteMids,
  onSelectModel,
  onToggleFavorite,
  onClose,
  onReset,
  onSavePreset,
  isLocked,
  compactHeight,
  renderParams,
}) => {
  const { themeMode } = useThemeStore();
  const { message } = App.useApp();
  const [tab, setTab] = useState<'all' | 'fav'>('all');
  const [search, setSearch] = useState('');

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return models.filter((m) => {
      if (tab === 'fav' && !favoriteMids.has(m.mid)) return false;
      if (q && !m.name.toLowerCase().includes(q) && !m.model_id.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [models, tab, search, favoriteMids]);

  return (
    <div
      className="pg26-theme-scope pg26-msp-panel"
      data-pg-theme={themeMode === 'light' ? 'light' : 'dark'}
      style={compactHeight ? { width: '100%', height: '100%', maxHeight: compactHeight } : undefined}
    >
      <div className="pg26-msp-header">
        <span>{title}</span>
        {onClose && (
          <button type="button" className="pg26-icon-btn-sm" onClick={onClose} aria-label="关闭">
            <CloseOutlined style={{ fontSize: 12 }} />
          </button>
        )}
      </div>

      <div className="pg26-msp-body">
        {/* Left Catalog */}
        <div className="pg26-msp-catalog">
          <div className="pg26-msp-tabs">
            <button type="button" className={`pg26-msp-tab ${tab === 'all' ? 'is-active' : ''}`} onClick={() => setTab('all')}>
              默认展示
            </button>
            <button type="button" className={`pg26-msp-tab ${tab === 'fav' ? 'is-active' : ''}`} onClick={() => setTab('fav')}>
              我的收藏
            </button>
          </div>
          <Input
            size="small"
            allowClear
            prefix={<SearchOutlined style={{ opacity: 0.5 }} />}
            placeholder="搜索体验模型..."
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            style={{ height: 34, borderRadius: 10 }}
          />
          <div className="pg26-msp-list">
            {filtered.length === 0 ? (
              <div style={{ textAlign: 'center', fontSize: 12.5, opacity: 0.55, padding: '24px 0' }}>
                {tab === 'fav' ? '暂无收藏模型' : '无匹配模型'}
              </div>
            ) : (
              filtered.map((m) => {
                const isAct = activeModel?.mid === m.mid;
                const isFav = favoriteMids.has(m.mid);
                const hasDiscount =
                  m.global_discount_enabled === 1 &&
                  typeof m.global_discount === 'number' &&
                  m.global_discount > 0 &&
                  m.global_discount < 1;
                return (
                  <div
                    key={m.mid}
                    className={`pg26-msp-row-wrap ${isAct ? 'is-active' : ''}`}
                  >
                    <div
                      className={`pg26-msp-row ${isAct ? 'is-active' : ''}`}
                      onClick={() => onSelectModel(m.mid)}
                    >
                      <ProviderMark name={m.provider_name} modelId={m.model_id} size={22} />
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div style={{ fontSize: 13.5, fontWeight: isAct ? 600 : 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                          {m.name}
                        </div>
                        {m.model_id !== m.name && (
                          <div style={{ fontSize: 11, color: 'var(--pg-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {m.model_id}
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        className="pg26-icon-btn-sm"
                        onClick={(e) => {
                          e.stopPropagation();
                          onToggleFavorite(m.mid);
                        }}
                        aria-label="收藏模型"
                      >
                        {isFav ? <StarFilled style={{ color: '#f59e0b', fontSize: 13 }} /> : <StarOutlined style={{ fontSize: 13 }} />}
                      </button>
                    </div>
                    {isAct && (
                      <div className="pg26-msp-confirm-bar">
                        <span className="pg26-msp-confirm-meta">
                          {hasDiscount ? `${(m.global_discount! * 10).toFixed(1)}折` : m.scheme_name || m.scheme_id}
                        </span>
                        {onClose && (
                          <button
                            type="button"
                            className="pg26-msp-confirm-btn"
                            onClick={(e) => {
                              e.stopPropagation();
                              onClose();
                            }}
                          >
                            确认
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                );
              })
            )}
          </div>
        </div>

        {/* Right Model Attributes */}
        <div className="pg26-msp-detail">
          {activeModel ? (
            <>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, paddingBottom: 10, borderBottom: '1px solid var(--pg-border)' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                  <ProviderMark name={activeModel.provider_name} modelId={activeModel.model_id} size={22} />
                  <strong style={{ fontSize: 13.5, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>
                    {activeModel.model_id}
                  </strong>
                  <button
                    type="button"
                    className="pg26-icon-btn-sm"
                    title="复制模型 ID"
                    onClick={() => {
                      void navigator.clipboard?.writeText(activeModel.model_id);
                      message.success('已复制模型 ID');
                    }}
                  >
                    <CopyOutlined style={{ fontSize: 12 }} />
                  </button>
                </div>
                <Space size={4}>
                  <button
                    type="button"
                    className="pg26-icon-btn-sm"
                    title={favoriteMids.has(activeModel.mid) ? '取消收藏' : '收藏模型'}
                    onClick={() => onToggleFavorite(activeModel.mid)}
                  >
                    {favoriteMids.has(activeModel.mid) ? <StarFilled style={{ color: '#f59e0b' }} /> : <StarOutlined />}
                  </button>
                  {onSavePreset && (
                    <button
                      type="button"
                      className="pg26-icon-btn-sm"
                      title={isLocked ? '已锁定参数预设（点击更新）' : '保存并锁定参数预设'}
                      style={isLocked ? { color: 'var(--pg-accent)', background: 'var(--pg-accent-soft)' } : undefined}
                      onClick={onSavePreset}
                    >
                      <LockOutlined style={{ fontSize: 12 }} />
                    </button>
                  )}
                  {onReset && (
                    <button type="button" className="pg26-chip" style={{ height: 26, fontSize: 11.5, padding: '0 8px' }} onClick={onReset}>
                      <ReloadOutlined style={{ fontSize: 10 }} /> 重置
                    </button>
                  )}
                </Space>
              </div>
              {renderParams()}
            </>
          ) : (
            <div style={{ opacity: 0.6, fontSize: 13, padding: 24, textAlign: 'center' }}>暂无可用模型</div>
          )}
        </div>
      </div>
    </div>
  );
};

export const ModelPickerCompactPanel: React.FC<{
  title?: string;
  models: PlaygroundModel[];
  activeModel?: PlaygroundModel;
  favoriteMids: Set<string>;
  onSelectModel: (mid: string) => void;
  onToggleFavorite: (mid: string) => void;
  onClose?: () => void;
}> = ({ title = '选择模型', models, activeModel, favoriteMids, onSelectModel, onToggleFavorite, onClose }) => {
  const { themeMode } = useThemeStore();
  const [tab, setTab] = useState<'all' | 'fav'>('all');
  const [search, setSearch] = useState('');

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return models.filter((m) => {
      if (tab === 'fav' && !favoriteMids.has(m.mid)) return false;
      if (q && !m.name.toLowerCase().includes(q) && !m.model_id.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [models, tab, search, favoriteMids]);

  return (
    <div className="pg26-theme-scope pg26-msp-compact" data-pg-theme={themeMode === 'light' ? 'light' : 'dark'}>
      <div className="pg26-msp-header">
        <span>{title}</span>
        {onClose && (
          <button type="button" className="pg26-icon-btn-sm" onClick={onClose} aria-label="关闭">
            <CloseOutlined style={{ fontSize: 12 }} />
          </button>
        )}
      </div>
      <div style={{ padding: 12, display: 'flex', flexDirection: 'column', gap: 10, minHeight: 0, flex: 1, overflow: 'hidden' }}>
        <div className="pg26-msp-tabs">
          <button type="button" className={`pg26-msp-tab ${tab === 'all' ? 'is-active' : ''}`} onClick={() => setTab('all')}>
            默认展示
          </button>
          <button type="button" className={`pg26-msp-tab ${tab === 'fav' ? 'is-active' : ''}`} onClick={() => setTab('fav')}>
            我的收藏
          </button>
        </div>
        <Input
          size="small"
          allowClear
          prefix={<SearchOutlined style={{ opacity: 0.5 }} />}
          placeholder="搜索模型..."
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          style={{ height: 34, borderRadius: 10 }}
        />
        <div className="pg26-msp-list" style={{ maxHeight: 310 }}>
          {filtered.length === 0 ? (
            <div style={{ textAlign: 'center', fontSize: 12.5, opacity: 0.55, padding: '20px 0' }}>
              {tab === 'fav' ? '暂无收藏模型' : '无匹配模型'}
            </div>
          ) : (
            filtered.map((m) => {
              const isAct = activeModel?.mid === m.mid;
              const isFav = favoriteMids.has(m.mid);
              return (
                <div
                  key={m.mid}
                  className={`pg26-msp-row ${isAct ? 'is-active' : ''}`}
                  onClick={() => {
                    onSelectModel(m.mid);
                    onClose?.();
                  }}
                >
                  <ProviderMark name={m.provider_name} modelId={m.model_id} size={22} />
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <div style={{ fontSize: 13.5, fontWeight: isAct ? 600 : 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {m.name}
                    </div>
                  </div>
                  {isAct && <CheckOutlined style={{ color: 'var(--pg-accent)', fontSize: 12 }} />}
                  <button
                    type="button"
                    className="pg26-icon-btn-sm"
                    onClick={(e) => {
                      e.stopPropagation();
                      onToggleFavorite(m.mid);
                    }}
                  >
                    {isFav ? <StarFilled style={{ color: '#f59e0b', fontSize: 13 }} /> : <StarOutlined style={{ fontSize: 13 }} />}
                  </button>
                </div>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
};

export const ModelAttributesPanel: React.FC<{
  title?: string;
  model?: PlaygroundModel;
  isFavorite?: boolean;
  isLocked?: boolean;
  compactHeight?: number;
  onToggleFavorite?: () => void;
  onReset?: () => void;
  onSavePreset?: () => void;
  onClose?: () => void;
  children: React.ReactNode;
}> = ({ title = '模型属性', model, isFavorite, isLocked, compactHeight, onToggleFavorite, onReset, onSavePreset, onClose, children }) => {
  const { themeMode } = useThemeStore();
  const { message } = App.useApp();
  return (
    <div
      className="pg26-theme-scope pg26-attr-panel"
      data-pg-theme={themeMode === 'light' ? 'light' : 'dark'}
      style={compactHeight ? { width: '100%', height: '100%', maxHeight: compactHeight } : undefined}
    >
      <div className="pg26-msp-header">
        <span>{title}</span>
        {onClose && (
          <button type="button" className="pg26-icon-btn-sm" onClick={onClose} aria-label="关闭">
            <CloseOutlined style={{ fontSize: 12 }} />
          </button>
        )}
      </div>
      <div className="pg26-attr-body">
        {model && (
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, paddingBottom: 10, borderBottom: '1px solid var(--pg-border)' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
              <ProviderMark name={model.provider_name} modelId={model.model_id} size={20} />
              <strong style={{ fontSize: 13, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>
                {model.model_id}
              </strong>
              <button
                type="button"
                className="pg26-icon-btn-sm"
                onClick={() => {
                  void navigator.clipboard?.writeText(model.model_id);
                  message.success('已复制模型 ID');
                }}
              >
                <CopyOutlined style={{ fontSize: 11 }} />
              </button>
            </div>
            <Space size={4}>
              {onToggleFavorite && (
                <button type="button" className="pg26-icon-btn-sm" onClick={onToggleFavorite}>
                  {isFavorite ? <StarFilled style={{ color: '#f59e0b' }} /> : <StarOutlined />}
                </button>
              )}
              {onSavePreset && (
                <button
                  type="button"
                  className="pg26-icon-btn-sm"
                  title={isLocked ? '已锁定参数预设（点击更新）' : '保存并锁定参数预设'}
                  style={isLocked ? { color: 'var(--pg-accent)', background: 'var(--pg-accent-soft)' } : undefined}
                  onClick={onSavePreset}
                >
                  <LockOutlined style={{ fontSize: 12 }} />
                </button>
              )}
              {onReset && (
                <button type="button" className="pg26-chip" style={{ height: 26, fontSize: 11.5, padding: '0 8px' }} onClick={onReset}>
                  <ReloadOutlined style={{ fontSize: 10 }} /> 重置
                </button>
              )}
            </Space>
          </div>
        )}
        {children}
      </div>
    </div>
  );
};

export const QuickChoicePopover: React.FC<{
  options: Array<{ value: string; label: string; ratioIcon?: boolean }>;
  value: string;
  onChange: (val: string) => void;
  onClose?: () => void;
  width?: number;
}> = ({ options, value, onChange, onClose, width = 228 }) => {
  const { themeMode } = useThemeStore();
  return (
    <div className="pg26-theme-scope pg26-qbar-pop" style={{ width }} data-pg-theme={themeMode === 'light' ? 'light' : 'dark'}>
      {options.map((opt) => {
        const active = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            className={`pg26-qbar-option ${active ? 'is-active' : ''}`}
            onClick={() => {
              onChange(opt.value);
              onClose?.();
            }}
          >
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
              {opt.ratioIcon && <AspectRatioIcon ratio={opt.value} size={16} />}
              <span>{opt.label}</span>
            </span>
            {active && <CheckOutlined style={{ fontSize: 11, color: 'var(--pg-accent)' }} />}
          </button>
        );
      })}
    </div>
  );
};

export const QuickSliderPopover: React.FC<{
  title: string;
  min: number;
  max: number;
  step?: number;
  unit?: string;
  value: number;
  onChange: (val: number) => void;
}> = ({ title, min, max, step = 1, unit = 's', value, onChange }) => {
  const { themeMode } = useThemeStore();
  return (
    <div className="pg26-theme-scope pg26-slider-pop" data-pg-theme={themeMode === 'light' ? 'light' : 'dark'}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
        <span style={{ fontSize: 12.5, fontWeight: 600 }}>{title}</span>
        <span style={{ fontSize: 12, fontWeight: 600, padding: '2px 8px', borderRadius: 8, background: 'var(--pg-surface)', fontVariantNumeric: 'tabular-nums' }}>
          {value} {unit}
        </span>
      </div>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <button type="button" className="pg26-icon-btn-sm" onClick={() => onChange(Math.max(min, value - step))}>
          <MinusOutlined style={{ fontSize: 11 }} />
        </button>
        <div style={{ flex: 1 }}>
          <Slider min={min} max={max} step={step} value={value} onChange={onChange} tooltip={{ open: false }} />
        </div>
        <button type="button" className="pg26-icon-btn-sm" onClick={() => onChange(Math.min(max, value + step))}>
          <PlusOutlined style={{ fontSize: 11 }} />
        </button>
      </div>
      <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 11, color: 'var(--pg-text-muted)', marginTop: 4 }}>
        <span>{min}{unit}</span>
        <span>{max}{unit}</span>
      </div>
    </div>
  );
};

export interface StudioVoiceItem {
  id: string;
  name: string;
  category?: string;
  gender?: string;
  sample_url?: string;
  tags?: string[];
}

export const DOUBAO_TTS_VOICES: StudioVoiceItem[] = (() => {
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

export const QWEN_TTS_VOICES: StudioVoiceItem[] = [
  { id: 'qwen_longanhuan_3_1', name: '龙安欢 3.1', category: '通用', gender: '女声', tags: ['亲切', '自然'] },
  { id: 'qwen_zhiyue_3_1', name: '知悦 3.1', category: '配音', gender: '女声', tags: ['温柔', '叙事'] },
  { id: 'qwen_qingyang_3_1', name: '清扬 3.1', category: '通用', gender: '男声', tags: ['播报', '清晰'] },
  { id: 'qwen_wenrun_3_1', name: '温润男声 3.1', category: '有声', gender: '男声', tags: ['沉稳', '电台'] },
  { id: 'qwen_chuxia_3_1', name: '初夏 3.1', category: '角色', gender: '女声', tags: ['活力', '青春'] },
  { id: 'qwen_xinyue_3_1', name: '心悦 3.1', category: '客服', gender: '女声', tags: ['专业', '礼貌'] },
  { id: 'qwen_mochen_3_1', name: '墨尘 3.1', category: '角色', gender: '男声', tags: ['故事', '低沉'] },
  { id: 'qwen_lingxi_3_1', name: '灵溪 3.1', category: '教育', gender: '女声', tags: ['舒缓', '讲解'] },
];

export function getVoicesForCatalog(catalog?: string): StudioVoiceItem[] {
  if (String(catalog || '').toLowerCase().includes('qwen')) {
    return QWEN_TTS_VOICES;
  }
  return DOUBAO_TTS_VOICES;
}

const AVATAR_GRADIENTS = [
  'linear-gradient(135deg, #3b82f6, #06b6d4)',
  'linear-gradient(135deg, #8b5cf6, #ec4899)',
  'linear-gradient(135deg, #10b981, #0ea5e9)',
  'linear-gradient(135deg, #f59e0b, #ef4444)',
  'linear-gradient(135deg, #6366f1, #3b82f6)',
];

export const VoiceAvatar: React.FC<{ name: string; index?: number; playing?: boolean; size?: number; onClick?: (e: React.MouseEvent) => void }> = ({
  name,
  index = 0,
  playing,
  size = 38,
  onClick,
}) => {
  const style: React.CSSProperties = {
    width: size,
    height: size,
    fontSize: size <= 20 ? 10 : 14,
    background: AVATAR_GRADIENTS[index % AVATAR_GRADIENTS.length],
  };
  const content = playing ? <PauseOutlined style={{ fontSize: 14 }} /> : (name || 'V').slice(0, 1);
  if (!onClick) {
    return (
      <span className="pg26-voice-avatar" style={{ ...style, cursor: 'inherit' }} aria-hidden="true">
        {content}
      </span>
    );
  }
  return (
    <button
      type="button"
      onClick={onClick}
      className="pg26-voice-avatar"
      style={style}
      title={playing ? '暂停试听' : '试听音色'}
    >
      {content}
    </button>
  );
};

export const VoiceLibraryBrowser: React.FC<{
  voices: StudioVoiceItem[];
  selectedVoiceId: string;
  favoriteVoiceIds: Set<string>;
  playingVoiceId: string | null;
  onSelectVoice: (voiceId: string) => void;
  onToggleFavorite: (voiceId: string) => void;
  onAudition: (voice: StudioVoiceItem) => void;
  maxItems?: number;
}> = ({
  voices,
  selectedVoiceId,
  favoriteVoiceIds,
  playingVoiceId,
  onSelectVoice,
  onToggleFavorite,
  onAudition,
  maxItems = 80,
}) => {
  const [query, setQuery] = useState('');
  const [cat, setCat] = useState('全部');
  const [gender, setGender] = useState('不限');

  const categories = useMemo(() => {
    const set = new Set<string>(['全部', '已收藏']);
    for (const v of voices) {
      if (v.category) set.add(v.category);
    }
    return Array.from(set);
  }, [voices]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return voices
      .filter((v) => {
        if (cat === '已收藏' && !favoriteVoiceIds.has(v.id)) return false;
        if (cat !== '全部' && cat !== '已收藏' && v.category !== cat) return false;
        if (gender === '女声' && !/female|女/i.test(v.gender || v.id)) return false;
        if (gender === '男声' && /female|女/i.test(v.gender || v.id)) return false;
        if (q) {
          const hay = `${v.name} ${v.category || ''} ${v.id} ${(v.tags || []).join(' ')}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .slice(0, maxItems);
  }, [voices, cat, gender, query, favoriteVoiceIds, maxItems]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, justifyContent: 'space-between', alignItems: 'center' }}>
        <div>
          <strong style={{ fontSize: 15 }}>音色库（{filtered.length}）</strong>
          <div style={{ fontSize: 12, color: 'var(--pg-text-muted)', marginTop: 2 }}>
            点击音色头像试听样例，点击卡片即可选用
          </div>
        </div>
        <Space size={8} wrap>
          <Input
            allowClear
            size="small"
            prefix={<SearchOutlined style={{ opacity: 0.5 }} />}
            placeholder="搜索音色名称或 ID..."
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            style={{ width: 210, height: 32, borderRadius: 10 }}
          />
          <Radio.Group
            size="small"
            value={gender}
            onChange={(e) => setGender(e.target.value)}
            options={['不限', '女声', '男声']}
            optionType="button"
          />
        </Space>
      </div>

      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
        {categories.map((c) => (
          <button
            key={c}
            type="button"
            className={`pg26-chip ${cat === c ? 'is-active' : ''}`}
            style={{ height: 28, fontSize: 12 }}
            onClick={() => setCat(c)}
          >
            {c}
          </button>
        ))}
      </div>

      <div className="pg26-voice-grid">
        {filtered.map((v, idx) => {
          const isAct = selectedVoiceId === v.id;
          const isFav = favoriteVoiceIds.has(v.id);
          return (
            <div
              key={v.id}
              className={`pg26-voice-card ${isAct ? 'is-active' : ''}`}
              onClick={() => onSelectVoice(v.id)}
            >
              <VoiceAvatar
                name={v.name}
                index={idx}
                playing={playingVoiceId === v.id}
                onClick={(e) => {
                  e.stopPropagation();
                  onAudition(v);
                }}
              />
              <div style={{ flex: 1, minWidth: 0 }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
                  <span style={{ fontSize: 13, fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {v.name}
                  </span>
                  {isAct && <CheckOutlined style={{ fontSize: 11, color: 'var(--pg-accent)', flexShrink: 0 }} />}
                </div>
                <div style={{ fontSize: 11.5, color: 'var(--pg-text-muted)', marginTop: 1 }}>
                  {v.category || '通用'}
                  {v.gender ? ` · ${v.gender}` : ''}
                </div>
              </div>
              <button
                type="button"
                className="pg26-icon-btn-sm"
                onClick={(e) => {
                  e.stopPropagation();
                  onToggleFavorite(v.id);
                }}
                aria-label="收藏音色"
              >
                {isFav ? <HeartFilled style={{ color: '#ef4444', fontSize: 13 }} /> : <HeartOutlined style={{ fontSize: 13 }} />}
              </button>
            </div>
          );
        })}
      </div>
    </div>
  );
};

export const VoiceLibraryModal: React.FC<{
  open: boolean;
  onClose: () => void;
  voices: StudioVoiceItem[];
  selectedVoiceId: string;
  favoriteVoiceIds: Set<string>;
  playingVoiceId: string | null;
  allowClear?: boolean;
  onSelectVoice: (voiceId: string) => void;
  onToggleFavorite: (voiceId: string) => void;
  onAudition: (voice: StudioVoiceItem) => void;
}> = ({ open, onClose, allowClear, ...rest }) => (
  <Modal
    open={open}
    onCancel={onClose}
    title={
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', paddingRight: 28 }}>
        <span>音色库</span>
        {allowClear && (
          <Button
            size="small"
            type={!rest.selectedVoiceId ? 'primary' : 'default'}
            onClick={() => {
              rest.onSelectVoice('');
              onClose();
            }}
          >
            不指定音色
          </Button>
        )}
      </div>
    }
    width={720}
    footer={null}
  >
    <div style={{ maxHeight: '64vh', overflowY: 'auto', paddingRight: 4 }}>
      <VoiceLibraryBrowser
        {...rest}
        onSelectVoice={(id) => {
          rest.onSelectVoice(id);
          onClose();
        }}
      />
    </div>
  </Modal>
);

export { CaretRightOutlined };
