import React, { useEffect, useMemo, useRef, useState } from 'react';
import ModelSelector from '../../components/ModelSelector';
import { EditorOptions, ReloadChoices, useRefreshOnReturn } from '../../components/Models/EditorOptions';
import { QueryGuard, isRequestAborted } from '../../utils/queryGuard';
import { Table, Button, Space, Tag, Modal, Form, Input, InputNumber, message, Popconfirm, Card, Typography, Select, Row, Col, Switch, Grid, Segmented, Tooltip, Divider, Alert, List, Checkbox, Spin, Radio, Popover } from 'antd';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import { listPagination, useListPager } from '../../components/ListPagination';
import { TableStickyHorizontalScroll } from '../../components/TableStickyHorizontalScroll';
import { PlusOutlined, EditOutlined, DeleteOutlined, CloseOutlined, UnorderedListOutlined, AppstoreOutlined, PlayCircleOutlined, SearchOutlined, ApartmentOutlined, CloudServerOutlined, CloudDownloadOutlined, SettingOutlined, ThunderboltOutlined, ReloadOutlined, ClearOutlined, StopOutlined, ExperimentOutlined, VideoCameraOutlined, CalculatorOutlined, CheckSquareOutlined, CheckCircleOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { activateWithKeyboard, matchesProviderName, useLocalizedErrors } from './channelLabels';
import './channelControls.css';
import { useNavigate, useLocation, useParams, useSearchParams, Navigate } from 'react-router-dom';
import { isAxiosError, type AxiosRequestConfig } from 'axios';
import request from '../../utils/request';
import {
  type ChannelCircuits, type CircuitMap, type ResetResult,
  circuitAction, circuitObservation, clearedCount, indexCircuits, openCircuits, resetBody,
} from './channelCircuits';
import { localizeClassificationName, localizeFeatureTag, toDisplayLocale } from '../../utils/language';
import { modelMatchesKeyword } from '../../utils/modelKeywordMatch';
import useSettingsStore from '../../store/settings';
import type { Channel, ChannelCategory, ChannelConfig, ServiceGroup } from '../../types';
import { useThemeStore } from '../../store/theme';
import ChannelCategoryManager from '../../components/Channels/ChannelCategoryManager';
import { ChannelBillingSimulator } from './components/ChannelBillingSimulator';
import { channelAnalysisPath, channelEditPath, channelListPath, channelNewPath } from './channelPaths';
import { AliasEditor, LimitFields, RuleEditor } from './components/ChannelRuntimeEditor';
import { limitPatch, readLimits, selectRules } from './channelRuntime';
import { selectedTargetIds, targetChanges, updateTargetStatus } from './targetSettings';

const { Title, Text } = Typography;
const { Option } = Select;
const { useBreakpoint } = Grid;

const isFilled = (v: unknown) => !!v && String(v).trim().length > 0;
const COMFYUI_DISPATCH_DEFAULT = 'priority_weight';

function parseComfyuiServerIds(cfg: Record<string, any> | undefined): number[] {
  const raw = Array.isArray(cfg?.comfyui_server_ids) ? cfg!.comfyui_server_ids : [];
  const ids: number[] = [];
  for (const v of raw) {
    const id = Number(v);
    if (id > 0 && !ids.includes(id)) ids.push(id);
  }
  if (ids.length) return ids;
  const n = Number(cfg?.comfyui_server_id);
  return n > 0 ? [n] : [];
}

function formatMeltdownRemain(t: TFunction, sec: number): string {
  const n = Math.max(0, Math.floor(sec));
  const h = Math.floor(n / 3600);
  const m = Math.floor((n % 3600) / 60);
  const s = n % 60;
  if (h > 0) return t('ui_channels.hours_left', { hours: h, minutes: m, seconds: String(s).padStart(2, '0') });
  if (m > 0) return t('ui_channels.minutes_left', { minutes: m, seconds: String(s).padStart(2, '0') });
  return t('ui_channels.seconds_left', { seconds: s });
}

/** 已选条目对应的当前模型请求 ID；模型表还没对上时保持原 key */
function selectionModelId(models: any[], midOrId: string): string {
  const key = String(midOrId);
  const match = models.find(m => String(m?.mid) === key);
  const id = match?.model_id != null ? String(match.model_id).trim() : '';
  return id || key;
}

/**
 * 渠道映射在库里按 model_id 存。编辑态改挂到已选 mid 上，
 * 这样模型请求 ID 被改掉之后，输入框不会因为 key 对不上把刚填的值丢掉。
 * 渠道只绑定一个模型、且只剩一个已不存在的旧 key 时，把旧 key 回挂到这个 mid。
 */
function rekeyMappingToSelection<T>(
  stored: Record<string, T> | null | undefined,
  selected: string[],
  models: any[],
): Record<string, T> {
  const src = stored || {};
  const next: Record<string, T> = {};
  const consumed = new Set<string>();
  for (const raw of selected) {
    const mid = String(raw);
    const modelId = selectionModelId(models, mid);
    if (modelId !== mid && Object.prototype.hasOwnProperty.call(src, modelId) && !consumed.has(modelId)) {
      next[mid] = src[modelId];
      consumed.add(modelId);
      continue;
    }
    if (Object.prototype.hasOwnProperty.call(src, mid) && !consumed.has(mid)) {
      next[mid] = src[mid];
      consumed.add(mid);
    }
  }
  const live = new Set<string>();
  for (const m of models) {
    if (m?.mid) live.add(String(m.mid));
    if (m?.model_id) live.add(String(m.model_id));
  }
  const pending = selected.map(String).filter(mid => !Object.prototype.hasOwnProperty.call(next, mid));
  const dead = Object.keys(src).filter(k => !consumed.has(k) && !live.has(k));
  // 渠道只绑了一个模型时，旧请求 ID 只能属于它；多个模型时不猜测，避免把别名挂错
  if (selected.length === 1 && pending.length === 1 && dead.length === 1) {
    next[pending[0]] = src[dead[0]];
    consumed.add(dead[0]);
  }
  for (const [k, v] of Object.entries(src)) {
    if (!consumed.has(k) && !live.has(k) && !Object.prototype.hasOwnProperty.call(next, k)) next[k] = v;
  }
  return next;
}

/** 保存时把已选 mid 写回当前 model_id；对不上的旧 key 原样保留 */
function rekeyMappingToModelId<T>(
  bySelection: Record<string, T>,
  models: any[],
  selected: string[],
): Record<string, T> {
  const selectedSet = new Set(selected.map(String));
  const next: Record<string, T> = {};
  for (const [key, value] of Object.entries(bySelection)) {
    const outKey = selectedSet.has(key) ? selectionModelId(models, key) : key;
    if (!Object.prototype.hasOwnProperty.call(next, outKey)) next[outKey] = value;
  }
  return next;
}

function dropRecordKeys<T>(prev: Record<string, T>, drop: Set<string>): Record<string, T> {
  let changed = false;
  const next = { ...prev };
  for (const k of Object.keys(next)) {
    if (drop.has(k)) {
      delete next[k];
      changed = true;
    }
  }
  return changed ? next : prev;
}

function channelBoundModels(record: Channel): string[] {
  if (!Array.isArray(record.models)) return [];
  return record.models.filter((m) => !!m && String(m).trim());
}

/** 按模型名称 / 模型 ID / MID / 别名 / GMID 找出「选择模型」里绑定了它的渠道分组 */
function locateChannelIdsByModel(
  query: string,
  listed: any[],
  unlisted: any[],
  channels: Channel[],
): Set<number> | null {
  const q = query.trim().toLowerCase();
  if (!q) return null;

  const catalog = new Map<string, { name: string; modelId: string; mid: string; alias: string; originalId: string }>();
  const put = (m: any) => {
    const mid = String(m?.mid || '').trim();
    const modelId = String(m?.model_id || '').trim();
    const key = mid || modelId;
    if (!key || catalog.has(key)) return;
    catalog.set(key, {
      name: String(m?.name || modelId || mid),
      modelId,
      mid,
      alias: String(m?.model_id_alias || '').trim(),
      originalId: String(m?.original_id || '').trim(),
    });
  };
  for (const m of listed) put(m);
  for (const m of unlisted) put(m);

  const hit = (name: string, modelId: string, mid: string, alias: string, originalId: string) =>
    modelMatchesKeyword({ name, model_id: modelId, mid, model_id_alias: alias, original_id: originalId }, query);

  const byKey = new Map<string, Channel[]>();
  for (const c of channels) {
    for (const k of channelBoundModels(c)) {
      const list = byKey.get(k);
      if (list) list.push(c);
      else byKey.set(k, [c]);
    }
  }

  const channelIds = new Set<number>();
  const consumed = new Set<string>();

  for (const model of catalog.values()) {
    if (!hit(model.name, model.modelId, model.mid, model.alias, model.originalId)) continue;
    for (const k of [model.mid, model.modelId]) {
      if (!k) continue;
      consumed.add(k);
      for (const c of byKey.get(k) || []) channelIds.add(c.id);
    }
  }

  for (const [k, chs] of byKey) {
    if (consumed.has(k) || !k.toLowerCase().includes(q)) continue;
    for (const c of chs) channelIds.add(c.id);
  }

  return channelIds;
}

const Channels: React.FC = () => {
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { t, i18n } = useTranslation();
  const displayLocale = toDisplayLocale(i18n.language);
  const observedAt = (row?: ChannelCircuits) => circuitObservation(t, row, displayLocale);
  const formatChannelTime = (raw?: string | null) => {
    if (!raw) return '-';
    const date = new Date(raw);
    return Number.isNaN(date.getTime()) ? raw : date.toLocaleString(displayLocale, {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
    });
  };
  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || 'admin';
  const [channels, setChannels] = useState<Channel[]>([]);
  const [viewMode, setViewMode] = useState<'list' | 'card'>(() => {
    return (localStorage.getItem('channels_view_mode') as 'list' | 'card') || 'card';
  });
  const { page: currentPage, pageSize, setPage: setCurrentPage, setPageSize, onChange: onPageChange } = useListPager(
    (localStorage.getItem('channels_view_mode') as 'list' | 'card') === 'list' ? 20 : 24
  );
  const [availableModels, setAvailableModels] = useState<any[]>([]);
  const [unlistedModels, setUnlistedModels] = useState<any[]>([]);
  const [availableUserLevels, setAvailableUserLevels] = useState<any[]>([]);
  const [presets, setPresets] = useState<any[]>([]);
  const [presetsLoading, setPresetsLoading] = useState(false);
  const presetQuery = useRef(new QueryGuard());
  const [activePlugins, setActivePlugins] = useState<Record<string, boolean>>({});
  const [loading, setLoading] = useState(true);
  const [editingChannel, setEditingChannel] = useState<Channel | null>(null);
  const [form] = Form.useForm();
  const navigate = useNavigate();
  const location = useLocation();
  const { id: routeParamId } = useParams<{ id?: string }>();
  const [searchParams] = useSearchParams();
  const normalizedPath = location.pathname.replace(/\/$/, '');
  const isNewRoute = /\/channels\/new$/.test(normalizedPath);
  const isEditRoute = /\/channels\/edit\/[^/]+$/.test(normalizedPath);
  const routeEditId = isEditRoute ? routeParamId : undefined;
  const isEditorOpen = isNewRoute || isEditRoute;
  useLocalizedErrors(form, t, isEditorOpen);
  const editQueryId = searchParams.get('edit');

  const handleCloseModal = () => {
    if (location.state && (location.state as { from?: string }).from === 'model-display') {
      navigate(`/${adminPath}/channels/model-display`);
    } else {
      navigate(channelListPath(adminPath));
    }
  };
  const [showMapping, setShowMapping] = useState(false);
  const [modelMappingState, setModelMappingState] = useState<Record<string, string>>({});
  // 高可用渠道组：编辑态按已选 mid 存 { mid: { sub_channel_id: alias } }，保存时写成 model_id
  const [haModelMappingState, setHaModelMappingState] = useState<Record<string, Record<string, string>>>({});
  const [submitting, setSubmitting] = useState(false);
  const screens = useBreakpoint();
  const [isExcludeMode, setIsExcludeMode] = useState(false);
  const panelTitles = {
    models: t('channels.select_models'),
    presets: t('channels.select_upstream_channel'),
    mapping: t('channels.mapping_title'),
    protocol: t('channels.policy_overrides'),
    levels: t('tokens.routing_group'),
  };
  type ChannelPanel = keyof typeof panelTitles;
  const [activeRightPanel, setActiveRightPanel] = useState<ChannelPanel>('models');
  const mobileEditor = !(screens.md ?? window.innerWidth >= 768);
  const [panelOpen, setPanelOpen] = useState(false);
  const [upstreamRequired, setUpstreamRequired] = useState(false);
  const upstreamTrigger = useRef<HTMLButtonElement>(null);
  function openPanel(panel: ChannelPanel) {
    setActiveRightPanel(panel);
    setPanelOpen(mobileEditor);
    if (panel === 'presets') setUpstreamRequired(false);
  }
  useEffect(() => {
    setPanelOpen(false);
    setUpstreamRequired(false);
  }, [location.pathname]);
  const [presetSearchText, setPresetSearchText] = useState('');
  /** 选择上游渠道 / 高可用绑定物理上游：全部 | 激活 | 禁用 */
  const [upstreamStatusFilter, setUpstreamStatusFilter] = useState<'all' | 1 | 0>('all');
  const [upstreamTab, setUpstreamTab] = useState<'preset' | 'volcengine_enhance' | 'comfyui'>('preset');
  const [volcengineEnhanceKeys, setVolcengineEnhanceKeys] = useState<any[]>([]);
  const [comfyuiServers, setComfyuiServers] = useState<any[]>([]);
  const [comfyuiDispatchRules, setComfyuiDispatchRules] = useState<any[]>([]);
  /** 模型选择的桥接状态，同步 form store 与 ModelSelector 双向数据 */
  const [channelModelMids, setChannelModelMids] = useState<string[]>([]);
  const [selectedSubChannelAids, setSelectedSubChannelAids] = useState<number[]>([]);
  const [meltdownMap, setMeltdownMap] = useState<CircuitMap>({});
  const circuitRead = useRef(0);
  const [meltdownLoading, setMeltdownLoading] = useState<Record<number, boolean>>({});
  const [subMeltLoading, setSubMeltLoading] = useState<Record<string, boolean>>({});

  // 计费全链路模拟仿真状态
  const [simulatingChannel, setSimulatingChannel] = useState<Channel | null>(null);

  // 从上游探测模型并导入模型库
  const [probeModalOpen, setProbeModalOpen] = useState(false);
  const [probingModels, setProbingModels] = useState(false);
  const [importingProbedModels, setImportingProbedModels] = useState(false);
  const [probedModels, setProbedModels] = useState<any[]>([]);
  const [probeSourceInfo, setProbeSourceInfo] = useState<{ baseUrl?: string; source?: string }>({});
  const [selectedProbedIds, setSelectedProbedIds] = useState<string[]>([]);
  const [probeFilterStatus, setProbeFilterStatus] = useState<'all' | 'new' | 'exists'>('all');
  const [probeKeyword, setProbeKeyword] = useState('');
  const [probeCustomUrl, setProbeCustomUrl] = useState('');
  const [probeCustomKey, setProbeCustomKey] = useState('');
  const [modelSelectorRefreshKey, setModelSelectorRefreshKey] = useState(0);
  const [forwardRules, setForwardRules] = useState<any[]>([]);
  const categorizedRules = useMemo(() => selectRules(forwardRules, rule => {
    const category = localizeClassificationName({ name: rule.category || rule.rule_type }, i18n.language, t);
    return `${rule.name} (${rule.eid})${category ? ' · ' + category : ''}`;
  }), [forwardRules, i18n.language, t]);
  const [billingRules, setBillingRules] = useState<any[]>([]);
  const billingChoices = useMemo(() => selectRules(billingRules, rule =>
    rule.pid ? `${rule.name} (${rule.pid})` : rule.name), [billingRules]);
  const [modelForwardRulesState, setModelForwardRulesState] = useState<Record<string, number>>({});
  const [modelBillingRulesState, setModelBillingRulesState] = useState<Record<string, number>>({});
  const [probedOverrides, setProbedOverrides] = useState<Record<string, { forward_rule_id?: number; target_model_id?: string }>>({});
  const [groupModalOpen, setGroupModalOpen] = useState(false);
  const [groupSaving, setGroupSaving] = useState(false);
  const [editingGroupName, setEditingGroupName] = useState<string | null>(null);
  const [groupForm] = Form.useForm();
  useLocalizedErrors(groupForm, t, groupModalOpen);

  // 快速编辑上游渠道在当前渠道分组下的优先级、权重
  const [quickEditModalOpen, setQuickEditModalOpen] = useState(false);
  const [quickEditTarget, setQuickEditTarget] = useState<any>(null);
  const [quickEditForm] = Form.useForm();
  useLocalizedErrors(quickEditForm, t, quickEditModalOpen);

  const getEffectiveUpstreamSchedule = (preset: any, cfgObj: Record<string, any> = configObj) => {
    const defaultRate = Number(preset?.rate ?? 1.0);
    const defaultPriority = Number(preset?.priority ?? 0);
    const defaultWeight = Number(preset?.weight ?? 1);
    const defaultStatus = (preset?.status ?? 1) === 1 ? 1 : 0;
    const rawOv = cfgObj?.upstream_overrides?.[String(preset?.id)];
    const customPriority = typeof rawOv?.priority === 'number' ? rawOv.priority : undefined;
    const customWeight = typeof rawOv?.weight === 'number' ? rawOv.weight : undefined;
    const customStatus = rawOv?.status === 0 ? 0 : undefined;
    const customRpmLimit =
      typeof rawOv?.rpm_limit === 'number' && rawOv.rpm_limit > 0
        ? Math.round(rawOv.rpm_limit)
        : undefined;
    const hasCustom =
      customPriority !== undefined ||
      customWeight !== undefined ||
      customStatus !== undefined ||
      customRpmLimit !== undefined;
    return {
      rate: defaultRate,
      priority: customPriority ?? defaultPriority,
      weight: customWeight ?? defaultWeight,
      rpmLimit: customRpmLimit ?? 0,
      status: defaultStatus === 0 ? 0 : (customStatus ?? 1),
      isGroupEnabled: customStatus !== 0,
      defaultRate,
      defaultPriority,
      defaultWeight,
      defaultStatus,
      customPriority,
      customWeight,
      customStatus,
      customRpmLimit,
      hasCustom,
    };
  };

  const renderUpstreamScheduleTags = (
    preset: any,
    size: 'xs' | 'sm' = 'sm',
    onlyRate = false,
  ) => {
    const sched = getEffectiveUpstreamSchedule(preset, configObj);
    const defaultTagStyle: React.CSSProperties = {
      margin: 0, padding: 0, fontSize: size === 'xs' ? 11 : 12, lineHeight: 1.5,
      fontVariantNumeric: 'tabular-nums', background: 'transparent',
      color: 'var(--text-secondary)', border: 0,
    };
    const rateTag = (
      <Tooltip title={t('ui_channels.global_multiplier', { rate: sched.rate })}>
        <Tag style={defaultTagStyle}>
          {t('ui_channels.rate_prefix')} {sched.rate}x
        </Tag>
      </Tooltip>
    );
    if (onlyRate) return rateTag;

    const customTagStyle: React.CSSProperties = {
      ...defaultTagStyle,
      color: 'var(--ui-accent)',
      fontWeight: 600,
    };

    return (
      <>
        {rateTag}
        <Tooltip
          title={
            sched.customPriority !== undefined
              ? t('ui_channels.group_priority', { value: sched.priority, base: sched.defaultPriority })
              : t('ui_channels.inherited_priority', { value: sched.defaultPriority })
          }
        >
          <Tag style={sched.customPriority !== undefined ? customTagStyle : defaultTagStyle}>
            {t('ui_channels.priority_prefix')} {sched.priority}
          </Tag>
        </Tooltip>
        <Tooltip
          title={
            sched.customWeight !== undefined
              ? t('ui_channels.group_weight', { value: sched.weight, base: sched.defaultWeight })
              : t('ui_channels.inherited_weight', { value: sched.defaultWeight })
          }
        >
          <Tag style={sched.customWeight !== undefined ? customTagStyle : defaultTagStyle}>
            {t('ui_channels.weight_prefix')} {sched.weight}
          </Tag>
        </Tooltip>
        {sched.rpmLimit > 0 && (
          <Tooltip title={t('ui_channels.rpm_tooltip', { limit: sched.rpmLimit })}>
            <Tag style={customTagStyle}>
              RPM: {sched.rpmLimit}{t('ui_channels.per_minute')}
            </Tag>
          </Tooltip>
        )}
      </>
    );
  };

  const handleQuickEditPreset = (target: any) => {
    if (!target || target.id === -99) return;
    const sched = getEffectiveUpstreamSchedule(target, configObj);
    setQuickEditTarget(target);
    quickEditForm.setFieldsValue({
      rate: sched.rate,
      priority: sched.priority,
      weight: sched.weight,
      rpm_limit: sched.rpmLimit,
    });
    setQuickEditModalOpen(true);
  };

  const applyQuickEditSchedule = (newPriority: number, newWeight: number, newRpmLimit = 0) => {
    if (!quickEditTarget?.id) return;
    const id = String(quickEditTarget.id);
    setConfigObj(prev => {
      const overrides = { ...prev.upstream_overrides };
      const entry: Record<string, number> = {};
      if (newPriority !== Number(quickEditTarget.priority ?? 0)) entry.priority = newPriority;
      if (newWeight !== Number(quickEditTarget.weight ?? 1)) entry.weight = newWeight;
      if (newRpmLimit > 0) entry.rpm_limit = newRpmLimit;
      if (overrides[id]?.status === 0) entry.status = 0;
      if (Object.keys(entry).length) overrides[id] = entry;
      else delete overrides[id];
      return { ...prev, upstream_overrides: overrides };
    });
    setQuickEditModalOpen(false);
    setQuickEditTarget(null);
  };

  const handleSaveQuickEdit = async () => {
    try {
      const values = await quickEditForm.validateFields();
      if (!quickEditTarget?.id) return;
      const newPriority = Math.round(Number(values.priority ?? 0));
      const newWeight = Math.max(1, Math.round(Number(values.weight ?? 1)));
      const newRpmLimit = Math.max(0, Math.round(Number(values.rpm_limit ?? 0)));
      applyQuickEditSchedule(newPriority, newWeight, newRpmLimit);
    } catch (err: any) {
      if (err?.errorFields) return;
    }
  };

  const handleResetQuickEdit = () => {
    if (!quickEditTarget?.id) return;
    const defaultRate = Number(quickEditTarget.rate ?? 1.0);
    const defaultPriority = Number(quickEditTarget.priority ?? 0);
    const defaultWeight = Number(quickEditTarget.weight ?? 1);
    quickEditForm.setFieldsValue({
      rate: defaultRate,
      priority: defaultPriority,
      weight: defaultWeight,
      rpm_limit: 0,
    });
    applyQuickEditSchedule(defaultPriority, defaultWeight, 0);
  };

  // useRef to hold reliable copies of models/levels/category outside AntD form store
  // (form store gets corrupted when model_mapping Form.Items are registered)
  const modelsRef = useRef<string[]>([]);
  const levelsRef = useRef<string[]>([]);
  const categoryIdRef = useRef<number | null>(null);
  const hydratedEditIdRef = useRef<string | null>(null);
  const newFormReadyRef = useRef(false);
  const saveIntentRef = useRef<'stay' | 'exit'>('exit');
  const keepEditorIdRef = useRef<string | null>(null);

  const [statusFilter, setStatusFilter] = useState<number | 'all'>('all');
  const [categoryFilter, setCategoryFilter] = useState<number | 'all' | 'unclassified'>('all');
  const [typeFilter, setTypeFilter] = useState<'all' | 'default' | 'volcengine' | 'ha' | 'comfyui'>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [modelLocateQuery, setModelLocateQuery] = useState('');
  const [configObj, setConfigObj] = useState<Record<string, any>>({});
  const limitsRef = useRef<HTMLDivElement>(null);
  const [categories, setCategories] = useState<ChannelCategory[]>([]);
  const [isCategoryManagerVisible, setIsCategoryManagerVisible] = useState(false);
  const [boundEditor, setBoundEditor] = useState<{ id: number; keys: string[]; checked: string[] } | null>(null);
  const [boundSaving, setBoundSaving] = useState(false);

  // 清除媒体封装凭证关联（取消选择时复用）
  const clearVolcengineEnhance = () => {
    setUpstreamTab('preset');
    form.setFieldsValue({ provider_type: 'custom' });
    setConfigObj(prev => {
      const { volcengine_enhance_credential_id, ...rest } = prev;
      return rest;
    });
  };

  const clearComfyui = () => {
    setUpstreamTab('preset');
    form.setFieldsValue({ provider_type: 'custom' });
    setConfigObj(prev => {
      const { comfyui_workflow_id, comfyui_server_id, comfyui_server_ids, comfyui_dispatch, ...rest } = prev;
      return rest;
    });
  };

  const getChannelTypeKey = (c: Channel): 'default' | 'volcengine' | 'ha' | 'comfyui' => {
    if (c.provider_type === 'high_availability_group') return 'ha';
    if (c.provider_type === 'volcengine') return 'volcengine';
    if (c.provider_type === 'comfyui') return 'comfyui';
    return 'default';
  };

  const modelLocateIds = useMemo(
    () => locateChannelIdsByModel(modelLocateQuery, availableModels, unlistedModels, channels),
    [modelLocateQuery, availableModels, unlistedModels, channels],
  );

  const isChannelActive = (c: Channel) => Number(c.status ?? 1) === 1;

  const statusScopedChannels = useMemo(
    () =>
      statusFilter === 'all'
        ? channels
        : channels.filter((c) => (statusFilter === 1 ? isChannelActive(c) : !isChannelActive(c))),
    [channels, statusFilter],
  );

  const categoryScopedChannels = useMemo(() => {
    if (categoryFilter === 'all') return statusScopedChannels;
    if (categoryFilter === 'unclassified') {
      return statusScopedChannels.filter((c) => !c.category_id || Number(c.category_id) === 0);
    }
    return statusScopedChannels.filter((c) => Number(c.category_id) === Number(categoryFilter));
  }, [statusScopedChannels, categoryFilter]);

  const filteredChannels = channels.filter(c => {
    if (modelLocateIds && !modelLocateIds.has(c.id)) return false;

    let matchStatus = true;
    if (statusFilter !== 'all') {
      matchStatus = statusFilter === 1 ? isChannelActive(c) : !isChannelActive(c);
    }
    
    let matchSearch = true;
    if (searchQuery) {
      const q = searchQuery.toLowerCase();
      matchSearch = !!((c.name && c.name.toLowerCase().includes(q)) || 
                    (c.group_aid && c.group_aid.toLowerCase().includes(q)));
    }

    let matchCategory = true;
    if (categoryFilter !== 'all') {
      if (categoryFilter === 'unclassified') {
        matchCategory = !c.category_id || Number(c.category_id) === 0;
      } else {
        matchCategory = Number(c.category_id) === Number(categoryFilter);
      }
    }

    let matchType = true;
    if (typeFilter !== 'all') {
      matchType = getChannelTypeKey(c) === typeFilter;
    }

    return matchStatus && matchSearch && matchCategory && matchType;
  });

  // ===== 当前页渠道列表（全选时仅全选当前页） =====
  const currentPageChannels = useMemo(() => {
    const startIndex = (currentPage - 1) * pageSize;
    return filteredChannels.slice(startIndex, startIndex + pageSize);
  }, [filteredChannels, currentPage, pageSize]);

  useEffect(() => {
    setCurrentPage(1);
  }, [searchQuery, modelLocateQuery, statusFilter, categoryFilter, typeFilter]);

  useEffect(() => {
    const maxPage = Math.ceil(filteredChannels.length / pageSize);
    if (maxPage > 0 && currentPage > maxPage) {
      setCurrentPage(maxPage);
    }
  }, [filteredChannels.length, pageSize, currentPage]);

  const fetchChannels = async () => {
    setLoading(true);
    try {
      const resp = await (request.get('/channels') as unknown as Promise<{ data: Channel[] }>);
      setChannels(resp.data || []);
    } catch (e) {
      console.error(e);
    } finally {
      setLoading(false);
    }
  };

  const fetchModels = async () => {
    try {
      const resp = await (request.get('/models') as unknown as Promise<{ data: any[] }>);
      setAvailableModels(resp.data || []);
    } catch (e) {
      console.error(e);
    }
  };

  const fetchUnlistedModels = async () => {
    try {
      const resp = await (request.get('/models', { params: { source: 'library' } }) as unknown as Promise<{ data: any[] }>);
      const rows = Array.isArray(resp?.data) ? resp.data : [];
      setUnlistedModels(rows.filter((m) => m.library_kind === 'unlisted'));
    } catch (e) {
      console.error(e);
    }
  };

  const fetchUserLevels = async () => {
    try {
      const resp = await (request.get('/groups') as unknown as Promise<{ data?: ServiceGroup[] }>);
      const list = Array.isArray(resp?.data) ? resp.data : [];
      if (list.length > 0) {
        setAvailableUserLevels(
          list.map((g, idx) => ({
            id: g.name,
            ulid_num: idx + 1,
            name: g.display_name || g.name,
            group_key: g.name,
            description: g.description || '',
            is_public: g.is_public,
            status: g.status,
            discount: Number(g.ratio_num ?? g.ratio ?? 1),
            ratio: g.ratio,
            sort_order: g.sort_order ?? 0,
            is_default: g.is_default ? 1 : 0,
          })),
        );
        return;
      }
    } catch { /* fallback to /user_levels */ }
    try {
      const resp = await (request.get('/user_levels') as unknown as Promise<{ data: any[] }>);
      setAvailableUserLevels(resp.data || []);
    } catch (e) {
      console.error(e);
    }
  };

  const fetchForwardRules = async () => {
    try {
      const resp = await (request.get('/forward-rules') as unknown as Promise<any>);
      const list = Array.isArray(resp) ? resp : (Array.isArray(resp?.data) ? resp.data : (Array.isArray(resp?.rules) ? resp.rules : []));
      setForwardRules(list);
    } catch {
      setForwardRules([]);
    }
  };

  const fetchBillingRules = async () => {
    try {
      const resp = await (request.get('/billing-rules') as unknown as Promise<any>);
      const list = Array.isArray(resp) ? resp : (Array.isArray(resp?.data) ? resp.data : (Array.isArray(resp?.rules) ? resp.rules : []));
      setBillingRules(list);
    } catch {
      setBillingRules([]);
    }
  };

  const fetchPresets = async () => {
    const signal = presetQuery.current.begin();
    setPresetsLoading(true);
    try {
      const resp = await (request.get('/channel-configs', { signal }) as unknown as Promise<{ data: any[] }>);
      if (signal.aborted) return;
      const data = resp.data || [];
      const haPreset = {
        id: -99,
        name: '高可用虚拟渠道组',
        provider_type: 'high_availability_group',
        yid: 'HA',
        rate: 1.0,
      };
      setPresets([haPreset, ...data]);
    } catch (e) {
      if (!isRequestAborted(e)) console.error(e);
    } finally {
      if (!signal.aborted) setPresetsLoading(false);
    }
  };
  const refreshPresetsOnReturn = useRefreshOnReturn(isEditorOpen, fetchPresets);

  const fetchCategories = async () => {
    try {
      const resp = await (request.get('/channel-categories') as any);
      setCategories(Array.isArray(resp) ? resp : []);
    } catch (e) {
      console.error(e);
    }
  };

  const resolveCategoryName = (categoryId?: number | null) => {
    if (!categoryId) return null;
    const cat = categories.find(c => c.id === categoryId);
    return cat?.name || null;
  };

  const activeCategories = categories.filter(c => !!c.is_active);

  const resolveUserLevelMeta = (rawKey: string) => {
    const idStr = String(rawKey ?? '').trim();
    const lv = availableUserLevels.find(
      (l: any) =>
        String(l.group_key || '') === idStr ||
        String(l.id) === idStr ||
        String(l.ulid_num ?? l.id) === idStr ||
        String(l.ulid_num ?? l.id).padStart(4, '0') === idStr ||
        l.name === idStr,
    );
    const isNumeric = /^\d+$/.test(idStr);
    if (!lv) {
      const ulid = isNumeric ? idStr.padStart(4, '0') : idStr;
      const baseLabel = isNumeric ? `ULID:${ulid}` : idStr;
      return {
        level: null as any,
        exists: false,
        isDisabled: false,
        hasLevelDisc: false,
        ulid,
        isNumeric,
        name: isNumeric ? `ULID: ${ulid}` : idStr,
        tagText: t('ui_channels.removed', { name: baseLabel }),
        statusTag: t('ui_channels.deleted'),
        discountText: '',
      };
    }
    const ulid = String(lv.ulid_num ?? lv.id).padStart(4, '0');
    const v = lv.discount_type ?? 0;
    const mask = v >= 16 ? (v & 15) : (v === 1 ? 6 : v === 2 ? 3 : 15);
    const hasLevelDisc = (mask & 1) !== 0;
    const isDisabled = lv.status === 0 || lv.is_active === 0 || lv.enabled === false;
    const statusTag = isDisabled ? (t('common.disabled')) : (!hasLevelDisc ? (t('ui_channels.multiplier_off')) : null);
    return {
      level: lv,
      exists: true,
      isDisabled,
      hasLevelDisc,
      ulid,
      isNumeric: /^\d+$/.test(String(lv.ulid_num ?? lv.id)),
      name: lv.name,
      tagText: isDisabled ? t('ui_channels.disabled_name', { name: lv.name }) : lv.name,
      statusTag,
      discountText: `${lv.discount}x`,
    };
  };

  const normalizeLevelIds = (rawIds: string[], levelsList: any[] = availableUserLevels) => {
    if (!Array.isArray(rawIds) || rawIds.length === 0) return [];
    const out: string[] = [];
    for (const val of rawIds) {
      const key = String(val ?? '').trim();
      if (!key) continue;
      const match = levelsList.find(
        (l: any) =>
          String(l.group_key || '') === key ||
          String(l.id) === key ||
          String(l.ulid_num ?? l.id) === key ||
          String(l.ulid_num ?? l.id).padStart(4, '0') === key ||
          l.name === key,
      );
      const resolved = match ? String(match.group_key || match.id) : key;
      if (!out.includes(resolved)) out.push(resolved);
    }
    return out;
  };

  const unlistedByKey = useMemo(() => {
    const map = new Map<string, any>();
    for (const m of unlistedModels) {
      if (m.mid) map.set(String(m.mid), m);
      if (m.model_id && !map.has(String(m.model_id))) map.set(String(m.model_id), m);
    }
    return map;
  }, [unlistedModels]);

  const modelByKey = useMemo(() => {
    const map = new Map<string, { modelId: string; mid: string; isActive: boolean; listed: boolean }>();
    for (const m of availableModels) {
      const info = {
        modelId: m.model_id || m.name || m.mid,
        mid: m.mid || '',
        isActive: m.is_active !== 0 && m.is_active !== false,
        listed: true,
      };
      if (m.mid) map.set(String(m.mid), info);
      if (m.model_id) map.set(String(m.model_id), info);
    }
    return map;
  }, [availableModels]);

  const editorChoices = useMemo(() => {
    const byMid = new Map(availableModels.map(item => [String(item.mid), item]));
    return channelModelMids.map(key => {
      const item = byMid.get(key) || unlistedByKey.get(key);
      const model = String(item?.model_id || key);
      return { key, model, name: String(item?.name || model) };
    });
  }, [availableModels, channelModelMids, unlistedByKey]);
  const resolveBoundModel = (key: string) => {
    const hit = modelByKey.get(key);
    if (hit) return hit;
    return { modelId: key, mid: key, isActive: false, listed: false };
  };

  const confirmBoundModels = async () => {
    if (!boundEditor) return;
    const channel = channels.find((c) => c.id === boundEditor.id);
    if (!channel) {
      setBoundEditor(null);
      return;
    }
    const original = channelBoundModels(channel);
    const remove = new Set(boundEditor.checked);
    const next = original.filter((k) => !remove.has(k));
    if (remove.size === 0 || next.length === original.length) {
      setBoundEditor(null);
      return;
    }
    setBoundSaving(true);
    try {
      const saved: any = await request.put(`/channels/${boundEditor.id}`, { models: next });
      const updated = (saved?.data || saved) as Channel | undefined;
      setChannels((prev) =>
        prev.map((c) =>
          c.id === boundEditor.id
            ? { ...c, ...(updated?.id ? updated : {}), models: next }
            : c,
        ),
      );
      message.success(t('ui_channels.models_unlinked', { total: remove.size }));
      setBoundEditor(null);
    } catch (e) {
      console.error(e);
    } finally {
      setBoundSaving(false);
    }
  };

  const toggleBoundCheck = (channelId: number, key: string) => {
    setBoundEditor((prev) => {
      if (!prev || prev.id !== channelId) return prev;
      const on = prev.checked.includes(key);
      return { ...prev, checked: on ? prev.checked.filter((k) => k !== key) : [...prev.checked, key] };
    });
  };

  const renderBoundModels = (record: Channel, compact = false) => {
    const savedKeys = channelBoundModels(record);
    const count = savedKeys.length;
    const tagStyle: React.CSSProperties = compact
      ? { margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, cursor: count ? 'pointer' : 'default' }
      : { margin: 0, padding: '0 6px', fontSize: 11, height: 20, lineHeight: '18px', borderRadius: 4, cursor: count ? 'pointer' : 'default' };
    if (count === 0) {
      if (compact) return null;
      return <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_channels.unbound')}</Text>;
    }
    const editing = boundEditor?.id === record.id;
    const listKeys = editing ? boundEditor.keys : savedKeys;
    const checkedKeys = editing ? boundEditor.checked : [];
    const checkedCount = checkedKeys.length;
    return (
      <Popover
        open={editing}
        onOpenChange={(open) => {
          if (boundSaving) return;
          if (open) setBoundEditor({ id: record.id, keys: [...savedKeys], checked: [] });
          else setBoundEditor(null);
        }}
        title={
          <div style={{ fontSize: 12, fontWeight: 600 }}>
            {t('ui_channels.bound_models')} ({listKeys.length})
          </div>
        }
        content={
          <div
            style={{ width: 'min(340px, calc(100vw - 56px))' }}
            onClick={(e) => e.stopPropagation()}
          >
            <div style={{ maxHeight: 220, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 4 }}>
              {listKeys.map((key) => {
                const item = resolveBoundModel(key);
                const midText = item.mid && item.mid !== item.modelId ? item.mid : '';
                const checked = checkedKeys.includes(key);
                return (
                  <div
                    key={key}
                    onClick={() => toggleBoundCheck(record.id, key)}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 8,
                      padding: '3px 6px',
                      borderRadius: 4,
                      cursor: 'pointer',
                      background: checked
                        ? (isLight ? 'rgba(255,77,79,0.06)' : 'rgba(255,77,79,0.12)')
                        : (isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)'),
                      border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.08)',
                    }}
                  >
                    <Checkbox
                      aria-label={item.modelId}
                      checked={checked}
                      disabled={boundSaving}
                      onClick={(e) => e.stopPropagation()}
                      onChange={() => toggleBoundCheck(record.id, key)}
                    />
                    <span
                      style={{
                        flex: 1,
                        minWidth: 0,
                        fontSize: 12,
                        lineHeight: '18px',
                        overflow: 'hidden',
                        textOverflow: 'ellipsis',
                        whiteSpace: 'nowrap',
                        color: item.listed && item.isActive ? undefined : 'var(--text-secondary, #8c8c8c)',
                      }}
                      title={midText ? `${item.modelId}  ${midText}` : item.modelId}
                    >
                      {item.modelId}
                      {midText ? (
                        <span style={{ marginLeft: 8, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', fontSize: 11, opacity: 0.65 }}>
                          {midText}
                        </span>
                      ) : null}
                    </span>
                    {!item.listed ? (
                      <Tag style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '14px', height: 16, borderRadius: 2, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>
                        {t('models.unlisted_tag')}
                      </Tag>
                    ) : !item.isActive ? (
                      <Tag style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '14px', height: 16, borderRadius: 2, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>
                        {t('common.disabled')}
                      </Tag>
                    ) : null}
                  </div>
                );
              })}
            </div>
            <div style={{ display: 'flex', justifyContent: 'flex-end', alignItems: 'center', gap: 8, marginTop: 8, paddingTop: 8, borderTop: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.08)' }}>
              <Button
                size="small"
                disabled={boundSaving}
                onClick={() => setBoundEditor(null)}
              >
                {t('common.cancel')}
              </Button>
              <Button
                type="primary"
                danger
                size="small"
                icon={<DeleteOutlined />}
                loading={boundSaving}
                disabled={!checkedCount || boundSaving}
                onClick={() => { void confirmBoundModels(); }}
              >
                {t('common.delete')}{checkedCount > 0 ? ` ${checkedCount}` : ''}
              </Button>
            </div>
          </div>
        }
        placement="bottom"
        trigger="click"
      >
        <Tag role="button" tabIndex={0} onKeyDown={activateWithKeyboard} aria-expanded={editing} style={{
          ...tagStyle,
          background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)',
          color: isLight ? '#18181b' : '#f4f4f5',
          border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)',
          fontWeight: 500
        }}>
          {t('ui_channels.model_count', { total: count })}
        </Tag>
      </Popover>
    );
  };

  const fetchPluginsAndPools = async () => {
    try {
      const resp = await (request.get('/plugins') as unknown as Promise<{ plugins: any[] }>);
      const plugins = resp.plugins || [];
      const activeMap: Record<string, boolean> = {};
      let hasVolcengineEnhance = false;
      let hasComfyui = false;

      plugins.forEach(p => {
        if (p.is_enabled === 1) {
          activeMap[p.name] = true;
          if (p.name === 'volcengine_enhance') hasVolcengineEnhance = true;
          if (p.name === 'comfyui_bridge') hasComfyui = true;
        }
      });
      setActivePlugins(activeMap);

      if (hasVolcengineEnhance) {
        request.get('/plugins/volcengine_enhance/volcengine-enhance-config').then((r: any) => {
          if (r && r.keys) {
            setVolcengineEnhanceKeys(r.keys);
          }
        }).catch(() => {});
      }
      if (hasComfyui) {
        request.get('/plugins/comfyui_bridge/servers').then((r: any) => {
          setComfyuiServers(r?.servers || []);
        }).catch(() => {});
        request.get('/plugins/comfyui_bridge/dispatch-rules').then((r: any) => {
          setComfyuiDispatchRules(r?.rules || []);
        }).catch(() => {});
      }
    } catch (e) {
      console.error(e);
    }
  };


  // 一次读取包含共享预设的所有目标。迟到的旧读不能覆盖重置后的新版本。
  const refreshCircuits = async () => {
    const seq = ++circuitRead.current;
    try {
      const result = await request.get<unknown, { data: ChannelCircuits[] }>('/channels/meltdowns');
      if (seq === circuitRead.current) setMeltdownMap(indexCircuits(result.data));
    } catch {
      if (seq === circuitRead.current) setMeltdownMap({});
    }
  };

  const handleResetMeltdown = async (channelId: number) => {
    const row = meltdownMap[channelId];
    const targets = openCircuits(row);
    if (meltdownLoading[channelId]) return;
    setMeltdownLoading(prev => ({ ...prev, [channelId]: true }));
    let cleared = 0;
    try {
      // 未知或没有熔断时只刷新。重置只使用点击时的版本，冲突后不自动重试。
      if (!row || !targets.length) return;
      for (const state of targets) {
        const result = await request.post<unknown, ResetResult>(
          `/channels/${channelId}/meltdown/reset`, resetBody(row, state),
          { skipErrorHandler: true } as AxiosRequestConfig,
        );
        cleared += clearedCount(result, state.revision);
      }
      message.success(t('ui_channels.cleared', { total: cleared }));
    } catch (error) {
      const conflict = isAxiosError(error) && error.response?.status === 409;
      message.warning(t('ui_channels.partial_reset', { reason: conflict ? t('ui_channels.circuit_changed') : t('ui_channels.reset_unconfirmed'), total: cleared }));
    } finally {
      await refreshCircuits();
      setMeltdownLoading(prev => ({ ...prev, [channelId]: false }));
    }
  };

  const handleToggleSubChannelStatus = async (
    channelId: number,
    configId: number,
    enabled: boolean,
  ) => {

    const loadKey = `${channelId}-${configId}`;
    setSubMeltLoading((prev) => ({ ...prev, [loadKey]: true }));
    try {
      const targetChannel = channels.find(c => c.id === channelId);
      if (!targetChannel) return;
      const before = parseChannelConfig(targetChannel);
      const next = updateTargetStatus(before, configId, enabled);
      const saved: any = await request.put(`/channels/${channelId}`, {
        expected_sub_channels: selectedTargetIds(before),
        target_changes: targetChanges(before, next),
      });
      const updatedChannel = (saved?.data || saved) as Channel;
      if (updatedChannel?.id) {
        setChannels((prev) =>
          prev.map((c) => (c.id === updatedChannel.id ? { ...c, ...updatedChannel } : c)),
        );
      }
      message.success(
        enabled
          ? t('ui_channels.active_upstream')
          : t('ui_channels.inactive_upstream'),
      );
      await refreshCircuits();
    } catch {
      await fetchChannels();
      await refreshCircuits();
    } finally {
      setSubMeltLoading((prev) => ({ ...prev, [loadKey]: false }));
    }
  };

  const changeGroupMembers = (members: number[]) => {
    setSelectedSubChannelAids(members);
    setConfigObj(prev => ({ ...prev, sub_channels: members }));
  };

  const renderGroupMember = (target: ChannelConfig, selectable: boolean) => {
    const { id, name, yid, provider_type } = target;
    const selected = selectedSubChannelAids.includes(id);
    const grouped = getEffectiveUpstreamSchedule(target).isGroupEnabled;
    const available = (target.status ?? 1) === 1;
    const observed = editingChannel ? meltdownMap[editingChannel.id] : undefined;
    const circuit = observed?.sub_channels.find(item => item.config_id === id);
    const remaining = Number(circuit?.remaining_seconds ?? 0);
    const demoted = !circuit?.is_melted && circuit?.is_demoted;
    const toggleLabel = grouped ? t('ui_channels.disable_in_group') : t('ui_channels.enable_in_group');
    const remove = () => changeGroupMembers(selectedSubChannelAids.filter(value => value !== id));
    const identity = (
      <span className="group-upstream-name">
        <strong>{name}</strong>
        <span>
          {selectable && provider_type && localizeClassificationName({ name: provider_type }, i18n.language, t)}
          {yid && <code>YID {yid}</code>}
          {!available && <em>{t('common.disabled')}</em>}
          {selected && !grouped && <em>{t('ui_channels.group_off')}</em>}
          {selected && grouped && available && editingChannel && !circuit && <em>{t('ui_channels.circuit_unknown')}</em>}
          {selected && grouped && available && (circuit?.is_melted || demoted) && (
            <em title={observedAt(observed)}>
              {demoted ? t('ui_channels.demoted') : circuit?.probing ? t('ui_channels.probing')
                : remaining > 0 ? t('ui_channels.circuit_time', { time: formatMeltdownRemain(t, remaining) }) : t('ui_channels.awaiting_probe')}
            </em>
          )}
        </span>
      </span>
    );
    return (
      <div key={id} className="group-upstream" data-selected={selectable && selected}>
        {selectable ? (
          <Checkbox checked={selected} onChange={() => selected ? remove() : changeGroupMembers([...selectedSubChannelAids, id])}>
            {identity}
          </Checkbox>
        ) : identity}
        <div className="group-upstream-actions">
          {selected && available && (
            <Tooltip title={toggleLabel}>
              <Switch aria-label={toggleLabel + ' · ' + name} checked={grouped}
                onChange={enabled => setConfigObj(prev => updateTargetStatus(prev, id, enabled))} />
            </Tooltip>
          )}
          {selected && (
            <Button aria-label={t('ui_channels.configure_group') + ' · ' + name} type="text"
              icon={<EditOutlined />} onClick={() => handleQuickEditPreset(target)} />
          )}
          {!selectable && (
            <Button aria-label={t('common.remove') + ' · ' + name} type="text"
              icon={<CloseOutlined />} onClick={remove} />
          )}
        </div>
        <div className="group-upstream-stats">{renderUpstreamScheduleTags(target)}</div>
      </div>
    );
  };
  useEffect(() => {
    fetchChannels();
    fetchModels();
    fetchUnlistedModels();
    fetchUserLevels();
    fetchForwardRules();
    fetchBillingRules();
    fetchPresets();
    fetchCategories();
    fetchPluginsAndPools();
    return () => presetQuery.current.dispose();
  }, []);

  useEffect(() => {
    if (channels.some(c => c.provider_type === 'high_availability_group')) {
      void refreshCircuits();
    } else {
      setMeltdownMap({});
    }
    return () => { circuitRead.current++; };
  }, [channels]);

  // 编辑高可用组时，熔断倒计时每秒递减
  useEffect(() => {
    if (!editingChannel || editingChannel.provider_type !== 'high_availability_group') return;
    const channelId = editingChannel.id;
    const timer = setInterval(() => {
      setMeltdownMap(prev => {
        const cur = prev[channelId];
        if (!cur) return prev;
        const subs = cur.sub_channels;
        if (!subs.some(s => s.is_melted && s.remaining_seconds > 0)) return prev;
        return {
          ...prev,
          [channelId]: {
            ...cur,
            sub_channels: subs.map(s => {
              if (!s.is_melted || (s.remaining_seconds || 0) <= 0) return s;
              const remaining = Math.max(0, (s.remaining_seconds || 0) - 1);
              // 冷却结束后仍须由网关探测，不能按本机倒计时判定恢复。
              return { ...s, remaining_seconds: remaining, probing: remaining > 0 && s.probing };
            }),
          },
        };
      });
    }, 1000);
    return () => clearInterval(timer);
  }, [editingChannel?.id, editingChannel?.provider_type]);

  // 选中的渠道类型在当前状态/分类下已不存在时，回退到「全部」
  useEffect(() => {
    if (typeFilter === 'all') return;
    const stillExists = categoryScopedChannels.some((ch) => getChannelTypeKey(ch) === typeFilter);
    if (!stillExists) setTypeFilter('all');
  }, [categoryScopedChannels, typeFilter]);

  const initNewChannelForm = () => {
    setEditingChannel(null);
    form.resetFields();
    setConfigObj({});
    setSelectedSubChannelAids([]);
    setShowMapping(false);
    setModelMappingState({});
    setModelForwardRulesState({});
    setModelBillingRulesState({});
    setHaModelMappingState({});
    setIsExcludeMode(false);
    setChannelModelMids([]);
    setActiveRightPanel('models');
    setPresetSearchText('');
    setUpstreamStatusFilter('all');
    setUpstreamTab('preset');
    modelsRef.current = [];
    levelsRef.current = [];
    const stateCategoryId = (location.state as { categoryId?: number | null } | null)?.categoryId;
    const defaultCategoryId = typeof stateCategoryId === 'number'
      ? stateCategoryId
      : (typeof categoryFilter === 'number' ? categoryFilter : null);
    categoryIdRef.current = defaultCategoryId;

    setTimeout(() => {
      form.setFieldsValue({
        name: '',
        provider_type: 'custom',
        base_url: '',
        api_key: '',
        sort_order: 0,
        category_id: defaultCategoryId,
        priority: 0,
        status: 1,
        weight: 1,
        rate: 1.0,
        preset_id: null,
        default_forward_rule_id: 0,
        model_mapping: {},
        models: [],
        level_select: [],
      });
    }, 0);
  };

  const handleAdd = () => {
    navigate(channelNewPath(adminPath), {
      state: { categoryId: typeof categoryFilter === 'number' ? categoryFilter : null },
    });
  };

  useEffect(() => {
    if (!isNewRoute) {
      newFormReadyRef.current = false;
      return;
    }
    if (newFormReadyRef.current) return;
    newFormReadyRef.current = true;
    initNewChannelForm();
  }, [isNewRoute]);

  const hydrateChannelEditor = (record: Channel) => {
    setEditingChannel(record);
    const isHaRecord = record.provider_type === 'high_availability_group';
    if (isHaRecord) {
      void refreshCircuits();
    }
    let mapping: Record<string, string> = {};
    if (!isHaRecord) {
      try {
        mapping = typeof record.model_mapping === 'string' ? JSON.parse(record.model_mapping) : (record.model_mapping || {});
      } catch (e) {}
    }

    // models 兼容处理：新格式存 mid，旧格式存 model_id，需要统一转为 mid
    const rawModels = Array.isArray(record.models) ? record.models : [];
    const modelsForForm = rawModels.map((val: string) => {
      const key = String(val);
      if (availableModels.find(m => String(m.mid) === key)) return key;
      const match = availableModels.find(m => String(m.model_id) === key);
      return match ? String(match.mid) : key;
    });
    const mappingBySel = rekeyMappingToSelection(mapping, modelsForForm, availableModels);

    const rawLevelIds = (record.exclude_user_groups && record.exclude_user_groups.length > 0)
      ? record.exclude_user_groups
      : ((record.groups && record.groups.length > 0) ? record.groups : (record.user_groups || []));
    const levelIds = normalizeLevelIds(rawLevelIds, availableUserLevels);

    // Sync refs (reliable source of truth for save)
    modelsRef.current = modelsForForm;
    levelsRef.current = levelIds;
    categoryIdRef.current = record.category_id || null;
    setChannelModelMids(modelsForForm);
    setModelForwardRulesState(record.model_forward_rules || {});
    setModelBillingRulesState(record.model_billing_rules || {});
    form.setFieldsValue({ default_forward_rule_id: record.default_forward_rule_id || 0 });

    const hasMapping = !isHaRecord && Object.values(mapping).some(v => v && String(v).trim());
    setShowMapping(hasMapping);
    setModelMappingState(mappingBySel);
    setIsExcludeMode(!!record.exclude_user_groups && record.exclude_user_groups.length > 0);
    setActiveRightPanel('models');
    setPresetSearchText('');
    setUpstreamStatusFilter('all');
    if (record.preset_id) {
      setUpstreamTab('preset');
    } else if (record.provider_type === 'volcengine') {
      setUpstreamTab('volcengine_enhance');
    } else if (record.provider_type === 'comfyui') {
      setUpstreamTab('comfyui');
    } else {
      setUpstreamTab('preset');
    }


    const parsedConfig = parseChannelConfig(record);
    setConfigObj(parsedConfig);
    const subAidNums = selectedTargetIds(parsedConfig);
    setSelectedSubChannelAids(subAidNums);

    // 恢复高可用子渠道独立映射（必须在 parsedConfig 解析之后，仅保留当前仍绑定子渠道）
    const rawHaMapping: Record<string, Record<string, string>> = {};
    if (isHaRecord && parsedConfig?.ha_model_mapping && typeof parsedConfig.ha_model_mapping === 'object') {
      for (const [mKey, subMap] of Object.entries(parsedConfig.ha_model_mapping as Record<string, Record<string, string>>)) {
        const validSubs: Record<string, string> = {};
        for (const [sid, alias] of Object.entries(subMap || {})) {
          if (subAidNums.includes(Number(sid)) && isFilled(alias)) {
            validSubs[sid] = String(alias).trim();
          }
        }
        if (Object.keys(validSubs).length > 0) {
          rawHaMapping[mKey] = validSubs;
        }
      }
    }
    const haMapping = rekeyMappingToSelection<Record<string, string>>(
      rawHaMapping,
      modelsForForm,
      availableModels,
    );
    setHaModelMappingState(haMapping);
    // 恢复分辨率映射（读入时按当前模式规范化 key 与作用域，与后端命中规则一致），再按已选 mid 回挂
    if (isHaRecord) setShowMapping(Object.keys(haMapping).length > 0);

    const singlePreset =
      record.provider_type !== 'high_availability_group' && record.preset_id
        ? presets.find((p) => Number(p.id) === Number(record.preset_id))
        : null;
    const effSched = singlePreset ? getEffectiveUpstreamSchedule(singlePreset, parsedConfig) : null;

    setTimeout(() => {
      form.setFieldsValue({
        name: record.name,
        provider_type: record.provider_type || 'custom',
        limits: readLimits(parsedConfig),
        base_url: singlePreset?.base_url || record.base_url,
        api_key: (record as any).api_key || '',
        sort_order: record.sort_order || 0,
        category_id: record.category_id || null,
        priority: effSched ? effSched.priority : (record.priority ?? 0),
        status: record.status ?? 1,
        weight: effSched ? effSched.weight : (record.weight ?? 1),
        rate: effSched ? effSched.rate : (record.rate ?? 1.0),
        max_rps: (record as any).max_rps || 0,
        preset_id: record.preset_id || null,
        model_mapping: mapping,
        models: modelsForForm,
        level_select: levelIds,
      });
    }, 0);
  };

  const handleEdit = (record: Channel) => {
    navigate(channelEditPath(adminPath, record.id));
  };

  useEffect(() => {
    if (!routeEditId) {
      if (!keepEditorIdRef.current) hydratedEditIdRef.current = null;
      return;
    }
    if (keepEditorIdRef.current === routeEditId || hydratedEditIdRef.current === routeEditId) {
      hydratedEditIdRef.current = routeEditId;
      keepEditorIdRef.current = null;
      return;
    }
    if (channels.length === 0 || availableModels.length === 0) return;
    const channelId = parseInt(routeEditId, 10);
    const ch = channels.find(c => c.id === channelId);
    if (ch) {
      hydratedEditIdRef.current = routeEditId;
      hydrateChannelEditor(ch);
    } else if (!loading) {
      message.error(t('ui_channels.channel_not_found'));
      navigate(channelListPath(adminPath));
    }
  }, [channels, availableModels, routeEditId, loading]);

  useEffect(() => {
    if (!editingChannel || availableUserLevels.length === 0) return;
    const current: string[] = form.getFieldValue('level_select') || levelsRef.current || [];
    if (current.length === 0) return;
    const normalized = normalizeLevelIds(current, availableUserLevels);
    if (normalized.length !== current.length || normalized.some((v, idx) => v !== current[idx])) {
      levelsRef.current = normalized;
      form.setFieldsValue({ level_select: normalized });
    }
  }, [availableUserLevels, editingChannel?.id]);

  const handleDelete = async (id: number) => {
    try {
      await request.delete(`/channels/${id}`);
      message.success(t('common.success'));
      fetchChannels();
    } catch (e) {
      console.error(e);
    }
  };

  const handleToggleStatus = async (record: Channel) => {
    try {
      const newStatus = record.status === 1 ? 0 : 1;
      if (newStatus === 1 && record.provider_type === 'high_availability_group' && !activePlugins['high_availability_channel']) {
        message.warning(t('ui_channels.ha_required'));
        return;
      }
      await request.put(`/channels/${record.id}`, { status: newStatus });
      setChannels(prev => prev.map(c => c.id === record.id ? { ...c, status: newStatus } : c));
      message.success(newStatus === 1 ? t('ui_channels.channel_enabled') : t('ui_channels.channel_disabled'));
    } catch (e) {
      console.error(e);
    }
  };

  const [isBatchEditMode, setIsBatchEditMode] = useState(false);
  const [selectedRowKeys, setSelectedRowKeys] = useState<React.Key[]>([]);
  const [batchLoading, setBatchLoading] = useState(false);
  const [batchCategoryKey, setBatchCategoryKey] = useState(0);

  const batchChecked = (id: number) => selectedRowKeys.some(k => Number(k) === id);

  const toggleBatchKey = (id: number, checked: boolean) => {
    setSelectedRowKeys(prev => {
      const has = prev.some(k => Number(k) === id);
      if (checked) return has ? prev : [...prev, id];
      return prev.filter(k => Number(k) !== id);
    });
  };

  const handleBatchChangeStatus = async (status: number) => {
    const idSet = new Set(selectedRowKeys.map(k => Number(k)));
    const targets = channels.filter(c => idSet.has(c.id));
    if (targets.length === 0) return;
    const skipped = status === 1
      ? targets.filter(c => c.provider_type === 'high_availability_group' && !activePlugins['high_availability_channel'])
      : [];
    const skippedIds = new Set(skipped.map(c => c.id));
    const actionable = targets.filter(c => !skippedIds.has(c.id));
    if (actionable.length === 0) {
      message.warning(t('ui_channels.ha_required'));
      return;
    }
    setBatchLoading(true);
    try {
      await Promise.all(actionable.map(c => request.put(`/channels/${c.id}`, { status })));
      const done = new Set(actionable.map(c => c.id));
      setChannels(prev => prev.map(c => done.has(c.id) ? { ...c, status } : c));
      message.success(status === 1 ? t('ui_channels.groups_enabled', { total: actionable.length }) : t('ui_channels.groups_disabled', { total: actionable.length }));
      if (skipped.length > 0) {
        message.warning(t('ui_channels.ha_skipped', { total: skipped.length }));
      }
    } catch (e) {
      console.error(e);
      fetchChannels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchChangeCategory = async (categoryId: number | null) => {
    const idSet = new Set(selectedRowKeys.map(k => Number(k)));
    const targets = channels.filter(c => idSet.has(c.id));
    if (targets.length === 0) return;
    setBatchLoading(true);
    try {
      await Promise.all(targets.map(c => request.put(`/channels/${c.id}`, { category_id: categoryId })));
      const done = new Set(targets.map(c => c.id));
      setChannels(prev => prev.map(c => done.has(c.id) ? { ...c, category_id: categoryId } : c));
      const name = categoryId == null ? t('common.unclassified') : (categories.find(c => c.id === categoryId)?.name || t('ui_channels.selected_category'));
      message.success(t('ui_channels.moved_groups', { total: targets.length, category: name }));
    } catch (e) {
      console.error(e);
      fetchChannels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleBatchDelete = async () => {
    const ids = channels.filter(c => batchChecked(c.id)).map(c => c.id);
    if (ids.length === 0) return;
    setBatchLoading(true);
    try {
      await Promise.all(ids.map(id => request.delete(`/channels/${id}`)));
      message.success(t('ui_channels.groups_deleted', { total: ids.length }));
      setSelectedRowKeys([]);
      setChannels(prev => prev.filter(c => !ids.includes(c.id)));
    } catch (e) {
      console.error(e);
      fetchChannels();
    } finally {
      setBatchLoading(false);
    }
  };

  const handleTest = (record: Channel) => {
    navigate(channelAnalysisPath(adminPath, record.id));
  };

  const handleOpenEditorAnalysis = async (e?: React.MouseEvent) => {
    e?.stopPropagation();
    e?.preventDefault();
    if (submitting) return;
    let values: any;
    try {
      values = await form.validateFields();
    } catch {
      return;
    }
    setSubmitting(true);
    try {
      const saved = await performSaveChannel(values);
      if (!saved?.id) return;
      message.success(t('common.success'));
      setChannels(prev => {
        const exists = prev.some(c => c.id === saved.id);
        return exists ? prev.map(c => c.id === saved.id ? { ...c, ...saved } : c) : [saved, ...prev];
      });
      setEditingChannel(saved);
      hydratedEditIdRef.current = String(saved.id);
      keepEditorIdRef.current = String(saved.id);
      navigate(channelAnalysisPath(adminPath, saved.id, 'edit'), {
        state: { from: 'edit', origin: (location.state as { from?: string } | null)?.from },
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleModelsChange = (nextModels: string[]) => {
    const nextSet = new Set(nextModels.map(String));
    const removed = new Set(modelsRef.current.map(String).filter(id => !nextSet.has(id)));
    for (const mid of [...removed]) {
      const modelId = selectionModelId(availableModels, mid);
      if (modelId !== mid) removed.add(modelId);
    }

    form.setFieldsValue({ models: nextModels });
    modelsRef.current = nextModels;
    setChannelModelMids(nextModels);

    if (removed.size === 0) return;

    // 只删掉这次取消勾选的模型，模型请求 ID 变化不会把仍选中的别名清掉
    setModelMappingState(prev => dropRecordKeys(prev, removed));
    setHaModelMappingState(prev => dropRecordKeys(prev, removed));
  };

  const getCurrentChannelOwnedModelKeys = () => {
    const owned = new Set<string>();
    const currentKeys = [...(modelsRef.current || []), ...(channelModelMids || [])];
    for (const rawVal of currentKeys) {
      const raw = String(rawVal || '').trim();
      if (!raw) continue;
      owned.add(raw);
      const matchListed = availableModels.find((m: any) => String(m.mid) === raw || String(m.model_id) === raw);
      if (matchListed) {
        if (matchListed.model_id) owned.add(String(matchListed.model_id).trim());
        if (matchListed.mid) owned.add(String(matchListed.mid).trim());
      }
      const matchUnlisted =
        unlistedByKey.get(raw) ||
        unlistedModels.find((m: any) => String(m.mid) === raw || String(m.model_id) === raw);
      if (matchUnlisted) {
        if (matchUnlisted.model_id) owned.add(String(matchUnlisted.model_id).trim());
        if (matchUnlisted.mid) owned.add(String(matchUnlisted.mid).trim());
      }
    }
    return owned;
  };

  const handleRunProbeModels = async (overrideUrl?: string, overrideKey?: string) => {
    const presetId = form.getFieldValue('preset_id');
    const providerType = form.getFieldValue('provider_type');
    const customUrl = (overrideUrl !== undefined ? overrideUrl : probeCustomUrl).trim();
    const customKey = (overrideKey !== undefined ? overrideKey : probeCustomKey).trim();
    const validPresetId = typeof presetId === 'number' && presetId > 0 ? presetId : undefined;
    const subIds = providerType === 'high_availability_group' ? selectedSubChannelAids.filter((n: any) => Number(n) > 0) : [];

    if (!customUrl && !validPresetId && subIds.length === 0 && !editingChannel?.id) {
      message.warning(t('channels.probe_require_source', '请先选择上游渠道或填写探测地址 (Base URL)'));
      return;
    }

    const extractOrigin = (raw?: string) => {
      const s = String(raw || '').trim();
      if (!s) return '';
      try {
        return new URL(s.includes('://') ? s : `https://${s}`).origin.toLowerCase();
      } catch {
        return s.replace(/\/+$/, '').toLowerCase();
      }
    };

    const matchedPreset = validPresetId ? presets.find((p: any) => p.id === validPresetId) : null;
    const customOrigin = extractOrigin(customUrl);
    const presetOrigin = extractOrigin(matchedPreset?.base_url);
    const sameOriginAsPreset = !customOrigin || !presetOrigin || customOrigin === presetOrigin;
    const presetHasKey = Boolean(
      matchedPreset &&
        sameOriginAsPreset &&
        (matchedPreset.has_api_key || (matchedPreset.api_key && !String(matchedPreset.api_key).includes('*')))
    );
    const haHasKey =
      subIds.length > 0 &&
      !customUrl &&
      subIds.some((id: number) => {
        const p = presets.find((x: any) => x.id === id);
        return Boolean(p && (p.has_api_key || (p.api_key && !String(p.api_key).includes('*'))));
      });
    const existingOrigin = extractOrigin(editingChannel?.base_url);
    const sameOriginAsExisting = !customOrigin || !existingOrigin || customOrigin === existingOrigin;
    const existingChannelCanReuse = Boolean(editingChannel?.id) && sameOriginAsExisting;
    const rawFormKey = String(form.getFieldValue('api_key') || '').trim();
    const formKey = rawFormKey && !rawFormKey.includes('*') && rawFormKey !== 'placeholder-key' ? rawFormKey : '';
    const effectiveKey = customKey || (sameOriginAsPreset ? formKey : '');

    if (!effectiveKey && !presetHasKey && !haHasKey && !existingChannelCanReuse) {
      message.warning(t('channels.probe_require_key', '请先填写 API Key（或选择已配置密钥的上游渠道）后再开始探测'));
      return;
    }

    const isCustomDifferentTarget = Boolean(customUrl && customKey && (!validPresetId || !sameOriginAsPreset));

    setProbingModels(true);
    try {
      const resp: any = await request.post('/channels/probe-models', {
        channel_id: isCustomDifferentTarget ? 0 : (editingChannel?.id || 0),
        preset_id: isCustomDifferentTarget ? undefined : validPresetId,
        sub_channel_ids: isCustomDifferentTarget ? [] : subIds,
        base_url: subIds.length > 0 ? customUrl : (customUrl || form.getFieldValue('base_url') || ''),
        api_key: effectiveKey,
        provider_type: providerType || '',
      });
      const list = Array.isArray(resp?.data) ? resp.data : [];
      const ownedKeys = getCurrentChannelOwnedModelKeys();
      setProbedModels(list);
      const nextOverrides: Record<string, { forward_rule_id?: number; target_model_id?: string }> = {};
      for (const m of list) {
        if (m?.model_id) {
          const existingOverride = Number(modelForwardRulesState[m.model_id] || 0);
          nextOverrides[m.model_id] = {
            forward_rule_id: existingOverride > 0 ? existingOverride : (m.suggested_forward_rule_id || undefined),
            target_model_id: '',
          };
        }
      }
      setProbedOverrides(nextOverrides);
      setProbeSourceInfo({ baseUrl: resp?.detected_base_url, source: resp?.source });
      const ownedIds = list
        .filter((m: any) => {
          const id = String(m?.model_id || '').trim();
          const mid = String(m?.existing_mid || '').trim();
          return (id && ownedKeys.has(id)) || (mid && ownedKeys.has(mid));
        })
        .map((m: any) => String(m.model_id));
      setSelectedProbedIds(ownedIds);
      if (list.length === 0) {
        message.warning(resp?.message || t('channels.probe_empty', '未探测到可用模型'));
      } else {
        message.success(t('channels.probe_found_summary', { total: list.length, newCount: resp?.new_count ?? 0, defaultValue: `探测到 ${list.length} 个模型（未入库 ${resp?.new_count ?? 0} 个）` }));
      }
    } catch (e) {
      console.error(e);
    } finally {
      setProbingModels(false);
    }
  };

  const handleOpenProbeModal = () => {
    const presetId = form.getFieldValue('preset_id');
    const providerType = form.getFieldValue('provider_type');
    const matchedPreset = typeof presetId === 'number' && presetId > 0 ? presets.find((p: any) => p.id === presetId) : null;
    const initialUrl = providerType === 'high_availability_group'
      ? ''
      : String(matchedPreset?.base_url || form.getFieldValue('base_url') || '').trim();
    setProbeCustomUrl(initialUrl);
    setProbeCustomKey('');
    setProbedModels([]);
    setSelectedProbedIds([]);
    setProbeSourceInfo({});
    setProbeFilterStatus('all');
    setProbeKeyword('');
    setProbeModalOpen(true);
  };

  const handleImportProbedModels = async (bindToChannel: boolean) => {
    const chosen = probedModels.filter((m) => selectedProbedIds.includes(m.model_id));
    if (chosen.length === 0) {
      message.warning(t('channels.probe_select_at_least_one', '请先勾选至少一个模型'));
      return;
    }
    setImportingProbedModels(true);
    try {
      const resp: any = await request.post('/channels/import-probed-models', {
        channel_id: bindToChannel && editingChannel?.id ? editingChannel.id : undefined,
        models: chosen.map((m) => {
          const ov = probedOverrides[m.model_id] || {};
          return {
            model_id: m.model_id,
            target_model_id: (ov.target_model_id || '').trim() || undefined,
            name: (ov.target_model_id || '').trim() || m.name || m.model_id,
            vendor_name: m.vendor_name || '',
            provider_id: m.provider_id || 0,
            type_id: m.type_id || 0,
            features: Array.isArray(m.default_features) ? m.default_features : [],
            billing_rule_id: m.suggested_billing_rule_id || 0,
            forward_rule_id: ov.forward_rule_id ?? m.suggested_forward_rule_id ?? 0,
            input_usd_per_1m: m.input_usd_per_1m || 0,
            output_usd_per_1m: m.output_usd_per_1m || 0,
            fixed_usd: m.fixed_usd || 0,
          };
        }),
      });
      const returnedModels = Array.isArray(resp?.models) ? resp.models : [];
      if (bindToChannel && returnedModels.length > 0) {
        setModelForwardRulesState((prev) => {
          const next = { ...prev };
          for (const rm of returnedModels) {
            if (rm?.model_id && Number(rm?.forward_rule_id) > 0) {
              next[String(rm.model_id)] = Number(rm.forward_rule_id);
            }
          }
          return next;
        });
      }
      setModelSelectorRefreshKey((k) => k + 1);
      await Promise.all([fetchModels(), fetchUnlistedModels()]);
      if (bindToChannel && returnedModels.length > 0) {
        const addedMids = returnedModels.map((m: any) => String(m.mid)).filter(Boolean);
        const merged = Array.from(new Set([...channelModelMids.map(String), ...addedMids]));
        handleModelsChange(merged);
        message.success(t('channels.probe_imported_and_bound', { imported: resp?.imported_count ?? 0, bound: addedMids.length, defaultValue: `已导入 ${resp?.imported_count ?? 0} 个新模型并绑定 ${addedMids.length} 个模型到当前渠道` }));
      } else {
        message.success(t('channels.probe_imported_only', { imported: resp?.imported_count ?? 0, existing: returnedModels.length - (resp?.imported_count ?? 0), defaultValue: `已放入模型库（新增 ${resp?.imported_count ?? 0} 个，已存在 ${returnedModels.length - (resp?.imported_count ?? 0)} 个）` }));
      }
      setProbeModalOpen(false);
    } catch (e) {
      console.error(e);
    } finally {
      setImportingProbedModels(false);
    }
  };

  const performSaveChannel = async (values: any): Promise<Channel | null> => {
    const isHaGroup = values.provider_type === 'high_availability_group';
    const finalMapping: Record<string, string> = {};
    if (!isHaGroup && showMapping) {
      const currentModelMapping = rekeyMappingToModelId(modelMappingState, availableModels, modelsRef.current);
      if (currentModelMapping) {
        for (const [k, v] of Object.entries(currentModelMapping)) {
          if (v && String(v).trim()) {
            finalMapping[k] = String(v).trim();
          }
        }
      }
    }

    // Read models and levels from refs (immune to form store corruption)
    const reliableModels = modelsRef.current;
    const reliableLevels = levelsRef.current;
    const reliableCategoryId = categoryIdRef.current;

    const name = String(values.name || '').trim();
    if (!name) {
      message.error(t('channels.channel_name_required'));
      return null;
    }

    const comfyServerIds = parseComfyuiServerIds(configObj);
    const comfyServerId = comfyServerIds[0];
    const hasVolcCred = Boolean(
      configObj.volcengine_enhance_credential_id &&
        String(configObj.volcengine_enhance_credential_id).trim(),
    );

    // Ensure only one upstream is used and others are explicitly cleared
    let { preset_id } = values;
    const isVolcEnhance =
      (upstreamTab === 'volcengine_enhance' || (!preset_id && values.provider_type === 'volcengine')) &&
      hasVolcCred;
    const isComfyui =
      (upstreamTab === 'comfyui' || (!preset_id && values.provider_type === 'comfyui')) &&
      comfyServerIds.length > 0;
    if (isHaGroup || isVolcEnhance || isComfyui) {
      preset_id = null;
    }

    // 校验必须选中上游渠道
    const hasUpstream = isHaGroup
      ? selectedSubChannelAids.length > 0
      : upstreamTab === 'volcengine_enhance'
        ? hasVolcCred
        : upstreamTab === 'comfyui'
          ? comfyServerIds.length > 0
          : isVolcEnhance || isComfyui || Boolean(preset_id && Number(preset_id) > 0);

    if (!hasUpstream) {
      setUpstreamRequired(true);
      upstreamTrigger.current?.focus({ preventScroll: true });
      upstreamTrigger.current?.scrollIntoView({ block: 'center' });
      return null;
    }

    // 构建 HA 子渠道独立映射（只保留有实际值的条目）
    let finalHaModelMapping: Record<string, Record<string, string>> | undefined;
    if (isHaGroup && showMapping) {
      const cleaned: Record<string, Record<string, string>> = {};
      for (const [modelId, subMap] of Object.entries(rekeyMappingToModelId(haModelMappingState, availableModels, modelsRef.current))) {
        const validEntries: Record<string, string> = {};
        for (const [subId, alias] of Object.entries(subMap)) {
          if (alias && String(alias).trim() && selectedSubChannelAids.includes(Number(subId))) {
            validEntries[subId] = String(alias).trim();
          }
        }
        if (Object.keys(validEntries).length > 0) {
          cleaned[modelId] = validEntries;
        }
      }
      if (Object.keys(cleaned).length > 0) {
        finalHaModelMapping = cleaned;
      }
    }

    // 清理并构建分组内独立上游调度覆盖参数 (upstream_overrides，优先级、权重、本组启用状态与 RPM 限制)
    const cleanedUpstreamOverrides: Record<string, Record<string, number>> = {};
    const singlePresetTarget = !isHaGroup && preset_id ? presets.find((p) => Number(p.id) === Number(preset_id)) : null;
    if (isHaGroup) {
      for (const tid of selectedSubChannelAids) {
        const entry = configObj.upstream_overrides?.[String(tid)];
        if (entry) cleanedUpstreamOverrides[String(tid)] = entry;
      }
    } else if (singlePresetTarget) {
      const entry: Record<string, number> = {};
      const numP = Number(values.priority ?? 0);
      const numW = Math.max(1, Number(values.weight ?? 1));
      if (numP !== Number(singlePresetTarget.priority ?? 0)) entry.priority = numP;
      if (numW !== Math.max(1, Number(singlePresetTarget.weight ?? 1))) entry.weight = numW;
      if (Object.keys(entry).length > 0) cleanedUpstreamOverrides[String(preset_id)] = entry;
    }
    const hasUpstreamOverrides = Object.keys(cleanedUpstreamOverrides).length > 0;

    const finalConfig = isHaGroup
      ? {
          sub_channels: selectedSubChannelAids,
          ha_model_mapping: finalHaModelMapping ?? null,
          upstream_overrides: hasUpstreamOverrides ? cleanedUpstreamOverrides : null,
        }
      : {
          ...((isVolcEnhance || (values.provider_type === 'volcengine' && configObj.volcengine_enhance_credential_id))
            ? { volcengine_enhance_credential_id: configObj.volcengine_enhance_credential_id }
            : {}),
          ...(isComfyui && comfyServerId
            ? {
                comfyui_server_id: comfyServerId,
                comfyui_server_ids: comfyServerIds,
                comfyui_dispatch: configObj.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT,
              }
            : {}),
          upstream_overrides: hasUpstreamOverrides ? cleanedUpstreamOverrides : null,
        };

    const canonicalGroups = reliableLevels
      .map((lvKey: string) => {
        const m = availableUserLevels.find(
          (l: any) =>
            String(l.group_key || '') === String(lvKey) ||
            String(l.id) === String(lvKey) ||
            String(l.ulid_num ?? l.id).padStart(4, '0') === String(lvKey),
        );
        return String(m?.group_key || lvKey).trim();
      })
      .filter(Boolean);

    const finalModelForwardRules: Record<string, number> = {};
    const finalModelBillingRules: Record<string, number> = {};
    const selectedModelIds = new Set<string>();
    for (const val of reliableModels) {
      const key = String(val);
      selectedModelIds.add(key);
      const m =
        availableModels.find((item) => String(item.mid) === key || String(item.model_id) === key) ||
        unlistedByKey.get(key);
      if (m?.model_id) selectedModelIds.add(String(m.model_id));
    }
    for (const [mKey, ruleId] of Object.entries(modelForwardRulesState)) {
      const numRule = Number(ruleId || 0);
      if (numRule > 0 && selectedModelIds.has(mKey)) {
        finalModelForwardRules[mKey] = numRule;
      }
    }
    for (const [mKey, ruleId] of Object.entries(modelBillingRulesState)) {
      const numRule = Number(ruleId || 0);
      if (numRule > 0 && selectedModelIds.has(mKey)) {
        finalModelBillingRules[mKey] = numRule;
      }
    }

    const original = editingChannel ? parseChannelConfig(editingChannel) : {};
    const data = {
      ...values,
      name,
      base_url: (!isHaGroup && !isVolcEnhance && !isComfyui && singlePresetTarget?.base_url) ? singlePresetTarget.base_url : (values.base_url || ''),
      models: reliableModels,
      provider_type: isHaGroup
        ? 'high_availability_group'
        : isVolcEnhance
          ? 'volcengine'
          : isComfyui
            ? 'comfyui'
            : (values.provider_type || 'custom'),
      model_mapping: finalMapping,
      groups: isExcludeMode ? [] : canonicalGroups,
      user_groups: isExcludeMode ? [] : canonicalGroups,
      exclude_user_groups: isExcludeMode ? canonicalGroups : [],
      default_forward_rule_id: Number(values.default_forward_rule_id || 0),
      model_forward_rules: finalModelForwardRules,
      model_billing_rules: finalModelBillingRules,
      config: { ...finalConfig, ...limitPatch(original, values.limits) },
      sort_order: values.sort_order || 0,
      category_id: reliableCategoryId,
      priority: values.priority || 0,
      weight: values.weight || 1,
      rate: singlePresetTarget ? Number(singlePresetTarget.rate ?? 1.0) : (typeof values.rate === 'number' ? values.rate : 1.0),
      preset_id: isHaGroup ? 0 : preset_id,
      expected_sub_channels: isHaGroup && editingChannel ? selectedTargetIds(original) : undefined,
      target_changes: isHaGroup ? targetChanges(original, finalConfig) : undefined,
    };
    delete data.level_select;
    delete data.limits;
    data.models = reliableModels;

    // 插件上游不落库密钥/基址，选渠时按凭证或服务节点实时覆盖
    if (data.provider_type === 'volcengine' || data.provider_type === 'comfyui') {
      data.api_key = '';
      data.base_url = '';
    }

    try {
      let saved: any;
      if (editingChannel) {
        // 密钥未修改（与加载时原值相同）或为空时不提交，防止覆盖（插件上游例外：必须清空）
        if (data.provider_type !== 'volcengine' && data.provider_type !== 'comfyui' && (!data.api_key || data.api_key === (editingChannel as any).api_key)) {
          delete data.api_key;
        }
        saved = await request.put(`/channels/${editingChannel.id}`, data);
      } else {
        saved = await request.post('/channels', data);
      }
      return (saved?.data || saved) as Channel;
    } catch (e) {
      console.error(e);
      return null;
    }
  };

  const handleSave = async (values: any) => {
    if (submitting) return;
    const stay = saveIntentRef.current === 'stay';
    saveIntentRef.current = 'exit';
    setSubmitting(true);
    try {
      const saved = await performSaveChannel(values);
      if (!saved?.id) return;
      message.success(t('common.success'));
      setChannels(prev => {
        const exists = prev.some(c => c.id === saved.id);
        return exists ? prev.map(c => c.id === saved.id ? { ...c, ...saved } : c) : [saved, ...prev];
      });
      if (stay) {
        setEditingChannel(saved);
        hydratedEditIdRef.current = String(saved.id);
        if (!routeEditId || String(saved.id) !== routeEditId) {
          keepEditorIdRef.current = String(saved.id);
          navigate(channelEditPath(adminPath, saved.id), { replace: true, state: location.state });
        }
        fetchChannels();
      } else {
        handleCloseModal();
        fetchChannels();
      }
      fetchModels();
      fetchUnlistedModels();
      setModelSelectorRefreshKey((k) => k + 1);
    } finally {
      setSubmitting(false);
    }
  };

  const handleUpdateSortOrder = async (id: number, sort_order: number) => {
    setChannels(prev =>
      prev
        .map(c => (c.id === id ? { ...c, sort_order } : c))
        .sort(
          (a, b) =>
            (b.status ?? 1) - (a.status ?? 1) ||
            (b.sort_order ?? 0) - (a.sort_order ?? 0) ||
            (b.priority ?? 0) - (a.priority ?? 0) ||
            b.id - a.id,
        ),
    );
    try {
      await request.put(`/channels/${id}`, { sort_order });
    } catch (e) {
      console.error(e);
      fetchChannels();
    }
  };

  /** 解析渠道 config（兼容 string / object） */
  const parseChannelConfig = (record: Channel): Record<string, any> => {
    try {
      if (!record.config) return {};
      return typeof record.config === 'string' ? JSON.parse(record.config) : record.config;
    } catch {
      return {};
    }
  };

  /** 媒体封装上游：凭证名称与基址 */
  const resolveVolcEnhanceUpstream = (record: Channel) => {
    const cfg = parseChannelConfig(record);
    const credId = cfg.volcengine_enhance_credential_id;
    const cred = volcengineEnhanceKeys.find((k) => k.id === credId);
    return {
      credId,
      name: cred?.name || (credId ? t('ui_channels.credential', { id: credId }) : t('ui_channels.no_credential')),
      baseUrl: cred?.base_url || '',
    };
  };

  const resolveComfyuiUpstream = (record: Channel) => {
    const cfg = parseChannelConfig(record);
    const ids = parseComfyuiServerIds(cfg);
    if (ids.length > 1) {
      const names = ids.map((id) => comfyuiServers.find((s) => s.id === id)?.name || `#${id}`);
      const dispatch = comfyuiDispatchRules.find((r) => r.code === cfg.comfyui_dispatch)?.name
        || cfg.comfyui_dispatch
        || t('ui_channels.weight_first');
      return { name: t('ui_channels.nodes', { total: ids.length, rule: dispatch }), baseUrl: names.join('、') };
    }
    const sid = ids[0];
    const server = comfyuiServers.find((s) => s.id === sid);
    if (server) {
      return { name: server.name, baseUrl: server.base_url || '' };
    }
    return {
      name: sid ? t('ui_channels.node', { id: sid }) : t('ui_channels.no_node'),
      baseUrl: '',
    };
  };

  const columns = [
    {
      title: t('ui_channels.group_name'),
      key: 'name_and_aid',
      width: 180,
      render: (_: any, record: Channel) => (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 1, minWidth: 120 }}>
          <Text strong style={{ fontSize: 13, lineHeight: 1.25 }}>{record.name}</Text>
          <Text type="secondary" style={{ fontSize: 11, lineHeight: 1.2, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace', opacity: 0.75 }}>
            AID: {record.group_aid || '-'}
          </Text>
        </div>
      ),
    },
    {
      title: t('common.status'),
      dataIndex: 'status',
      key: 'status',
      width: 75,
      render: (status: number) => (
        <Space size={6} style={{ color: status === 1 ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#a1a1aa' : '#71717a') }}>
          <div style={{ width: 6, height: 6, borderRadius: '50%', backgroundColor: status === 1 ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#d4d4d8' : '#3f3f46') }} />
          <span style={{ fontSize: 12, fontWeight: status === 1 ? 500 : 400 }}>{status === 1 ? t('common.enabled') : t('common.disabled')}</span>
        </Space>
      ),
    },
    {
      title: t('ui_channels.bound_models'),
      key: 'bound_models',
      width: 105,
      align: 'center' as const,
      sorter: (a: Channel, b: Channel) => channelBoundModels(a).length - channelBoundModels(b).length,
      render: (_: unknown, record: Channel) => renderBoundModels(record),
    },
    {
      title: t('channels.priority'),
      dataIndex: 'priority',
      key: 'priority',
      width: 75,
      sorter: (a: Channel, b: Channel) => (a.priority || 0) - (b.priority || 0),
      render: (priority: number) => <Text type="secondary" style={{ fontSize: 12 }}>{priority || 0}</Text>,
    },
    {
      title: t('ui_channels.user_levels'),
      key: 'user_groups',
      width: 150,
      render: (_: any, record: Channel) => {
        const groups = record.user_groups;
        const excludeGroups = record.exclude_user_groups;
        const tagStyle: React.CSSProperties = { borderRadius: 4, margin: 0, padding: '0 5px', fontSize: 11, height: 19, lineHeight: '17px' };
        const renderLevelTag = (id: string, isExclude: boolean) => {
          const meta = resolveUserLevelMeta(id);
          const isInvalid = !meta.exists || meta.isDisabled;
          const style: React.CSSProperties = isInvalid
            ? { ...tagStyle, background: 'transparent', color: isLight ? '#a1a1aa' : '#71717a', border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46' }
            : isExclude
              ? { ...tagStyle, background: 'transparent', color: isLight ? '#71717a' : '#a1a1aa', border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46' }
              : { ...tagStyle, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#27272a' : '#e4e4e7', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' };
          const tip = !meta.exists
            ? t('ui_channels.level_deleted', { id: meta.name })
            : meta.isDisabled
              ? t('ui_channels.level_disabled', { name: meta.name, id: meta.ulid })
              : `${meta.name} (ULID: ${meta.ulid} · ${meta.discountText}${meta.hasLevelDisc ? '' : ' ' + t('ui_channels.multiplier_off')})`;
          return (
            <Tooltip key={id} title={tip}>
              <Tag style={style}>{meta.tagText}</Tag>
            </Tooltip>
          );
        };
        if (excludeGroups && excludeGroups.length > 0) {
          const visible = excludeGroups.slice(0, 2);
          const hiddenCount = excludeGroups.length - visible.length;
          const allNames = excludeGroups.map((id: string) => resolveUserLevelMeta(id).tagText).join(', ');
          return (
            <div style={{ display: 'flex', flexWrap: 'nowrap', gap: 3, alignItems: 'center' }}>
              <Tag style={{ ...tagStyle, background: isLight ? '#18181b' : '#f4f4f5', color: isLight ? '#ffffff' : '#18181b', border: 'none', fontWeight: 600 }}>{t('channels.exclude_mode')}</Tag>
              {visible.map((id: string) => renderLevelTag(id, true))}
              {hiddenCount > 0 && (
                <Tooltip title={t('ui_channels.excluded', { levels: allNames })}>
                  <Tag style={{ ...tagStyle, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#71717a' : '#a1a1aa', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)', cursor: 'pointer' }}>+{hiddenCount}</Tag>
                </Tooltip>
              )}
            </div>
          );
        }
        if (!groups || groups.length === 0) {
          return <Tag style={{ ...tagStyle, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)', fontWeight: 500 }}>{t('ui_channels.all_levels')}</Tag>;
        }
        const visible = groups.slice(0, 2);
        const hiddenCount = groups.length - visible.length;
        const allNames = groups.map((id: string) => resolveUserLevelMeta(id).tagText).join(', ');
        return (
          <div style={{ display: 'flex', flexWrap: 'nowrap', gap: 3, alignItems: 'center' }}>
            {visible.map((id: string) => renderLevelTag(id, false))}
            {hiddenCount > 0 && (
              <Tooltip title={t('ui_channels.allowed', { levels: allNames })}>
                <Tag style={{ ...tagStyle, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#71717a' : '#a1a1aa', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)', cursor: 'pointer' }}>+{hiddenCount}</Tag>
              </Tooltip>
            )}
          </div>
        );
      },
    },
    {
      title: t('ui_channels.selected_upstream'),
      key: 'upstream',
      width: 240,
      filters: [
        { text: t('ui_channels.preset_channel'), value: 'preset' },
        { text: t('ui_channels.ha_channel'), value: 'ha' },
      ],
      onFilter: (value: any, record: Channel) => {
        if (value === 'preset') {
          return record.provider_type !== 'high_availability_group' && !!record.preset_id;
        }
        if (value === 'ha') {
          return record.provider_type === 'high_availability_group';
        }
        return true;
      },
      render: (_: any, record: Channel) => {
        const tagStyle: React.CSSProperties = {
          borderRadius: 4,
          margin: 0,
          padding: '0 5px',
          fontSize: 10,
          height: 18,
          lineHeight: '16px',
          flexShrink: 0,
          background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)',
          color: isLight ? '#18181b' : '#f4f4f5',
          border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)'
        };
        if (record.provider_type === 'high_availability_group') {
          const parsed = parseChannelConfig(record);
          const subIds: any[] = Array.isArray(parsed.sub_channels) ? parsed.sub_channels : [];
          const subCount = subIds.length;
          const meltdown = meltdownMap[record.id];
          const open = openCircuits(meltdown);
          return (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4, flexWrap: 'wrap' }}>
                <Popover
                  placement="bottom"
                  trigger={['hover', 'click']}
                  title={
                    <div style={{ fontSize: 12, fontWeight: 600, paddingBottom: 4 }}>
                      {t('ui_channels.linked_upstreams')} ({subCount})
                    </div>
                  }
                  content={
                    subCount > 0 ? (
                      <div style={{ maxHeight: 260, overflowY: 'auto', display: 'flex', flexDirection: 'column', gap: 6, width: 'min(420px, calc(100vw - 56px))' }}>
                        {subIds.map((id: any) => {
                          const p = presets.find((x: any) => Number(x.id) === Number(id));
                          const disabled = p && (p.status ?? 1) !== 1;
                          const eff = p ? getEffectiveUpstreamSchedule(p, parsed) : null;
                          const isGroupEnabled = eff ? eff.isGroupEnabled : parsed?.upstream_overrides?.[String(id)]?.status !== 0;
                          const subMelt = meltdown?.sub_channels.find(s => s.config_id === Number(id));
                          const isSubMelted = isGroupEnabled && Boolean(subMelt?.is_melted || subMelt?.is_demoted);
                          const isSubDemoted = isSubMelted && !subMelt?.is_melted;
                          const subRemaining = subMelt?.remaining_seconds || 0;
                          const loadKey = `${record.id}-${id}`;
                          return (
                            <div
                              key={id}
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'space-between',
                                gap: 8,
                                padding: '5px 8px',
                                borderRadius: 6,
                                background: isSubMelted
                                  ? (isSubDemoted
                                      ? (isLight ? 'rgba(250,140,22,0.06)' : 'rgba(250,140,22,0.12)')
                                      : (isLight ? 'rgba(255,77,79,0.06)' : 'rgba(255,77,79,0.12)'))
                                  : (isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)'),
                                border: isSubMelted
                                  ? (isSubDemoted ? '1px solid rgba(250,140,22,0.35)' : '1px solid rgba(255,77,79,0.35)')
                                  : (isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.08)'),
                                opacity: disabled || !isGroupEnabled ? 0.72 : 1,
                              }}
                            >
                              <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flex: 1 }}>
                                <span
                                  style={{
                                    fontSize: 12,
                                    fontWeight: 500,
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    whiteSpace: 'nowrap',
                                    color: disabled || !isGroupEnabled ? 'var(--text-secondary, #8c8c8c)' : undefined,
                                  }}
                                  title={p ? p.name : t('ui_channels.unknown_channel', { id })}
                                >
                                  {p ? p.name : t('ui_channels.unknown_channel', { id })}
                                </span>
                                {disabled && (
                                  <Tag style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '14px', height: 16, borderRadius: 2, flexShrink: 0, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>
                                    {t('common.disabled')}
                                  </Tag>
                                )}
                                {!isGroupEnabled && (
                                  <Tag color="warning" style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '14px', height: 16, borderRadius: 2, flexShrink: 0 }}>
                                    {t('ui_channels.group_off')}
                                  </Tag>
                                )}
                                {!subMelt && isGroupEnabled && <Tag>{t('ui_channels.circuit_unknown')}</Tag>}
                                {isSubMelted && (
                                  <Tooltip title={observedAt(meltdown)}>
                                    <Tag color={isSubDemoted ? 'warning' : 'error'} style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '14px', height: 16, borderRadius: 2, flexShrink: 0 }}>
                                      {isSubDemoted ? t('ui_channels.demoted') : subMelt?.probing ? t('ui_channels.probing') : subRemaining > 0 ? t('ui_channels.tripped_seconds', { seconds: subRemaining }) : t('ui_channels.awaiting_probe')}
                                    </Tag>
                                  </Tooltip>
                                )}
                              </div>
                              <Space size={4} style={{ flexShrink: 0, alignItems: 'center' }}>
                                {eff && (
                                  <Tag
                                    color={eff.customPriority !== undefined || eff.customWeight !== undefined || eff.customRpmLimit !== undefined ? 'blue' : undefined}
                                    style={{
                                      margin: 0,
                                      fontSize: 10,
                                      padding: '0 4px',
                                      lineHeight: '14px',
                                      height: 16,
                                      borderRadius: 2,
                                      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                                    }}
                                  >
                                    P:{eff.priority} W:{eff.weight}{eff.rpmLimit > 0 ? ` RPM:${eff.rpmLimit}` : ''} {eff.rate}x
                                  </Tag>
                                )}
                                <Text
                                  type="secondary"
                                  style={{
                                    fontSize: 11,
                                    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                                    flexShrink: 0,
                                  }}
                                >
                                  {p?.yid ? `YID: ${p.yid}` : `ID: ${id}`}
                                </Text>
                                <Tooltip title={isGroupEnabled ? t('ui_channels.disable_in_group') : t('ui_channels.enable_in_group')}>
                                  <Switch
                                    aria-label={(isGroupEnabled ? t('ui_channels.disable_in_group') : t('ui_channels.enable_in_group')) + ' · ' + (p?.name || id)}
                                    size="small"
                                    checked={isGroupEnabled}
                                    loading={Boolean(subMeltLoading[loadKey])}
                                    onChange={(checked) => handleToggleSubChannelStatus(record.id, Number(id), checked)}
                                  />
                                </Tooltip>
                              </Space>
                            </div>
                          );
                        })}
                      </div>
                    ) : (
                      <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_channels.no_upstreams')}</Text>
                    )
                  }
                >
                  <span role="button" tabIndex={0} onKeyDown={activateWithKeyboard} style={{ display: 'inline-flex', alignItems: 'center', gap: 4, cursor: 'pointer' }}>
                    <Tag style={{
                      ...tagStyle,
                      background: activePlugins['high_availability_channel'] ? (isLight ? '#18181b' : '#f4f4f5') : 'transparent',
                      color: activePlugins['high_availability_channel'] ? (isLight ? '#ffffff' : '#18181b') : (isLight ? '#71717a' : '#a1a1aa'),
                      border: activePlugins['high_availability_channel'] ? 'none' : (isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46'),
                      fontWeight: 600,
                      cursor: 'pointer',
                    }}>
                      {activePlugins['high_availability_channel'] ? t('ui_channels.high_availability') : t('ui_channels.ha_off')}
                    </Tag>
                    <Tag style={{ ...tagStyle, fontWeight: 600, cursor: 'pointer' }}>HA {subCount}</Tag>
                  </span>
                </Popover>
                <Tag style={tagStyle}>{observedAt(meltdown)}</Tag>
                {open.length > 0 && <Tag color="error" style={{ margin: 0 }}>{t('ui_channels.circuit_open')} {open.length}</Tag>}
              </div>
            </div>
          );
        }
        if (record.provider_type === 'volcengine') {
          const { name, baseUrl } = resolveVolcEnhanceUpstream(record);
          return (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 1, maxWidth: 260 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                <Tag style={tagStyle}>{t('models.sys_names.encapsulation')}</Tag>
                <Text strong style={{ fontSize: 12, lineHeight: 1.25 }} ellipsis={{ tooltip: name }}>{name}</Text>
              </div>
              {baseUrl ? (
                <Text type="secondary" style={{ fontSize: 11, lineHeight: 1.2 }} ellipsis={{ tooltip: baseUrl }}>
                  {baseUrl}
                </Text>
              ) : null}
            </div>
          );
        }
        if (record.provider_type === 'comfyui') {
          const { name, baseUrl } = resolveComfyuiUpstream(record);
          return (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 1, maxWidth: 260 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                <Tag style={tagStyle}>ComfyUI</Tag>
                <Text strong style={{ fontSize: 12, lineHeight: 1.25 }} ellipsis={{ tooltip: name }}>{name}</Text>
              </div>
              {baseUrl ? (
                <Text type="secondary" style={{ fontSize: 11, lineHeight: 1.2 }} ellipsis={{ tooltip: baseUrl }}>
                  {baseUrl}
                </Text>
              ) : null}
            </div>
          );
        }
        if (record.preset_id) {
          const preset = presets.find(p => p.id === record.preset_id);
          const presetDisabled = preset && (preset.status ?? 1) !== 1;
          return (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4, flexWrap: 'wrap' }}>
                <Tag style={tagStyle}>{t('ui_channels.preset_channel')}</Tag>
                <Tag style={{ ...tagStyle, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace' }}>
                  {preset?.yid ? `YID: ${preset.yid}` : `ID: ${record.preset_id}`}
                </Tag>
                {presetDisabled && (
                  <Tag style={{ ...tagStyle, background: 'transparent', color: isLight ? '#a1a1aa' : '#71717a', border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46' }}>
                    {t('common.disabled')}
                  </Tag>
                )}
              </div>
              <Text strong style={{ fontSize: 12, lineHeight: 1.25 }}>{preset ? preset.name : t('ui_channels.unknown_preset')}</Text>
            </div>
          );
        }
        return <Text type="secondary" style={{ fontSize: 12 }}>-</Text>;
      }
    },
    {
      title: t('channels.category_label'),
      dataIndex: 'category_id',
      key: 'category_id',
      width: 90,
      render: (categoryId: number | null) => {
        const name = resolveCategoryName(categoryId);
        return name ? (
          <Tag style={{ margin: 0, padding: '0 5px', fontSize: 11, height: 19, lineHeight: '17px', borderRadius: 4 }}>
            {name}
          </Tag>
        ) : <Text type="secondary" style={{ fontSize: 12 }}>-</Text>;
      },
    },
    {
      title: t('ui_channels.activity'),
      dataIndex: 'updated_at',
      key: 'updated_at',
      width: 225,
      sorter: (a: Channel, b: Channel) => {
        const ta = a.updated_at || a.created_at || '';
        const tb = b.updated_at || b.created_at || '';
        return ta.localeCompare(tb);
      },
      render: (updatedAt: string, record: Channel) => {
        const modTime = updatedAt || record.created_at;
        const usedTime = record.last_used_at;
        return (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
            <Text type="secondary" style={{ fontSize: 12, lineHeight: 1.25, whiteSpace: 'nowrap' }}>
              {t('ui_channels.edited')} {formatChannelTime(modTime)}
            </Text>
            <Text type="secondary" style={{ fontSize: 12, lineHeight: 1.25, whiteSpace: 'nowrap' }}>
              {t('ui_channels.used')} {usedTime ? formatChannelTime(usedTime) : t('ui_channels.never_used')}
            </Text>
          </div>
        );
      },
    },
    {
      title: t('channels.order_label'),
      dataIndex: 'sort_order',
      key: 'sort_order',
      width: 90,
      align: 'center' as const,
      sorter: (a: Channel, b: Channel) => (a.sort_order || 0) - (b.sort_order || 0),
      render: (_sort_order: number, record: Channel) => {
        const order = record.sort_order ?? 0;
        return (
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
            <Text
              editable={{
                tooltip: false,
                text: String(order),
                onChange: (newVal) => {
                  const num = parseInt(newVal.trim(), 10);
                  handleUpdateSortOrder(record.id, isNaN(num) ? 0 : num);
                },
              }}
              style={{
                fontFamily: 'monospace',
                fontSize: 12,
                fontWeight: 600,
                padding: '2px 8px',
                borderRadius: 6,
                whiteSpace: 'nowrap',
                background: order > 0 ? 'rgba(59, 130, 246, 0.08)' : 'rgba(128, 128, 128, 0.06)',
                color: order > 0 ? '#2563eb' : 'var(--text-secondary, #8c8c8c)',
                border: order > 0 ? '1px solid rgba(59, 130, 246, 0.2)' : '1px solid rgba(128, 128, 128, 0.15)',
                cursor: 'pointer',
                transition: 'all 0.2s',
              }}
            >
              {order}
            </Text>
          </div>
        );
      },
    },
    {
      title: t('common.actions'),
      key: 'actions',
      align: 'center' as const,
      width: 170,
      fixed: 'right' as const,
      render: (_: unknown, record: Channel) => (
        <Space size={2} style={{ justifyContent: 'center', width: '100%' }}>
          <Tooltip title={record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')}>
            <Button
              aria-label={(record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')) + ' · ' + record.name}
              type="text"
              size="small"
              className="channel-table-action-btn"
              icon={record.status === 1
                ? <PlayCircleOutlined style={{ color: isLight ? '#18181b' : '#f4f4f5' }} />
                : <StopOutlined style={{ color: isLight ? '#a1a1aa' : '#71717a' }} />}
              onClick={() => handleToggleStatus(record)}
            />
          </Tooltip>
          {record.provider_type === 'high_availability_group' && (
            <Tooltip title={circuitAction(t, meltdownMap[record.id])}>
              <Button
                aria-label={circuitAction(t, meltdownMap[record.id]) + ' · ' + record.name}
                type="text"
                size="small"
                className="channel-table-action-btn"
                icon={<ReloadOutlined style={{ color: isLight ? '#52525b' : '#a1a1aa' }} />}
                onClick={() => handleResetMeltdown(record.id)}
                loading={meltdownLoading[record.id]}
              />
            </Tooltip>
          )}
          <Tooltip title={t('common.test')}>
            <Button
              aria-label={t('common.test') + ' · ' + record.name}
              type="text"
              size="small"
              className="channel-table-action-btn"
              icon={<ExperimentOutlined />}
              onClick={() => handleTest(record)}
            />
          </Tooltip>
          <Tooltip title={t('channels.simulate_billing_short', '计费模拟')}>
            <Button
              aria-label={t('channels.simulate_billing_short') + ' · ' + record.name}
              type="text"
              size="small"
              className="channel-table-action-btn"
              icon={<CalculatorOutlined />}
              onClick={() => setSimulatingChannel(record)}
            />
          </Tooltip>
          <Tooltip title={t('ui_channels.reset_unsupported')}>
            <Button disabled aria-label={t('ui_channels.reset_unsupported')} type="text" size="small" className="channel-table-action-btn" icon={<ClearOutlined />} />
          </Tooltip>
          <Tooltip title={t('common.edit')}>
            <Button aria-label={t('common.edit') + ' · ' + record.name} type="text" size="small" className="channel-table-action-btn" icon={<EditOutlined />} onClick={() => handleEdit(record)} />
          </Tooltip>
          <Tooltip title={t('common.delete')}>
            <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
              <Button aria-label={t('common.delete') + ' · ' + record.name} type="text" size="small" className="channel-table-action-btn" icon={<DeleteOutlined />} danger />
            </Popconfirm>
          </Tooltip>
        </Space>
      ),
    },
  ];

  if (editQueryId && !isEditRoute) {
    return <Navigate to={channelEditPath(adminPath, editQueryId)} replace state={location.state} />;
  }

  return (
    <Card variant="borderless" className="channel-local">
      <style>{`
        .channel-card-disabled {
          opacity: 0.62;
          filter: grayscale(18%);
        }
        .channels-grid-list .ant-list-items {
          display: grid !important;
          grid-template-columns: repeat(auto-fill, minmax(max(248px, calc(100% / 6)), 1fr)) !important;
          gap: 10px !important;
        }
        .channels-grid-list .ant-list-item {
          margin: 0 !important;
          padding: 0 !important;
          width: 100% !important;
          border-block-end: none !important;
        }
        .channel-dash-card {
          transition: border-color 0.15s ease, box-shadow 0.15s ease, transform 0.15s ease;
          cursor: default;
        }
        .channel-dash-card:hover {
          border-color: ${isLight ? 'rgba(22,119,255,0.35)' : 'rgba(105,177,255,0.35)'} !important;
          box-shadow: ${isLight ? '0 4px 14px rgba(15,23,42,0.08)' : '0 4px 16px rgba(0,0,0,0.35)'} !important;
          transform: translateY(-1px);
        }
        .channel-dash-card .channel-dash-actions {
          opacity: 0.72;
          transition: opacity 0.15s ease;
        }
        .channel-dash-card:hover .channel-dash-actions {
          opacity: 1;
        }
        .channel-dash-card .channel-dash-action-btn {
          width: 24px !important;
          height: 24px !important;
          min-width: 24px !important;
          padding: 0 !important;
          display: inline-flex !important;
          align-items: center;
          justify-content: center;
          border-radius: 6px !important;
        }
        .channel-dash-card .channel-dash-action-btn:hover {
          background: ${isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'} !important;
        }
        @keyframes meltdownPulse {
          0%, 100% { opacity: 1; box-shadow: 0 0 0 0 rgba(255, 77, 79, 0.5); }
          50% { opacity: 0.6; box-shadow: 0 0 0 4px rgba(255, 77, 79, 0); }
        }
        .meltdown-pulse-dot {
          animation: meltdownPulse 1.5s ease-in-out infinite;
        }
        .channel-groups-table .ant-table,
        .channel-groups-table .ant-table-container,
        .channel-groups-table .ant-table-content,
        .channel-groups-table table {
          border-collapse: collapse !important;
          border-spacing: 0 !important;
        }
        .channel-groups-table .ant-table-content {
          overflow-x: auto !important;
          scrollbar-width: none !important;
        }
        .channel-groups-table .ant-table-content::-webkit-scrollbar {
          display: none !important;
          height: 0 !important;
        }
        .channel-groups-table .ant-table-thead {
          background: ${isLight ? '#f9fafb' : '#18181b'} !important;
        }
        .channel-groups-table .ant-table-thead > tr {
          height: 28px !important;
          background: ${isLight ? '#f9fafb' : '#18181b'} !important;
        }
        .channel-groups-table .ant-table-thead > tr > th,
        .channel-groups-table .ant-table-thead > tr > th.ant-table-cell {
          padding: 3px 8px !important;
          height: 28px !important;
          line-height: 20px !important;
          font-size: 12px !important;
          font-weight: 600 !important;
          white-space: nowrap !important;
          background: ${isLight ? '#f9fafb' : '#18181b'} !important;
          border-bottom: 1px solid ${isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'} !important;
          color: ${isLight ? '#64748b' : '#a1a1aa'} !important;
        }
        .channel-groups-table .ant-table-thead .ant-table-column-sorters {
          padding: 0 !important;
          margin: 0 !important;
          height: 20px !important;
          display: inline-flex !important;
          align-items: center !important;
        }
        .channel-groups-table .ant-table-thead .ant-table-column-title {
          line-height: 20px !important;
          font-size: 12px !important;
          font-weight: 600 !important;
        }
        .channel-groups-table .ant-table-thead .ant-table-column-sorter {
          margin-inline-start: 3px !important;
          font-size: 9px !important;
        }
        .channel-groups-table .ant-table-thead > tr > th::before {
          display: none !important;
        }
        .channel-groups-table .ant-table-tbody {
          margin: 0 !important;
          padding: 0 !important;
        }
        .channel-groups-table .ant-table-tbody > tr {
          margin: 0 !important;
          background: transparent !important;
        }
        .channel-groups-table .ant-table-tbody > tr > td {
          padding: 4px 8px !important;
          font-size: 12px !important;
          border-bottom: 1px solid ${isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.05)'} !important;
          vertical-align: middle !important;
          line-height: 1.3 !important;
        }
        .channel-groups-table .ant-table-tbody > tr:first-child > td {
          border-top: none !important;
        }
        .channel-groups-table .ant-table-measure-row,
        .channel-groups-table .ant-table-measure-row td,
        .channel-groups-table .ant-table-measure-row th,
        .channel-groups-table tr.ant-table-measure-row,
        .channel-groups-table tr.ant-table-measure-row td,
        .channel-groups-table tr.ant-table-measure-row th,
        .channel-groups-table tr.ant-table-measure-row .ant-table-cell {
          padding: 0 !important;
          height: 0 !important;
          font-size: 0 !important;
          line-height: 0 !important;
          border: none !important;
          visibility: hidden !important;
        }
        .channel-groups-table .ant-table-tbody > tr > td.ant-table-cell-fix-left,
        .channel-groups-table .ant-table-tbody > tr > td.ant-table-cell-fix-right {
          background: ${isLight ? '#ffffff' : '#141414'} !important;
        }
        .channel-groups-table .ant-table-tbody > tr:hover > td,
        .channel-groups-table .ant-table-tbody > tr:hover > td.ant-table-cell-fix-left,
        .channel-groups-table .ant-table-tbody > tr:hover > td.ant-table-cell-fix-right {
          background: ${isLight ? '#fafafa' : '#1d1d1d'} !important;
        }
        .channel-groups-table .ant-table-pagination.ant-pagination {
          margin: 10px 0 0 0 !important;
        }
        .channel-table-action-btn {
          width: 22px !important;
          height: 22px !important;
          min-width: 22px !important;
          padding: 0 !important;
          display: inline-flex !important;
          align-items: center;
          justify-content: center;
          border-radius: 4px !important;
          font-size: 12px !important;
        }
        .channel-table-action-btn:hover {
          background: ${isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'} !important;
        }
        .channel-name-form-item .ant-form-item-label {
          width: 100%;
        }
        .channel-name-form-item .ant-form-item-label > label {
          width: 100%;
          max-width: 100%;
          display: flex;
        }
        .channel-name-form-item .channel-name-label-row {
          flex: 1;
          min-width: 0;
          width: 100%;
        }
      `}</style>
      {!isEditorOpen ? (
        <div style={{ width: '100%' }}>
          <div style={{ display: 'flex', flexDirection: screens.xs ? 'column' : 'row', justifyContent: 'space-between', marginBottom: 24, gap: 12 }}>
            <Title level={4} style={{ margin: 0, fontSize: screens.xs ? 18 : 20, fontWeight: 600 }}>{t('channels.title')}</Title>
            <Space wrap className="catalog-actions channel-actions">
              <Segmented
                aria-label={t('common.status')}
                options={[
                  { label: `${t('common.all')} (${channels.length})`, value: 'all' },
                  { label: `${t('common.enabled')} (${channels.filter(isChannelActive).length})`, value: '1' },
                  { label: `${t('common.disabled')} (${channels.filter(c => !isChannelActive(c)).length})`, value: '0' },
                ]}
                value={statusFilter === 'all' ? 'all' : statusFilter.toString()}
                onChange={(val) => setStatusFilter(val === 'all' ? 'all' : parseInt(val as string, 10))}
              />
              <Segmented
                aria-label={t('common.view')}
                options={[
                  { value: 'card', title: t('ui_channels.card_view'), label: <><AppstoreOutlined /><span className="channel-sr-only">{t('ui_channels.card_view')}</span></> },
                  { value: 'list', title: t('ui_channels.list_view'), label: <><UnorderedListOutlined /><span className="channel-sr-only">{t('ui_channels.list_view')}</span></> },
                ]}
                value={viewMode}
                onChange={(val) => {
                  const nextMode = val as 'list' | 'card';
                  setViewMode(nextMode);
                  localStorage.setItem('channels_view_mode', val as string);
                  setCurrentPage(1);
                  setPageSize(nextMode === 'card' ? 24 : 20);
                }}
              />
              <Input.Search
                aria-label={t('channels.name_or_aid')}
                placeholder={t('channels.name_or_aid')}
                allowClear
                onSearch={setSearchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                style={{ width: 160 }}
              />
              <Input.Search
                aria-label={t('channels.model_or_mid')}
                placeholder={t('channels.model_or_mid')}
                allowClear
                value={modelLocateQuery}
                onChange={(e) => setModelLocateQuery(e.target.value)}
                style={{ width: 240 }}
              />
              <Button
                icon={<CheckSquareOutlined />}
                type={isBatchEditMode ? 'primary' : 'default'}
                danger={isBatchEditMode}
                onClick={() => {
                  setIsBatchEditMode(!isBatchEditMode);
                  if (isBatchEditMode) setSelectedRowKeys([]);
                }}
              >
                {isBatchEditMode ? t('common.exit_selection') : t('common.edit_selection')}
              </Button>
              <Button type="default" icon={<ApartmentOutlined />} onClick={() => navigate(`/${adminPath}/channels/model-display`)}>{t('channels.display_models')}</Button>
              <Button type="primary" icon={<PlusOutlined />} onClick={handleAdd}>{t('channels.add_channel')}</Button>
            </Space>
          </div>

          <div style={{
            backgroundColor: isLight ? 'rgba(0, 0, 0, 0.04)' : 'rgba(255, 255, 255, 0.04)',
            padding: '12px 16px',
            borderRadius: 8,
            marginBottom: 16,
            border: isLight ? '1px solid rgba(0, 0, 0, 0.06)' : '1px solid rgba(255, 255, 255, 0.08)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}>
            <div className="channel-filter-row" style={{ display: 'flex', alignItems: 'center', padding: 0 }}>
              <Text type="secondary" style={{ width: 80, flexShrink: 0, fontSize: 13 }}>{t('channels.category_label')}</Text>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, flexGrow: 1 }}>
                {([
                  { key: 'all' as const, label: t('common.all'), count: statusScopedChannels.length },
                  ...categories.map(c => ({
                    key: c.id,
                    label: c.name,
                    count: statusScopedChannels.filter(ch => Number(ch.category_id) === Number(c.id)).length,
                  })),
                  {
                    key: 'unclassified' as const,
                    label: t('common.unclassified'),
                    count: statusScopedChannels.filter(ch => !ch.category_id || Number(ch.category_id) === 0).length,
                  },
                ] as { key: number | 'all' | 'unclassified'; label: string; count: number }[]).map(item => {
                  const selected = categoryFilter === item.key;
                  return (
                    <button
                      type="button" className="channel-filter" aria-pressed={selected}
                      key={String(item.key)}
                      onClick={() => setCategoryFilter(item.key)}
                      style={{
                        padding: '3px 10px',
                        borderRadius: 6,
                        fontSize: 13,
                        fontWeight: selected ? 500 : 400,
                        backgroundColor: selected ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#ffffff' : '#141414'),
                        color: selected ? (isLight ? '#ffffff' : '#09090b') : (isLight ? '#52525b' : 'rgba(255, 255, 255, 0.65)'),
                        border: selected ? (isLight ? '1px solid #18181b' : '1px solid #f4f4f5') : (isLight ? '1px solid rgba(0, 0, 0, 0.08)' : '1px solid rgba(255, 255, 255, 0.12)'),
                        cursor: 'pointer',
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: 6,
                        transition: 'all 0.15s ease',
                      }}
                    >
                      {item.label}
                      <span style={{ opacity: 0.6, fontSize: 11 }}>{item.count}</span>
                    </button>
                  );
                })}
                <Tooltip title={t('common.manage', '管理')}>
                  <Button
                    aria-label={t('ui_channels.manage_categories')}
                    type="text"
                    size="small"
                    icon={<SettingOutlined style={{ color: isLight ? '#71717a' : '#a1a1aa' }} />}
                    onClick={() => setIsCategoryManagerVisible(true)}
                    style={{ marginLeft: 8 }}
                  />
                </Tooltip>
              </div>
            </div>

            {(() => {
              const typeCounts = {
                default: categoryScopedChannels.filter(ch => getChannelTypeKey(ch) === 'default').length,
                volcengine: categoryScopedChannels.filter(ch => getChannelTypeKey(ch) === 'volcengine').length,
                ha: categoryScopedChannels.filter(ch => getChannelTypeKey(ch) === 'ha').length,
                comfyui: categoryScopedChannels.filter(ch => getChannelTypeKey(ch) === 'comfyui').length,
              };
              const typeOptions = (
                [
                  { key: 'all' as const, label: t('common.all'), count: categoryScopedChannels.length },
                  { key: 'default' as const, label: t('ui_channels.preset'), count: typeCounts.default },
                  { key: 'volcengine' as const, label: t('models.sys_names.encapsulation'), count: typeCounts.volcengine },
                  { key: 'comfyui' as const, label: 'ComfyUI', count: typeCounts.comfyui },
                  { key: 'ha' as const, label: t('ui_channels.high_availability'), count: typeCounts.ha },
                ] as { key: 'all' | 'default' | 'volcengine' | 'ha' | 'comfyui'; label: string; count: number }[]
              ).filter((item) => item.key === 'all' || item.count > 0);

              if (typeOptions.length <= 1) return null;

              return (
                <div className="channel-filter-row" style={{ display: 'flex', alignItems: 'center', padding: 0 }}>
                  <Text type="secondary" style={{ width: 80, flexShrink: 0, fontSize: 13 }}>{t('ui_channels.channel_type')}</Text>
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, flexGrow: 1 }}>
                    {typeOptions.map((item) => {
                      const selected = typeFilter === item.key;
                      return (
                        <button
                          type="button" className="channel-filter" aria-pressed={selected}
                          key={item.key}
                          onClick={() => setTypeFilter(item.key)}
                          style={{
                            padding: '3px 10px',
                            borderRadius: 6,
                            fontSize: 13,
                            fontWeight: selected ? 500 : 400,
                            backgroundColor: selected ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#ffffff' : '#141414'),
                            color: selected ? (isLight ? '#ffffff' : '#09090b') : (isLight ? '#52525b' : 'rgba(255, 255, 255, 0.65)'),
                            border: selected ? (isLight ? '1px solid #18181b' : '1px solid #f4f4f5') : (isLight ? '1px solid rgba(0, 0, 0, 0.08)' : '1px solid rgba(255, 255, 255, 0.12)'),
                            cursor: 'pointer',
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: 6,
                            transition: 'all 0.15s ease',
                          }}
                        >
                          {item.label}
                          <span style={{ opacity: 0.6, fontSize: 11 }}>{item.count}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              );
            })()}
          </div>

          {isBatchEditMode && (
            <div style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              flexWrap: 'wrap',
              gap: 8,
              padding: '8px 14px',
              marginBottom: 12,
              borderRadius: 8,
              backgroundColor: isLight ? '#e6f4ff' : '#111b26',
              border: isLight ? '1px solid #91caff' : '1px solid #154173',
            }}>
              <Space wrap size={10} style={{ alignItems: 'center' }}>
                <Button
                  size="small"
                  onClick={() => {
                    const ids = currentPageChannels.map(c => c.id);
                    setSelectedRowKeys(prev => Array.from(new Set([...prev.map(k => Number(k)), ...ids])));
                  }}
                >
                  {t('common.select_all')}
                </Button>
                <Button size="small" disabled={selectedRowKeys.length === 0} onClick={() => setSelectedRowKeys([])}>
                  {t('assets.cancel_selection')}
                </Button>
                <Text strong style={{ fontSize: 13, color: isLight ? '#0958d9' : '#1677ff', marginLeft: 4 }}>
                  {t('channels.selected_number', { count: selectedRowKeys.length })}
                </Text>
              </Space>
              <Space wrap size={8}>
                <Select
                  aria-label={t('ui_channels.change_category')}
                  key={batchCategoryKey}
                  size="small"
                  placeholder={t('ui_channels.change_category')}
                  style={{ width: 140 }}
                  disabled={selectedRowKeys.length === 0 || batchLoading}
                  options={[
                    { label: t('common.unclassified'), value: 0 },
                    ...activeCategories.map(c => ({ label: c.name, value: c.id })),
                  ]}
                  onChange={(value) => {
                    handleBatchChangeCategory(value === 0 ? null : value);
                    setBatchCategoryKey(k => k + 1);
                  }}
                />
                <Button size="small" type="primary" icon={<CheckCircleOutlined />} disabled={selectedRowKeys.length === 0} loading={batchLoading} onClick={() => handleBatchChangeStatus(1)}>
                  {t('ui_channels.enable_tip')}
                </Button>
                <Button size="small" icon={<StopOutlined />} disabled={selectedRowKeys.length === 0} loading={batchLoading} onClick={() => handleBatchChangeStatus(0)}>
                  {t('ui_channels.disable_tip')}
                </Button>
                <Popconfirm
                  title={t('ui_channels.delete_groups')}
                  description={t('ui_channels.delete_groups_warning', { total: selectedRowKeys.length })}
                  onConfirm={handleBatchDelete}
                  okText={t('assets.confirm_delete')}
                  cancelText={t('common.cancel')}
                  okButtonProps={{ danger: true, loading: batchLoading }}
                  disabled={selectedRowKeys.length === 0}
                >
                  <Button size="small" danger type="primary" icon={<DeleteOutlined />} disabled={selectedRowKeys.length === 0} loading={batchLoading}>
                    {t('assets.batch_delete')}
                  </Button>
                </Popconfirm>
              </Space>
            </div>
          )}

          {screens.xs ? (
            <MobileCardList
              dataSource={currentPageChannels}
              loading={loading}
              rowKey="id"
              pagination={listPagination({
                current: currentPage,
                pageSize,
                total: filteredChannels.length,
                onChange: onPageChange,
              })}
              renderCard={(record: any) => {
                const groups = record.user_groups;
                const excludeGroups = record.exclude_user_groups;
                return (
                  <MobileCard
                    title={
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                        {isBatchEditMode && (
                          <Checkbox
                            aria-label={record.name}
                            checked={batchChecked(record.id)}
                            onClick={(e) => e.stopPropagation()}
                            onChange={(e) => toggleBatchKey(record.id, e.target.checked)}
                          />
                        )}
                        <Text strong>{record.name}</Text>
                      </div>
                    }
                    extra={
                      <Space size={6} style={{ color: record.status === 1 ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#a1a1aa' : '#71717a') }}>
                        <div style={{ width: 6, height: 6, borderRadius: '50%', backgroundColor: record.status === 1 ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#d4d4d8' : '#3f3f46') }} />
                        <span style={{ fontSize: 12 }}>{record.status === 1 ? t('common.enabled') : t('common.disabled')}</span>
                      </Space>
                    }
                  >
                    {record.group_aid && <CardRow label="AID"><Text type="secondary">{record.group_aid}</Text></CardRow>}
                    <CardRow label={t('ui_channels.user_levels')}>
                      {excludeGroups && excludeGroups.length > 0 ? (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4, alignItems: 'center' }}>
                          <Tag style={{ borderRadius: 4, margin: 0, fontSize: 11, background: isLight ? '#18181b' : '#f4f4f5', color: isLight ? '#ffffff' : '#18181b', border: 'none', fontWeight: 600 }}>{t('channels.exclude_mode')}</Tag>
                          {excludeGroups.map((id: string) => {
                            const meta = resolveUserLevelMeta(id);
                            return <Tag key={id} style={{ borderRadius: 4, margin: 0, fontSize: 11, background: 'transparent', color: (!meta.exists || meta.isDisabled) ? (isLight ? '#a1a1aa' : '#71717a') : (isLight ? '#71717a' : '#a1a1aa'), border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46' }}>{meta.tagText}</Tag>;
                          })}
                        </div>
                      ) : (!groups || groups.length === 0) ? (
                        <Tag style={{ borderRadius: 4, margin: 0, fontSize: 11, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)', fontWeight: 500 }}>{t('ui_channels.all_levels')}</Tag>
                      ) : (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                          {groups.map((id: string) => {
                            const meta = resolveUserLevelMeta(id);
                            const isInvalid = !meta.exists || meta.isDisabled;
                            return <Tag key={id} style={{ borderRadius: 4, margin: 0, fontSize: 11, background: isInvalid ? 'transparent' : (isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)'), color: isInvalid ? (isLight ? '#a1a1aa' : '#71717a') : (isLight ? '#27272a' : '#e4e4e7'), border: isInvalid ? (isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46') : (isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)') }}>{meta.tagText}</Tag>;
                          })}
                        </div>
                      )}
                    </CardRow>
                    <CardRow label={t('ui_channels.bound_models')}>
                      {renderBoundModels(record)}
                    </CardRow>
                    <CardRow label={t('ui_channels.selected_upstream')}>
                      {record.provider_type === 'high_availability_group' ? (
                        <Text>{activePlugins['high_availability_channel']
                          ? t('ui_channels.ha_info', { info: selectedTargetIds(parseChannelConfig(record)).length })
                          : t('ui_channels.ha_off')}</Text>
                      ) : record.provider_type === 'volcengine' ? (
                        (() => {
                          const { name, baseUrl } = resolveVolcEnhanceUpstream(record);
                          return (
                            <Space size={4} wrap>
                              <Tag style={{ borderRadius: 4, margin: 0, fontSize: 10, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>{t('models.sys_names.encapsulation')}</Tag>
                              <Text style={{ fontSize: 12 }}>
                                {name}{baseUrl ? ` (${baseUrl})` : ''}
                              </Text>
                            </Space>
                          );
                        })()
                      ) : record.provider_type === 'comfyui' ? (
                        (() => {
                          const { name, baseUrl } = resolveComfyuiUpstream(record);
                          return (
                            <Space size={4} wrap>
                              <Tag style={{ borderRadius: 4, margin: 0, fontSize: 10, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>ComfyUI</Tag>
                              <Text style={{ fontSize: 12 }}>
                                {name}{baseUrl ? ` (${baseUrl})` : ''}
                              </Text>
                            </Space>
                          );
                        })()
                      ) : record.preset_id ? (
                        (() => {
                          const preset = presets.find(p => p.id === record.preset_id);
                          const presetDisabled = preset && (preset.status ?? 1) !== 1;
                          return (
                            <Space size={4} wrap>
                              <Tag style={{ borderRadius: 4, margin: 0, fontSize: 10, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>{t('ui_channels.preset')}</Tag>
                              {presetDisabled && <Tag style={{ borderRadius: 4, margin: 0, fontSize: 10, background: 'transparent', color: isLight ? '#a1a1aa' : '#71717a', border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46' }}>{t('ui_channels.upstream_off')}</Tag>}
                              <Text style={{ fontSize: 12 }}>
                                {preset?.name || t('ui_channels.unknown_preset')} ({preset?.yid ? `YID: ${preset.yid}` : `ID: ${record.preset_id}`})
                              </Text>
                            </Space>
                          );
                        })()
                      ) : (
                        <Text type="secondary">-</Text>
                      )}
                    </CardRow>
                    <CardRow label={t('channels.order_label')}>
                      <div style={{ display: 'flex', alignItems: 'center' }}>
                        <Text
                          editable={{
                            tooltip: false,
                            text: String(record.sort_order ?? 0),
                            onChange: (val) => {
                              const num = parseInt(val.trim(), 10);
                              handleUpdateSortOrder(record.id, isNaN(num) ? 0 : num);
                            },
                          }}
                          style={{
                            fontFamily: 'monospace',
                            fontSize: 12,
                            fontWeight: 600,
                            color: (record.sort_order ?? 0) > 0 ? '#1677ff' : undefined,
                          }}
                        >
                          {record.sort_order ?? 0}
                        </Text>
                      </div>
                    </CardRow>
                    <CardRow label={t('channels.category_label')}>
                      {resolveCategoryName(record.category_id) ? (
                        <Tag style={{ margin: 0 }}>{resolveCategoryName(record.category_id)}</Tag>
                      ) : (
                        <Text type="secondary">-</Text>
                      )}
                    </CardRow>
                    <CardRow label={t('channels.priority')}>
                      <Text type="secondary">{record.priority || 0}</Text>
                    </CardRow>

                    <CardRow label={t('ui_channels.activity')}>
                      <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: 1 }}>
                      <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_channels.edited')} {formatChannelTime(record.updated_at || record.created_at)}</Text>
                      <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_channels.used')} {record.last_used_at ? formatChannelTime(record.last_used_at) : t('ui_channels.never_used')}</Text>
                      </div>
                    </CardRow>

                    {/* 熔断状态可视化（仅 HA 渠道且有熔断时显示） */}
                    {record.provider_type === 'high_availability_group' && (() => {
                      const meltdown = meltdownMap[record.id];
                      const open = openCircuits(meltdown);
                      if (!open.length) return <Text type="secondary">{observedAt(meltdown)}</Text>;
                      return (
                        <div style={{
                          background: isLight ? 'rgba(255, 77, 79, 0.04)' : 'rgba(255, 77, 79, 0.08)',
                          borderRadius: 6,
                          padding: '8px 10px',
                          margin: '4px 0',
                          border: isLight ? '1px solid rgba(255, 77, 79, 0.12)' : '1px solid rgba(255, 77, 79, 0.2)',
                        }}>
                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 6 }}>
                            <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                              <div className="meltdown-pulse-dot" style={{ width: 7, height: 7, borderRadius: '50%', backgroundColor: '#ff4d4f', flexShrink: 0 }} />
                              <Text style={{ fontSize: 12, color: '#ff4d4f', fontWeight: 500 }}>
                                <ThunderboltOutlined style={{ marginRight: 3 }} />
                                {t('ui_channels.circuit_open')} {open.length} · {observedAt(meltdown)}
                              </Text>
                            </div>
                            <Popconfirm
                              title={t('ui_channels.reset_all')}
                              description={t('ui_channels.reset_scope')}
                              onConfirm={() => handleResetMeltdown(record.id)}
                              okText={t('channels.simulator.reset')}
                              cancelText={t('common.cancel')}
                            >
                              <Button
                                type="link"
                                size="small"
                                danger
                                loading={meltdownLoading[record.id]}
                                icon={<ReloadOutlined />}
                                style={{ padding: 0, fontSize: 12, height: 20 }}
                              >
                                {t('ui_channels.reset_circuit')}
                              </Button>
                            </Popconfirm>
                          </div>
                          {open.map(sub => (
                            <div key={sub.config_id} style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', fontSize: 12, padding: '2px 0' }}>
                              <Text style={{ fontSize: 12, color: isLight ? 'rgba(0,0,0,0.65)' : 'rgba(255,255,255,0.65)' }} ellipsis>
                                {sub === meltdown?.channel_meltdown ? t('ui_channels.main_channel') : presets.find(p => p.id === sub.config_id)?.name || t('ui_channels.preset_id', { id: sub.config_id })}
                              </Text>
                              <Tag style={{ borderRadius: 4, margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '16px', background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>
                                {sub.probing ? t('ui_channels.probing') : sub.remaining_seconds > 0 ? t('ui_channels.remaining', { seconds: sub.remaining_seconds }) : t('ui_channels.awaiting_probe')}
                              </Tag>
                            </div>
                          ))}
                        </div>
                      );
                    })()}

                    <CardActions>
                      <Tooltip title={record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')}>
                        <Button
                          aria-label={(record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')) + ' · ' + record.name}
                          type="text"
                          size="small"
                          icon={record.status === 1
                            ? <PlayCircleOutlined style={{ color: isLight ? '#18181b' : '#f4f4f5' }} />
                            : <StopOutlined style={{ color: isLight ? '#a1a1aa' : '#71717a' }} />}
                          onClick={() => handleToggleStatus(record)}
                        />
                      </Tooltip>
                      {record.provider_type === 'high_availability_group' && (
                        <Tooltip title={circuitAction(t, meltdownMap[record.id])}>
                          <Button
                            aria-label={circuitAction(t, meltdownMap[record.id]) + ' · ' + record.name}
                            type="text"
                            size="small"
                            icon={<ReloadOutlined style={{ color: isLight ? '#52525b' : '#a1a1aa' }} />}
                            onClick={() => handleResetMeltdown(record.id)}
                            loading={meltdownLoading[record.id]}
                          />
                        </Tooltip>
                      )}
                      <Tooltip title={t('common.test')}>
                        <Button aria-label={t('common.test') + ' · ' + record.name} type="text" size="small" icon={<ExperimentOutlined />} onClick={() => handleTest(record)} />
                      </Tooltip>
                      <Tooltip title={t('channels.simulate_billing_short', '计费模拟')}>
                        <Button aria-label={t('channels.simulate_billing_short') + ' · ' + record.name} type="text" size="small" icon={<CalculatorOutlined />} onClick={() => setSimulatingChannel(record)} />
                      </Tooltip>
                      <Tooltip title={t('ui_channels.reset_unsupported')}>
                        <Button disabled aria-label={t('ui_channels.reset_unsupported')} type="text" size="small" icon={<ClearOutlined />} />
                      </Tooltip>
                      <Tooltip title={t('common.edit')}>
                        <Button aria-label={t('common.edit') + ' · ' + record.name} type="text" size="small" icon={<EditOutlined />} onClick={() => handleEdit(record)} />
                      </Tooltip>
                      <Tooltip title={t('common.delete')}>
                        <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
                          <Button aria-label={t('common.delete') + ' · ' + record.name} type="text" size="small" icon={<DeleteOutlined />} danger />
                        </Popconfirm>
                      </Tooltip>
                    </CardActions>
                  </MobileCard>
                );
              }}
            />
          ) : viewMode === 'list' ? (
            <TableStickyHorizontalScroll isLight={isLight}>
              <Table
                className="channel-groups-table compact-table"
                size="small"
                dataSource={filteredChannels}
                columns={columns}
                rowKey="id"
                loading={loading}
                pagination={listPagination({
                  current: currentPage,
                  pageSize,
                  total: filteredChannels.length,
                  onChange: onPageChange,
                })}
                scroll={{ x: 1540 }}
                rowSelection={isBatchEditMode ? {
                  getCheckboxProps: record => ({ 'aria-label': record.name }),
                  selectedRowKeys,
                  preserveSelectedRowKeys: true,
                  onChange: (keys) => setSelectedRowKeys(keys),
                } : undefined}
              />
            </TableStickyHorizontalScroll>
          ) : (
            <List
              className="channels-grid-list"
              dataSource={filteredChannels}
              loading={loading}
              pagination={listPagination({
                current: currentPage,
                pageSize,
                total: filteredChannels.length,
                pageSizeOptions: ['24', '48', '72', '96'],
                size: 'small',
                onChange: onPageChange,
              })}
              renderItem={(record: Channel) => {
                const groups = record.user_groups || [];
                const excludeGroups = record.exclude_user_groups || [];
                const resolveName = (idStr: string) => resolveUserLevelMeta(idStr).tagText;
                const levelIds = excludeGroups.length > 0 ? excludeGroups : groups;
                const levelMode = excludeGroups.length > 0 ? 'exclude' : (!groups.length ? 'all' : 'allow');
                const visibleLevels = levelIds.slice(0, 2);
                const moreLevels = levelIds.length - visibleLevels.length;

                const isHa = record.provider_type === 'high_availability_group';
                const meltdown = isHa ? meltdownMap[record.id] : undefined;
                const open = openCircuits(meltdown);
                const hasMeltdown = open.length > 0;
                const categoryName = resolveCategoryName(record.category_id);

                let upstreamTag: React.ReactNode = (
                  <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4 }}>{t('ui_channels.no_upstream')}</Tag>
                );
                if (isHa) {
                  const parsed = parseChannelConfig(record);
                  const subIds = parsed.sub_channels || [];
                  const boundChannels = subIds.map((id: any) => {
                    const p = presets.find((x: any) => x.id === id);
                    return p ? `- ${p.name} (YID: ${p.yid || t('rate_display.none')})` : '- ' + t('ui_channels.unknown_channel', { id });
                  });
                  const tip = boundChannels.length > 0
                    ? t('ui_channels.ha_links', { names: boundChannels.join('\n') })
                    : t('ui_channels.empty_ha');
                  upstreamTag = (
                    <Tooltip title={<div style={{ whiteSpace: 'pre-wrap' }}>{tip}</div>}>
                      <Tag style={{
                        margin: 0,
                        padding: '0 5px',
                        fontSize: 10,
                        lineHeight: '18px',
                        borderRadius: 4,
                        background: activePlugins['high_availability_channel'] ? (isLight ? '#18181b' : '#f4f4f5') : 'transparent',
                        color: activePlugins['high_availability_channel'] ? (isLight ? '#ffffff' : '#18181b') : (isLight ? '#71717a' : '#a1a1aa'),
                        border: activePlugins['high_availability_channel'] ? 'none' : (isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46'),
                        fontWeight: 600
                      }}>
                        {activePlugins['high_availability_channel'] ? t('ui_channels.ha_info', { info: subIds.length }) : t('ui_channels.ha_off')}
                      </Tag>
                    </Tooltip>
                  );
                } else if (record.provider_type === 'volcengine') {
                  const { name, baseUrl } = resolveVolcEnhanceUpstream(record);
                  upstreamTag = (
                    <Tooltip title={<div style={{ whiteSpace: 'pre-wrap' }}>{baseUrl ? t('ui_channels.wrapper_details', { name, url: baseUrl }) : t('ui_channels.wrapper', { name })}</div>}>
                      <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>{t('models.sys_names.encapsulation')}</Tag>
                    </Tooltip>
                  );
                } else if (record.provider_type === 'comfyui') {
                  const { name, baseUrl } = resolveComfyuiUpstream(record);
                  upstreamTag = (
                    <Tooltip title={<div style={{ whiteSpace: 'pre-wrap' }}>{baseUrl ? `ComfyUI: ${name}\n${baseUrl}` : `ComfyUI: ${name}`}</div>}>
                      <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>ComfyUI</Tag>
                    </Tooltip>
                  );
                } else if (record.preset_id) {
                  const preset = presets.find(p => p.id === record.preset_id);
                  const presetDisabled = preset && (preset.status ?? 1) !== 1;
                  upstreamTag = (
                    <Tooltip title={preset ? t('ui_channels.preset_info', { name: preset.name, id: preset.yid || t('rate_display.none'), status: presetDisabled ? ' · ' + t('common.disabled') : '' }) : t('ui_channels.unknown_preset')}>
                      <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: presetDisabled ? 'transparent' : (isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)'), color: presetDisabled ? (isLight ? '#a1a1aa' : '#71717a') : (isLight ? '#18181b' : '#f4f4f5'), border: presetDisabled ? (isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46') : (isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)') }}>
                        {presetDisabled ? t('ui_channels.upstream_off') : t('ui_channels.preset')}
                      </Tag>
                    </Tooltip>
                  );
                }

                return (
                  <List.Item style={{ height: '100%', marginBottom: 0, width: '100%' }}>
                    <Card
                      className={`channel-dash-card${record.status === 0 ? ' channel-card-disabled' : ''}`}
                      onDoubleClick={() => { if (!isBatchEditMode) handleEdit(record); }}
                      style={{
                        background: isLight ? '#fff' : '#1a1a1a',
                        borderRadius: 8,
                        border: isLight ? '1px solid #d4d4d8' : '1px solid rgba(255, 255, 255, 0.1)',
                        boxShadow: 'none',
                        display: 'flex',
                        flexDirection: 'column',
                        width: '100%',
                        height: '100%',
                        ...(hasMeltdown ? { borderLeft: '3px solid #ff4d4f' } : {}),
                      }}
                      styles={{ body: { padding: '10px 12px', display: 'flex', flexDirection: 'column', gap: 6, flex: 1 } }}
                    >
                      {/* 头部：状态 + 名称 */}
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6, minHeight: 24 }}>
                        {isBatchEditMode && (
                          <Checkbox
                            aria-label={record.name}
                            checked={batchChecked(record.id)}
                            onClick={(e) => e.stopPropagation()}
                            onChange={(e) => toggleBatchKey(record.id, e.target.checked)}
                          />
                        )}
                        <Tooltip title={record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')}>
                          <button
                            type="button"
                            className="channel-state-dot"
                            onClick={(e) => { e.stopPropagation(); handleToggleStatus(record); }}
                            style={{
                              width: 8,
                              height: 8,
                              borderRadius: '50%',
                              border: 'none',
                              padding: 0,
                              flexShrink: 0,
                              cursor: 'pointer',
                              backgroundColor: record.status === 1 ? (isLight ? '#18181b' : '#f4f4f5') : (isLight ? '#d1d5db' : 'rgba(255,255,255,0.28)'),
                            }}
                            aria-label={(record.status === 1 ? t('ui_channels.disable_tip') : t('ui_channels.enable_tip')) + ' · ' + record.name}
                          />
                        </Tooltip>
                        <Tooltip title={t('ui_channels.edit_name', { name: record.name, detail: record.group_aid ? ` · AID ${record.group_aid}` : '' })}>
                          <Text
                            role="button" tabIndex={0} onKeyDown={activateWithKeyboard} aria-label={t('common.edit') + ' · ' + record.name}
                            strong
                            onClick={() => handleEdit(record)}
                            style={{
                              flex: 1,
                              minWidth: 0,
                              fontSize: 13,
                              lineHeight: '20px',
                              whiteSpace: 'nowrap',
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              color: isLight ? '#111827' : '#f3f4f6',
                              cursor: 'pointer',
                            }}
                          >
                            {record.name}
                          </Text>
                        </Tooltip>
                      </div>

                      {/* 标签行：上游 + 绑定模型 + 等级 */}
                      <div style={{ display: 'flex', alignItems: 'center', gap: 4, flexWrap: 'wrap', minHeight: 20 }}>
                        {upstreamTag}
                        {renderBoundModels(record, true)}
                        {levelMode === 'all' ? (
                          <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#18181b' : '#f4f4f5', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>{t('ui_channels.all_levels')}</Tag>
                        ) : (
                          <>
                            {levelMode === 'exclude' && (
                              <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: isLight ? '#18181b' : '#f4f4f5', color: isLight ? '#ffffff' : '#18181b', border: 'none', fontWeight: 600 }}>{t('channels.exclude_mode')}</Tag>
                            )}
                            {visibleLevels.map((id: string) => {
                              const meta = resolveUserLevelMeta(id);
                              const isInvalid = !meta.exists || meta.isDisabled;
                              return (
                                <Tooltip key={id} title={meta.tagText}>
                                  <Tag
                                    style={{
                                      margin: 0,
                                      padding: '0 5px',
                                      fontSize: 10,
                                      lineHeight: '18px',
                                      borderRadius: 4,
                                      maxWidth: isInvalid ? 110 : 72,
                                      overflow: 'hidden',
                                      textOverflow: 'ellipsis',
                                      background: (levelMode === 'exclude' || isInvalid) ? 'transparent' : (isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)'),
                                      color: isInvalid ? (isLight ? '#a1a1aa' : '#71717a') : (levelMode === 'exclude' ? (isLight ? '#71717a' : '#a1a1aa') : (isLight ? '#27272a' : '#e4e4e7')),
                                      border: (levelMode === 'exclude' || isInvalid) ? (isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46') : (isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)')
                                    }}
                                  >
                                    {meta.tagText}
                                  </Tag>
                                </Tooltip>
                              );
                            })}
                            {moreLevels > 0 && (
                              <Tooltip title={levelIds.slice(2).map(resolveName).join('、')}>
                                <Tag style={{ margin: 0, padding: '0 5px', fontSize: 10, lineHeight: '18px', borderRadius: 4, background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.06)', color: isLight ? '#71717a' : '#a1a1aa', border: isLight ? '1px solid #e4e4e7' : '1px solid rgba(255,255,255,0.1)' }}>+{moreLevels}</Tag>
                              </Tooltip>
                            )}
                          </>
                        )}
                      </div>

                      {/* 元信息一行 */}
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          gap: 6,
                          fontSize: 11,
                          color: isLight ? 'rgba(0,0,0,0.4)' : 'rgba(255,255,255,0.4)',
                          lineHeight: 1.2,
                          minHeight: 16,
                        }}
                      >
                        <span>{t('channels.priority')} {record.priority || 0}</span>
                        <span style={{ opacity: 0.45 }}>·</span>
                        <span
                          style={{ display: 'inline-flex', alignItems: 'center', gap: 3 }}
                          onClick={(e) => e.stopPropagation()}
                        >
                          <span>{t('ui_channels.sort')}</span>
                          <Text
                            editable={{
                              tooltip: false,
                              text: String(record.sort_order ?? 0),
                              onChange: (newVal) => {
                                const num = parseInt(newVal.trim(), 10);
                                handleUpdateSortOrder(record.id, isNaN(num) ? 0 : num);
                              },
                            }}
                            style={{
                              fontFamily: 'monospace',
                              fontSize: 11,
                              fontWeight: 600,
                              padding: '0 5px',
                              borderRadius: 4,
                              background: (record.sort_order ?? 0) > 0 ? 'rgba(59, 130, 246, 0.08)' : 'rgba(128, 128, 128, 0.06)',
                              color: (record.sort_order ?? 0) > 0 ? '#2563eb' : 'var(--text-secondary, #8c8c8c)',
                              border: (record.sort_order ?? 0) > 0 ? '1px solid rgba(59, 130, 246, 0.2)' : '1px solid rgba(128, 128, 128, 0.15)',
                              cursor: 'pointer',
                              lineHeight: '16px',
                            }}
                          >
                            {record.sort_order ?? 0}
                          </Text>
                        </span>
                        {categoryName && (
                          <>
                            <span style={{ opacity: 0.45 }}>·</span>
                            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: 72 }}>{categoryName}</span>
                          </>
                        )}
                      </div>

                      {isHa && <Text type="secondary" style={{ fontSize: 11 }}>{observedAt(meltdown)}</Text>}
                      {hasMeltdown && (
                        <div
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: 6,
                            background: isLight ? 'rgba(255,77,79,0.05)' : 'rgba(255,77,79,0.1)',
                            borderRadius: 6,
                            padding: '4px 8px',
                          }}
                        >
                          <div style={{ display: 'flex', alignItems: 'center', gap: 5, minWidth: 0 }}>
                            <div className="meltdown-pulse-dot" style={{ width: 6, height: 6, borderRadius: '50%', backgroundColor: '#ff4d4f', flexShrink: 0 }} />
                            <Text style={{ fontSize: 11, color: '#ff4d4f', fontWeight: 500 }} ellipsis>
                              {t('ui_channels.circuit_open')} {open.length}
                            </Text>
                          </div>
                          <Popconfirm
                            title={t('ui_channels.reset_targets')}
                            onConfirm={() => handleResetMeltdown(record.id)}
                            okText={t('channels.simulator.reset')}
                            cancelText={t('common.cancel')}
                          >
                            <Button type="link" size="small" danger loading={meltdownLoading[record.id]} style={{ padding: 0, height: 18, fontSize: 11 }}>
                              {t('channels.simulator.reset')}
                            </Button>
                          </Popconfirm>
                        </div>
                      )}

                      {/* 底栏：AID + 操作 */}
                      <div
                        className="channel-dash-actions"
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 6,
                          marginTop: 'auto',
                          paddingTop: 6,
                          borderTop: isLight ? '1px solid rgba(0,0,0,0.06)' : '1px solid rgba(255,255,255,0.08)',
                        }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <Text
                          type="secondary"
                          style={{
                            flex: 1,
                            minWidth: 0,
                            fontSize: 11,
                            fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                            opacity: 0.75,
                            overflow: 'hidden',
                            textOverflow: 'ellipsis',
                            whiteSpace: 'nowrap',
                            margin: 0,
                          }}
                        >
                          {record.group_aid ? `AID ${record.group_aid}` : '—'}
                        </Text>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
                          {isHa && (
                            <Tooltip title={circuitAction(t, meltdownMap[record.id])}>
                              <Button
                                aria-label={circuitAction(t, meltdownMap[record.id]) + ' · ' + record.name}
                                className="channel-dash-action-btn"
                                type="text"
                                size="small"
                                icon={<ReloadOutlined style={{ fontSize: 12, color: isLight ? '#52525b' : '#a1a1aa' }} />}
                                loading={meltdownLoading[record.id]}
                                onClick={() => handleResetMeltdown(record.id)}
                              />
                            </Tooltip>
                          )}
                          <Tooltip title={t('common.test')}>
                            <Button
                              aria-label={t('common.test') + ' · ' + record.name}
                              className="channel-dash-action-btn"
                              type="text"
                              size="small"
                              icon={<ExperimentOutlined style={{ fontSize: 12 }} />}
                              onClick={() => handleTest(record)}
                            />
                          </Tooltip>
                          <Tooltip title={t('channels.simulate_billing_short', '计费模拟')}>
                            <Button
                              aria-label={t('channels.simulate_billing_short') + ' · ' + record.name}
                              className="channel-dash-action-btn"
                              type="text"
                              size="small"
                              icon={<CalculatorOutlined style={{ fontSize: 12 }} />}
                              onClick={() => setSimulatingChannel(record)}
                            />
                          </Tooltip>
                          <Tooltip title={t('ui_channels.reset_unsupported')}>
                            <Button disabled aria-label={t('ui_channels.reset_unsupported')}
                              className="channel-dash-action-btn"
                              type="text"
                              size="small"
                              icon={<ClearOutlined style={{ fontSize: 12 }} />}
                            />
                          </Tooltip>
                          <Tooltip title={t('common.edit')}>
                            <Button
                              aria-label={t('common.edit') + ' · ' + record.name}
                              className="channel-dash-action-btn"
                              type="text"
                              size="small"
                              icon={<EditOutlined style={{ fontSize: 12 }} />}
                              onClick={() => handleEdit(record)}
                            />
                          </Tooltip>
                          <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
                            <Tooltip title={t('common.delete')}>
                              <Button
                                aria-label={t('common.delete') + ' · ' + record.name}
                                className="channel-dash-action-btn"
                                type="text"
                                size="small"
                                danger
                                icon={<DeleteOutlined style={{ fontSize: 12 }} />}
                              />
                            </Tooltip>
                          </Popconfirm>
                        </div>
                      </div>
                    </Card>
                  </List.Item>
                );
              }}
            />
          )}
        </div>
      ) : (
        <div className="channel-editor">
          <div className="model-editor-header">
            <Button onClick={handleCloseModal} disabled={submitting}>{t('common.back')}</Button>
            <Title level={3} style={{ margin: 0 }}>
              {editingChannel ? t('channels.edit_channel') : t('channels.add_channel')}
            </Title>
            {editingChannel && (
              <Button
                icon={<CalculatorOutlined />}
                onClick={() => setSimulatingChannel(editingChannel)}
                style={{ marginLeft: 'auto' }}
              >
                {t('channels.simulate_billing_short', '计费模拟')}
              </Button>
            )}
          </div>
          <div style={{ maxWidth: 1600, width: '100%' }}>
            <Spin spinning={isEditRoute && !editingChannel} size="large">
              <Form
                form={form}
                layout="vertical"
                onFinish={handleSave}
                onFinishFailed={({ errorFields }) => {
                  if (errorFields.some(field => field.name[0] === 'limits')) {
                    const details = limitsRef.current?.querySelector('details');
                    if (details) details.open = true;
                  }
                }}
                scrollToFirstError={{ block: 'center', focus: true }}
                preserve={true}
              >
              <Row gutter={24}>
                {/* 左侧基本配置栏 */}
                <Col xs={24} md={10} xl={10}>
                  <div className="model-main-pane">
                    <Form.Item
                      name="name"
                      className="channel-name-form-item"
                      colon={false}
                      labelCol={{ style: { width: '100%' } }}
                      label={
                        <div className="channel-name-label-row" style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', width: '100%', gap: 8 }}>
                          <Space size={8}>
                            <Text strong>{t('channels.name')}</Text>
                            {editingChannel?.group_aid && (
                              <Text type="secondary" style={{ fontSize: 12 }}>AID: {editingChannel.group_aid}</Text>
                            )}
                          </Space>
                          <Button
                            size="small"
                            htmlType="button"
                            icon={<ExperimentOutlined />}
                            loading={submitting}
                            onClick={handleOpenEditorAnalysis}
                            style={{
                              height: 24,
                              padding: '0 8px',
                              fontSize: 12,
                              display: 'inline-flex',
                              alignItems: 'center',
                              borderRadius: 4,
                              marginLeft: 'auto',
                              flexShrink: 0,
                            }}
                          >
                            {t('common.test')}
                          </Button>
                        </div>
                      }
                      rules={[{ required: true, whitespace: true, message: t('channels.channel_name_required') }]}
                    >
                      <Input placeholder={t('ui_channels.primary_example')} />
                    </Form.Item>

                    <Row gutter={16}>
                      <Col xs={12} sm={8}>
                        <Form.Item name="sort_order" label={<Text strong>{t('channels.order_label')}</Text>} initialValue={0}>
                          <InputNumber min={0} max={9999} style={{ width: '100%' }} placeholder={t('models.sort_order_placeholder')} />
                        </Form.Item>
                      </Col>
                      <Col xs={12} sm={10}>
                        <Form.Item name="category_id" label={<Text strong>{t('channels.category_label')}</Text>}>
                          <Select
                            allowClear
                            placeholder={t('common.select_placeholder')}
                            onChange={(v) => { categoryIdRef.current = v ?? null; }}
                            options={categories
                              .filter(c => !!c.is_active || c.id === form.getFieldValue('category_id') || c.id === editingChannel?.category_id)
                              .map(c => ({ label: c.name, value: c.id }))}
                            dropdownRender={(menu) => (
                              <>
                                {menu}
                                <Divider style={{ margin: '8px 0' }} />
                                <Button
                                  type="link"
                                  icon={<SettingOutlined />}
                                  onClick={() => setIsCategoryManagerVisible(true)}
                                  style={{ width: '100%' }}
                                >
                                  {t('common.manage')} · {t('channels.category_label')}
                                </Button>
                              </>
                            )}
                          />
                        </Form.Item>
                      </Col>
                      <Col xs={24} sm={6}>
                        <Form.Item
                          name="status"
                          label={<Text strong>{t('common.status')}</Text>}
                          valuePropName="checked"
                          getValueProps={(value) => ({ checked: (value ?? 1) === 1 })}
                          getValueFromEvent={(checked: boolean) => (checked ? 1 : 0)}
                          normalize={(value) => (value ? 1 : 0)}
                          initialValue={1}
                        >
                          <Switch aria-label={t('common.status')} checkedChildren={t('common.on')} unCheckedChildren={t('common.off')} style={{ marginTop: 4 }} />
                        </Form.Item>
                      </Col>
                    </Row>

                    <Form.Item name="provider_type" style={{ display: 'none' }}><Input /></Form.Item>
                    <Form.Item name="preset_id" style={{ display: 'none' }}><Input /></Form.Item>
                    <Form.Item name="api_key" style={{ display: 'none' }}><Input /></Form.Item>
                    <Form.Item name="base_url" style={{ display: 'none' }}><Input /></Form.Item>

                    <Form.Item shouldUpdate={(prev, curr) => 
                      prev.preset_id !== curr.preset_id || 
                      prev.provider_type !== curr.provider_type ||
                      prev.api_key !== curr.api_key
                    } noStyle>
                      {() => {
                        const providerType = form.getFieldValue('provider_type');
                        const currentPreset = form.getFieldValue('preset_id');
                        const isActive = (!mobileEditor || panelOpen) && activeRightPanel === 'presets';

                        let displayType = '';
                        let displayName = t('channels.no_selection');
                        let displayDetail: React.ReactNode = '';
                        let displayRate: React.ReactNode = null;

                        if (providerType === 'high_availability_group') {
                          displayType = t('ui_channels.ha_group');
                          displayName = t('ui_channels.virtual_ha');
                          displayDetail = t('ui_channels.linked_channels', { total: selectedSubChannelAids.length });
                        } else if (currentPreset) {
                          const preset = presets.find(p => p.id === currentPreset);
                          displayType = t('ui_channels.preset_channel');
                          displayName = preset ? preset.name : t('ui_channels.unknown_preset');
                          displayDetail = preset?.yid ? `YID: ${preset.yid}` : `ID: ${currentPreset}`;
                          if (preset) {
                            displayRate = (
                              <Space size={4} style={{ alignItems: 'center' }}>
                                {(preset.status ?? 1) !== 1 && <Tag style={{ margin: 0, borderRadius: 4, fontSize: 10, padding: '0 4px', lineHeight: '18px', background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('common.disabled')}</Tag>}
                                {renderUpstreamScheduleTags(preset, 'xs', true)}
                              </Space>
                            );
                          }
                        } else if (providerType === 'volcengine') {
                          displayType = t('models.sys_names.encapsulation');
                          const credId = configObj.volcengine_enhance_credential_id;
                          const cred = volcengineEnhanceKeys.find(k => k.id === credId);
                          displayName = cred ? cred.name : t('ui_channels.wrapper_key');
                          displayDetail = cred ? t('ui_channels.base_url', { url: cred.base_url || '-' }) : '';
                        } else if (providerType === 'comfyui') {
                          displayType = 'ComfyUI';
                          const comfyIds = parseComfyuiServerIds(configObj);
                          const dispatchName = comfyuiDispatchRules.find((r) => r.code === (configObj.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT))?.name
                            || t('ui_channels.weight_first');
                          if (comfyIds.length > 1) {
                            displayName = t('ui_channels.selected_nodes', { total: comfyIds.length });
                            displayDetail = dispatchName;
                          } else {
                            const sid = comfyIds[0];
                            const server = comfyuiServers.find(s => s.id === sid);
                            displayName = server ? server.name : (sid ? t('ui_channels.node', { id: sid }) : t('ui_channels.no_selection_nodes'));
                            displayDetail = server?.base_url ? t('ui_channels.base_url', { url: server.base_url }) : (sid ? dispatchName : '');
                          }
                        }

                        return (
                          <div className="channel-choice" data-active={isActive} data-invalid={upstreamRequired} style={{ marginBottom: 12 }}>
                            <button type="button" className="channel-choice-trigger" aria-haspopup={mobileEditor ? 'dialog' : undefined} onClick={() => openPanel('presets')} ref={upstreamTrigger} aria-invalid={upstreamRequired} aria-describedby={upstreamRequired ? "missing-upstream" : undefined}>
                              <Text strong={isActive} style={{ color: isActive ? 'var(--text)' : 'inherit' }}>
                                <span style={{ color: '#ff4d4f', marginRight: 4, fontFamily: 'SimSun, sans-serif' }}>*</span>
                                {t('channels.select_upstream_channel')}
                              </Text>
                              <span style={{ fontSize: 12, color: isActive ? 'var(--text)' : 'var(--text-secondary)' }}>
                                {displayType ? (
                                  <Tag
                                    style={{
                                      margin: 0,
                                      borderRadius: 4,
                                      background: isLight ? '#f4f4f5' : '#27272a',
                                      color: isLight ? '#18181b' : '#f4f4f5',
                                      border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}`
                                    }}
                                  >
                                    {displayType}
                                  </Tag>
                                ) : t('channels.no_selection')}

                              </span>
                            </button>
                              {upstreamRequired && <div id="missing-upstream" role="alert">{t('channels.need_upstream')}</div>}
                            {displayType && (
                              <>
                                <div style={{ marginTop: 8, padding: '6px 8px', background: isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.05)', borderRadius: 4, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                                  <span style={{ fontSize: 12, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, marginRight: 8 }}>
                                    {displayName}
                                  </span>
                                  <Space size={6} style={{ flexShrink: 0, alignItems: 'center' }}>
                                    {displayRate}
                                    <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>{displayDetail}</span>
                                    <Button
                                      aria-label={t('common.clear') + ' · ' + t('channels.select_upstream_channel')}
                                      type="text" 
                                      size="small" 
                                      icon={<CloseOutlined style={{ fontSize: 10 }} />} 
                                      style={{ width: 20, height: 20, minWidth: 20, display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--text-secondary)', margin: 0, padding: 0 }}
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        setSelectedSubChannelAids([]);
                                        if (editingChannel?.provider_type === 'high_availability_group') {
                                          setConfigObj(prev => ({ ...prev, sub_channels: [] }));
                                          return;
                                        }
                                        form.setFieldsValue({
                                          preset_id: null,
                                          provider_type: 'custom'
                                        });
                                        setConfigObj(prev => {
                                          const { volcengine_enhance_credential_id, comfyui_workflow_id, comfyui_server_id, comfyui_server_ids, comfyui_dispatch, ...rest } = prev;
                                          return rest;
                                        });
                                        setUpstreamTab('preset');
                                      }}
                                    />
                                  </Space>
                                </div>
                                {providerType === 'high_availability_group' && selectedSubChannelAids.length > 0 && (
                                  <div className="group-upstreams" onClick={e => e.stopPropagation()}>
                                    {presets
                                      .filter(p => selectedSubChannelAids.includes(p.id))
                                      .sort((a, b) => getEffectiveUpstreamSchedule(b, configObj).priority - getEffectiveUpstreamSchedule(a, configObj).priority)
                                      .map(preset => renderGroupMember(preset, false))}
                                  </div>
                                )}
                                {providerType === 'comfyui' && parseComfyuiServerIds(configObj).length > 0 && (
                                  <div style={{ marginTop: 6, display: 'flex', flexDirection: 'column', gap: 4 }} onClick={(e) => e.stopPropagation()}>
                                    {parseComfyuiServerIds(configObj).map((id) => {
                                      const s = comfyuiServers.find((x) => x.id === id);
                                      return (
                                        <div
                                          key={id}
                                          style={{
                                            display: 'flex',
                                            justifyContent: 'space-between',
                                            alignItems: 'center',
                                            padding: '4px 8px',
                                            background: isLight ? 'rgba(0,0,0,0.015)' : 'rgba(255,255,255,0.015)',
                                            borderRadius: 4,
                                            border: isLight ? '1px dashed rgba(0,0,0,0.06)' : '1px dashed rgba(255,255,255,0.06)',
                                            opacity: s && s.is_active !== 1 ? 0.75 : 1,
                                          }}
                                        >
                                          <span style={{ fontSize: 11, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                            {s?.name || t('ui_channels.node', { id })}
                                          </span>
                                          <Space size={4} style={{ flexShrink: 0, alignItems: 'center' }}>
                                            <Tag style={{ margin: 0, fontSize: 10, lineHeight: '14px', height: 16, padding: '0 4px', borderRadius: 2, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.priority_prefix')} {s?.priority ?? 0}</Tag>
                                            <Tag style={{ margin: 0, fontSize: 10, lineHeight: '14px', height: 16, padding: '0 4px', borderRadius: 2, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.weight_prefix')} {s?.weight ?? 1}</Tag>
                                            <Tooltip title={t('ui_channels.remove_node')}>
                                              <Button
                                                aria-label={t('ui_channels.remove_node') + ' · ' + (s?.name || id)}
                                                type="text"
                                                size="small"
                                                danger
                                                icon={<CloseOutlined style={{ fontSize: 10 }} />}
                                                style={{ width: 20, height: 20, minWidth: 20, display: 'flex', alignItems: 'center', justifyContent: 'center', margin: 0, padding: 0 }}
                                                onClick={(e) => {
                                                  e.stopPropagation();
                                                  const next = parseComfyuiServerIds(configObj).filter((x) => x !== id);
                                                  form.setFieldsValue({
                                                    preset_id: null,
                                                    provider_type: next.length ? 'comfyui' : 'custom',
                                                  });
                                                  setConfigObj(prev => {
                                                    const { volcengine_enhance_credential_id, comfyui_workflow_id, comfyui_server_id, comfyui_server_ids, ...rest } = prev;
                                                    return {
                                                      ...rest,
                                                      comfyui_server_ids: next,
                                                      comfyui_server_id: next[0],
                                                      comfyui_dispatch: prev.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT,
                                                    };
                                                  });
                                                }}
                                              />
                                            </Tooltip>
                                          </Space>
                                        </div>
                                      );
                                    })}
                                  </div>
                                )}
                              </>
                            )}
                          </div>
                        );
                      }}
                    </Form.Item>


                    <Form.Item label={<Text strong>{t('channels.range_title')}</Text>} style={{ marginBottom: 0 }}>
                      <Space direction="vertical" style={{ width: '100%' }} size={12}>
                        {/* Models */}
                        <Form.Item shouldUpdate={(prev, curr) => prev.models !== curr.models} noStyle>
                           {() => {
                            const m = form.getFieldValue('models') || [];
                            const isActive = (!mobileEditor || panelOpen) && activeRightPanel === 'models';

                            return (
                              <div className="channel-choice" data-active={isActive}>
                                <button type="button" className="channel-choice-trigger" aria-haspopup={mobileEditor ? 'dialog' : undefined} onClick={() => openPanel('models')}>
                                  <Text strong={isActive} style={{ color: isActive ? 'var(--text)' : 'inherit' }}>{t('channels.select_models')}</Text>
                                  <span style={{ fontSize: 12, color: isActive ? 'var(--text)' : 'var(--text-secondary)' }}>{t('channels.selected_number', { count: m.length })}</span>
                                </button>
                                {m.length > 0 && (
                                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6, maxHeight: 300, overflowY: 'auto', paddingRight: 4 }}>
                                    {m.map((mid: string) => {
                                      const match = availableModels.find((model: any) => model.mid === mid);
                                      const archived = match ? undefined : unlistedByKey.get(String(mid));
                                      const delisted = !match;
                                      const label = match ? match.name : (archived?.model_id || archived?.name || mid);
                                      const remark = match?.remark || archived?.remark;
                                      const shownMid = match?.mid || archived?.mid || mid;
                                      const mutedTagStyle: React.CSSProperties = { borderRadius: 4, margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '18px', marginLeft: 8, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` };
                                      return (
                                        <div key={mid} style={{ padding: '6px 8px', background: isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.05)', borderRadius: 4, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                                          <span style={{ fontSize: 12, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, marginRight: 8, color: delisted ? 'var(--text-secondary)' : undefined }}>
                                            {label}
                                            {remark ? <span style={{ color: 'var(--text-secondary)', fontWeight: 'normal', marginLeft: 4 }}>({remark})</span> : null}
                                            {delisted && <Tag style={mutedTagStyle}>{t('models.unlisted_tag')}</Tag>}
                                            {match && match.is_active === 0 && <Tag style={mutedTagStyle}>{t('common.disabled')}</Tag>}
                                          </span>
                                          <Space size={4} style={{ flexShrink: 0 }}>
                                            <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>MID: {shownMid}</span>
                                            <Button
                                              aria-label={t('common.remove') + ' · ' + label}
                                              type="text" 
                                              size="small" 
                                              icon={<CloseOutlined style={{ fontSize: 10 }} />} 
                                              style={{ width: 20, height: 20, minWidth: 20, display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--text-secondary)', margin: 0, padding: 0 }}
                                              onClick={(e) => {
                                                e.stopPropagation();
                                                const next = m.filter((id: string) => id !== mid);
                                                handleModelsChange(next);
                                              }}
                                            />
                                          </Space>
                                        </div>
                                      );
                                    })}
                                  </div>
                                )}
                              </div>
                            );
                          }}
                        </Form.Item>

                        {/* Model Mapping */}
                        <Form.Item shouldUpdate noStyle>
                          {() => {
                            const mapping = modelMappingState || {};
                            const isActive = (!mobileEditor || panelOpen) && activeRightPanel === 'mapping';
                            const providerType = form.getFieldValue('provider_type');
                            const isHaMode = providerType === 'high_availability_group';
                            const mappedEntries = isHaMode
                              ? []
                              : Object.entries(mapping).filter(([_, v]) => v && String(v).trim());
                            const boundSubIdSet = new Set(selectedSubChannelAids.map(String));
                            // 统计 HA 子渠道独立映射数量（仅统计当前已绑定的子渠道）
                            const haMappingCount = isHaMode
                              ? Object.values(haModelMappingState).reduce(
                                  (sum, subMap) =>
                                    sum +
                                    Object.entries(subMap || {}).filter(
                                      ([sid, v]) => boundSubIdSet.has(sid) && isFilled(v),
                                    ).length,
                                  0,
                                )
                              : 0;
                            const primaryCount = isHaMode ? haMappingCount : mappedEntries.length;
                            return (
                              <div className="channel-choice" data-active={isActive}>
                                <button type="button" className="channel-choice-trigger" aria-haspopup={mobileEditor ? 'dialog' : undefined} onClick={() => openPanel('mapping')}>
                                  <Text strong={isActive} style={{ color: isActive ? 'var(--text)' : 'inherit' }}>{t('channels.mapping_title')}</Text>
                                  <span style={{ fontSize: 12, color: isActive ? 'var(--text)' : 'var(--text-secondary)' }}>
                                    {showMapping ? <span>{t('common.enabled')} {primaryCount || ''}</span> : t('common.not_enabled')}
                                  </span>
                                </button>
                                {showMapping && mappedEntries.length > 0 && (
                                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                    {mappedEntries.slice(0, 8).map(([k, v]) => {
                                      const label = selectionModelId(availableModels, k);
                                      return (
                                      <div key={k} style={{ padding: '6px 8px', background: isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.05)', borderRadius: 4, display: 'flex', alignItems: 'center' }}>
                                        <span style={{ fontSize: 12, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, marginRight: 8 }} title={label}>{label}</span>
                                        <span style={{ fontSize: 11, color: 'var(--text-secondary)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, marginRight: 8, textAlign: 'right' }} title={String(v)}>{String(v)}</span>
                                        <Button
                                          aria-label={t('common.remove') + ' · ' + label}
                                          type="text" 
                                          size="small" 
                                          icon={<CloseOutlined style={{ fontSize: 10 }} />} 
                                          style={{ width: 20, height: 20, minWidth: 20, display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--text-secondary)', margin: 0, padding: 0, flexShrink: 0 }}
                                          onClick={(e) => {
                                            e.stopPropagation();
                                            setModelMappingState(prev => {
                                              const next = { ...prev };
                                              delete next[k];
                                              form.setFieldsValue({ model_mapping: next });
                                              return next;
                                            });
                                          }}
                                        />
                                      </div>
                                      );
                                    })}
                                    {mappedEntries.length > 8 && <div style={{ fontSize: 11, color: 'var(--text-secondary)', textAlign: 'center', marginTop: 2 }}>{t('ui_channels.more', { total: mappedEntries.length - 8 })}</div>}
                                  </div>
                                )}
                                {showMapping && isHaMode && haMappingCount > 0 && (
                                  <div style={{ padding: '6px 8px', background: isLight ? '#f4f4f5' : '#27272a', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}`, borderRadius: 4, marginTop: mappedEntries.length > 0 ? 6 : 0, display: 'flex', alignItems: 'center', gap: 4 }}>
                                    <ApartmentOutlined style={{ fontSize: 11, color: isLight ? '#18181b' : '#f4f4f5' }} />
                                    <span style={{ fontSize: 11, color: isLight ? '#18181b' : '#f4f4f5', fontWeight: 500 }}>{t('ui_channels.custom_maps', { total: haMappingCount })}</span>
                                  </div>
                                )}
                              </div>
                            );
                          }}
                        </Form.Item>

                        {/* User Groups (Routing Groups) */}
                        <Form.Item shouldUpdate={(prev, curr) => prev.level_select !== curr.level_select} noStyle>
                          {() => {
                            const levels = form.getFieldValue('level_select') || [];
                            const isActive = (!mobileEditor || panelOpen) && activeRightPanel === 'levels';
                            return (
                              <div className="channel-choice" data-active={isActive}>
                                <button type="button" className="channel-choice-trigger" aria-haspopup={mobileEditor ? 'dialog' : undefined} onClick={() => openPanel('levels')}>
                                  <Text strong={isActive} style={{ color: isActive ? 'var(--text)' : 'inherit' }}>{isExcludeMode ? t('channels.excluded_groups') : t('channels.allowed_groups')}</Text>
                                  <span style={{ fontSize: 12, color: isActive ? 'var(--text)' : 'var(--text-secondary)' }}>
                                    <Tag style={{ marginRight: 4, border: 'none', background: isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.1)', color: 'var(--text)' }}>{isExcludeMode ? t('channels.exclude_mode') : t('channels.allow_mode')}</Tag>

                                  </span>
                                </button>
                                {levels.length > 0 ? (
                                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                    {levels.slice(0, 8).map((idStr: string) => {
                                      const meta = resolveUserLevelMeta(idStr);
                                      const isInvalid = !meta.exists || meta.isDisabled;
                                      const mutedTagStyle: React.CSSProperties = { borderRadius: 4, margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '18px', marginLeft: 6, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` };
                                      return (
                                      <div key={idStr} style={{ padding: '6px 8px', background: isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.05)', borderRadius: 4, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                                        <span style={{ fontSize: 12, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', flex: 1, marginRight: 8, color: isInvalid ? 'var(--text-secondary)' : undefined }}>
                                          {meta.exists ? `${meta.name} (${meta.discountText})` : meta.name}
                                          {!meta.exists && <Tag style={mutedTagStyle}>{t('ui_channels.deleted')}</Tag>}
                                          {meta.exists && meta.isDisabled && <Tag style={mutedTagStyle}>{t('common.disabled')}</Tag>}
                                          {meta.exists && !meta.isDisabled && !meta.hasLevelDisc && <Tag style={mutedTagStyle}>{t('ui_channels.multiplier_off')}</Tag>}
                                        </span>
                                        <Space size={4} style={{ flexShrink: 0 }}>
                                          <span style={{ fontSize: 11, color: 'var(--text-secondary)' }}>{meta.isNumeric ? `ULID: ${meta.ulid}` : t('ui_channels.identifier', { id: idStr })}</span>
                                          <Button
                                            aria-label={t('common.remove') + ' · ' + meta.name}
                                            type="text" 
                                            size="small" 
                                            icon={<CloseOutlined style={{ fontSize: 10 }} />} 
                                            style={{ width: 20, height: 20, minWidth: 20, display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--text-secondary)', margin: 0, padding: 0 }}
                                            onClick={(e) => {
                                              e.stopPropagation();
                                              const next = levels.filter((id: string) => id !== idStr);
                                              form.setFieldsValue({ level_select: next });
                                              levelsRef.current = next;
                                            }}
                                          />
                                        </Space>
                                      </div>
                                      );
                                    })}
                                    {levels.length > 8 && <div style={{ fontSize: 11, color: 'var(--text-secondary)', textAlign: 'center', marginTop: 2 }}>{t('ui_channels.more', { total: levels.length - 8 })}</div>}
                                  </div>
                                ) : (
                                  <Text type="secondary" style={{ fontSize: 12 }}>{isExcludeMode ? t('ui_channels.none_excluded') : t('ui_channels.all_allowed')}</Text>
                                )}
                              </div>
                            );
                          }}
                        </Form.Item>

                        <Form.Item shouldUpdate noStyle>
                          {() => {
                            const active = (!mobileEditor || panelOpen) && activeRightPanel === 'protocol';
                            const hasDefault = Boolean(Number(form.getFieldValue('default_forward_rule_id')));
                            const protocolCount = editorChoices.filter(({ model }) => modelForwardRulesState[model]).length;
                            const billingCount = editorChoices.filter(({ model }) => modelBillingRulesState[model]).length;
                            return (
                              <div className="channel-choice" data-active={active}>
                                <button type="button" className="channel-choice-trigger"
                                  aria-haspopup={mobileEditor ? 'dialog' : undefined} onClick={() => openPanel('protocol')}>
                                  <Text strong={active}>{t('channels.policy_overrides')}</Text>
                                  <span className="channel-rule-status">
                                    {hasDefault ? t('ui_channels.channel_set') : t('ui_channels.inherit_model')}
                                    {protocolCount > 0 && t('ui_channels.protocol_count', { total: protocolCount })}
                                    {billingCount > 0 && t('ui_channels.billing_count', { total: billingCount })}
                                  </span>
                                </button>
                              </div>
                            );
                          }}
                        </Form.Item>
                      </Space>
                    </Form.Item>

                      <Form.Item name="default_forward_rule_id" initialValue={0} hidden><InputNumber /></Form.Item>
                      <Form.Item name="rate" initialValue={1} hidden><InputNumber /></Form.Item>
                      <div ref={limitsRef}><LimitFields /></div>
                  </div>
                </Col>

                {/* 右侧动态面板 */}
                <Col xs={24} md={14} xl={14}>
                  <EditorOptions
                    title={panelTitles[activeRightPanel]}
                    mobile={mobileEditor}
                    open={panelOpen}
                    onClose={() => setPanelOpen(false)}
                    keepMounted
                  >
                    
                    <div style={{ display: activeRightPanel === 'models' ? 'block' : 'none', animation: 'fadeIn 0.2s' }}>
                          <Form.Item name="models" style={{ marginBottom: 0 }} hidden>
                            <Select mode="multiple" />
                          </Form.Item>
                          <ModelSelector
                            hideTitle={mobileEditor}
                            selectedMids={channelModelMids}
                            onSelectionChange={handleModelsChange}
                            onModelsLoaded={(models) => setAvailableModels(models)}
                            allowDuplicateModelId={false}
                            enableLibrarySource={true}
                            title={t('channels.select_models', '选择模型')}
                            refreshKey={modelSelectorRefreshKey}
                            headerExtra={
                              <Button
                                type="primary"
                                ghost
                                size="small"
                                icon={<CloudDownloadOutlined />}
                                onClick={handleOpenProbeModal}
                              >
                                {t('channels.probe_from_upstream', '从上游探测模型')}
                              </Button>
                            }
                          />
                    </div>

                    <div className="channel-options" style={{ display: activeRightPanel === 'presets' ? 'block' : 'none', animation: 'fadeIn 0.2s' }}>
                      <Form.Item shouldUpdate={(prev, curr) => 
                        prev.provider_type !== curr.provider_type || 
                        prev.preset_id !== curr.preset_id ||
                        prev.api_key !== curr.api_key
                      } noStyle>
                        {() => {
                          const providerType = form.getFieldValue('provider_type');
                          return (
                            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 16, flexWrap: 'wrap', gap: 8 }}>
                              <Title level={4} style={{ margin: 0 }}>{t('channels.select_upstream_channel', '选择上游渠道')}</Title>
                              <Space size={8} style={{ flexWrap: 'wrap' }}>
                                <Button
                                  type="default"
                                  icon={<CloudDownloadOutlined />}
                                  size="small"
                                  onClick={handleOpenProbeModal}
                                >
                                  {t('channels.probe_upstream_models', '探测上游模型')}
                                </Button>
                                {/* 按钮一：高可用虚拟渠道组 */}
                                <Tooltip title={editingChannel?.provider_type === 'high_availability_group' ? t('ui_channels.ha_existing') : !activePlugins['high_availability_channel'] ? t('ui_channels.plugin_off') : ''}>
                                  <Button
                                    type={providerType === 'high_availability_group' ? 'primary' : 'dashed'}
                                    icon={<ApartmentOutlined />}
                                    size="small"
                                    disabled={editingChannel?.provider_type === 'high_availability_group' || (!activePlugins['high_availability_channel'] && providerType !== 'high_availability_group')}
                                    onClick={() => {
                                      if (providerType === 'high_availability_group') {
                                        // 若已是高可用组，点击则取消选择并清理 HA 专属映射状态
                                        setSelectedSubChannelAids([]);
                                        setHaModelMappingState({});
                                        form.setFieldsValue({
                                          preset_id: null,
                                          provider_type: 'custom'
                                        });
                                      } else {
                                        if (!activePlugins['high_availability_channel']) {
                                          message.warning(t('ui_channels.plugin_off'));
                                          return;
                                        }
                                        // 一键设置为高可用虚拟组，隔离并清理单渠道残留的模型别名映射
                                        setSelectedSubChannelAids([]);
                                        setModelMappingState({});
                                        clearComfyui();
                                        clearVolcengineEnhance();
                                        form.setFieldsValue({
                                          preset_id: -99, // 对应预设 ID
                                          rate: 1.0,
                                          provider_type: 'high_availability_group',
                                          model_mapping: {},
                                        });
                                      }
                                    }}
                                  >
                                    {providerType === 'high_availability_group' ? t('ui_channels.ha_active') : t('ui_channels.enable_ha')}
                                  </Button>
                                </Tooltip>

                                {/* 按钮四：媒体封装渠道 (仅在启用时展示) */}
                                {activePlugins['volcengine_enhance'] && (
                                  <Button
                                    type={upstreamTab === 'volcengine_enhance' ? 'primary' : 'dashed'}
                                    icon={<SettingOutlined />}
                                    size="small"
                                    onClick={() => {
                                      if (upstreamTab === 'volcengine_enhance') {
                                        clearVolcengineEnhance();
                                      } else {
                                        clearComfyui();
                                        setUpstreamTab('volcengine_enhance');
                                        setSelectedSubChannelAids([]);
                                        form.setFieldsValue({
                                          preset_id: null,
                                          provider_type: 'custom'
                                        });
                                      }
                                    }}
                                  >
                                    {upstreamTab === 'volcengine_enhance' ? t('ui_channels.volc_on') : t('ui_channels.enable_volc')}
                                  </Button>
                                )}
                                {activePlugins['comfyui_bridge'] && (
                                  <Button
                                    type={upstreamTab === 'comfyui' ? 'primary' : 'dashed'}
                                    icon={<VideoCameraOutlined />}
                                    size="small"
                                    onClick={() => {
                                      if (upstreamTab === 'comfyui') {
                                        clearComfyui();
                                      } else {
                                        clearVolcengineEnhance();
                                        setUpstreamTab('comfyui');
                                        setSelectedSubChannelAids([]);
                                        form.setFieldsValue({
                                          preset_id: null,
                                          provider_type: 'custom'
                                        });
                                      }
                                    }}
                                  >
                                    {upstreamTab === 'comfyui' ? t('ui_channels.comfy_on') : t('ui_channels.enable_comfy')}
                                  </Button>
                                )}
                              </Space>
                            </div>
                          );
                        }}
                      </Form.Item>

                      <Form.Item shouldUpdate={(prev, curr) => prev.preset_id !== curr.preset_id || prev.provider_type !== curr.provider_type} noStyle>
                        {() => {
                          const providerType = form.getFieldValue('provider_type');
                          const currentPreset = form.getFieldValue('preset_id');

                          const matchPresetSearch = (p: any) =>
                            p.name?.toLowerCase().includes(presetSearchText.toLowerCase()) ||
                            matchesProviderName(p.provider_type, presetSearchText, i18n.language, t) ||
                            String(p.id).includes(presetSearchText) ||
                            (p.yid && String(p.yid).includes(presetSearchText));
                          if (providerType === 'high_availability_group') {
                            const searchedPresets = presets.filter(p => p.id !== -99 && matchPresetSearch(p));
                            const statusCounts = {
                              all: searchedPresets.length,
                              active: searchedPresets.filter(p => (p.status ?? 1) === 1).length,
                              disabled: searchedPresets.filter(p => (p.status ?? 1) !== 1).length,
                            };
                            const subCandidates = searchedPresets.filter(p =>
                              upstreamStatusFilter === 'all' || (p.status ?? 1) === upstreamStatusFilter
                            );

                            return (
                              <>
                                {/* 搜索 + 状态筛选 */}
                                <div style={{ marginBottom: 10, display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
                                  <Input
                                    aria-label={t('channels.find_upstream')}
                                    placeholder={t('channels.find_upstream')}
                                    allowClear
                                    prefix={<SearchOutlined style={{ color: 'var(--text-secondary)' }} />}
                                    value={presetSearchText}
                                    onChange={(e) => setPresetSearchText(e.target.value)}
                                    style={{ flex: '1 1 170px', minWidth: 0 }}
                                  />
                                  <ReloadChoices loading={presetsLoading} onReload={fetchPresets} />
                                  <Segmented
                                    aria-label={t('common.status')}
                                    size="small"
                                    options={[
                                      { label: `${t('common.all')} (${statusCounts.all})`, value: 'all' },
                                      { label: `${t('common.enabled')} (${statusCounts.active})`, value: '1' },
                                      { label: `${t('common.disabled')} (${statusCounts.disabled})`, value: '0' },
                                    ]}
                                    value={upstreamStatusFilter === 'all' ? 'all' : String(upstreamStatusFilter)}
                                    onChange={(val) => setUpstreamStatusFilter(val === 'all' ? 'all' : parseInt(val as string, 10) as 0 | 1)}
                                  />
                                </div>

                                <p className="group-upstream-help">{t('ui_channels.ha_limit')}</p>

                                <div style={{ marginBottom: 6, display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                                  <Text strong>
                                    {t('ui_channels.physical_links')} ({selectedSubChannelAids.length})
                                  </Text>
                                  <Button
                                    size="small"
                                    disabled={subCandidates.length === 0}
                                    onClick={() => {
                                      const eligibleIds = subCandidates.map(c => c.id);
                                      if (eligibleIds.length === 0) {
                                        message.warning(t('ui_channels.no_available'));
                                        return;
                                      }
                                      const next = [...new Set([...selectedSubChannelAids, ...eligibleIds])];
                                      setSelectedSubChannelAids(next);
                                      setConfigObj(prev => ({ ...prev, sub_channels: next }));
                                    }}
                                  >
                                    {t('common.select_all')}
                                  </Button>
                                  <Button
                                    size="small"
                                    disabled={selectedSubChannelAids.length === 0}
                                    onClick={() => {
                                      setSelectedSubChannelAids([]);
                                      setConfigObj(prev => ({ ...prev, sub_channels: [] }));
                                    }}
                                  >
                                    {t('assets.cancel_selection')}
                                  </Button>
                                  {selectedSubChannelAids.length === 0 && (
                                    <span style={{ color: '#ff4d4f', fontSize: 12, fontWeight: 500 }}>
                                      {t('ui_channels.upstream_required')}
                                    </span>
                                  )}
                                </div>

                                {subCandidates.length === 0 ? (
                                  <div style={{ padding: '40px 0', textAlign: 'center', color: 'var(--text-secondary)', border: '1px dashed #e5e4e7', borderRadius: 8 }}>
                                    {t('ui_channels.no_config')}
                                  </div>
                                ) : (
                                  <div className="group-upstreams group-upstreams-select">
                                    {subCandidates.map(preset => renderGroupMember(preset, true))}
                                  </div>
                                )}
                              </>
                            );
                          }

                          let items: any[] = [];
                          let statusCounts = { all: 0, active: 0, disabled: 0 };
                          if (upstreamTab === 'preset') {
                            const searched = presets.filter(p => p.id !== -99 && p.provider_type !== 'high_availability_group' && matchPresetSearch(p));
                            statusCounts = {
                              all: searched.length,
                              active: searched.filter(p => (p.status ?? 1) === 1).length,
                              disabled: searched.filter(p => (p.status ?? 1) !== 1).length,
                            };
                            items = searched.filter(p =>
                              upstreamStatusFilter === 'all' || (p.status ?? 1) === upstreamStatusFilter
                            );
                          } else if (upstreamTab === 'volcengine_enhance') {
                            items = volcengineEnhanceKeys.filter(p =>
                              p.name?.toLowerCase().includes(presetSearchText.toLowerCase()) ||
                              p.api_key?.toLowerCase().includes(presetSearchText.toLowerCase())
                            );
                          } else if (upstreamTab === 'comfyui') {
                            items = comfyuiServers.filter(p =>
                              p.name?.toLowerCase().includes(presetSearchText.toLowerCase()) ||
                              p.base_url?.toLowerCase().includes(presetSearchText.toLowerCase()) ||
                              String(p.id).includes(presetSearchText)
                            );
                          }

                          return (
                            <>


                              {/* 2. 搜索框 + 状态筛选 */}
                              <div style={{ marginBottom: 10, display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
                                <Input
                                  aria-label={t('channels.find_upstream')}
                                  placeholder={t('channels.find_upstream')}
                                  allowClear
                                  prefix={<SearchOutlined style={{ color: 'var(--text-secondary)' }} />}
                                  value={presetSearchText}
                                  onChange={(e) => setPresetSearchText(e.target.value)}
                                  style={{ flex: '1 1 170px', minWidth: 0 }}
                                />
                                {upstreamTab === 'preset' && <ReloadChoices loading={presetsLoading} onReload={fetchPresets} />}
                                {upstreamTab === 'preset' && (
                                  <Segmented
                                    aria-label={t('common.status')}
                                    size="small"
                                    options={[
                                      { label: `${t('common.all')} (${statusCounts.all})`, value: 'all' },
                                      { label: `${t('common.enabled')} (${statusCounts.active})`, value: '1' },
                                      { label: `${t('common.disabled')} (${statusCounts.disabled})`, value: '0' },
                                    ]}
                                    value={upstreamStatusFilter === 'all' ? 'all' : String(upstreamStatusFilter)}
                                    onChange={(val) => setUpstreamStatusFilter(val === 'all' ? 'all' : parseInt(val as string, 10) as 0 | 1)}
                                  />
                                )}
                              </div>

                              {upstreamTab === 'comfyui' && (
                                <div style={{ marginBottom: 10, display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
                                  <Text strong style={{ whiteSpace: 'nowrap' }}>{t('ui_channels.dispatch_rule')}</Text>
                                  <Select
                                    aria-label={t('ui_channels.dispatch_rule')}
                                    style={{ minWidth: 220, flex: 1 }}
                                    value={configObj.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT}
                                    onChange={(v) => setConfigObj((prev) => ({ ...prev, comfyui_dispatch: v }))}
                                    options={comfyuiDispatchRules
                                      .filter((r) => r.is_active === 1)
                                      .map((r) => ({ value: r.code, label: r.name, title: r.remark || undefined }))}
                                    placeholder={t('ui_channels.select_dispatch')}
                                  />
                                  <Text type="secondary" style={{ fontSize: 12 }}>
                                    {comfyuiDispatchRules.find((r) => r.code === (configObj.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT))?.remark
                                      || t('ui_channels.dispatch_hint')}
                                  </Text>
                                </div>
                              )}

                              {items.length === 0 ? (
                                <div style={{ padding: '40px 0', textAlign: 'center', color: 'var(--text-secondary)' }}>
                                  {upstreamTab === 'comfyui' ? t('channels.empty_comfy')
                                    : upstreamTab === 'preset' && presetsLoading ? <Spin />
                                    : upstreamTab === 'preset' && !presets.some(p => p.id > 0 && p.provider_type !== 'high_availability_group') ? (
                                      <Button
                                        href={`/${adminPath}/channel-configs`}
                                        target="_blank" rel="noopener" onClick={refreshPresetsOnReturn}
                                      >
                                        {t('channels.manage_upstreams')}
                                      </Button>
                                    ) : t('channels.no_upstream_match')}
                                </div>
                              ) : (
                                <div style={{ 
                                  maxHeight: 'calc(100vh - 320px)', minHeight: '400px', 
                                  overflowY: 'auto', 
                                  paddingRight: 4 
                                }}>
                                  <Space direction="vertical" style={{ width: '100%' }} size={4}>

                                    {items.map((item) => {
                                      let isSelected = false;
                                      let cardTitle = item.name;
                                      let cardSubtitle = '';
                                      let extraTag = null;
                                      const isConfigDisabled = (upstreamTab === 'preset' && (item.status ?? 1) !== 1)
                                        || (upstreamTab === 'comfyui' && item.is_active !== 1);

                                      if (upstreamTab === 'preset') {
                                        isSelected = currentPreset === item.id;
                                        cardSubtitle = item.yid ? `YID: ${item.yid}` : 'YID: -';
                                        extraTag = (
                                          <Space size={4} style={{ alignItems: 'center' }}>
                                              {isConfigDisabled && <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('common.disabled')}</Tag>}
                                              <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{localizeClassificationName({ name: item.provider_type }, i18n.language, t)}</Tag>
                                              {renderUpstreamScheduleTags(item, 'sm', true)}
                                          </Space>
                                        );
                                      } else if (upstreamTab === 'volcengine_enhance') {
                                        isSelected = configObj.volcengine_enhance_credential_id === item.id;
                                        cardSubtitle = t('ui_channels.base_url', { url: item.base_url || '-' });
                                        extraTag = <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.volc_key')}</Tag>;
                                      } else if (upstreamTab === 'comfyui') {
                                        const selectedIds = parseComfyuiServerIds(configObj);
                                        isSelected = selectedIds.includes(item.id);
                                        cardSubtitle = item.base_url ? t('ui_channels.base_url', { url: item.base_url }) : '';
                                        extraTag = (
                                          <Space size={4}>
                                            {item.is_active !== 1 && <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('common.disabled')}</Tag>}
                                            <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.priority_prefix')} {item.priority ?? 0}</Tag>
                                            <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.weight_prefix')} {item.weight ?? 1}</Tag>
                                            <Tag style={{ margin: 0, fontSize: 11, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>{t('ui_channels.service_node')}</Tag>
                                          </Space>
                                        );
                                      }

                                      return (

                                          <div
                                            role="button" tabIndex={0} onKeyDown={activateWithKeyboard} className="channel-upstream-choice" aria-pressed={isSelected}
                                            onClick={() => {
                                              if (upstreamTab === 'preset') {
                                                const isHa = item.provider_type === 'high_availability_group';
                                                if (!isHa) {
                                                  setSelectedSubChannelAids([]);
                                                }
                                                const eff = getEffectiveUpstreamSchedule(item, configObj);
                                                const currentCat = categoryIdRef.current;
                                                form.setFieldsValue({
                                                  preset_id: item.id,
                                                  base_url: item.base_url || '',
                                                  rate: eff.rate,
                                                  priority: eff.priority,
                                                  weight: eff.weight,
                                                  provider_type: item.provider_type || 'custom',
                                                });
                                                const targetCatId = (Array.isArray(item.category_ids) && item.category_ids.length > 0)
                                                  ? item.category_ids[0]
                                                  : item.category_id;
                                                if (currentCat == null && targetCatId) {
                                                  categoryIdRef.current = targetCatId;
                                                  form.setFieldsValue({ category_id: targetCatId });
                                                }
                                              } else {
                                                setSelectedSubChannelAids([]);
                                                if (upstreamTab === 'volcengine_enhance') {
                                                  form.setFieldsValue({
                                                    preset_id: null,
                                                    provider_type: 'volcengine',
                                                  });
                                                  setConfigObj(prev => {
                                                    const { comfyui_workflow_id, comfyui_server_id, comfyui_server_ids, comfyui_dispatch, ...rest } = prev;
                                                    return { ...rest, volcengine_enhance_credential_id: item.id };
                                                  });
                                                } else if (upstreamTab === 'comfyui') {
                                                  const selectedIds = parseComfyuiServerIds(configObj);
                                                  const next = selectedIds.includes(item.id)
                                                    ? selectedIds.filter((id: number) => id !== item.id)
                                                    : [...selectedIds, item.id];
                                                  form.setFieldsValue({
                                                    preset_id: null,
                                                    provider_type: next.length ? 'comfyui' : 'custom',
                                                  });
                                                  setConfigObj(prev => {
                                                    const { volcengine_enhance_credential_id, comfyui_workflow_id, comfyui_server_id, comfyui_server_ids, ...rest } = prev;
                                                    return {
                                                      ...rest,
                                                      comfyui_server_ids: next,
                                                      comfyui_server_id: next[0],
                                                      comfyui_dispatch: prev.comfyui_dispatch || COMFYUI_DISPATCH_DEFAULT,
                                                    };
                                                  });
                                                }
                                              }
                                            }}
                                            style={{
                                              padding: '6px 10px',
                                              borderRadius: 6,
                                              border: isSelected ? '1px solid #91caff' : (isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)'),
                                              background: isSelected ? (isLight ? 'rgba(22,119,255,0.08)' : 'rgba(22,119,255,0.15)') : 'transparent',
                                              cursor: 'pointer',
                                              opacity: isConfigDisabled ? 0.75 : 1,
                                              display: 'flex',
                                              justifyContent: 'space-between',
                                              alignItems: 'center',
                                              transition: 'all 0.15s'
                                            }}
                                          >
                                            <div style={{ flex: 1, display: 'flex', alignItems: 'center', minWidth: 0, gap: 8 }}>
                                              <span style={{ fontWeight: 600, fontSize: 13, color: isSelected ? 'var(--text)' : 'inherit', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                                                {cardTitle}
                                              </span>
                                              {upstreamTab === 'preset' ? (
                                                <Typography.Text keyboard style={{ color: 'var(--text-secondary)', fontSize: 11, margin: 0 }}>
                                                  {item.yid ? `YID: ${item.yid}` : 'YID: -'}
                                                </Typography.Text>
                                              ) : (
                                                <span style={{ fontSize: 11, color: 'var(--text-secondary)', whiteSpace: 'nowrap' }}>
                                                  {cardSubtitle}
                                                </span>
                                              )}
                                            </div>
                                            <div style={{ flexShrink: 0, display: 'flex', alignItems: 'center' }}>
                                              {extraTag}
                                            </div>
                                          </div>
                                      );
                                    })}
                                  </Space>
                                </div>
                              )}
                            </>
                          );
                        }}
                      </Form.Item>
                    </div>

                    <div className="channel-options" style={{ display: activeRightPanel === 'levels' ? 'block' : 'none', animation: 'fadeIn 0.2s' }}>
                        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12, flexWrap: 'wrap', gap: 12 }}>
                          <Space size={16} align="center" wrap>
                            <Title level={4} style={{ margin: 0, whiteSpace: 'nowrap' }}>{isExcludeMode ? t('channels.excluded_groups') : t('channels.allowed_groups')}</Title>
                            <Form.Item shouldUpdate={(prev, curr) => prev.level_select !== curr.level_select} noStyle>
                              {() => {
                                const selected = form.getFieldValue('level_select') || [];
                                const allLevelIds = availableUserLevels.map(l => String(l.group_key || l.id));
                                return (
                                  <Space>
                                    <Button onClick={() => { levelsRef.current = allLevelIds; form.setFieldsValue({ level_select: allLevelIds }); }}>{t('common.select_all')}</Button>
                                    <Button onClick={() => { levelsRef.current = []; form.setFieldsValue({ level_select: [] }); }} disabled={selected.length === 0}>
                                      {t('common.clear')}
                                    </Button>
                                    <Button
                                      icon={<SettingOutlined />}
                                      onClick={() => {
                                        setEditingGroupName(null);
                                        groupForm.resetFields();
                                        groupForm.setFieldsValue({ ratio: '1', is_public: 1, status: 1, sort_order: 0 });
                                        setGroupModalOpen(true);
                                      }}
                                    >
                                      {t('ui_channels.manage_groups')}
                                    </Button>
                                  </Space>
                                );
                              }}
                            </Form.Item>
                          </Space>
                          <Space size={4} align="center">
                            <Text type="secondary" style={{ fontSize: 13, display: screens.xs ? 'none' : 'inline-block' }}>{t('ui_channels.access_mode')}</Text>
                            <Segmented
                              aria-label={t('ui_channels.access_mode')}
                              options={[
                                { value: '允许模式', label: t('ui_channels.allow_mode') },
                                { value: '排除模式', label: t('ui_channels.exclude_mode') },
                              ]}
                              value={isExcludeMode ? '排除模式' : '允许模式'}
                              onChange={(val) => setIsExcludeMode(val === '排除模式')}
                            />
                          </Space>
                        </div>
                        <div style={{ marginBottom: 24 }}>
                          <Text type="secondary" style={{ fontSize: 13 }}>
                            {isExcludeMode ? t('ui_channels.exclude_help') : t('ui_channels.allow_help')}
                          </Text>
                        </div>
                        
                        <Form.Item name="level_select" style={{ marginBottom: 0 }} hidden>
                          <Select mode="multiple" />
                        </Form.Item>
                        
                        <Form.Item shouldUpdate={(prev, curr) => prev.level_select !== curr.level_select} noStyle>
                          {() => {
                            const selectedLevels: string[] = form.getFieldValue('level_select') || [];
                            const orphanIds = selectedLevels.filter((id: string) => !resolveUserLevelMeta(id).exists);
                            const mutedTagStyle: React.CSSProperties = { borderRadius: 4, margin: 0, padding: '0 4px', fontSize: 10, lineHeight: '18px', marginLeft: 6, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#71717a' : '#a1a1aa', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` };
                            return (
                              <div style={{ maxHeight: 600, overflowY: 'auto', paddingRight: 8 }}>
                                <Row gutter={[12, 12]}>
                                  {availableUserLevels.map((l) => {
                                    const idStr = l.id.toString();
                                    const meta = resolveUserLevelMeta(idStr);
                                    const matchKeys = [idStr, String(l.id).padStart(4, '0'), l.group_key, l.name].filter(Boolean);
                                    const isSelected = selectedLevels.some((k: string) => matchKeys.includes(String(k)));
                                    return (
                                      <Col xs={24} sm={12} lg={12} key={idStr}>
                                        <div
                                          role="button" tabIndex={0} onKeyDown={activateWithKeyboard} aria-pressed={isSelected}
                                          onClick={() => {
                                            const filtered = selectedLevels.filter((id: string) => !matchKeys.includes(String(id)));
                                            const next = isSelected ? filtered : [...filtered, idStr];
                                            levelsRef.current = next;
                                            form.setFieldsValue({ level_select: next });
                                          }}
                                          style={{
                                            padding: '8px 12px',
                                            borderRadius: 6,
                                            border: isSelected ? '1px solid var(--text)' : (isLight ? '1px solid #e5e4e7' : '1px solid rgba(255,255,255,0.08)'),
                                            background: isSelected ? (isLight ? 'rgba(0,0,0,0.04)' : 'rgba(255,255,255,0.08)') : 'transparent',
                                            opacity: meta.isDisabled ? 0.72 : 1,
                                            cursor: 'pointer',
                                            display: 'flex',
                                            alignItems: 'center',
                                            transition: 'all 0.2s'
                                          }}
                                        >
                                          <div style={{ flex: 1, minWidth: 0 }}>
                                            <div style={{ fontWeight: 500, fontSize: 14, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', color: isSelected ? 'var(--text)' : 'inherit' }}>
                                              {l.name} ({l.discount}x)
                                              {meta.isDisabled && <Tag style={mutedTagStyle}>{t('common.disabled')}</Tag>}
                                              {!meta.isDisabled && !meta.hasLevelDisc && <Tag style={mutedTagStyle}>{t('ui_channels.multiplier_off')}</Tag>}
                                            </div>
                                            <div style={{ fontSize: 12, color: 'var(--text-secondary)', marginTop: 2 }}>
                                              {l.ulid_num ? `GID: ${String(l.ulid_num).padStart(4, '0')} | ` : ''}{l.group_key}
                                              {l.is_public === 0 ? ' · ' + t('ui_channels.private') : ' · ' + t('ui_channels.public')}
                                            </div>
                                          </div>
                                        </div>
                                      </Col>
                                    );
                                  })}
                                  {orphanIds.map((idStr: string) => {
                                    const meta = resolveUserLevelMeta(idStr);
                                    return (
                                      <Col xs={24} sm={12} lg={12} key={`orphan-${idStr}`}>
                                        <div
                                          role="button" tabIndex={0} onKeyDown={activateWithKeyboard} aria-label={t('common.remove') + ' · ' + meta.name}
                                          onClick={() => {
                                            const next = selectedLevels.filter((id: string) => id !== idStr);
                                            levelsRef.current = next;
                                            form.setFieldsValue({ level_select: next });
                                          }}
                                          style={{
                                            padding: '8px 12px',
                                            borderRadius: 6,
                                            border: isLight ? '1px dashed #d4d4d8' : '1px dashed #3f3f46',
                                            background: isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.04)',
                                            opacity: 0.75,
                                            cursor: 'pointer',
                                            display: 'flex',
                                            alignItems: 'center',
                                            transition: 'all 0.2s'
                                          }}
                                        >
                                          <div style={{ flex: 1, minWidth: 0 }}>
                                            <div style={{ fontWeight: 500, fontSize: 14, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis', color: 'var(--text-secondary)' }}>
                                              {meta.name}
                                              <Tag style={mutedTagStyle}>{t('ui_channels.deleted')}</Tag>
                                            </div>
                                            <div style={{ fontSize: 12, color: 'var(--text-secondary)', marginTop: 2 }}>
                                              {meta.isNumeric ? `ULID: ${meta.ulid}` : t('ui_channels.identifier', { id: idStr })} {t('ui_channels.remove_inactive')}
                                            </div>
                                          </div>
                                        </div>
                                      </Col>
                                    );
                                  })}
                                </Row>
                              </div>
                            );
                          }}
                        </Form.Item>
                      </div>

                        {activeRightPanel === 'protocol' && (
                          <RuleEditor choices={editorChoices} forward={categorizedRules} billing={billingChoices}
                            modelForward={modelForwardRulesState} setModelForward={setModelForwardRulesState}
                            modelBilling={modelBillingRulesState} setModelBilling={setModelBillingRulesState} />
                        )}
                        {activeRightPanel === 'mapping' && (
                          <Form.Item shouldUpdate noStyle>
                            {() => (
                              <AliasEditor choices={editorChoices} enabled={showMapping} onEnable={setShowMapping}
                                aliases={modelMappingState} setAliases={setModelMappingState}
                                targetAliases={haModelMappingState} setTargetAliases={setHaModelMappingState}
                                targets={form.getFieldValue('provider_type') === 'high_availability_group'
                                  ? presets.filter(preset => selectedSubChannelAids.includes(preset.id)) : null} />
                            )}
                          </Form.Item>
                        )}

                  </EditorOptions>
                </Col>
              </Row>

              <div className="editor-save-actions channel-save-actions">
                <Button size="large" disabled={submitting} onClick={handleCloseModal}>{t('common.cancel')}</Button>
                <Button
                  size="large"
                  htmlType="button"
                  loading={submitting}
                  onClick={async () => {
                    saveIntentRef.current = 'stay';
                    try {
                      const values = await form.validateFields();
                      await handleSave(values);
                    } catch (err: any) {
                      saveIntentRef.current = 'exit';
                      const first = err?.errorFields?.[0]?.name;
                      if (first) form.scrollToField(first, { block: 'center', focus: true });
                    }
                  }}
                >
                  {t('common.save')}
                </Button>
                <Button
                  size="large"
                  type="primary"
                  htmlType="submit"
                  loading={submitting}
                  onClick={() => { saveIntentRef.current = 'exit'; }}

                >
                  {t('common.save_close')}
                </Button>
              </div>
            </Form>
          </Spin>
        </div>
        </div>
      )}

      <ChannelCategoryManager
        visible={isCategoryManagerVisible}
        onClose={() => setIsCategoryManagerVisible(false)}
        onUpdate={() => {
          fetchCategories();
          fetchChannels();
        }}
      />

      {/* 快速编辑上游配置倍率、优先级、权重（仅当前渠道组生效，未设置项继承默认） */}
      <Modal
        className="channel-dialog"
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <EditOutlined style={{ fontSize: 15 }} />
            <span>{t('ui_channels.configure_group')}</span>
            {quickEditTarget?.name && (
              <Tag style={{ margin: 0, borderRadius: 4, background: isLight ? '#f4f4f5' : '#27272a', color: isLight ? '#18181b' : '#f4f4f5', border: `1px solid ${isLight ? '#e4e4e7' : '#3f3f46'}` }}>
                {quickEditTarget.name}
              </Tag>
            )}
            {quickEditTarget?.yid && (
              <Typography.Text keyboard style={{ color: 'var(--text-secondary)', fontSize: 11, margin: 0 }}>
                YID: {quickEditTarget.yid}
              </Typography.Text>
            )}
          </div>
        }
        open={quickEditModalOpen}
        onCancel={() => {
            setQuickEditModalOpen(false);
            setQuickEditTarget(null);
        }}
        footer={[
          <Button
            key="reset"
            onClick={handleResetQuickEdit}
          >
            {t('common.restore_defaults')}
          </Button>,
          <Button
            key="cancel"
            onClick={() => {
              setQuickEditModalOpen(false);
              setQuickEditTarget(null);
            }}
          >
            {t('common.cancel')}
          </Button>,
          <Button
            key="ok"
            type="primary"
            onClick={handleSaveQuickEdit}
          >
              {t('common.confirm')}
          </Button>,
        ]}
        width={680}
        destroyOnClose
        styles={{
          header: {
            background: 'transparent',
            borderBottom: `1px solid ${isLight ? '#f4f4f5' : '#27272a'}`,
            paddingBottom: 12,
          },
          body: {
            paddingTop: 16,
            paddingBottom: 8,
          },
          footer: {
            borderTop: `1px solid ${isLight ? '#f4f4f5' : '#27272a'}`,
            paddingTop: 12,
          },
        }}
      >
        {quickEditTarget && (
          <div
            style={{
              marginBottom: 14,
              padding: '8px 12px',
              borderRadius: 6,
              background: isLight ? '#f4f4f5' : 'rgba(255,255,255,0.04)',
              border: `1px solid ${isLight ? '#e4e4e7' : 'rgba(255,255,255,0.08)'}`,
              fontSize: 12,
              color: 'var(--text-secondary)',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              flexWrap: 'wrap',
              gap: 8,
            }}
          >
            <span>
              {t('ui_channels.default_parameters', {
                  priority: quickEditTarget.priority ?? 0,
                  weight: quickEditTarget.weight ?? 1,
                  rate: quickEditTarget.rate ?? 1.0,
                })}
            </span>
            <span style={{ fontSize: 11 }}>
              {t('ui_channels.draft_schedule')}
            </span>
          </div>
        )}
        <Form form={quickEditForm} layout="vertical">
          <Row gutter={[12, 12]}>
            <Col xs={24} sm={12} md={6}>
              <Form.Item
                name="rate"
                label={<span style={{ fontWeight: 500, fontSize: 13, whiteSpace: 'nowrap' }}>{t('channels.simulator.channel_rate_tag')}</span>}
                tooltip={t('ui_channels.rate_global')}
                style={{ marginBottom: 0 }}
              >
                <InputNumber
                  min={0}
                  step={0.1}
                  disabled
                  style={{ width: '100%', borderRadius: 6 }}
                  placeholder="1.0"
                  addonAfter="x"
                />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.Item
                name="priority"
                label={<span style={{ fontWeight: 500, fontSize: 13, whiteSpace: 'nowrap' }}>{t('channels.priority')}</span>}
                tooltip={t('ui_channels.priority_hint_group')}
                rules={[{ required: true, message: t('ui_channels.enter_priority') }]}
                style={{ marginBottom: 0 }}
              >
                <InputNumber
                  min={-2147483648} max={2147483647} precision={0}
                  style={{ width: '100%', borderRadius: 6 }}
                  placeholder="0"
                />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.Item
                name="weight"
                label={<span style={{ fontWeight: 500, fontSize: 13, whiteSpace: 'nowrap' }}>{t('channels.weight')}</span>}
                tooltip={t('ui_channels.weight_hint')}
                rules={[{ required: true, message: t('ui_channels.enter_weight') }]}
                style={{ marginBottom: 0 }}
              >
                <InputNumber
                  min={1}
                  max={2147483647} precision={0}
                  style={{ width: '100%', borderRadius: 6 }}
                  placeholder="1"
                />
              </Form.Item>
            </Col>
            <Col xs={24} sm={12} md={6}>
              <Form.Item
                name="rpm_limit"
                label={<span style={{ fontWeight: 500, fontSize: 13, whiteSpace: 'nowrap' }}>{t('ui_channels.rpm')}</span>}
                tooltip={t('ui_channels.rpm_hint')}
                style={{ marginBottom: 0 }}
              >
                <InputNumber
                  min={0}
                  max={100000}
                  precision={0}
                  style={{ width: '100%', borderRadius: 6 }}
                  placeholder={t('ui_channels.unlimited_zero')}
                  addonAfter={t('ui_channels.per_minute')}
                />
              </Form.Item>
            </Col>
          </Row>
        </Form>
      </Modal>

      <ChannelBillingSimulator
        open={!!simulatingChannel}
        onClose={() => setSimulatingChannel(null)}
        channelId={simulatingChannel?.id || 0}
        channelName={simulatingChannel?.name}
        channelData={simulatingChannel}
      />

      <Modal
        className="channel-dialog"
        title={t('channels.probe_modal_title', '从上游探测并导入模型')}
        open={probeModalOpen}
        onCancel={() => setProbeModalOpen(false)}
        width={880}
        footer={[
          <Button key="cancel" onClick={() => setProbeModalOpen(false)}>{t('common.close', '关闭')}</Button>,
          <Button
            key="import-only"
            loading={importingProbedModels}
            disabled={selectedProbedIds.length === 0}
            onClick={() => handleImportProbedModels(false)}
          >
            {t('channels.probe_import_only', { count: selectedProbedIds.length, defaultValue: `仅放入模型库 (${selectedProbedIds.length})` })}
          </Button>,
          <Button
            key="import-bind"
            type="primary"
            loading={importingProbedModels}
            disabled={selectedProbedIds.length === 0}
            onClick={() => handleImportProbedModels(true)}
          >
            {t('channels.probe_import_and_bind', { count: selectedProbedIds.length, defaultValue: `放入模型库并绑定当前渠道 (${selectedProbedIds.length})` })}
          </Button>,
        ]}
      >
        <Space direction="vertical" style={{ width: '100%' }} size={12}>
          <Row gutter={[8, 8]} align="middle">
            <Col xs={24} md={11}>
              <Input
                aria-label={t('channels.probe_url_placeholder')}
                placeholder={t('channels.probe_url_placeholder', '探测地址 (如 https://mux.la 或 https://api.openai.com)')}
                value={probeCustomUrl}
                onChange={(e) => setProbeCustomUrl(e.target.value)}
                allowClear
              />
            </Col>
            <Col xs={24} md={9}>
              <Input.Password
                aria-label={t('channels.probe_key_placeholder')}
                placeholder={t('channels.probe_key_placeholder', 'API Key（留空则复用所选上游渠道密钥，探测 /v1/models）')}
                value={probeCustomKey}
                onChange={(e) => setProbeCustomKey(e.target.value)}
                onPressEnter={() => handleRunProbeModels()}
              />
            </Col>
            <Col xs={24} md={4}>
              <Button
                type="primary"
                block
                icon={<SearchOutlined />}
                loading={probingModels}
                onClick={() => handleRunProbeModels()}
              >
                {t('channels.probe_start_btn', '开始探测')}
              </Button>
            </Col>
          </Row>

          {!probeSourceInfo.baseUrl && probedModels.length === 0 && !probingModels && (
            <Alert
              type="info"
              showIcon
              message={t(
                'channels.probe_ready_hint',
                '请确认探测地址与 API Key 后点击「开始探测」（如已选择带密钥的上游渠道可留空 Key 直接探测）。'
              )}
            />
          )}

          {probeSourceInfo.baseUrl && (
            <Alert
              type="info"
              showIcon
              message={t('channels.probe_source_banner', {
                baseUrl: probeSourceInfo.baseUrl,
                source: probeSourceInfo.source || 'auto',
                count: probedModels.length,
                defaultValue: `探测来源: ${probeSourceInfo.baseUrl} (${probeSourceInfo.source || 'auto'})，共 ${probedModels.length} 个模型；已自动推断厂商、模型类型与默认二级功能属性，导入后可直接勾选并前往连通拨测。`,
              })}
            />
          )}

          {(() => {
            const ownedKeys = getCurrentChannelOwnedModelKeys();
            const kw = probeKeyword.trim().toLowerCase();
            const filtered = probedModels.filter((m) => {
              if (probeFilterStatus === 'new' && m.exists) return false;
              if (probeFilterStatus === 'exists' && !m.exists) return false;
              if (kw &&
                !String(m.model_id || '').toLowerCase().includes(kw) &&
                !String(m.vendor_name || '').toLowerCase().includes(kw) &&
                !matchesProviderName(m.provider_name || m.vendor_name, kw, i18n.language, t)) {
                return false;
              }
              return true;
            });
            const newOnly = filtered.filter((m) => !m.exists).map((m) => m.model_id);
            const allFilteredIds = filtered.map((m) => m.model_id);
            return (
              <>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                  <Space wrap>
                    <Segmented
                      aria-label={t('common.status')}
                      size="small"
                      options={[
                        { label: `${t('common.all', '全部')} (${probedModels.length})`, value: 'all' },
                        { label: `${t('channels.probe_status_new', '未入库')} (${probedModels.filter((m) => !m.exists).length})`, value: 'new' },
                        { label: `${t('channels.probe_status_exists', '已入库')} (${probedModels.filter((m) => m.exists).length})`, value: 'exists' },
                      ]}
                      value={probeFilterStatus}
                      onChange={(val) => setProbeFilterStatus(val as 'all' | 'new' | 'exists')}
                    />
                    <Input.Search
                      aria-label={t('channels.probe_filter_placeholder', '过滤模型 ID / 厂商...')}
                      size="small"
                      placeholder={t('channels.probe_filter_placeholder', '过滤模型 ID / 厂商...')}
                      value={probeKeyword}
                      onChange={(e) => setProbeKeyword(e.target.value)}
                      style={{ width: 200 }}
                      allowClear
                    />
                  </Space>
                  <Space wrap>
                    <Button size="small" onClick={() => setSelectedProbedIds((prev) => Array.from(new Set([...prev, ...newOnly])))} disabled={newOnly.length === 0}>{t('channels.probe_select_new', '全选未入库')}</Button>
                    <Button size="small" onClick={() => setSelectedProbedIds((prev) => Array.from(new Set([...prev, ...allFilteredIds])))} disabled={allFilteredIds.length === 0}>{t('channels.probe_select_current', '全选当前')}</Button>
                    <Button size="small" onClick={() => setSelectedProbedIds([])} disabled={selectedProbedIds.length === 0}>
                      {`${t('common.clear', '清空')}${selectedProbedIds.length > 0 ? ` (${selectedProbedIds.length})` : ''}`}
                    </Button>
                  </Space>
                </div>

                <Table
                  size="small"
                  loading={probingModels}
                  rowKey="model_id"
                  dataSource={filtered}
                  scroll={{ x: 880, y: 360 }}
                  pagination={{ pageSize: 50, size: 'small', showSizeChanger: false }}
                  rowSelection={{
                    getCheckboxProps: record => ({ 'aria-label': record.model_id }),
                    preserveSelectedRowKeys: true,
                    selectedRowKeys: selectedProbedIds,
                    onChange: (keys) => setSelectedProbedIds(keys.map(String)),
                  }}
                  columns={[
                    {
                      title: t('models.model_id', '模型 ID'),
                      dataIndex: 'model_id',
                      key: 'model_id',
                      ellipsis: true,
                      render: (v: string, rec: any) => {
                        const ov = probedOverrides[v] || {};
                        const isOwned =
                          ownedKeys.has(String(v).trim()) ||
                          Boolean(rec.existing_mid && ownedKeys.has(String(rec.existing_mid).trim()));
                        return (
                          <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                            <div>
                              <Text strong style={{ fontSize: 13 }}>{v}</Text>
                              {rec.exists && <Tag color="green" style={{ marginLeft: 6, fontSize: 11 }}>{t('channels.probe_tag_exists', '已入库')}</Tag>}
                              {!rec.exists && <Tag color="blue" style={{ marginLeft: 6, fontSize: 11 }}>{t('channels.probe_tag_new', '新模型')}</Tag>}
                              {isOwned && <Tag color="cyan" style={{ marginLeft: 4, fontSize: 11 }}>{t('ui_channels.linked')}</Tag>}
                              {rec.protocol_conflict && (
                                <Tooltip title={t('ui_channels.conflict_hint')}>
                                  <Tag color="warning" style={{ marginLeft: 4, fontSize: 11 }}>{t('ui_channels.protocol_conflict')}</Tag>
                                </Tooltip>
                              )}
                            </div>
                            {rec.exists && (
                              <Input
                                aria-label={t('ui_channels.variant_hint') + ' · ' + v}
                                size="small"
                                placeholder={t('ui_channels.variant_hint')}
                                value={ov.target_model_id || ''}
                                onChange={(e) => {
                                  const val = e.target.value;
                                  setProbedOverrides((prev) => ({
                                    ...prev,
                                    [v]: { ...(prev[v] || {}), target_model_id: val },
                                  }));
                                }}
                                style={{ fontSize: 11 }}
                              />
                            )}
                          </div>
                        );
                      },
                    },
                    {
                      title: t('ui_channels.forwarding_rule'),
                      key: 'forward_rule_id',
                      width: 210,
                      render: (_: any, rec: any) => (
                        <Select
                          aria-label={t('ui_channels.forwarding_rule') + ' · ' + rec.model_id}
                          size="small"
                          allowClear
                          showSearch
                          optionFilterProp="label"
                          style={{ width: '100%' }}
                          placeholder={t('settings.default_label')}
                          value={probedOverrides[rec.model_id]?.forward_rule_id ?? (rec.suggested_forward_rule_id || undefined)}
                          onChange={(val) => {
                            setProbedOverrides((prev) => ({
                              ...prev,
                              [rec.model_id]: { ...(prev[rec.model_id] || {}), forward_rule_id: val ? Number(val) : 0 },
                            }));
                          }}
                          options={forwardRules.map((fr: any) => ({
                            value: fr.id,
                            label: `${fr.name} (${fr.eid})`,
                          }))}
                        />
                      ),
                    },
                    {
                      title: t('channels.probe_col_meta', '服务商 / 类型'),
                      key: 'meta',
                      width: 170,
                      render: (_: any, rec: any) => (
                        <Space size={4} wrap>
                          <Tag style={{ margin: 0 }}>{localizeClassificationName({ name: rec.provider_name || rec.vendor_name }, i18n.language, t) || t('common.other')}</Tag>
                          <Tag color="geekblue" style={{ margin: 0 }}>{localizeClassificationName({ name: rec.type_name || 'chat' }, i18n.language, t)}</Tag>
                        </Space>
                      ),
                    },
                    {
                      title: t('models.default_secondary_features', '默认二级功能属性'),
                      dataIndex: 'default_features',
                      key: 'default_features',
                      render: (feats: string[]) => (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                          {(feats || []).slice(0, 4).map((f) => (
                            <Tag key={f} style={{ margin: 0, fontSize: 11 }}>{localizeFeatureTag(f, t)}</Tag>
                          ))}
                          {(feats || []).length > 4 && <Tag style={{ margin: 0, fontSize: 11 }}>+{feats.length - 4}</Tag>}
                        </div>
                      ),
                    },
                  ]}
                />
              </>
            );
          })()}
        </Space>
      </Modal>

      <Modal
        className="channel-dialog"
        title={t('ui_channels.manage_groups')}
        open={groupModalOpen}
        onCancel={() => {
          setGroupModalOpen(false);
          setEditingGroupName(null);
        }}
        footer={null}
        width={720}
      >
        <Space direction="vertical" style={{ width: '100%' }} size={16}>
          <Form
            form={groupForm}
            layout="vertical"
            onFinish={async (vals) => {
              setGroupSaving(true);
              try {
                const payload = {
                  name: String(vals.name || '').trim(),
                  display_name: String(vals.display_name || vals.name || '').trim(),
                  ratio: String(vals.ratio ?? '1').trim(),
                  is_public: vals.is_public ? 1 : 0,
                  status: 1,
                  sort_order: Number(vals.sort_order || 0),
                  description: String(vals.description || '').trim(),
                };
                if (editingGroupName) {
                  await request.put(`/groups/${encodeURIComponent(editingGroupName)}`, payload);
                } else {
                  await request.post('/groups', payload);
                }
                message.success(t('common.success'));
                setEditingGroupName(null);
                groupForm.resetFields();
                groupForm.setFieldsValue({ ratio: '1', is_public: true, sort_order: 0 });
                await fetchUserLevels();
              } catch (e) {
                console.error(e);
              } finally {
                setGroupSaving(false);
              }
            }}
          >
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'flex-start' }}>
              <Form.Item label={t('ui_channels.group_key')} name="name" rules={[{ required: true, message: t('ui_channels.enter_group_key') }]} style={{ marginBottom: 8 }}>
                <Input placeholder={t('ui_channels.key_example')} disabled={!!editingGroupName} style={{ width: 150 }} />
              </Form.Item>
              <Form.Item label={t('auth.display_name')} name="display_name" rules={[{ required: true, message: t('ui_channels.enter_display_name') }]} style={{ marginBottom: 8 }}>
                <Input placeholder={t('ui_channels.display_example')} style={{ width: 150 }} />
              </Form.Item>
              <Form.Item label={t('ui_channels.billing_multiplier')} name="ratio" initialValue="1" style={{ marginBottom: 8 }}>
                <Input placeholder={t('ui_channels.multiplier_example')} style={{ width: 95 }} />
              </Form.Item>
              <Form.Item label={t('ui_channels.publicly_visible')} name="is_public" valuePropName="checked" initialValue={true} style={{ marginBottom: 8 }}>
                <Switch aria-label={t('ui_channels.publicly_visible')} checkedChildren={t('ui_channels.public')} unCheckedChildren={t('ui_channels.private')} />
              </Form.Item>
              <Form.Item label={t('models.sort_order')} name="sort_order" initialValue={0} style={{ marginBottom: 8 }}>
                <InputNumber placeholder="0" style={{ width: 85 }} />
              </Form.Item>
              <Form.Item label=" " style={{ marginBottom: 8 }}>
                <Space>
                  <Button type="primary" htmlType="submit" loading={groupSaving}>
                    {editingGroupName ? t('ui_channels.save_group') : t('ui_channels.add_group')}
                  </Button>
                  {editingGroupName && (
                    <Button
                      onClick={() => {
                        setEditingGroupName(null);
                        groupForm.resetFields();
                        groupForm.setFieldsValue({ ratio: '1', is_public: true, sort_order: 0 });
                      }}
                    >
                      {t('ui_channels.cancel_edit')}
                    </Button>
                  )}
                </Space>
              </Form.Item>
            </div>
          </Form>

          <Table
            size="small"
            rowKey="group_key"
            scroll={{ x: 600 }}
            pagination={false}
            dataSource={availableUserLevels}
            columns={[
              { title: t('ui_channels.key'), dataIndex: 'group_key', key: 'group_key', width: 130 },
              { title: t('common.name'), dataIndex: 'name', key: 'name' },
              { title: t('ui_channels.multiplier'), dataIndex: 'discount', key: 'discount', width: 80, render: (v: number) => `${v ?? 1}x` },
              {
                title: t('ui_channels.visibility'),
                dataIndex: 'is_public',
                key: 'is_public',
                width: 80,
                render: (v: number) => (v === 0 ? <Tag color="orange">{t('ui_channels.private')}</Tag> : <Tag color="green">{t('ui_channels.public')}</Tag>),
              },
              {
                title: t('common.actions'),
                key: 'actions',
                width: 140,
                render: (_: any, rec: any) => (
                  <Space size={4}>
                    <Button
                      size="small"
                      onClick={() => {
                        setEditingGroupName(rec.group_key);
                        groupForm.setFieldsValue({
                          name: rec.group_key,
                          display_name: rec.name,
                          ratio: String(rec.ratio ?? rec.discount ?? 1),
                          is_public: rec.is_public !== 0,
                          sort_order: rec.sort_order ?? 0,
                        });
                      }}
                    >
                      {t('common.edit')}
                    </Button>
                    {rec.group_key !== 'default' && (
                      <Popconfirm
                        title={t('ui_channels.delete_route_group')}
                        onConfirm={async () => {
                          await request.delete(`/groups/${encodeURIComponent(rec.group_key)}`);
                          message.success(t('common.success'));
                          await fetchUserLevels();
                        }}
                      >
                        <Button size="small" danger>{t('common.delete')}</Button>
                      </Popconfirm>
                    )}
                  </Space>
                ),
              },
            ]}
          />
        </Space>
      </Modal>

    </Card>
  );
};

export default Channels;
