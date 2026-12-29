import {
  BILLING_ZONE, billingAmount, billingClock, billingCopy, billingDraftError, billingPayload, billingReceipt, billingRuleError,
  billingRuleKey, billingUnit, decodeConfig, decodeTiers, formatBillingMultiplier as formatRate, isValidRate, supportsWebSearch, switchBillingChanges, switchBillingDraft, tierRules,
} from './billingContract';
import { billingLabels } from './billingI18n';
import './billingEditor.css';
import React, { useState, useEffect, useMemo, useRef } from 'react';
import { Card, Table, Button, Space, Form, Input, Switch, message, Popconfirm, Tag, Radio, InputNumber, Row, Col, Typography, Grid, Tooltip, Select, Modal, TimePicker, Alert, Segmented } from 'antd';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';
import { listPagination, useListPager } from '../../components/ListPagination';
import { PlusOutlined, EditOutlined, DeleteOutlined, DeleteTwoTone, CopyOutlined, SearchOutlined, DownOutlined, UpOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { localizeClassificationName } from '../../utils/language';
import '../../components/Models/editorOptions.css';
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import request from '../../utils/request';
import useSettingsStore from '../../store/settings';
import RateDisplay, { isClaudeRule } from './RateDisplay';
import TimeMultiplierChart from './TimeMultiplierChart';
import { useThemeStore } from '../../store/theme';
import { formDefaultFreeImageCount, resolveFreeImageCount } from '../../utils/billingFreeImages';
import {
  ALL_WEEKDAYS,
  expandTimeMultiplierIntervals,
  findOverlappingAllDayDays,
  findOverlappingTimeMultipliers,
  formatWeekdayRange,
  hasExplicitRemainder,
  invertRemainderFromExt,
  isAllDayMultiplier,
  isAllWeekdays,
  isFreeTimeMultiplier,
  migrateLegacyInvertItems,
  normalizeWeekdays,
  resolveTimeMultiplierAt,
} from '../../utils/timeMultipliers';
import { formatApiDateTime, formatWallClock } from '../../utils/timedisplay';
import { convertScheduleSlots, scheduleInputTzName, type ScheduleTzMode } from './scheduleTzConvert';
import dayjs from 'dayjs';
import utc from 'dayjs/plugin/utc';
import timezone from 'dayjs/plugin/timezone';

dayjs.extend(utc);
dayjs.extend(timezone);
import { type ModelProvider, type ModelType } from '../../types';
import ClassificationFilter from '../../components/Models/ClassificationFilter';
import { unclassifiedChip } from '../../utils/classificationParams';
import { fetchActivePlugins } from '../../utils/activePlugins';
import { billingRulesEditPath, billingRulesListPath, billingRulesNewPath } from './modelPaths';
const { Title, Text } = Typography;
const { useBreakpoint } = Grid;

const GPT_BILLING_ITEMS = [
  { key: 'input_text' },
  { key: 'input_image' },
  { key: 'output_image' },
  { key: 'cached_input_text' },
  { key: 'cached_input_image' },
];

const unitKeys = {
  millionTokens: 'models.unit_1M',
  tenThousandChars: 'rate_display.per_10k_chars',
  perImage: 'rate_display.per_image',
  perRequest: 'rate_display.per_request',
  perMinute: 'rate_display.per_minute',
  perSecond: 'rate_display.per_second',
};

const clockValue = (value: unknown) => {
  const time = billingClock(value);
  return time ? dayjs().hour(time[0]).minute(time[1]).second(0).millisecond(0) : null;
};

const VIDU_VIDEO_RESOLUTIONS = ['480p', '540p', '720p', '1080p', '2k', '4k'];

const DEFAULT_VOLC_AUDIO_PRICE_TABLE: Record<string, number> = {
  text: 1.0,
  ref_no_video: 1.0,
  ref_video: 6.0,
  dubbing: 4.0,
  separate: 0.35,
};

const VOLC_AUDIO_MODES = Object.keys(DEFAULT_VOLC_AUDIO_PRICE_TABLE);

interface BillingRuleGuideItem {
  value: string;
  labelKey?: string;
  fallbackLabel: string;
  tag: string;
  category: 'general' | 'vendor';
  pluginOnly?: boolean;
}

const BILLING_RULE_GUIDE_META: Record<string, BillingRuleGuideItem[]> = {
  tokens: [
    { value: 'standard', labelKey: 'models.rule_standard', fallbackLabel: '标准计费', tag: '通用主流', category: 'general' },
    { value: 'claude', labelKey: 'models.rule_claude', fallbackLabel: 'Claude 计费', tag: 'Anthropic', category: 'vendor' },
    { value: 'kimi_chat', labelKey: 'models.rule_kimi_chat', fallbackLabel: 'Kimi 上下文缓存', tag: '月之暗面', category: 'vendor' },
    { value: 'multimodal', labelKey: 'models.rule_multimodal', fallbackLabel: '多模态计费', tag: '多模态', category: 'general' },
    { value: 'gpt_billing', fallbackLabel: 'GPT图片计费', tag: 'OpenAI', category: 'vendor' },
    { value: 'tiered', labelKey: 'models.rule_tiered', fallbackLabel: '阶梯计费 (按上下文)', tag: '上下文阶梯', category: 'general' },
    { value: 'doubao_chat', fallbackLabel: '豆包聊天阶梯', tag: '火山豆包', category: 'vendor' },
    { value: 'seedance2.0', fallbackLabel: 'Seedance 2 规则', tag: '火山视频', category: 'vendor' },
    { value: 'seedance1.5pro', fallbackLabel: 'Seedance 1.5 规则', tag: '火山视频', category: 'vendor' },
    { value: 'seedance1.0', fallbackLabel: 'Seedance 1 规则', tag: '火山视频', category: 'vendor' },
    { value: 'glm_5_3', fallbackLabel: 'glm 5.3', tag: '智谱 GLM', category: 'vendor' },
  ],
  requests: [
    { value: 'fixed', fallbackLabel: '固定费率', tag: '按次通用', category: 'general' },
    { value: 'per_image', fallbackLabel: '按张收费', tag: '生图通用', category: 'general' },
    { value: 'image_resolution', fallbackLabel: '分辨率 K', tag: '生图阶梯', category: 'general' },
    { value: 'image_resolution_io', fallbackLabel: '分辨率 K(双向)', tag: '生图阶梯', category: 'general' },
    { value: 'image_size_pixel', fallbackLabel: '分辨率像素', tag: '生图阶梯', category: 'general' },
    { value: 'vidu_image', fallbackLabel: 'Vidu 图片', tag: 'Vidu 专有', category: 'vendor' },
    { value: 'volc_seedream_pro', fallbackLabel: '火山 Seedream 5.0 Pro', tag: '火山生图', category: 'vendor' },
    { value: 'characters', fallbackLabel: '字符计费', tag: '语音/TTS', category: 'general' },
  ],
  duration: [
    { value: 'standard', fallbackLabel: '固定时长', tag: '时长通用', category: 'general' },
    { value: 'video_resolution', fallbackLabel: '分辨率阶梯', tag: '视频通用', category: 'general' },
    { value: 'minimax_h3', fallbackLabel: 'MiniMax (秒价+参考图)', tag: 'MiniMax', category: 'vendor' },
    { value: 'video_seconds_io', fallbackLabel: '双向秒价 + 参考图', tag: '视频阶梯', category: 'general' },
    { value: 'video_seconds_ref', fallbackLabel: '双向秒价 + 参考视频', tag: '视频阶梯', category: 'general' },
    { value: 'fal_ref_video', fallbackLabel: 'fal H3-MAX', tag: 'fal.ai', category: 'vendor' },
    { value: 'video_quality', fallbackLabel: '画质与帧率', tag: '画质超分', category: 'general' },
    { value: 'kling_video', fallbackLabel: '可灵视频', tag: '快手可灵', category: 'vendor' },
    { value: 'kling4_video', fallbackLabel: '可灵 4.0 视频', tag: '快手可灵', category: 'vendor' },
    { value: 'vidu_video', fallbackLabel: 'Vidu 视频', tag: 'Vidu 专有', category: 'vendor' },
    { value: 'volc_audio_gen', fallbackLabel: '火山音频生成', tag: '火山音频', category: 'vendor' },
    { value: 'volc_enhance_cascade', fallbackLabel: '火山级联封装', tag: '级联插件', category: 'vendor', pluginOnly: true },
  ],
};

interface RuleContainerProps {
  isLight: boolean;
  title?: React.ReactNode;
  description?: React.ReactNode;
  extra?: React.ReactNode;
  children: React.ReactNode;
  padding?: string | number;
}

const RuleContainer: React.FC<RuleContainerProps> = ({ isLight, title, description, extra, children, padding = 20 }) => {
  return (
    <div className="billing-rule-block" style={{
      background: 'var(--ui-panel)',
      padding: typeof padding === 'number' ? `${padding}px` : padding,
      borderRadius: '12px',
      marginBottom: 24,
      border: '1px solid var(--ui-line)'
    }}>
      {(title || description || extra) && (
        <div style={{ marginBottom: 16 }}>
          <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 12, marginBottom: description ? 6 : 0 }}>
            {title && (
              typeof title === 'string' ? (
                <Title level={5} style={{ margin: 0, fontSize: '14px', color: isLight ? 'rgba(0,0,0,0.85)' : 'rgba(255,255,255,0.85)' }}>
                  {title}
                </Title>
              ) : title
            )}
            {extra}
          </div>
          {description && (
            typeof description === 'string' ? (
              <Text type="secondary" style={{ fontSize: '12px', display: 'block', lineHeight: '1.5' }}>
                {description}
              </Text>
            ) : description
          )}
        </div>
      )}
      {children}
    </div>
  );
};

interface CacheRateControlProps {
  name: string;
  rateName: string;
  label: string;
  isLight: boolean;
  extraRateName?: string;
  extraLabel?: string;
}

const CacheRateControl: React.FC<CacheRateControlProps> = ({ name, rateName, label, isLight, extraRateName, extraLabel }) => {
  const { t } = useTranslation();
  return (
    <Form.Item noStyle dependencies={[name]}>
      {({ getFieldValue: gfv }) => {
        const enabled = gfv(name);
        return (
          <div style={{ padding: '12px 16px', background: isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8, marginBottom: 12 }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: enabled ? 12 : 0 }}>
              <Text style={{ fontSize: 13 }}>{label}</Text>
              <Form.Item name={name} valuePropName="checked" style={{ margin: 0 }}>
                <Switch size="small" />
              </Form.Item>
            </div>
            {enabled && (
              <Row gutter={16}>
                <Col xs={24} sm={12}>
                  <Form.Item name={rateName} label={extraRateName ? t('rate_display.cache_create_5m') : undefined} style={{ marginBottom: 0 }}>
                    <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={extraRateName ? '5m' : label} />
                  </Form.Item>
                </Col>
                {extraRateName && (
                  <Col xs={24} sm={12}>
                    <Form.Item name={extraRateName} label={extraLabel || t('rate_display.cache_create_1h')} tooltip={t('rate_display.cache_write_1h') + ' = 2 × 5m'} style={{ marginBottom: 0 }}>
                      <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="2 × 5m" />
                    </Form.Item>
                  </Col>
                )}
              </Row>
            )}
          </div>
        );
      }}
    </Form.Item>
  );
};

const WebSearchRateControl: React.FC<{ isLight: boolean; currencyUnit: string }> = ({ isLight, currencyUnit }) => {
  const { t } = useTranslation();
  return (
    <div style={{ marginBottom: 16, paddingBlock: 12, borderTop: `1px dashed ${isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.06)'}` }}>
      <Row gutter={16}>
        <Col xs={24} sm={12}>
          <Form.Item name={["extended_config", "web_search_rate"]} label={t('rate_display.web_search') + ' · ' + currencyUnit} initialValue={0}>
            <InputNumber style={{ width: '100%' }} precision={8} min={0} addonAfter={t('rate_display.per_1k_queries')} />
          </Form.Item>
        </Col>
      </Row>
    </div>
  );
};

interface PriceTableRowProps {
  label: string;
  value?: number;
  isDisabled: boolean;
  precision?: number;
  step?: number;
  addonAfter: string;
  onChange: (val: number) => void;
  onActiveChange: (active: boolean) => void;
}

const PriceTableRow: React.FC<PriceTableRowProps> = ({
  label,
  value,
  isDisabled,
  precision = 8,
  step = 0.001,
  addonAfter,
  onChange,
  onActiveChange
}) => {
  const active = !isDisabled && value != null;
  return (
    <Row className="billing-price-row" gutter={12} align="middle" style={{ marginBottom: 8 }}>
      <Col span={9}>
        <Text style={{ fontSize: 13 }}>{label}</Text>
      </Col>
      <Col span={10}>
        <InputNumber
          style={{ width: '100%' }}
          precision={precision}
          step={step}
          min={0}
          addonAfter={addonAfter}
          aria-label={label}
          status={active && !isValidRate(value) ? 'error' : undefined}
          disabled={!active}
          value={Number.isNaN(value) ? null : value ?? null}
          onChange={(val) => onChange(val ?? Number.NaN)}
        />
      </Col>
      <Col span={5} style={{ textAlign: 'right' }}>
        <Switch
          size="small"
          aria-label={label}
          checked={active}
          onChange={next => {
            if (next && value == null) onChange(Number.NaN);
            onActiveChange(next);
          }}
        />
      </Col>
    </Row>
  );
};

interface BillingRuleData {
  id: number;
  name: string;
  billing_type: string;
  billing_rule: string;
  prompt_rate: number;
  completion_rate: number;
  cached_rate?: number;
  claude_cache_creation_rate?: number;
  claude_cache_read_rate?: number;
  fixed_rate: number;
  duration_rate: number;
  pricing_tiers: string;
  extended_config: string;
  pid?: string;
  provider_id?: number;
  type_id?: number;
  pricing_type: string;
  is_active: number;
  is_system: number;
  sort_order?: number;
  created_at: string;
  updated_at: string;
}

const weekdayKeys = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];

const WeekdayPicker: React.FC<{
  value?: number[];
  onChange?: (v: number[]) => void;
}> = ({ value, onChange }) => {
  const { t } = useTranslation();
  const selected = normalizeWeekdays(value);
  const toggle = (day: number) => {
    const next = selected.includes(day)
      ? selected.filter((d) => d !== day)
      : [...selected, day].sort((a, b) => a - b);
    if (next.length === 0) return;
    onChange?.(next);
  };
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
      {weekdayKeys.map((key, index) => {
        const chip = { v: index + 1, l: t('models.weekdays.' + key) };
        const checked = selected.includes(chip.v);
        return (
          <Tag.CheckableTag
            key={chip.v}
            checked={checked}
            onChange={() => toggle(chip.v)}
            style={{
              border: '1px solid',
              borderColor: checked ? 'transparent' : 'var(--border-color, rgba(128,128,128,0.2))',
              padding: '0 8px',
              fontSize: 12,
              lineHeight: '22px',
              marginInlineEnd: 0,
            }}
          >
            {chip.l}
          </Tag.CheckableTag>
        );
      })}
      <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => onChange?.([...ALL_WEEKDAYS])}>{t('models.everyday')}</Button>
      <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => onChange?.([1, 2, 3, 4, 5])}>{t('models.weekdays_btn')}</Button>
      <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => onChange?.([6, 7])}>{t('models.weekend_btn')}</Button>
    </div>
  );
};

const MultiplierInput: React.FC<{
  value?: number | null;
  onChange?: (value: number | null) => void;
  placeholder?: string;
  style?: React.CSSProperties;
  addonBefore?: React.ReactNode;
}> = ({ value, onChange, placeholder, style, addonBefore }) => {
  const { t } = useTranslation();
  const [editing, setEditing] = useState(false);
  const hasValue = value != null && (value as unknown) !== '';
  const numeric = hasValue ? Number(value) : NaN;
  const showFree = !editing && isFreeTimeMultiplier(numeric);
  return (
    <InputNumber
      value={value ?? undefined}
      onChange={(next) => {
        if (next == null || (next as unknown) === '') {
          onChange?.(null);
          return;
        }
        const n = Number(next);
        onChange?.(Number.isFinite(n) ? n : null);
      }}
      placeholder={placeholder}
      min={0}
      precision={8}
      step={0.1}
      style={style}
      addonBefore={addonBefore}
      addonAfter={showFree ? undefined : '×'}
      onFocus={() => setEditing(true)}
      onBlur={() => setEditing(false)}
      formatter={(raw, info) => {
        if (info?.userTyping) return info.input;
        if (raw == null || (raw as unknown) === '') return '';
        const n = Number(raw);
        if (isFreeTimeMultiplier(n)) return editing ? '0' : t('common.free');
        return String(raw);
      }}
      parser={(raw) => {
        const str = String(raw ?? '');
        if (str.trim() === t('common.free')) return 0;
        const text = str.trim();
        if (text === '' || text === '.') return '' as unknown as number;
        const n = Number(text);
        return Number.isFinite(n) ? n : ('' as unknown as number);
      }}
    />
  );
};

const RealTimeClock: React.FC<{
  defaultTz: string;
  label?: string;
  enabled?: boolean;
  items?: any[];
  remainder?: number;
}> = ({ defaultTz, label, enabled, items, remainder }) => {
  const { t } = useTranslation();
  const [time, setTime] = useState(dayjs());

  useEffect(() => {
    const timer = setInterval(() => {
      setTime(dayjs());
    }, 1000);
    return () => clearInterval(timer);
  }, []);

  let displayTime = time;
  try {
    if (defaultTz) {
      if (defaultTz.startsWith('UTC') || defaultTz.match(/^[+-]\d/)) {
        displayTime = time.utcOffset(defaultTz.replace('UTC', ''));
      } else {
        displayTime = time.tz(defaultTz);
      }
    }
  } catch (e) {
    // Ignore invalid timezone
  }

  const weekday = displayTime.day() === 0 ? 7 : displayTime.day();
  const minutes = displayTime.hour() * 60 + displayTime.minute();
  const currentRate = enabled
    ? resolveTimeMultiplierAt(items, true, weekday, minutes, remainder)
    : 1;

  return (
    <Text type="secondary" style={{ fontSize: 12 }}>
      {label || t('common.time')} · {formatWallClock(defaultTz || 'UTC')} · {defaultTz}
      {enabled ? ' · ' + (isFreeTimeMultiplier(currentRate) ? t('common.free') : formatRate(currentRate) + '×') : ''}
    </Text>
  );
};

const BillingRules: React.FC = () => {
  const { themeMode } = useThemeStore();
  const _isLight = themeMode === 'light';
  const { t, i18n } = useTranslation();
  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || 'admin';
  const operationTz = BILLING_ZONE;
  const b = billingLabels(i18n.language);
  const weekdayLabels = weekdayKeys.map(key => t('models.weekdays.' + key));
  const multiplierPhrase = (rate: number) => isFreeTimeMultiplier(rate) ? t('common.free') : formatRate(rate) + '×';
  const pricingTypeLabel = (type: string) => {
    if (type === 'official') return t('models.official_price');
    if (type === 'custom') return t('models.custom_price');
    return type || t('common.not_set');
  };
  const categoryLabel = t('models.provider') + ' / ' + t('models.type');
  const adminTz = settings?.site?.admin_display_timezone?.trim() || settings?.site?.default_timezone?.trim() || operationTz;
  const navigate = useNavigate();
  const location = useLocation();
  const { id: routeParamId } = useParams<{ id?: string }>();
  const [searchParams] = useSearchParams();
  const normalizedPath = location.pathname.replace(/\/$/, '');
  const isNewRoute = /\/billing-rules\/new$/.test(normalizedPath);
  const isEditRoute = /\/billing-rules\/edit\/[^/]+$/.test(normalizedPath);
  const routeEditId = isEditRoute ? routeParamId : undefined;
  const isEditorOpen = isNewRoute || isEditRoute;
  const currencySymbol = '$';
  const currencyUnit = 'USD';

  const auxiliaryCurrencies = useMemo(() => {
    const list = settings?.currency?.auxiliary_currencies;
    return Array.isArray(list) ? list.filter(c => c.enabled && c.code && Number.isFinite(Number(c.exchange_rate)) && Number(c.exchange_rate) > 0) : [];
  }, [settings?.currency?.auxiliary_currencies]);
  const [selectedCurrencyCode, setSelectedCurrencyCode] = useState<string>('');

  const selectedCurrency = selectedCurrencyCode
    ? auxiliaryCurrencies.find(currency => currency.code === selectedCurrencyCode)
    : undefined;
  const formatPrice = (price: number | string | undefined | null) => billingAmount(price, selectedCurrency);

  const [items, setItems] = useState<BillingRuleData[]>([]);
  const [filterType, setFilterType] = useState('all');
  const [filterPricingType, setFilterPricingType] = useState('all');
  const [searchText, setSearchText] = useState('');
  const [loading, setLoading] = useState(true);
  const { page: currentPage, pageSize, setPage: setCurrentPage, onChange } = useListPager();
  const [saving, setSaving] = useState(false);
  const [editingItem, setEditingItem] = useState<BillingRuleData | null>(null);
  const [copySource, setCopySource] = useState<BillingRuleData | null>(null);
  const [copyName, setCopyName] = useState('');
  const [copying, setCopying] = useState(false);
  const [billingType, setBillingType] = useState('tokens');
  const [form] = Form.useForm();
  const dirtyFields = useRef(new Set<string>());
  const strategyDrafts = useRef(new Map<string, Record<string, any>>());
  const strategyChanges = useRef(new Map<string, Set<string>>());
  const fetchVersion = useRef(0);
  const [loadError, setLoadError] = useState(false);
  const [invalidConfig, setInvalidConfig] = useState(false);
  const routeMatchesEditor = !!editingItem && [editingItem.pid, String(editingItem.id)].includes(routeEditId);
  const editorReady = !invalidConfig && (isNewRoute ? !editingItem : !loading && !loadError && routeMatchesEditor);
  const markChanged = (changed: Record<string, any>) => {
    for (const [name, value] of Object.entries(changed)) {
      if (name === 'extended_config') {
        for (const key of Object.keys(value || {})) dirtyFields.current.add(key === 'web_search_rate' ? key : 'time_multipliers');
      } else {
        dirtyFields.current.add(name);
      }
    }
  };
  const switchRule = (nextType: string, nextRule: string) => {
    const prevRule = form.getFieldValue('billing_rule');
    if (billingType === nextType && nextRule === prevRule) return;
    const previousKey = billingType + ':' + prevRule;
    const nextKey = nextType + ':' + nextRule;
    const next = switchBillingDraft(
      strategyDrafts.current,
      form.getFieldsValue(true),
      previousKey,
      nextKey,
      formDefaultFreeImageCount(nextRule),
    );
    dirtyFields.current = switchBillingChanges(strategyChanges.current, dirtyFields.current, previousKey, nextKey);
    form.setFieldsValue({ ...next, billing_rule: nextRule });
    setBillingType(nextType);
    setEditingRuleRemarkKey(null);
  };
  const changeTable = (apply: () => void) => {
    dirtyFields.current.add('price_table');
    apply();
  };
  const screens = useBreakpoint();
  // 精确查表模式：使用独立 state 管理价格表（form store 无法触发 re-render）
  const [klingPriceTable, setKlingPriceTable] = useState<Record<string, number>>({});
  const [klingDisabledKeys, setKlingDisabledKeys] = useState<string[]>([]);

  // 腾讯云 Vidu 视频/图片精确查表 state
  const [viduVideoPriceTable, setViduVideoPriceTable] = useState<Record<string, number>>({});
  const [viduVideoDisabledKeys, setViduVideoDisabledKeys] = useState<string[]>([]);
  const [viduActiveAttr, setViduActiveAttr] = useState<string>('text');
  const [viduImagePriceTable, setViduImagePriceTable] = useState<Record<string, number>>({});
  const [viduImageDisabledKeys, setViduImageDisabledKeys] = useState<string[]>([]);
  // 火山引擎级联增强精确查表 state
  const [volcCascadePriceTable, setVolcCascadePriceTable] = useState<Record<string, number>>({});
  const [volcCascadeDisabledKeys, setVolcCascadeDisabledKeys] = useState<string[]>([]);
  // 火山音频生成 1.5 分模态查表 state
  const [volcAudioPriceTable, setVolcAudioPriceTable] = useState<Record<string, number>>({ ...DEFAULT_VOLC_AUDIO_PRICE_TABLE });
  const [volcAudioDisabledKeys, setVolcAudioDisabledKeys] = useState<string[]>([]);
  const [volcAudioDurationUnit, setVolcAudioDurationUnit] = useState<'minute' | 'second'>('minute');
  const [allProviders, setAllProviders] = useState<ModelProvider[]>([]);
  const [allTypes, setAllTypes] = useState<ModelType[]>([]);
  const [filterProvider, setFilterProvider] = useState<number | null>(null);
  const [filterTypeSelect, setFilterTypeSelect] = useState<number | null>(null);
  const [hasVolcengineEnhance, setHasVolcengineEnhance] = useState(false);
  const [ruleSearchKeyword, setRuleSearchKeyword] = useState('');
  const [ruleCategoryFilter, setRuleCategoryFilter] = useState<'all' | 'general' | 'vendor'>('all');
  const [showAllRuleCards, setShowAllRuleCards] = useState<boolean>();
  const [customRuleRemarks, setCustomRuleRemarks] = useState<Record<string, string>>({});
  const [editingRuleRemarkKey, setEditingRuleRemarkKey] = useState<string | null>(null);
  const [ruleRemarkDraft, setRuleRemarkDraft] = useState('');
  const tableContainerRef = useRef<HTMLDivElement>(null);
  const newFormReadyRef = useRef(false);
  const hydratedEditIdRef = useRef<string | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [filterType, filterPricingType, searchText, filterProvider, filterTypeSelect]);

  const fetchPlugins = async () => {
    try {
      const res = await fetchActivePlugins();
      const active = res?.active_plugins || [];
      setHasVolcengineEnhance(active.some((p: any) => p.name === 'volcengine_enhance'));
    } catch (e) {
      console.error(e);
    }
  };

  const fetchClassifications = async () => {
    try {
      const providers = await (request.get('/model-providers') as any);
      setAllProviders(Array.isArray(providers) ? providers.filter(p => p.is_active) : []);
      const types = await (request.get('/model-types') as any);
      setAllTypes(Array.isArray(types) ? types.filter(t => t.is_active) : []);
    } catch (e) {
      console.error(e);
    }
  };

  const fetchItems = async () => {
    const version = ++fetchVersion.current;
    setLoading(true);
    setLoadError(false);
    try {
      const list = await (request.get('/billing-rules') as any);
      if (version !== fetchVersion.current) return;
      if (!Array.isArray(list)) throw new Error('Invalid billing rule list');
      // Preserve the API order by sort_order DESC, id DESC on both mobile and desktop.
      setItems(list);
    } catch {
      if (version === fetchVersion.current) setLoadError(true);
    } finally {
      if (version === fetchVersion.current) setLoading(false);
    }
  };

  useEffect(() => {
    fetchClassifications();
    fetchPlugins();
  }, []);

  useEffect(() => {
    fetchItems();
    return () => { fetchVersion.current++; };
  }, [routeEditId]);

  // ===== PC端鼠标左键按下拖拽滚动表格功能 =====
  useEffect(() => {
    const tableEl = tableContainerRef.current;
    if (!tableEl) return;

    // 查找 Ant Design Table 内部实际滚动的容器
    const container = tableEl.querySelector('.ant-table-content') || tableEl.querySelector('.ant-table-body') as HTMLElement | null;
    if (!container) return;

    let isDown = false;
    let startX: number;
    let scrollLeft: number;

    const handleMouseDown = (e: MouseEvent) => {
      // 避开可操作性子项（按钮、链接、输入框等），以及选中文本的操作
      const target = e.target as HTMLElement;
      if (
        target.closest('button') || 
        target.closest('a') || 
        target.closest('input') || 
        target.closest('textarea') ||
        target.closest('.ant-typography-copy') ||
        target.closest('.ant-select') ||
        target.closest('.ant-table-filter-trigger') ||
        target.closest('.ant-popconfirm') ||
        target.closest('.ant-popover') ||
        window.getSelection()?.toString()
      ) {
        return;
      }

      isDown = true;
      startX = e.pageX - (container as HTMLElement).offsetLeft;
      scrollLeft = (container as HTMLElement).scrollLeft;
    };

    const handleMouseLeave = () => {
      isDown = false;
    };

    const handleMouseUp = () => {
      isDown = false;
    };

    const handleMouseMove = (e: MouseEvent) => {
      if (!isDown) return;
      e.preventDefault();
      const x = e.pageX - (container as HTMLElement).offsetLeft;
      const walk = (x - startX) * 1.5; // 滚动速度倍率
      (container as HTMLElement).scrollLeft = scrollLeft - walk;
    };

    // 默认保持系统默认指针，不显示手掌手势
    (container as HTMLElement).style.cursor = 'default';

    container.addEventListener('mousedown', handleMouseDown as any);
    container.addEventListener('mouseleave', handleMouseLeave as any);
    container.addEventListener('mouseup', handleMouseUp as any);
    container.addEventListener('mousemove', handleMouseMove as any);

    return () => {
      (container as HTMLElement).style.cursor = '';
      container.removeEventListener('mousedown', handleMouseDown as any);
      container.removeEventListener('mouseleave', handleMouseLeave as any);
      container.removeEventListener('mouseup', handleMouseUp as any);
      container.removeEventListener('mousemove', handleMouseMove as any);
    };
  }, [loading]);

  const handleAdd = () => {
    navigate(billingRulesNewPath(adminPath));
  };

  const resetDraft = () => {
    dirtyFields.current.clear();
    strategyDrafts.current.clear();
    strategyChanges.current.clear();
    form.resetFields();
    setInvalidConfig(false);
    setEditingRuleRemarkKey(null);
    setRuleSearchKeyword('');
    setRuleCategoryFilter('all');
    setShowAllRuleCards(undefined);
    setCustomRuleRemarks({});
  };

  const initNewBillingForm = () => {
    resetDraft();
    setEditingItem(null);
    setBillingType('tokens');
    setKlingPriceTable({});
    setKlingDisabledKeys([]);
    setViduVideoPriceTable({});
    setViduVideoDisabledKeys([]);
    setViduActiveAttr('text');
    setViduImagePriceTable({});
    setViduImageDisabledKeys([]);
    setVolcCascadePriceTable({});
    setVolcCascadeDisabledKeys([]);
    setVolcAudioPriceTable({ ...DEFAULT_VOLC_AUDIO_PRICE_TABLE });
    setVolcAudioDisabledKeys([]);
    setVolcAudioDurationUnit('minute');
    form.setFieldsValue({
      pid: '',
      billing_type: 'tokens',
      billing_rule: 'standard',
      pricing_type: 'custom',
      is_active: true,
      sort_order: 0,
      prompt_rate: 0,
      completion_rate: 0,
      fixed_rate: 0,
      duration_rate: 0,
      pricing_tiers: [],
      extended_config: {
        enable_time_multipliers: false,
        invert_time_multipliers: false,
        invert_remainder_multiplier: 1,
        time_input_tz: 'operation',
        time_multipliers: [],
        web_search_rate: 0,
      },
      sd2_resolutions: [
        { resolution: '480p', enabled: false, with_video: 0, without_video: 0 },
        { resolution: '720p', enabled: false, with_video: 0, without_video: 0 },
        { resolution: '1080p', enabled: false, with_video: 0, without_video: 0 },
        { resolution: '4k', enabled: false, with_video: 0, without_video: 0 },
      ],
      volc_audio_rate: 0, volc_base_rate: 0,
      volc_offline_discount: 0.5,
      s1_online_rate: 0, s1_offline_rate: 0,
      prompt_extend_multiplier: 1,
      image_ref_multiplier: 1,
      quality_pricing_enabled: false,
      doubao_fast_enabled: false,
      layer_pricing_enabled: false,
      kling_mode_std: 1.0, kling_mode_pro: 1.33, kling_mode_2k: 1.5, kling_mode_4k: 2.0,
      kling_sound_off: 1.0, kling_sound_on: 1.5,

      kling_enable_mode: true, kling_enable_sound: true, kling_enable_video_ref: false,
      kling_use_price_table: false,
      kling4_resolutions: [
        { resolution: '720p', enabled: true, no_input: 1.0, with_input: 0.6 },
        { resolution: '1080p', enabled: true, no_input: 1.5, with_input: 0.9 },
      ],
      vidu_offpeak_discount: 1.0,
      enable_cached_rate: false,
      cache_write_rate: 0,
      cache_write_1h_rate: 0,
      claude_cache_creation_rate: 0,
      claude_cache_read_rate: 0,
      claude_cache_creation_1h_rate: 0,
      provider_id: null,
      type_id: null,
      supported_models: [],
      free_ref_tokens: 4096,
      ref_token_rate_per_1k: 0.02,
      image_tokens_default: 1024,
      video_ref_tokens_480p: 2886,
      video_ref_tokens_768p: 7459,
      audio_ref_tokens_per_sec: 80,
      ...(() => {
        const gptDefaultValues: Record<string, any> = {};
        GPT_BILLING_ITEMS.forEach(it => {
          gptDefaultValues[`gpt_${it.key}_enabled`] = false;
          gptDefaultValues[`gpt_${it.key}_rate`] = 0;
        });
        return gptDefaultValues;
      })(),
    });
  };

    const hydrateBillingEditor = (item: BillingRuleData) => {
    let tiers: any[];
    let ext: Record<string, any>;
    resetDraft();
    setEditingItem(item);
    try {
      tiers = decodeTiers(item.pricing_tiers).map(tier => ({ ...tier }));
      ext = decodeConfig(item.extended_config);
    } catch {
      setInvalidConfig(true);
      return;
    }

    setBillingType(item.billing_type);
    // 可灵精确查表回显
    if (item.billing_rule === 'kling_video') {
      setKlingPriceTable(ext.price_table || {});
      setKlingDisabledKeys(Array.isArray(ext.price_table_disabled) ? ext.price_table_disabled : []);
    } else {
      setKlingPriceTable({});
      setKlingDisabledKeys([]);
    }
    // Vidu 视频/图片精确查表回显
    if (item.billing_rule === 'vidu_video') {
      setViduVideoPriceTable(ext.price_table || {});
      setViduVideoDisabledKeys(Array.isArray(ext.price_table_disabled) ? ext.price_table_disabled : []);
    } else {
      setViduVideoPriceTable({});
      setViduVideoDisabledKeys([]);
    }
    if (item.billing_rule === 'vidu_image') {
      setViduImagePriceTable(ext.price_table || {});
      setViduImageDisabledKeys(Array.isArray(ext.price_table_disabled) ? ext.price_table_disabled : []);
    } else {
      setViduImagePriceTable({});
      setViduImageDisabledKeys([]);
    }
    if (item.billing_rule === 'volc_enhance_cascade') {
      setVolcCascadePriceTable(ext.price_table || {});
      setVolcCascadeDisabledKeys(Array.isArray(ext.price_table_disabled) ? ext.price_table_disabled : []);
    } else {
      setVolcCascadePriceTable({});
      setVolcCascadeDisabledKeys([]);
    }
    if (item.billing_rule === 'volc_audio_gen') {
      setVolcAudioPriceTable({ ...(ext.price_table || {}) });
      setVolcAudioDisabledKeys(Array.isArray(ext.price_table_disabled) ? ext.price_table_disabled : []);
      setVolcAudioDurationUnit(ext.duration_unit === 'minute' ? 'minute' : 'second');
    } else {
      setVolcAudioPriceTable({ ...DEFAULT_VOLC_AUDIO_PRICE_TABLE });
      setVolcAudioDisabledKeys([]);
      setVolcAudioDurationUnit('minute');
    }

    let timeMultipliers: any[] = [];
    const timeInputTz = ext.time_input_tz === 'admin_display' ? 'admin_display' : 'operation';
    if (Array.isArray(ext.time_multipliers)) {
      timeMultipliers = ext.time_multipliers.map((i: any) => ({
        start: clockValue(i.start),
        end: clockValue(i.end),
        multiplier: i.multiplier ?? 1.0,
        days: normalizeWeekdays(i.days),
        all_day: !!i.all_day,
      })).filter((i: any) => i.all_day || (i.start && i.end));
      if (ext.invert_time_multipliers && !hasExplicitRemainder(ext)) {
        timeMultipliers = migrateLegacyInvertItems(timeMultipliers);
      }
      timeMultipliers = convertScheduleSlots(
        timeMultipliers,
        operationTz,
        scheduleInputTzName(timeInputTz, operationTz, adminTz),
      );
    }

    const defaultSd2Keys = ['480p', '720p', '1080p', '4k'];
    let sd2_resolutions: any[] = [];
    if (ext.resolution_rates && typeof ext.resolution_rates === 'object') {
      const rateMap: Record<string, any> = {};
      Object.keys(ext.resolution_rates).forEach(res => {
        rateMap[res.trim().toLowerCase()] = ext.resolution_rates[res];
      });
      const seen = new Set<string>();
      defaultSd2Keys.forEach(res => {
        seen.add(res);
        const matched = rateMap[res];
        sd2_resolutions.push({
          resolution: res,
          enabled: !!matched,
          with_video: matched?.with_video || 0,
          without_video: matched?.without_video || 0,
        });
      });
      Object.keys(rateMap).forEach(res => {
        if (!seen.has(res)) {
          sd2_resolutions.push({
            resolution: res,
            enabled: true,
            with_video: rateMap[res]?.with_video || 0,
            without_video: rateMap[res]?.without_video || 0,
          });
        }
      });
    } else {
      sd2_resolutions = defaultSd2Keys.map(res => ({
        resolution: res,
        enabled: false,
        with_video: 0,
        without_video: 0,
      }));
    }

    const defaultKling4Keys = ['720p', '1080p'];
    let kling4_resolutions: any[] = [];
    const savedRates = item.billing_rule === 'kling4_video' && typeof ext.resolution_rates === 'object' ? ext.resolution_rates : null;
    if (savedRates) {
      const rateMap = Object.fromEntries(Object.entries(savedRates).map(([k, v]) => [k.trim().toLowerCase(), v as any]));
      const keys = Array.from(new Set([...defaultKling4Keys, ...Object.keys(rateMap)]));
      kling4_resolutions = keys.map(res => {
        const r = rateMap[res];
        return {
          resolution: res,
          enabled: !!r,
          no_input: r?.no_input ?? (res === '720p' ? 1.0 : 1.5),
          with_input: r?.with_input ?? (res === '720p' ? 0.6 : 0.9),
        };
      });
    } else {
      kling4_resolutions = defaultKling4Keys.map(res => ({
        resolution: res,
        enabled: true,
        no_input: res === '720p' ? 1.0 : 1.5,
        with_input: res === '720p' ? 0.6 : 0.9,
      }));
    }

    const isClaude = item.billing_type === 'tokens' && isClaudeRule(item);
    const targetRule = isClaude ? 'claude' : billingRuleKey(item.billing_type, item.billing_rule);
    if (typeof ext.rule_remark === 'string') {
      setCustomRuleRemarks({ [item.billing_type + ':' + targetRule]: ext.rule_remark });
    }

    form.setFieldsValue({
      ...item,
      billing_rule: targetRule,
      pricing_tiers: tiers,
      sd2_resolutions,
      kling4_resolutions,
      volc_audio_rate: ext.audio_rate || 0,
      volc_base_rate: ext.base_rate || 0,
      volc_offline_discount: ext.offline_discount ?? 0.5,
      s1_online_rate: ext.online_rate || 0,
      s1_offline_rate: ext.offline_rate || 0,
      image_prompt_rate: ext.image_prompt_rate || 0,
      image_completion_rate: ext.image_completion_rate || 0,
      prompt_extend_multiplier: ext.prompt_extend_multiplier ?? 1,
      image_ref_multiplier: ext.image_ref_multiplier ?? 1,
      free_image_count: resolveFreeImageCount(ext.free_image_count, item.billing_rule),
      free_ref_tokens: ext.free_ref_tokens ?? 4096,
      ref_token_rate_per_1k: ext.ref_token_rate_per_1k ?? 0.02,
      image_tokens_default: ext.image_tokens_default ?? 1024,
      video_ref_tokens_480p: ext.video_ref_tokens_per_sec?.['480p'] ?? 2886,
      video_ref_tokens_768p: ext.video_ref_tokens_per_sec?.['768p'] ?? 7459,
      audio_ref_tokens_per_sec: ext.audio_ref_tokens_per_sec ?? 80,
      quality_pricing_enabled: !!ext.quality_pricing_enabled
        || (item.billing_rule === 'image_size_pixel' && tiers.some((t: any) => t.quality_pricing)),
      doubao_fast_enabled: !!ext.doubao_fast_enabled,
      layer_pricing_enabled: !!ext.layer_pricing_enabled
        || (item.billing_rule === 'volc_seedream_pro' && tiers.some((t: any) => Number(t.layer_rate) > 0)),
      kling_mode_std: ext.mode_multipliers?.std ?? 1.0,
      kling_mode_pro: ext.mode_multipliers?.pro ?? 1,
      kling_mode_4k: ext.mode_multipliers?.['4k'] ?? 1,
      kling_mode_2k: ext.mode_multipliers?.['2k'] ?? 1,
      kling_sound_off: ext.sound_multipliers?.off ?? 1.0,
      kling_sound_on: ext.sound_multipliers?.on ?? 1,


      kling_enable_mode: ext.enable_mode !== false,
      kling_enable_sound: ext.enable_sound !== false,
      kling_enable_video_ref: ext.enable_video_ref === true,
      enable_video_ref: ext.enable_video_ref !== false,
      kling_use_price_table: item.billing_rule === 'kling_video' && !!ext.price_table && Object.keys(ext.price_table).length > 0,
      vidu_offpeak_discount: ext.offpeak_discount ?? 1.0,
      enable_cached_rate: isClaude ? false : (item as any).cached_rate > 0,
      claude_cache_creation_rate: (item as any).claude_cache_creation_rate || 0,
      claude_cache_read_rate: (item as any).claude_cache_read_rate || 0,
      cache_write_rate: ext.cache_write_rate ?? 0,
      cache_write_1h_rate: ext.cache_write_1h_rate ?? 0,
      claude_cache_creation_1h_rate: ext.claude_cache_creation_1h_rate ?? 0,
      is_active: Number(item.is_active) === 1,
      provider_id: item.provider_id ?? null,
      type_id: item.type_id ?? null,
      supported_models: Array.isArray(ext.supported_models) ? ext.supported_models : [],
      ...(() => {
        const gptConfig = ext.gpt_config || {};
        const gptValues: Record<string, any> = {};
        GPT_BILLING_ITEMS.forEach(it => {
          const cfg = gptConfig[it.key] || {};
          gptValues[`gpt_${it.key}_enabled`] = !!cfg.enabled;
          gptValues[`gpt_${it.key}_rate`] = cfg.rate ?? 0;
        });
        return gptValues;
      })(),
      extended_config: {
        enable_time_multipliers: !!ext.enable_time_multipliers,
        invert_time_multipliers: !!ext.invert_time_multipliers,
        invert_remainder_multiplier: invertRemainderFromExt(ext),
        time_input_tz: timeInputTz,
        time_multipliers: timeMultipliers,
        web_search_rate: ext.web_search_rate || 0,
      },
    });
  };

  const handleEdit = (item: BillingRuleData) => {
    navigate(billingRulesEditPath(adminPath, item.pid || item.id));
  };

  const handleCloseEditor = () => {
    navigate(billingRulesListPath(adminPath));
  };

  useEffect(() => {
    const legacyPid = searchParams.get('pid');
    const legacyId = searchParams.get('edit_id');
    const target = legacyPid || legacyId;
    if (target) {
      navigate(billingRulesEditPath(adminPath, target), { replace: true });
    }
  }, [searchParams, adminPath]);

  useEffect(() => {
    if (!isNewRoute) {
      newFormReadyRef.current = false;
      return;
    }
    if (newFormReadyRef.current) return;
    newFormReadyRef.current = true;
    initNewBillingForm();
  }, [isNewRoute]);

  useEffect(() => {
    if (!routeEditId) {
      // 新建页点「保存更新」会先短暂停在 /new 再跳编辑页；此时不要清掉刚写入的 id，否则列表尚未包含新规则时会被误踢回列表
      if (!isNewRoute) {
        hydratedEditIdRef.current = null;
      }
      return;
    }
    if (hydratedEditIdRef.current === routeEditId) return;
    if (loading || loadError) return;
    const target = items.find((item) => item.pid && String(item.pid) === String(routeEditId))
      || items.find((item) => String(item.id) === String(routeEditId));
    if (target) {
      hydratedEditIdRef.current = routeEditId;
      hydrateBillingEditor(target);
    } else if (editingItem && ((editingItem.pid && String(editingItem.pid) === String(routeEditId)) || String(editingItem.id) === String(routeEditId))) {
      hydratedEditIdRef.current = routeEditId;
    } else {
      message.error(b.missingRule);
      handleCloseEditor();
    }
  }, [routeEditId, items, loading, loadError, isNewRoute, editingItem]);

  const handleDelete = async (id: number) => {
    try {
      const result: any = await request.delete(`/billing-rules/${id}`);
      if (result?.deleted !== id) {
        message.error(b.unconfirmed);
        fetchItems();
        return;
      }
      message.success(t('common.success'));
      fetchItems();
    } catch (e) {
      console.error(e);
    }
  };

  const openCopy = (record: BillingRuleData) => {
    setCopySource(record);
    setCopyName(record.name + ' · ' + t('common.copy'));
  };

  const commitCopy = async () => {
    if (!copySource || copying) return;
    const nameTrim = (copyName || '').trim();
    if (!nameTrim) {
      message.error(b.nameRequired);
      return;
    }
    if (items.some(i => i.name === nameTrim)) {
      message.error(b.duplicateName);
      return;
    }
    try {
      setCopying(true);
      let payload;
      try {
        payload = billingCopy(copySource, nameTrim);
      } catch {
        message.error(b.invalidConfig);
        return;
      }
      const issue = billingRuleError(payload);
      if (issue) {
        message.error(b[issue]);
        return;
      }
      const saved = await request.post('/billing-rules', payload);
      if (!billingReceipt(saved)) {
        message.error(b.unconfirmed);
        fetchItems();
        return;
      }
      message.success(t('common.success'));
      setCopySource(null);
      fetchItems();
    } catch (e) {
      console.error(e);
    } finally {
      setCopying(false);
    }
  };

  const handleSave = async (values: any, stayOnPage = false) => {
    if (saving || !editorReady) return;
    setSaving(true);
    try {
      values = { ...values };
      if (!String(values.name || '').trim()) {
        message.error(b.nameRequired);
        return;
      }
      if (items.some(item => item.id !== editingItem?.id && item.name === values.name.trim())) {
        message.error(b.duplicateName);
        return;
      }
      for (const [field, value] of Object.entries(values)) {
        if (/_rate$/.test(field) && value == null && dirtyFields.current.has(field) &&
            !['cache_write_rate', 'cache_write_1h_rate', 'claude_cache_creation_1h_rate', 'cached_rate'].includes(field)) {
          form.setFields([{ name: field, errors: [b.invalidRate] }]);
          form.scrollToField(field, { block: 'center', focus: true });
          message.error(b.invalidRate);
          return;
        }
      }
      const draftIssue = billingDraftError(values);
      if (draftIssue) {
        message.error(b[draftIssue]);
        return;
      }
      // 提取并校验时间段倍率设置
      const enableTimeMultipliers = form.getFieldValue(['extended_config', 'enable_time_multipliers']) === true;
      let timeMultipliers = form.getFieldValue(['extended_config', 'time_multipliers']) || [];

      if (enableTimeMultipliers) {
        if (!timeMultipliers.length) {
          message.error(b.timeRequired);
          return;
        }
        const intervals = [];
        for (let i = 0; i < timeMultipliers.length; i++) {
          const item = timeMultipliers[i];
          if (!isValidRate(item.multiplier)) {
            message.error('#' + (i + 1) + ' · ' + b.invalidMultiplier);
            return;
          }

          const days = normalizeWeekdays(item.days);
          if (days.length === 0) {
            message.error('#' + (i + 1) + ' · ' + t('models.weekday_label'));
            return;
          }

          if (isAllDayMultiplier(item)) {
            continue;
          }

          if (!item.start || !item.end) {
            message.error(b.invalidTime);
            return;
          }
          const startMin = item.start.hour() * 60 + item.start.minute();
          const endMin = item.end.hour() * 60 + item.end.minute();

          if (startMin === endMin) {
            message.error('#' + (i + 1) + ' · ' + b.invalidTime);
            return;
          }

          intervals.push(...expandTimeMultiplierIntervals(startMin, endMin, days, i));
        }

        const overlap = findOverlappingTimeMultipliers(intervals);
        if (overlap) {
          const [intA, intB] = overlap;
          message.error([b.overlap, weekdayLabels[intA.day - 1], '#' + (intA.index + 1), '#' + (intB.index + 1)].join(' · '));
          return;
        }
        const allDayOverlap = findOverlappingAllDayDays(timeMultipliers);
        if (allDayOverlap) {
          message.error([b.overlap, weekdayLabels[allDayOverlap.day - 1], '#' + (allDayOverlap.a + 1), '#' + (allDayOverlap.b + 1)].join(' · '));
          return;
        }
      }
      if (!tierRules.has(values.billing_rule)) {
        values.pricing_tiers = [];
      }

      // 只有特定多模态规则才打包 extended_config，其他保持空对象
      let extConfig: Record<string, any> = {};
      if (values.billing_rule === 'seedance2.0') {
        let resRates: any = {};
        if (values.sd2_resolutions && Array.isArray(values.sd2_resolutions)) {
          values.sd2_resolutions.forEach((item: any) => {
            const key = String(item.resolution || '').trim().toLowerCase();
            if (item.enabled && key) {
              resRates[key] = {
                with_video: item.with_video || 0,
                without_video: item.without_video || 0
              };
            }
          });
        }
        extConfig = { resolution_rates: resRates };
      } else if (values.billing_rule === 'seedance1.5pro') {
        extConfig = {
          audio_rate: values.volc_audio_rate || 0,
          base_rate: values.volc_base_rate || 0,
          offline_discount: values.volc_offline_discount ?? 0.5,
        };
      } else if (values.billing_rule === 'seedance1.0') {
        extConfig = {
          online_rate: values.s1_online_rate || 0,
          offline_rate: values.s1_offline_rate || 0,
        };
      } else if (values.billing_rule === 'kling_video') {
        // 直接从 form store 读取（这些字段通过条件渲染挂载，onFinish values 中可能缺失）
        const enableMode = form.getFieldValue('kling_enable_mode') !== false;
        const enableSound = form.getFieldValue('kling_enable_sound') !== false;
        const enableVideoRef = form.getFieldValue('kling_enable_video_ref') === true;
        const usePriceTable = form.getFieldValue('kling_use_price_table');
        if (usePriceTable) {
          // 精确查表模式——从 React state 读取
          extConfig = {
            price_table: klingPriceTable,
            price_table_disabled: klingDisabledKeys,
            enable_mode: enableMode,
            enable_sound: enableSound,
            enable_video_ref: enableVideoRef,
          };
        } else {
          // 倍率模式（兼容旧规则）
          extConfig = {
            mode_multipliers: { std: values.kling_mode_std ?? 1.0, pro: values.kling_mode_pro ?? 1.33, '2k': values.kling_mode_2k ?? 1.5, '4k': values.kling_mode_4k ?? 2.0 },
            sound_multipliers: { off: values.kling_sound_off ?? 1.0, on: values.kling_sound_on ?? 1.5 },

            enable_mode: enableMode,
            enable_sound: enableSound,
          };
        }
      } else if (values.billing_rule === 'kling4_video') {
        let resRates: Record<string, { no_input: number; with_input: number }> = {};
        if (values.kling4_resolutions && Array.isArray(values.kling4_resolutions)) {
          values.kling4_resolutions.forEach((item: any) => {
            const key = String(item.resolution || '').trim().toLowerCase();
            if (item.enabled && key) {
              resRates[key] = {
                no_input: item.no_input || 0,
                with_input: item.with_input || 0,
              };
            }
          });
        }
        extConfig = { resolution_rates: resRates };
      } else if (values.billing_rule === 'vidu_video') {
        extConfig = {
          price_table: viduVideoPriceTable,
          price_table_disabled: viduVideoDisabledKeys,
          offpeak_discount: values.vidu_offpeak_discount ?? 1.0,
        };
      } else if (values.billing_rule === 'volc_enhance_cascade') {
        extConfig = {
          price_table: volcCascadePriceTable,
          price_table_disabled: volcCascadeDisabledKeys,
        };
      } else if (values.billing_rule === 'volc_audio_gen') {
        const activeRates = Object.entries(volcAudioPriceTable)
          .filter(([k]) => !volcAudioDisabledKeys.includes(k))
          .map(([, v]) => Number(v) || 0);
        values.duration_rate = activeRates.length > 0 ? Math.max(...activeRates) : 0;
        extConfig = {
          duration_unit: volcAudioDurationUnit,
          price_table: volcAudioPriceTable,
          ...(volcAudioDisabledKeys.length > 0 ? { price_table_disabled: volcAudioDisabledKeys } : {}),
        };
      } else if (values.billing_rule === 'vidu_image') {
        extConfig = {
          price_table: viduImagePriceTable,
          price_table_disabled: viduImageDisabledKeys,
        };
      } else if (values.billing_rule === 'multimodal') {
        extConfig = {
          image_prompt_rate: values.image_prompt_rate || 0,
          image_completion_rate: values.image_completion_rate || 0,
        };
        values.completion_rate = values.completion_rate || 0;
      } else if (values.billing_rule === 'gpt_billing') {
        const gpt_config: Record<string, any> = {};
        GPT_BILLING_ITEMS.forEach(it => {
          gpt_config[it.key] = {
            enabled: !!values[`gpt_${it.key}_enabled`],
            rate: values[`gpt_${it.key}_rate`] || 0,
          };
        });

        extConfig = {
          gpt_config,
        };
        values.prompt_rate = values.gpt_input_text_rate || 0;
        values.completion_rate = values.gpt_output_image_rate || 0;
        values.cached_rate = 0;
        values.fixed_rate = 0;
        values.duration_rate = 0;
        values.claude_cache_creation_rate = 0;
        values.claude_cache_read_rate = 0;
      } else if (values.billing_rule === 'kimi_chat') {
        extConfig = {
          ...extConfig,
          cache_write_rate: Number(values.cache_write_rate || 0),
          cache_write_1h_rate: Number(values.cache_write_1h_rate || 0),
        };
      }

      // 图像模型特有：提示词扩写倍率（per_image 全局生效，image_resolution 仅保留扩写倍率，有图倍率已下沉到每个阶梯行）
      if (values.billing_rule === 'per_image') {
        extConfig = { ...extConfig, prompt_extend_multiplier: values.prompt_extend_multiplier ?? 1, image_ref_multiplier: values.image_ref_multiplier ?? 1 };
      } else if (values.billing_rule === 'image_resolution') {
        extConfig = { ...extConfig, prompt_extend_multiplier: values.prompt_extend_multiplier ?? 1 };
      } else if (values.billing_rule === 'image_size_pixel') {
        const qpEnabled = form.getFieldValue('quality_pricing_enabled') === true;
        extConfig = {
          ...extConfig,
          prompt_extend_multiplier: values.prompt_extend_multiplier ?? 1,
          quality_pricing_enabled: qpEnabled,
        };
      } else if (values.billing_rule === 'doubao_chat') {
        const fastEnabled = form.getFieldValue('doubao_fast_enabled') === true;
        extConfig = { ...extConfig, doubao_fast_enabled: fastEnabled };
      } else if (values.billing_rule === 'minimax_h3' || values.billing_rule === 'video_seconds_io' || values.billing_rule === 'video_seconds_ref' || values.billing_rule === 'volc_seedream_pro') {
        const freeDefault = formDefaultFreeImageCount(values.billing_rule);
        const freeCount = Number(values.free_image_count ?? freeDefault);
        extConfig = {
          ...extConfig,
          free_image_count: Number.isFinite(freeCount) && freeCount >= 0 ? freeCount : freeDefault,
        };
        if (values.billing_rule === 'video_seconds_ref') {
          extConfig.enable_video_ref = form.getFieldValue('enable_video_ref') !== false;
        }
        if (values.billing_rule === 'volc_seedream_pro') {
          extConfig.layer_pricing_enabled = form.getFieldValue('layer_pricing_enabled') === true;
        }
      } else if (values.billing_rule === 'fal_ref_video') {
        extConfig = {
          ...extConfig,
          free_ref_tokens: Number(values.free_ref_tokens ?? 4096),
          ref_token_rate_per_1k: Number(values.ref_token_rate_per_1k ?? 0.02),
          image_tokens_default: Number(values.image_tokens_default ?? 1024),
          video_ref_tokens_per_sec: {
            '480p': Number(values.video_ref_tokens_480p ?? 2886),
            '768p': Number(values.video_ref_tokens_768p ?? 7459),
          },
          audio_ref_tokens_per_sec: Number(values.audio_ref_tokens_per_sec ?? 80),
        };
      }
      if (Array.isArray(values.supported_models) && values.supported_models.length > 0) {
        extConfig.supported_models = values.supported_models;
      }
      const currentRuleRemarkKey = `${values.billing_type || billingType}:${values.billing_rule}`;
      if (customRuleRemarks[currentRuleRemarkKey]?.trim()) {
        extConfig.rule_remark = customRuleRemarks[currentRuleRemarkKey].trim();
      }
      if (supportsWebSearch(values.billing_type, values.billing_rule)) {
        const wsRate = values.extended_config?.web_search_rate ?? values.web_search_rate;
        if (wsRate !== undefined) extConfig.web_search_rate = wsRate;
      } else {
        delete extConfig.web_search_rate;
      }
      if (values.billing_rule === 'claude') {
        values.enable_cached_rate = false;
        values.cached_rate = 0;
        values.claude_cache_creation_rate = Number(values.claude_cache_creation_rate || 0);
        values.claude_cache_read_rate = Number(values.claude_cache_read_rate || 0);
        if (Number(values.claude_cache_creation_1h_rate) > 0) {
          extConfig.claude_cache_creation_1h_rate = Number(values.claude_cache_creation_1h_rate);
        } else {
          delete extConfig.claude_cache_creation_1h_rate;
        }
      } else {
        values.claude_cache_creation_rate = 0;
        values.claude_cache_read_rate = 0;
        delete extConfig.claude_cache_creation_1h_rate;
      }

      // 将时间段倍率配置序列化为 HH:mm 并写入 extConfig
      const invertRemainderField = form.getFieldValue(['extended_config', 'invert_remainder_multiplier']);
      const invertRemainderRaw = invertRemainderField == null || invertRemainderField === '' ? NaN : Number(invertRemainderField);
      if (enableTimeMultipliers && (!Number.isFinite(invertRemainderRaw) || invertRemainderRaw < 0)) {
        message.error(b.invalidMultiplier);
        return;
      }
      if (enableTimeMultipliers) {
        const timeInputTz = form.getFieldValue(['extended_config', 'time_input_tz']) === 'admin_display'
          ? 'admin_display'
          : 'operation';
        const storedMultipliers = convertScheduleSlots(
          timeMultipliers,
          scheduleInputTzName(timeInputTz, operationTz, adminTz),
          operationTz,
        );
        const storedIntervals = [];
        for (let i = 0; i < storedMultipliers.length; i++) {
          const item: any = storedMultipliers[i];
          const days = normalizeWeekdays(item.days);
          if (isAllDayMultiplier(item)) continue;
          if (!item.start || !item.end || typeof item.start.format !== 'function' || typeof item.end.format !== 'function') {
            message.error('#' + (i + 1) + ' · ' + b.invalidTime);
            return;
          }
          const startMin = item.start.hour() * 60 + item.start.minute();
          const endMin = item.end.hour() * 60 + item.end.minute();
          if (startMin === endMin) {
            message.error('#' + (i + 1) + ' · ' + b.invalidTime);
            return;
          }
          storedIntervals.push(...expandTimeMultiplierIntervals(startMin, endMin, days, i));
        }
        if (findOverlappingTimeMultipliers(storedIntervals)) {
          message.error(b.overlap + ' · UTC+8');
          return;
        }
        const formattedMultipliers = storedMultipliers.map((item: any) => {
          const days = normalizeWeekdays(item.days);
          if (isAllDayMultiplier(item)) {
            return {
              all_day: true,
              multiplier: item.multiplier ?? 1.0,
              days,
            };
          }
          return {
            start: item.start.format("HH:mm"),
            end: item.end.format("HH:mm"),
            multiplier: item.multiplier ?? 1.0,
            days,
          };
        });
        extConfig = {
          ...extConfig,
          enable_time_multipliers: true,
          invert_time_multipliers: true,
          invert_remainder_multiplier: invertRemainderRaw,
          time_input_tz: timeInputTz,
          time_multipliers: formattedMultipliers,
        };
      } else {
        extConfig = {
          ...extConfig,
          enable_time_multipliers: false,
          invert_time_multipliers: false,
          time_multipliers: [],
        };
        delete extConfig.invert_remainder_multiplier;
      }

      // 开关关闭时清零对应费率，防止旧值残留（kimi_chat 与 claude 直接按输入费率生效，不依赖布尔开关）
      if (!values.enable_cached_rate && values.billing_rule !== 'kimi_chat') values.cached_rate = 0;
      delete values.enable_cached_rate;

      const draft = {
        prompt_rate: 0,
        completion_rate: 0,
        fixed_rate: 0,
        duration_rate: 0,
        ...values,
        provider_id: values.provider_id || null,
        type_id: values.type_id || null,
        cached_rate: values.cached_rate || 0,
        claude_cache_creation_rate: values.claude_cache_creation_rate || 0,
        claude_cache_read_rate: values.claude_cache_read_rate || 0,
        pricing_tiers: values.pricing_tiers?.map((tier: any) => {
          const t = {
            ...tier,
            cached_rate: tier.cached_rate || 0,
            cache_write_rate: tier.cache_write_rate || 0,
            cache_write_1h_rate: tier.cache_write_1h_rate || 0,
          };
          t.enabled ??= true;
          if (typeof t.resolution === 'string') t.resolution = t.resolution.trim();
          if (typeof t.size === 'string') t.size = t.size.trim();
          if (values.billing_rule === 'image_size_pixel') {
            t.quality_pricing = form.getFieldValue('quality_pricing_enabled') === true;
          }
          if (values.billing_rule === 'doubao_chat' && !form.getFieldValue('doubao_fast_enabled')) {
            t.fast_prompt_rate = 0; t.fast_completion_rate = 0; t.fast_cached_rate = 0;
            t.fast_audio_prompt_rate = 0; t.fast_audio_cached_rate = 0;
          }
          if (values.billing_rule === 'volc_seedream_pro' && !form.getFieldValue('layer_pricing_enabled')) {
            t.layer_rate = 0;
          }
          if (values.billing_rule === 'video_seconds_ref') {
            const isRefAware = form.getFieldValue('enable_video_ref') !== false;
            if (isRefAware) {
              t.rate_no_ref = Number(tier.rate_no_ref ?? tier.rate ?? 0);
              t.rate_ref = Number(tier.rate_ref ?? tier.rate ?? 0);
              t.input_rate_ref = Number(tier.input_rate_ref ?? tier.input_rate ?? 0);
              t.rate = t.rate_no_ref;
              t.input_rate = t.input_rate_ref;
            } else {
              t.rate = Number(tier.rate ?? 0);
              t.input_rate = Number(tier.input_rate ?? 0);
            }
          }
          return t;
        }) || [],
        extended_config: extConfig,
      };
      const payload = billingPayload(draft, editingItem, dirtyFields.current);
      const issue = billingRuleError({ ...editingItem, ...payload });
      if (issue) {
        message.error(b[issue]);
        return;
      }
      if (!Object.keys(payload).length) {
        if (stayOnPage) message.info(b.unchanged);
        else handleCloseEditor();
        return;
      }
      const wasCreate = !editingItem;
      let saved: any;
      if (editingItem) {
        saved = await request.put(`/billing-rules/${editingItem.id}`, payload);
      } else {
        saved = await request.post('/billing-rules', payload);
      }
      const rule = billingReceipt(saved, editingItem?.id);
      if (!rule) {
        message.error(b.unconfirmed);
        fetchItems();
        return;
      }
      message.success(t('common.success'));
      if (stayOnPage) {
        hydrateBillingEditor(rule);
        if (wasCreate) {
          hydratedEditIdRef.current = String(rule.pid || rule.id);
          navigate(billingRulesEditPath(adminPath, rule.pid || rule.id), { replace: true });
        }
      } else {
        handleCloseEditor();
      }
      fetchItems();
    } catch (e) {
      console.error(e);
    } finally {
      setSaving(false);
    }
  };

  const saveAndStay = async () => {
    try {
      const values = await form.validateFields();
      await handleSave(values, true);
    } catch (error: any) {
      const first = error?.errorFields?.[0]?.name;
      if (first) form.scrollToField(first, { block: 'center', focus: true });
    }
  };

  const handleRestoreDefault = async () => {
    if (!editingItem || !editorReady || saving || editingItem.is_system !== 1) return;
    Modal.confirm({
      title: t('common.restore_defaults'),
      content: b.restoreWarning,
      okText: t('common.confirm'),
      cancelText: t('common.cancel'),
      okButtonProps: { danger: true },
      onOk: async () => {
        setSaving(true);
        try {
          const resp = await request.post(`/billing-rules/${editingItem.id}/restore-default`);
          const rule = billingReceipt(resp, editingItem.id);
          if (!rule) {
            message.error(b.unconfirmed);
            return;
          }
          hydrateBillingEditor(rule);
          message.success(t('common.success'));
          fetchItems();
        } finally {
          setSaving(false);
        }
      },
    });
  };

  const columns = [
    {
      title: 'PID',
      dataIndex: 'pid',
      key: 'pid',
      width: 120,
      render: (text: string, record: BillingRuleData) => (
        <Tag 
          color="blue" 
          style={{ cursor: 'pointer' }}
          onClick={() => handleEdit(record)}
          title={t('models.edit_billing_rule')}
        >
          {text || '-'}
        </Tag>
      )
    },
    {
      title: t('models.template_name'),
      dataIndex: 'name',
      key: 'name',
      width: 200,
      render: (text: string, record: BillingRuleData) => (
        <Text 
          strong 
          style={{ cursor: 'pointer' }}
          onClick={() => handleEdit(record)}
          title={t('models.edit_billing_rule')}
        >
          {text}
        </Text>
      )
    },
    {
      title: categoryLabel + ' / ' + t('models.billing_rule'),
      key: 'attributes',
      width: 250,
      render: (_: any, record: BillingRuleData) => {
        const p = record.provider_id != null ? allProviders.find(x => Number(x.id) === Number(record.provider_id)) : undefined;
        const tObj = record.type_id != null ? allTypes.find(x => Number(x.id) === Number(record.type_id)) : undefined;
        const colors: Record<string, string> = { tokens: 'cyan', requests: 'orange', duration: 'purple' };

        return (
          <Space size={[4, 4]} wrap>
            {p && <Tag color="default" style={{ margin: 0 }}>{localizeClassificationName(p, i18n.language, t)}</Tag>}
            {tObj && <Tag color="processing" style={{ margin: 0 }}>{localizeClassificationName(tObj, i18n.language, t)}</Tag>}
            <Tag color={record.pricing_type === 'official' ? 'orange' : 'green'} style={{ margin: 0 }}>{pricingTypeLabel(record.pricing_type)}</Tag>
            {Number(record.is_active) === 0 && <Tag>{t('common.disabled')}</Tag>}
            <Tag color={colors[record.billing_type]} style={{ margin: 0 }}>{t(`models.type_${record.billing_type}`)}</Tag>
          </Space>
        );
      }
    },
    {
      title: t('models.rates'),
      key: 'rates',
      width: 320,
      render: (_: any, record: BillingRuleData) => {
        return <RateDisplay rule={record} currencySymbol={currencySymbol} formatPrice={formatPrice} />;
      }
    },
    {
      title: b.origin,
      dataIndex: 'is_system',
      key: 'is_system',
      render: (isSystem: number) => {
        const isSys = isSystem === 1;
        return (
          <Tag color={isSys ? 'blue' : 'orange'}>
            {isSys ? b.preset : b.manual}
          </Tag>
        );
      },
      width: 120,
    },
    {
      title: t('models.sort_order'),
      dataIndex: 'sort_order',
      key: 'sort_order',
      width: 100,
      sorter: (a: BillingRuleData, b: BillingRuleData) => (a.sort_order || 0) - (b.sort_order || 0),
      render: (sort_order: number) => <Text type="secondary" style={{ fontSize: 13 }}>{sort_order || 0}</Text>,
    },
    {
      title: t('common.updated'),
      dataIndex: 'updated_at',
      key: 'updated_at',
      width: 170,
      sorter: (a: BillingRuleData, b: BillingRuleData) => {
        const timeA = a.updated_at ? dayjs(a.updated_at).valueOf() : 0;
        const timeB = b.updated_at ? dayjs(b.updated_at).valueOf() : 0;
        return timeA - timeB;
      },
      render: (text: string) => <Text type="secondary" style={{ fontSize: 12 }}>{formatApiDateTime(text)}</Text>,
    },
    {
      title: t('common.actions'),
      key: 'actions',
      render: (_: any, record: BillingRuleData) => (
        <Space>
          <Button aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} size="small" />
          <Button aria-label={t('common.copy')} icon={<CopyOutlined />} onClick={() => openCopy(record)} size="small" />
          {record.is_system === 1 ? (
            <Tooltip title={b.locked}>
              <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} disabled size="small" />
            </Tooltip>
          ) : (
            <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
              <Button aria-label={t('common.delete')} icon={<DeleteOutlined />} danger size="small" />
            </Popconfirm>
          )}
        </Space>
      ),
      width: 150,
    },
  ];

  const filteredItems = items.filter(item => {
    if (filterType !== 'all' && item.billing_type !== filterType) return false;
    if (filterPricingType === 'system' && item.is_system !== 1) return false;
    if (filterPricingType === 'manual' && item.is_system === 1) return false;
    if (searchText) {
      const lower = searchText.trim().toLowerCase();
      if (!item.name?.toLowerCase().includes(lower) && !String(item.pid || '').toLowerCase().includes(lower)) {
        return false;
      }
    }
    if (filterProvider === 0 && item.provider_id) return false;
    if (filterProvider && Number(item.provider_id) !== Number(filterProvider)) return false;
    if (filterTypeSelect === 0 && item.type_id) return false;
    if (filterTypeSelect && Number(item.type_id) !== Number(filterTypeSelect)) return false;
    return true;
  });

  const page = Math.min(currentPage, Math.max(1, Math.ceil(filteredItems.length / pageSize)));
  const paginationConfig = listPagination({
    current: page,
    total: filteredItems.length,
    pageSize,
    onChange,
  });

  return (
    <>
      {loadError && !isNewRoute && (
        <Alert type="error" title={t('common.fetch_failed')} action={<Button onClick={fetchItems}>{t('common.try_again')}</Button>} />
      )}
      {!isEditorOpen && (
        <Card variant="borderless" className="billing-rules-list">
          <div style={{ display: 'flex', flexDirection: screens.xs ? 'column' : 'row', justifyContent: 'space-between', marginBottom: 16, gap: 12 }}>
            <Typography.Title level={4} style={{ margin: 0, fontSize: screens.xs ? 18 : 20, fontWeight: 600 }}>
              {t('menu.billing_rules')}
            </Typography.Title>
            <Button type="primary" icon={<PlusOutlined />} onClick={handleAdd}>
              {screens.xs ? t('common.add') : t('models.create_billing_rule')}
            </Button>
          </div>
          <div className="billing-filters" style={{ marginBottom: 20, display: 'flex', flexWrap: 'wrap', gap: 16, alignItems: 'center' }}>
            <Space wrap>
              <Text strong>{t('models.billing_type')}</Text>
              <Radio.Group
                value={filterType}
                onChange={e => setFilterType(e.target.value)}
                optionType="button"
                buttonStyle="solid"
              >
                <Radio value="all">{t('common.all')}</Radio>
                <Radio value="tokens">{t('models.type_tokens')}</Radio>
                <Radio value="requests">{t('models.type_requests')}</Radio>
                <Radio value="duration">{t('models.type_duration')}</Radio>
              </Radio.Group>
            </Space>
            <Space wrap>
              <Text strong>{b.origin}</Text>
              <Radio.Group
                value={filterPricingType}
                onChange={e => setFilterPricingType(e.target.value)}
                optionType="button"
                buttonStyle="solid"
              >
                <Radio value="all">{t('common.all')}</Radio>
                <Radio value="system">{b.preset}</Radio>
                <Radio value="manual">{b.manual}</Radio>
              </Radio.Group>
            </Space>
            <Input.Search
              placeholder={b.search}
              allowClear
              value={searchText}
              onChange={e => setSearchText(e.target.value)}
              style={{ width: 200 }}
            />
            {auxiliaryCurrencies.length > 0 && (
              <Select
                value={selectedCurrency?.code || ''}
                onChange={setSelectedCurrencyCode}
                style={{ width: 140 }}
                options={[
                  { value: '', label: 'USD ($)' },
                  ...auxiliaryCurrencies.map(c => ({ value: c.code, label: `${c.code} (${c.symbol})` }))
                ]}
              />
            )}
          </div>

          <ClassificationFilter
            providers={[
              ...allProviders.map(p => ({
                ...p,
                count: items.filter(i => i.provider_id != null && Number(i.provider_id) === Number(p.id)).length
              })),
              unclassifiedChip(items.filter(i => !i.provider_id).length),
            ]}
            types={[
              ...allTypes.map(t => ({
                ...t,
                count: items.filter(i => i.type_id != null && Number(i.type_id) === Number(t.id)).length
              })),
              unclassifiedChip(items.filter(i => !i.type_id).length),
            ]}
            selectedProvider={filterProvider}
            selectedType={filterTypeSelect}
            onProviderChange={setFilterProvider}
            onTypeChange={setFilterTypeSelect}
          />

          {screens.xs ? (
            <MobileCardList
              dataSource={filteredItems}
              paginationMode="local"
              loading={loading}
              rowKey="id"
              pagination={paginationConfig}
              renderCard={(record: any) => {
                const colors: Record<string, string> = { tokens: 'cyan', requests: 'orange', duration: 'purple' };
                const p = record.provider_id != null ? allProviders.find(x => Number(x.id) === Number(record.provider_id)) : undefined;
                const tObj = record.type_id != null ? allTypes.find(x => Number(x.id) === Number(record.type_id)) : undefined;
                return (
                  <MobileCard
                    title={<Text strong>{record.name}</Text>}
                    extra={
                      <Tag color={record.is_system === 1 ? 'blue' : 'orange'} style={{ margin: 0 }}>
                        {record.is_system === 1 ? b.preset : b.manual}
                      </Tag>
                    }
                  >
                    <CardRow label={'PID'}><Tag color="blue">{record.pid || '-'}</Tag></CardRow>
                    <CardRow label={categoryLabel}>
                      <Space size={[4, 4]} wrap>
                        {p ? <Tag color="default" style={{ margin: 0 }}>{localizeClassificationName(p, i18n.language, t)}</Tag> : <Tag style={{ margin: 0 }}>{t('common.unclassified')}</Tag>}
                        {tObj ? <Tag color="processing" style={{ margin: 0 }}>{localizeClassificationName(tObj, i18n.language, t)}</Tag> : <Tag style={{ margin: 0 }}>{t('common.unclassified')}</Tag>}
                      </Space>
                    </CardRow>
                    <CardRow label={t('models.billing_type')}>{Number(record.is_active) === 0 && <Tag>{t('common.disabled')}</Tag>}
                      <Tag color={colors[record.billing_type]}>{t(`models.type_${record.billing_type}`)}</Tag></CardRow>
                    <CardRow label={t('models.rates')}><RateDisplay rule={record} currencySymbol={currencySymbol} formatPrice={formatPrice} /></CardRow>
                    <CardRow label={t('models.sort_order')}><Text type="secondary" style={{ fontSize: 13 }}>{record.sort_order || 0}</Text></CardRow>
                    <CardRow label={t('common.updated')}><Text type="secondary" style={{ fontSize: 12 }}>{formatApiDateTime(record.updated_at)}</Text></CardRow>
                    <CardActions>
                      <Button size="small" aria-label={t('common.edit')} icon={<EditOutlined />} onClick={() => handleEdit(record)} />
                      <Button size="small" aria-label={t('common.copy')} icon={<CopyOutlined />} onClick={() => openCopy(record)} />
                      {record.is_system === 1 ? (
                        <Tooltip title={b.locked}>
                          <Button size="small" icon={<DeleteOutlined />} disabled />
                        </Tooltip>
                      ) : (
                        <Popconfirm title={t('common.confirm_delete')} onConfirm={() => handleDelete(record.id)}>
                          <Button size="small" icon={<DeleteOutlined />} danger />
                        </Popconfirm>
                      )}
                    </CardActions>
                  </MobileCard>
                );
              }}
            />
          ) : (
            <div ref={tableContainerRef}>
              <Table
                dataSource={filteredItems}
                columns={columns}
                rowKey="id"
                loading={loading}
                pagination={paginationConfig}
                size="middle"
                scroll={{ x: 'max-content' }}
              />
            </div>
          )}
        </Card>
      )}

      <Modal
        title={b.copy}
        open={!!copySource}
        onCancel={() => !copying && setCopySource(null)}
        closable={!copying}
        cancelButtonProps={{ disabled: copying }}
        onOk={commitCopy}
        confirmLoading={copying}
        okText={t('common.confirm')}
        cancelText={t('common.cancel')}
        destroyOnHidden
      >
        <div style={{ marginBottom: 8 }}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {copySource?.name} · {b.copyHint}
          </Text>
        </div>
        <Input
          autoFocus
          placeholder={b.nameRequired}
          value={copyName}
          onChange={e => setCopyName(e.target.value)}
          onPressEnter={commitCopy}
        />
      </Modal>

      {isEditorOpen && (
        <Card
          className="model-rule-editor billing-editor"
          title={isEditRoute ? t('models.edit_billing_rule') : t('models.create_billing_rule')}
          extra={
            <div className="editor-save-actions">
              <Button onClick={handleCloseEditor} disabled={saving}>{t('common.cancel')}</Button>
              <Button type="primary" loading={saving} disabled={!editorReady} onClick={saveAndStay}>{t('common.save')}</Button>
              {editingItem?.is_system === 1 && (
                <Button danger onClick={handleRestoreDefault} disabled={saving || !editorReady}>{t('common.restore_defaults')}</Button>
              )}
              <Button loading={saving} disabled={!editorReady} onClick={() => form.submit()}>{t('common.save_close')}</Button>
            </div>
          }
        >
          <div style={{ maxWidth: 1400, margin: '0 auto' }}>
            {invalidConfig && <Alert type="error" title={b.invalidConfig} />}
            <Form form={form} disabled={!editorReady || saving} onValuesChange={markChanged} layout="vertical" scrollToFirstError={{ block: 'center', focus: true }} onFinish={(values) => handleSave(values, false)}>
              <RuleContainer
                isLight={_isLight}
                title={t('models.template_details')}
              >
                <Row gutter={16}>
                  <Col xs={24} md={12} xl={7}>
                    <Form.Item name="name" label={t('models.template_name')} rules={[{ required: true, whitespace: true, message: b.nameRequired }]} style={{ marginBottom: 14 }}>
                      <Input />
                    </Form.Item>
                  </Col>
                  <Col xs={24} md={12} xl={6}>
                    <Form.Item
                      name="supported_models"
                      label={t('models.supported_ids')}
                      tooltip={t('models.enter_id')}
                      style={{ marginBottom: 14 }}
                    >
                      <Select mode="tags" open={false} placeholder={t('models.enter_id')} style={{ width: '100%' }} />
                    </Form.Item>
                  </Col>
                  <Col xs={24} md={9} xl={5}>
                    <Form.Item name="pricing_type" label={t('models.pricing_source')} style={{ marginBottom: 14 }}>
                      <Radio.Group optionType="button" buttonStyle="solid" style={{ display: 'flex', flexWrap: 'wrap' }}>
                        <Radio value="custom" style={{ flex: 1, textAlign: 'center', paddingInline: 8 }}>{t('models.custom_price')}</Radio>
                        <Radio value="official" style={{ flex: 1, textAlign: 'center', paddingInline: 8 }}>{t('models.official_price')}</Radio>
                      {editingItem?.pricing_type && !['custom', 'official'].includes(editingItem.pricing_type) && (
                          <Radio value={editingItem.pricing_type}>{editingItem.pricing_type}</Radio>
                        )}
                        </Radio.Group>
                    </Form.Item>
                  </Col>
                  <Col xs={12} md={8} xl={3}>
                    <Form.Item
                      name="pid"
                      label="PID"
                      tooltip={t('models.pid_edit_hint')}
                      style={{ marginBottom: 14 }}
                    >
                      <Input placeholder={t('common.auto_generated')} disabled />
                    </Form.Item>
                  </Col>
                  <Col xs={12} md={7} xl={3}>
                    <Form.Item name="sort_order" label={t('models.sort_order')} tooltip={t('models.sort_order_hint')} style={{ marginBottom: 14 }}>
                      <InputNumber min={0} max={2147483647} precision={0} style={{ width: '100%' }} placeholder="0" />
                    </Form.Item>
                  </Col>
                </Row>

                <div
                  style={{
                    paddingTop: 12,
                    borderTop: `1px dashed ${_isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'}`,
                  }}
                >
                  <Row gutter={[20, 12]}>
                    <Col xs={24} lg={4}>
                      <Form.Item name="is_active" label={t('common.status')} valuePropName="checked" style={{ marginBottom: 0 }}>
                        <Switch checkedChildren={t('common.enabled')} unCheckedChildren={t('common.disabled')} />
                      </Form.Item>
                    </Col>
                    {([
                      ['provider_id', t('models.provider'), allProviders],
                      ['type_id', t('models.type'), allTypes],
                    ] as const).map(([field, label, items]) => (
                      <Col key={field} xs={24} lg={10}>
                        <Form.Item
                          name={field}
                          label={<Text type="secondary" style={{ fontSize: 13 }}>{label} · {t('models.filter_only')}</Text>}
                          style={{ marginBottom: 0 }}
                          normalize={id => id ?? null}
                        >
                          <Select
                            allowClear
                            placeholder={t('models.no_classification')}
                            showSearch={{ optionFilterProp: 'label' }}
                            options={items.map(item => ({
                              value: item.id, label: localizeClassificationName(item, i18n.language, t),
                            }))}
                          />
                        </Form.Item>
                      </Col>
                    ))}
                  </Row>
                </div>
              </RuleContainer>

              <Form.Item name="billing_rule" hidden initialValue="standard" rules={[{ required: true, message: t('models.billing_rule_required') }]}>
                <Input />
              </Form.Item>

              <Form.Item noStyle shouldUpdate={(prev, curr) => prev.billing_rule !== curr.billing_rule || prev.billing_type !== curr.billing_type}>
                {({ getFieldValue }) => {
                  const currentRuleVal = getFieldValue('billing_rule') || (billingType === 'requests' ? 'fixed' : 'standard');
                  const unit = billingUnit(billingType, currentRuleVal, volcAudioDurationUnit);
                  const rawRuleList = (BILLING_RULE_GUIDE_META[billingType] || []).filter(item => {
                    if (item.pluginOnly) {
                      return hasVolcengineEnhance || editingItem?.billing_rule === item.value || currentRuleVal === item.value;
                    }
                    return true;
                  });
                  const getRuleLabel = (item: BillingRuleGuideItem) => {
                    if (item.value === 'glm_5_3') return 'GLM 5.3';
                    if (item.value === 'fal_ref_video') return 'fal H3-MAX';
                    if (item.value === 'volc_audio_gen') return t('rate_display.volc_audio_gen');
                    const aliases: Record<string, string> = {
                      'seedance2.0': 'seedance2', 'seedance1.5pro': 'seedance15', 'seedance1.0': 'seedance1',
                      fixed: 'fixed_rate', standard: 'fixed_duration', gpt_billing: 'gpt_image',
                    };
                    return t(item.labelKey || 'models.rule_' + (aliases[item.value] || item.value), item.fallbackLabel);
                  };
                  const getRuleRemarkKey = (type: string, ruleVal: string) => `${type}:${ruleVal}`;
                  const getRuleRemark = (type: string, item: BillingRuleGuideItem) => {
                    const custom = customRuleRemarks[getRuleRemarkKey(type, item.value)];
                    return (custom && custom.trim()) ? custom.trim() : '';
                  };
                  const commitInlineRemark = (remarkKey: string) => {
                    const trimmed = ruleRemarkDraft.trim();
                    const next = { ...customRuleRemarks };
                    if (!trimmed) {
                      delete next[remarkKey];
                    } else {
                      next[remarkKey] = trimmed;
                    }
                    setCustomRuleRemarks(next);
                    dirtyFields.current.add('rule_remark');
                    setEditingRuleRemarkKey(null);
                  };

                  const kw = ruleSearchKeyword.trim().toLowerCase();
                  const filteredRules = rawRuleList.filter(item => {
                    if (ruleCategoryFilter !== 'all' && item.category !== ruleCategoryFilter) return false;
                    if (!kw) return true;
                    const label = getRuleLabel(item).toLowerCase();
                    const remark = getRuleRemark(billingType, item).toLowerCase();
                    return (
                      label.includes(kw) ||
                      item.value.toLowerCase().includes(kw) ||
                      item.tag.toLowerCase().includes(kw) ||
                      remark.includes(kw)
                    );
                  });

                  // 确保已选中的规则在未搜索但折叠时始终可见
                  const maxCollapsedCards = screens.xs ? 4 : 8;
                  const canCollapseCards = !kw && ruleCategoryFilter === 'all' && filteredRules.length > maxCollapsedCards;
                  const cardsExpanded = showAllRuleCards ?? !screens.xs;
                  const displayedRules = (!canCollapseCards || cardsExpanded)
                    ? filteredRules
                    : filteredRules.filter((r, idx) => idx < maxCollapsedCards || r.value === currentRuleVal);

                  const ruleSectionLabel = billingType === 'tokens'
                    ? t('models.token_billing_rule_label')
                    : billingType === 'requests'
                      ? t('models.request_billing_rule_label')
                      : t('models.duration_billing_rule_label');

                  return (
                    <RuleContainer
                      isLight={_isLight}
                      title={t('models.billing_rule')}
                      extra={<Tag className="billing-unit">USD {unit === 'millionTokens' ? '/ 1M tokens' : t(unitKeys[unit])}</Tag>}
                    >
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'flex-end',
                          justifyContent: 'space-between',
                          flexWrap: 'wrap',
                          gap: 12,
                          paddingBottom: 12,
                          marginBottom: 12,
                          borderBottom: `1px dashed ${_isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'}`,
                        }}
                      >
                        <div>
                          <div style={{ fontSize: 12, color: 'var(--text-secondary)', marginBottom: 4, lineHeight: '18px' }}>
                            <span style={{ color: '#ff4d4f', marginRight: 3, fontFamily: 'SimSun, sans-serif' }}>*</span>
                            {t('models.billing_type')}
                          </div>
                          <Form.Item name="billing_type" rules={[{ required: true }]} noStyle>
                            <Radio.Group
                              size="small"
                              optionType="button"
                              buttonStyle="solid"
                              onChange={(e) => {
                                const type = e.target.value;
                                switchRule(type, type === 'requests' ? 'fixed' : 'standard');
                              }}
                            >
                              <Radio value="tokens">{t('models.type_tokens')}</Radio>
                              <Radio value="requests">{t('models.type_requests')}</Radio>
                              <Radio value="duration">{t('models.type_duration')}</Radio>
                            </Radio.Group>
                          </Form.Item>
                        </div>

                        <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 8 }}>
                          <Radio.Group
                            size="small"
                            optionType="button"
                            buttonStyle="solid"
                            value={ruleCategoryFilter}
                            onChange={e => setRuleCategoryFilter(e.target.value)}
                          >
                            <Radio.Button value="all">{t('common.all')} ({rawRuleList.length})</Radio.Button>
                            <Radio.Button value="general">{b.general} ({rawRuleList.filter(r => r.category === 'general').length})</Radio.Button>
                            <Radio.Button value="vendor">{b.vendor} ({rawRuleList.filter(r => r.category === 'vendor').length})</Radio.Button>
                          </Radio.Group>
                          <Input
                            allowClear
                            size="small"
                            prefix={<SearchOutlined style={{ color: 'var(--text-secondary)' }} />}
                            placeholder={b.searchRule}
                            value={ruleSearchKeyword}
                            onChange={e => setRuleSearchKeyword(e.target.value)}
                            style={{ width: 220, maxWidth: '100%' }}
                          />
                          {canCollapseCards && (
                            <Button
                              type="link"
                              size="small"
                              style={{ padding: 0, fontSize: 12 }}
                              icon={cardsExpanded ? <UpOutlined /> : <DownOutlined />}
                              onClick={() => setShowAllRuleCards(!cardsExpanded)}
                            >
                              {cardsExpanded ? b.collapse : b.expand + ' (' + filteredRules.length + ')'}
                            </Button>
                          )}
                        </div>
                      </div>

                      <div style={{ marginBottom: 6 }}>
                        <span style={{ fontSize: 12, color: 'var(--text-secondary)', lineHeight: '18px' }}>
                          <span style={{ color: '#ff4d4f', marginRight: 3, fontFamily: 'SimSun, sans-serif' }}>*</span>
                          {ruleSectionLabel}
                        </span>
                      </div>

                      {displayedRules.length > 0 ? (
                        <div
                          role="radiogroup"
                          aria-label={ruleSectionLabel}
                          className="billing-choices"
                          style={{
                            display: 'grid',
                            gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 200px), 1fr))',
                            gap: 8,
                          }}
                        >
                          {displayedRules.map(item => {
                            const selected = currentRuleVal === item.value;
                            const itemLabel = getRuleLabel(item);
                            const itemKey = getRuleRemarkKey(billingType, item.value);
                            const itemRemark = getRuleRemark(billingType, item);
                            const isEditingCard = editingRuleRemarkKey === itemKey;

                            return (
                              <div
                                key={item.value}
                                className="billing-choice"
                                role="radio"
                                aria-checked={selected}
                                aria-disabled={!editorReady || saving}
                                tabIndex={editorReady && !saving ? 0 : -1}
                                onKeyDown={(event) => {
                                  if (event.currentTarget !== event.target || !editorReady || saving) return;
                                  if (event.key === 'Enter' || event.key === ' ') {
                                    event.preventDefault();
                                    switchRule(billingType, item.value);
                                  }
                                }}
                                onClick={() => {
                                  if (editorReady && !saving) switchRule(billingType, item.value);
                                }}
                                style={{
                                  cursor: 'pointer',
                                  padding: '7px 10px',
                                  borderRadius: 7,
                                  border: selected
                                    ? '1.5px solid var(--ui-accent)'
                                    : (_isLight ? '1px solid #e5e7eb' : '1px solid rgba(255,255,255,0.12)'),
                                  background: selected
                                    ? (_isLight ? 'var(--ui-tint)' : 'rgba(22,119,255,0.16)')
                                    : (_isLight ? '#fafafa' : 'rgba(255,255,255,0.025)'),
                                  transition: 'all 0.18s',
                                  display: 'flex',
                                  flexDirection: 'column',
                                  gap: 4,
                                }}
                              >
                                <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                                  <span
                                    style={{
                                      width: 12,
                                      height: 12,
                                      borderRadius: '50%',
                                      border: selected
                                        ? '3.5px solid var(--ui-accent)'
                                        : (_isLight ? '1px solid #d9d9d9' : '1px solid rgba(255,255,255,0.28)'),
                                      background: selected ? '#fff' : 'transparent',
                                      flexShrink: 0,
                                    }}
                                  />
                                  <Text
                                    strong={selected}
                                    style={{
                                      fontSize: 12,
                                      color: selected ? 'var(--ui-accent)' : undefined,
                                      overflow: 'hidden',
                                      textOverflow: 'ellipsis',
                                      whiteSpace: 'nowrap',
                                    }}
                                  >
                                    {itemLabel}
                                  </Text>
                                </div>
                                {isEditingCard ? (
                                  <div
                                    onClick={(e) => e.stopPropagation()}
                                    style={{ paddingLeft: 18 }}
                                  >
                                    <Input
                                      size="small"
                                      autoFocus
                                      value={ruleRemarkDraft}
                                      placeholder={t('common.remark')}
                                      style={{ fontSize: 11, height: 22, padding: '0 6px' }}
                                      onChange={e => setRuleRemarkDraft(e.target.value)}
                                      onPressEnter={() => commitInlineRemark(itemKey)}
                                      onBlur={() => commitInlineRemark(itemKey)}
                                      onKeyDown={(e) => {
                                        if (e.key === 'Escape') {
                                          setEditingRuleRemarkKey(null);
                                          setRuleRemarkDraft('');
                                        }
                                      }}
                                    />
                                  </div>
                                ) : (
                                  <div
                                    style={{
                                      display: 'flex',
                                      alignItems: 'center',
                                      justifyContent: 'space-between',
                                      gap: 6,
                                      minHeight: 16,
                                      paddingLeft: 18,
                                    }}
                                  >
                                    <span
                                      title={itemRemark || undefined}
                                      style={{
                                        fontSize: 11,
                                        lineHeight: '16px',
                                        color: itemRemark
                                          ? (_isLight ? 'rgba(0,0,0,0.58)' : 'rgba(255,255,255,0.58)')
                                          : (_isLight ? 'rgba(0,0,0,0.28)' : 'rgba(255,255,255,0.28)'),
                                        overflow: 'hidden',
                                        textOverflow: 'ellipsis',
                                        whiteSpace: 'nowrap',
                                        flex: 1,
                                        minWidth: 0,
                                      }}
                                    >
                                      {itemRemark}
                                    </span>
                                    <Tooltip title={itemRemark ? t('common.edit') : t('common.remark')}>
                                      <EditOutlined
                                        onClick={(e) => {
                                          e.stopPropagation();
                                          if (!selected) switchRule(billingType, item.value);
                                          setEditingRuleRemarkKey(itemKey);
                                          setRuleRemarkDraft(itemRemark);
                                        }}
                                        style={{
                                          fontSize: 11,
                                          color: _isLight ? 'rgba(0,0,0,0.4)' : 'rgba(255,255,255,0.45)',
                                          padding: 2,
                                          cursor: 'pointer',
                                          flexShrink: 0,
                                        }}
                                      />
                                    </Tooltip>
                                  </div>
                                )}
                              </div>
                            );
                          })}
                        </div>
                      ) : (
                        <div
                          style={{
                            padding: '16px',
                            textAlign: 'center',
                            borderRadius: 8,
                            background: _isLight ? '#fafafa' : 'rgba(255,255,255,0.02)',
                          }}
                        >
                          <Text type="secondary" style={{ fontSize: 12 }}>
                            {t('common.no_data')} · {ruleSearchKeyword}
                          </Text>
                        </div>
                      )}
                    </RuleContainer>
                  );
                }}
              </Form.Item>

              {billingType === 'tokens' && (
                <>
                  <Form.Item noStyle shouldUpdate={(prev, curr) => prev.billing_rule !== curr.billing_rule}>
                    {({ getFieldValue }) => {
                      const rule = getFieldValue('billing_rule');
                      const unitLabel = t('models.prompt_rate');
                      const unitLabelComp = t('models.completion_rate');

                      if (rule === 'gpt_billing') {
                        const items = GPT_BILLING_ITEMS.map(({ key }) => ({ key, label: t('rate_display.gpt_' + key) }));
                        return (
                          <RuleContainer isLight={_isLight} title={t('models.rule_gpt_image')} description={t('models.unit_1M')}>
                            <Row gutter={16}>
                              {items.map(item => (
                                <Col xs={24} sm={12} key={item.key}>
                                  <Form.Item noStyle dependencies={[`gpt_${item.key}_enabled`]}>
                                    {({ getFieldValue: gfv }) => {
                                      const enabled = gfv(`gpt_${item.key}_enabled`);
                                      return (
                                        <div style={{
                                          padding: '12px 16px',
                                          background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)',
                                          borderRadius: 8,
                                          marginBottom: 12,
                                          border: _isLight ? '1px solid #f0f0f0' : '1px solid #303030'
                                        }}>
                                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: enabled ? 12 : 0 }}>
                                            <span style={{ fontSize: 13, fontWeight: 500 }}>{item.label}</span>
                                            <Form.Item name={`gpt_${item.key}_enabled`} valuePropName="checked" style={{ margin: 0 }}>
                                              <Switch size="small" />
                                            </Form.Item>
                                          </div>
                                          {enabled && (
                                            <Form.Item name={`gpt_${item.key}_rate`} style={{ margin: 0 }} rules={[{ required: true, message: b.invalidRate }]}>
                                              <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={t('models.rates')} />
                                            </Form.Item>
                                          )}
                                        </div>
                                      );
                                    }}
                                  </Form.Item>
                                </Col>
                              ))}
                            </Row>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'multimodal') {
                        return (
                          <RuleContainer isLight={_isLight} title={t('models.rule_multimodal')}>
                            <Row gutter={16}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={t('models.text_input_rate')} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item name="image_prompt_rate" label={t('models.image_input_rate')} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                            </Row>
                            <Row gutter={16} style={{ marginTop: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="completion_rate" label={t('models.text_completion_rate', '文本/思考输出单价')} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item name="image_completion_rate" label={t('models.image_completion_rate', '图片输出单价')} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                            </Row>

                          </RuleContainer>
                        );
                      }

                      if (rule === 'standard' || rule === 'glm_5_3') {
                        const isGlm53 = rule === 'glm_5_3';
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={isGlm53 ? 'glm 5.3' : t('models.rule_standard')}
                            description={t('models.unit_1M')}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={unitLabel} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item name="completion_rate" label={unitLabelComp} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" />
                                </Form.Item>
                              </Col>
                            </Row>
                            <CacheRateControl name="enable_cached_rate" rateName="cached_rate" label={t('rate_display.cache_read')} isLight={_isLight} />
                          </RuleContainer>
                        );
                      }

                      if (rule === 'claude') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_claude', 'Claude 计费')}
                            description={t('models.rule_claude_desc', '针对 Claude 系列模型，支持 5 分钟与 1 小时长效缓存创建及读取独立拆账。')}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={unitLabel} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={t('models.input_rate')} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item name="completion_rate" label={unitLabelComp} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={t('models.output_rate')} />
                                </Form.Item>
                              </Col>
                            </Row>
                            <Row gutter={16} style={{ marginBottom: 0 }}>
                              <Col span={8}>
                                <Form.Item
                                  name="claude_cache_read_rate"
                                  label={t('rate_display.cache_read')}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="0" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="claude_cache_creation_rate"
                                  label={t('rate_display.cache_write_5m')}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="0" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="claude_cache_creation_1h_rate"
                                  label={t('rate_display.cache_write_1h')}
                                  tooltip={b.claude1h}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="1.5 × 5m" />
                                </Form.Item>
                              </Col>
                            </Row>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'kimi_chat') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_kimi_chat')}
                            description={b.kimiHint}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={unitLabel} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={t('models.input_rate')} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item name="completion_rate" label={unitLabelComp} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder={t('models.output_rate')} />
                                </Form.Item>
                              </Col>
                            </Row>
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col span={8}>
                                <Form.Item
                                  name="cached_rate"
                                  label={t('rate_display.cache_read')}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="0" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="cache_write_rate"
                                  label={t('rate_display.cache_write_5m')}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="0" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="cache_write_1h_rate"
                                  label={t('rate_display.cache_write_1h')}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" placeholder="0" />
                                </Form.Item>
                              </Col>
                            </Row>

                          </RuleContainer>
                        );
                      }

                      if (rule === 'seedance2.0') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_seedance2')}
                            description={t('assets.resolution') + ' · USD'}
                          >
                            <Form.List name="sd2_resolutions" initialValue={[
                              { resolution: '480p', enabled: false, with_video: 0, without_video: 0 },
                              { resolution: '720p', enabled: false, with_video: 0, without_video: 0 },
                              { resolution: '1080p', enabled: false, with_video: 0, without_video: 0 },
                              { resolution: '4k', enabled: false, with_video: 0, without_video: 0 }
                            ]}>
                              {(fields, { add, remove }) => (
                                <>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <div key={key} style={{ marginBottom: 16, padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: '8px' }}>
                                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 8 }}>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                          <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                            <Input placeholder="480p, 720p" style={{ width: 130, maxWidth: '100%' }} size="small" />
                                          </Form.Item>
                                          <Text strong style={{ fontSize: '13px' }}>{t('models.rule_video_resolution')}</Text>
                                        </div>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ margin: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} size="small" />
                                        </div>
                                      </div>
                                      <Form.Item noStyle dependencies={[['sd2_resolutions', name, 'enabled']]}>
                                        {({ getFieldValue }) => {
                                          const isEnabled = getFieldValue(['sd2_resolutions', name, 'enabled']);
                                          const resValue = getFieldValue(['sd2_resolutions', name, 'resolution']) || t('assets.resolution');
                                          return isEnabled ? (
                                            <Row gutter={16} align="middle">
                                              <Col xs={24} sm={12}>
                                                <Form.Item {...restField} name={[name, 'with_video']} label={<Text style={{ fontSize: '12px' }}>{t('rate_display.with_video_input')} · {currencyUnit}/1M</Text>} rules={[{ required: true, message: '' }]} style={{ marginBottom: 0 }}>
                                                  <InputNumber style={{ width: '100%' }} precision={8} min={0} />
                                                </Form.Item>
                                              </Col>
                                              <Col xs={24} sm={12}>
                                                <Form.Item {...restField} name={[name, 'without_video']} label={<Text style={{ fontSize: '12px' }}>{t('rate_display.without_video_input')} · {currencyUnit}/1M</Text>} rules={[{ required: true, message: '' }]} style={{ marginBottom: 0 }}>
                                                  <InputNumber style={{ width: '100%' }} precision={8} min={0} />
                                                </Form.Item>
                                              </Col>
                                            </Row>
                                          ) : (
                                            <Text type="secondary" style={{ fontSize: '12px' }}>{resValue} · {t('common.disabled')}</Text>
                                          );
                                        }}
                                      </Form.Item>
                                    </div>
                                  ))}
                                  <Button
                                    type="dashed"
                                    onClick={() => add({ resolution: '', enabled: true, with_video: 0, without_video: 0 })}
                                    block
                                    icon={<PlusOutlined />}
                                    style={{ marginTop: 8, height: '40px' }}
                                  >
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'seedance1.5pro') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            description={t('models.unit_1M') + ' · service_tier=flex'}
                          >
                            <Row gutter={16} align="middle">
                              <Col span={8}><Form.Item name="volc_audio_rate" label={t('rate_display.with_audio')} rules={[{ required: true }]} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" /></Form.Item></Col>
                              <Col span={8}><Form.Item name="volc_base_rate" label={t('rate_display.without_audio')} rules={[{ required: true }]} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" /></Form.Item></Col>
                              <Col span={8}><Form.Item name="volc_offline_discount" label={t('rate_display.offline_discount')} tooltip="0.5 × = 50%" rules={[{ required: true }]} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} step={0.1} /></Form.Item></Col>
                            </Row>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'seedance1.0') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            description={t('models.unit_1M') + ' · service_tier=flex'}
                          >
                            <Row gutter={16} align="middle">
                              <Col xs={24} sm={12}><Form.Item name="s1_online_rate" label={t('rate_display.online')} rules={[{ required: true }]} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" /></Form.Item></Col>
                              <Col xs={24} sm={12}><Form.Item name="s1_offline_rate" label={t('rate_display.offline')} rules={[{ required: true }]} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ 1M" /></Form.Item></Col>
                            </Row>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'tiered') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.pricing_tiers')}
                            description={b.tierHint}
                          >
                            <Form.List name="pricing_tiers" initialValue={[]}>
                              {(fields, { add, remove }) => (
                                <>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <Row key={key} className="billing-tier" gutter={[8, 8]} align="middle" style={{ marginBottom: 12 }}>
                                      <Col xs={24} md={5} data-label={t('models.context_limit') + ' (K)'}>
                                        <Space.Compact style={{ width: '100%' }}>
                                          <Form.Item {...restField} name={[name, 'max_prompt_tokens']} rules={[{ required: true, message: '' }]} noStyle>
                                            <InputNumber placeholder={t('logs.input') + ' (K)'} min={0} style={{ width: '50%' }} />
                                          </Form.Item>
                                          <Form.Item {...restField} name={[name, 'max_completion_tokens']} noStyle>
                                            <InputNumber placeholder={t('logs.output') + ' (K)'} min={0} style={{ width: '50%' }} />
                                          </Form.Item>
                                        </Space.Compact>
                                      </Col>
                                      <Col xs={12} md={3} data-label={t('models.input_rate')}>
                                        <Form.Item {...restField} name={[name, 'prompt_rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('models.input_rate')} style={{ width: '100%' }} precision={8} />
                                        </Form.Item>
                                      </Col>
                                      <Col xs={12} md={3} data-label={t('models.output_rate')}>
                                        <Form.Item {...restField} name={[name, 'completion_rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('models.output_rate')} style={{ width: '100%' }} precision={8} />
                                        </Form.Item>
                                      </Col>
                                      <Col xs={8} md={3} data-label={t('rate_display.cache_read')}>
                                        <Form.Item {...restField} name={[name, 'cached_rate']} noStyle>
                                          <InputNumber min={0} placeholder={t('rate_display.cache_read')} style={{ width: '100%' }} precision={8} />
                                        </Form.Item>
                                      </Col>
                                      <Col xs={8} md={4} data-label={t('rate_display.cache_write_5m')}>
                                        <Form.Item {...restField} name={[name, 'cache_write_rate']} noStyle>
                                          <InputNumber min={0} placeholder={t('rate_display.cache_write_5m')} style={{ width: '100%' }} precision={8} />
                                        </Form.Item>
                                      </Col>
                                      <Col xs={8} md={4} data-label={t('rate_display.cache_write_1h')}>
                                        <Form.Item {...restField} name={[name, 'cache_write_1h_rate']} noStyle>
                                          <InputNumber min={0} placeholder={t('rate_display.cache_write_1h')} style={{ width: '100%' }} precision={8} />
                                        </Form.Item>
                                      </Col>
                                      <Col xs={24} md={2} style={{ textAlign: 'right' }}>
                                        <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} />
                                      </Col>
                                    </Row>
                                  ))}
                                  <Button
                                    type="dashed"
                                    onClick={() => add()}
                                    block
                                    icon={<PlusOutlined />}
                                    style={{ marginTop: 8, height: '40px' }}
                                  >
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>

                          </RuleContainer>
                        );
                      }

                      if (rule === 'doubao_chat') {
                        return (
                          <Form.Item noStyle dependencies={['doubao_fast_enabled']}>
                            {({ getFieldValue: gfv }) => {
                              const fastEnabled = gfv('doubao_fast_enabled');
                              return (
                                <RuleContainer
                                  isLight={_isLight}
                                  title={t('models.rule_doubao_chat')}
                                  extra={
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                      <Text style={{ fontSize: 12 }}>{b.lowLatency}</Text>
                                      <Form.Item name="doubao_fast_enabled" valuePropName="checked" style={{ margin: 0 }}>
                                        <Switch size="small" />
                                      </Form.Item>
                                    </div>
                                  }
                                  description={fastEnabled ? b.tierHint + ' · service_tier=fast' : b.tierHint}
                                >
                                  <Form.List name="pricing_tiers" initialValue={[]}>
                                    {(fields, { add, remove }) => (
                                      <>
                                        {/* 表头 */}
                                        <Row className="billing-headings" gutter={8} style={{ marginBottom: 6, opacity: 0.6, fontSize: 11, paddingLeft: fastEnabled ? '45px' : 0 }}>
                                          <Col span={4}>{t('models.context_limit')}</Col>
                                          <Col span={4}>{t('rate_display.input_label')}</Col>
                                          <Col span={3}>{t('rate_display.output_label')}</Col>
                                          <Col span={4}>{t('rate_display.cache_read')}</Col>
                                          <Col span={4}>{t('rate_display.audio_p')}</Col>
                                          <Col span={4}>{t('rate_display.audio_cache')}</Col>
                                          <Col span={1}></Col>
                                        </Row>
                                        {fields.map(({ key, name, ...restField }) => (
                                          <Row key={key} className="billing-tier" gutter={8} align="middle" style={{
                                            position: 'relative',
                                            paddingLeft: fastEnabled ? '45px' : 0,
                                            marginBottom: fastEnabled ? 16 : 10,
                                            paddingTop: fastEnabled ? '10px' : '4px',
                                            paddingBottom: fastEnabled ? '10px' : '4px',
                                            borderBottom: fastEnabled ? (_isLight ? '1px dashed #e8e8e8' : '1px dashed #303030') : 'none'
                                          }}>
                                            {fastEnabled && (
                                              <div style={{ position: 'absolute', left: 0, top: '10px', display: 'flex', flexDirection: 'column', gap: '8px', flexShrink: 0 }}>
                                                <div style={{ height: '32px', display: 'flex', alignItems: 'center' }}>
                                                  <Tag color="success" style={{ margin: 0, fontSize: '10px', padding: '0 4px', lineHeight: '18px' }}>{t('rate_display.standard')}</Tag>
                                                </div>
                                                <div style={{ height: '32px', display: 'flex', alignItems: 'center' }}>
                                                  <Tag color="warning" style={{ margin: 0, fontSize: '10px', padding: '0 4px', lineHeight: '18px' }}>{b.lowLatency}</Tag>
                                                </div>
                                              </div>
                                            )}
                                            {/* 第一列：上下文区间（两个输入框） */}
                                            <Col span={4} data-label={t('models.context_limit') + ' (K)'}>
                                              <Space.Compact style={{ width: '100%' }}>
                                                <Form.Item {...restField} name={[name, 'max_prompt_tokens']} rules={[{ required: true, message: '' }]} noStyle>
                                                  <InputNumber placeholder={t('logs.input') + ' (K)'} min={0} style={{ width: '50%' }} />
                                                </Form.Item>
                                                <Form.Item {...restField} name={[name, 'max_completion_tokens']} noStyle>
                                                  <InputNumber placeholder={t('logs.output') + ' (K)'} min={0} style={{ width: '50%' }} />
                                                </Form.Item>
                                              </Space.Compact>
                                            </Col>
                                            {/* 第二列：输入(非音频)费率 */}
                                            <Col span={4}>
                                              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                                                <Form.Item {...restField} name={[name, 'prompt_rate']} rules={[{ required: true }]} noStyle>
                                                  <InputNumber min={0} placeholder={t('rate_display.input_label')} style={{ width: '100%' }} precision={8} />
                                                </Form.Item>
                                                {fastEnabled && (
                                                  <Form.Item {...restField} name={[name, 'fast_prompt_rate']} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.fast_p')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} />
                                                  </Form.Item>
                                                )}
                                              </div>
                                            </Col>
                                            {/* 第三列：输出费率 */}
                                            <Col span={3}>
                                              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                                                <Form.Item {...restField} name={[name, 'completion_rate']} rules={[{ required: true }]} noStyle>
                                                  <InputNumber min={0} placeholder={t('rate_display.output_label')} style={{ width: '100%' }} precision={8} />
                                                </Form.Item>
                                                {fastEnabled && (
                                                  <Form.Item {...restField} name={[name, 'fast_completion_rate']} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.fast_c')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} />
                                                  </Form.Item>
                                                )}
                                              </div>
                                            </Col>
                                            {/* 第四列：缓存(非音频)费率 */}
                                            <Col span={4}>
                                              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                                                <Form.Item {...restField} name={[name, 'cached_rate']} noStyle>
                                                  <InputNumber min={0} placeholder={t('rate_display.cache_read')} style={{ width: '100%' }} precision={8} />
                                                </Form.Item>
                                                {fastEnabled && (
                                                  <Form.Item {...restField} name={[name, 'fast_cached_rate']} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.fast_cache')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} />
                                                  </Form.Item>
                                                )}
                                              </div>
                                            </Col>
                                            {/* 第五列：输入(音频)费率 */}
                                            <Col span={4}>
                                              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                                                <Form.Item {...restField} name={[name, 'audio_prompt_rate']} noStyle>
                                                  <InputNumber min={0} placeholder={t('rate_display.audio_p')} style={{ width: '100%' }} precision={8} />
                                                </Form.Item>
                                                {fastEnabled && (
                                                  <Form.Item {...restField} name={[name, 'fast_audio_prompt_rate']} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.fast_audio_p')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} />
                                                  </Form.Item>
                                                )}
                                              </div>
                                            </Col>
                                            {/* 第六列：缓存(音频)费率 */}
                                            <Col span={4}>
                                              <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
                                                <Form.Item {...restField} name={[name, 'audio_cached_rate']} noStyle>
                                                  <InputNumber min={0} placeholder={t('rate_display.audio_cache')} style={{ width: '100%' }} precision={8} />
                                                </Form.Item>
                                                {fastEnabled && (
                                                  <Form.Item {...restField} name={[name, 'fast_audio_cached_rate']} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.fast_audio_cache')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} />
                                                  </Form.Item>
                                                )}
                                              </div>
                                            </Col>
                                            {/* 第七列：操作区（删除按钮） */}
                                            <Col span={1} style={{ textAlign: 'right' }}>
                                              <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} size="small" />
                                            </Col>
                                          </Row>
                                        ))}
                                        <Button
                                          type="dashed"
                                          onClick={() => add()}
                                          block
                                          icon={<PlusOutlined />}
                                          style={{ marginTop: 8, height: '40px' }}
                                        >
                                          {t('models.add_tier')}
                                        </Button>
                                      </>
                                    )}
                                  </Form.List>

                                </RuleContainer>
                              );
                            }}
                          </Form.Item>
                        );
                      }

                      return null;
                    }}
                  </Form.Item>
                </>
              )}


              {billingType === 'tokens' && (
                <Form.Item noStyle dependencies={['billing_rule']}>
                  {({ getFieldValue }) => supportsWebSearch('tokens', getFieldValue('billing_rule')) && (
                    <WebSearchRateControl isLight={_isLight} currencyUnit={currencyUnit} />
                  )}
                </Form.Item>
              )}

              {billingType === 'requests' && (
                <>
                  <Form.Item noStyle shouldUpdate={(prev, curr) => prev.billing_rule !== curr.billing_rule}>
                    {({ getFieldValue }) => {
                      const rule = getFieldValue('billing_rule');

                      if (rule === 'image_resolution') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_image_resolution')}
                            description={t('assets.resolution') + ' · USD'}
                          >
                            <Form.List name="pricing_tiers" initialValue={[]}>
                              {(fields, { add, remove }) => (
                                <>
                                  <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                    <Col span={7}>{t('assets.resolution')}</Col>
                                    <Col span={6}>{t('models.rule_per_image')}</Col>
                                    <Col span={5}>{t('rate_display.img2img_mult')}</Col>
                                    <Col span={4}>{t('common.status')}</Col>
                                  </Row>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                      <Col span={7} data-label={t('assets.resolution')}>
                                        <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                          <Input placeholder="1k" style={{ width: '100%' }} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={6} data-label={t('models.rates')}>
                                        <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('models.rule_per_image')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={5} data-label={t('rate_display.img2img_mult')}>
                                        <Form.Item {...restField} name={[name, 'image_ref_multiplier']} noStyle>
                                          <InputNumber placeholder={t('rate_display.img2img_mult')} style={{ width: '100%' }} precision={8} step={0.1} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={4}>
                                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                        </div>
                                      </Col>
                                    </Row>
                                  ))}
                                  <Button
                                    type="dashed"
                                    onClick={() => add({ resolution: '', rate: 0, image_ref_multiplier: 1.0, enabled: true })}
                                    block
                                    icon={<PlusOutlined />}
                                    style={{ marginTop: 8, height: '40px' }}
                                  >
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                            <Form.Item name="prompt_extend_multiplier" label={t('rate_display.prompt_extend_mult')} tooltip="prompt_extend = true" style={{ margin: '16px 0 0' }}>
                              <InputNumber min={0} precision={8} step={0.1} addonAfter="×" style={{ width: '100%', maxWidth: 280 }} />
                            </Form.Item>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'image_resolution_io') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_image_resolution_io')}
                            description={t('assets.resolution') + ' · USD'}
                          >
                            <Form.List name="pricing_tiers" initialValue={[]}>
                              {(fields, { add, remove }) => (
                                <>
                                  <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                    <Col span={5}>{t('assets.resolution')}</Col>
                                    <Col span={7}>{t('logs.input') + t('rate_display.per_image')}</Col>
                                    <Col span={7}>{t('logs.output') + t('rate_display.per_image')}</Col>
                                    <Col span={5}>{t('common.status')}</Col>
                                  </Row>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                      <Col span={5} data-label={t('assets.resolution')}>
                                        <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                          <Input placeholder="1k" style={{ width: '100%' }} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={7} data-label={t('rate_display.input_label')}>
                                        <Form.Item {...restField} name={[name, 'input_rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('rate_display.input_label')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={7} data-label={t('models.rates')}>
                                        <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('rate_display.gen_label')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={5}>
                                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                        </div>
                                      </Col>
                                    </Row>
                                  ))}
                                  <Button
                                    type="dashed"
                                    onClick={() => add({ resolution: '', input_rate: 0, rate: 0, enabled: true })}
                                    block
                                    icon={<PlusOutlined />}
                                    style={{ marginTop: 8, height: '40px' }}
                                  >
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'image_size_pixel') {
                        return (
                          <Form.Item noStyle dependencies={['quality_pricing_enabled']}>
                            {({ getFieldValue: gfv }) => {
                              const qpEnabled = gfv('quality_pricing_enabled') === true;
                              return (
                                <RuleContainer
                                  isLight={_isLight}
                                  title={t('models.rule_image_size_pixel')}
                                  extra={
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                      <Text style={{ fontSize: 12 }}>{b.quality}</Text>
                                      <Form.Item name="quality_pricing_enabled" valuePropName="checked" style={{ margin: 0 }}>
                                        <Switch size="small" />
                                      </Form.Item>
                                    </div>
                                  }
                                  description={qpEnabled ? 'size × quality · low / medium / high' : 'size · W × H'}
                                >
                                  <Form.List name="pricing_tiers" initialValue={[]}>
                                    {(fields, { add, remove }) => (
                                      <>
                                        <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                          <Col span={qpEnabled ? 5 : 7}>{t('assets.resolution')}</Col>
                                          {qpEnabled ? (
                                            <>
                                              <Col span={4}>{t('rate_display.quality_low')}</Col>
                                              <Col span={4}>{t('rate_display.quality_med')}</Col>
                                              <Col span={4}>{t('rate_display.quality_high')}</Col>
                                            </>
                                          ) : (
                                            <Col span={6}>{t('models.rule_per_image')}</Col>
                                          )}
                                          <Col span={qpEnabled ? 3 : 5}>{t('rate_display.img2img_mult')}</Col>
                                          <Col span={3}>{t('common.status')}</Col>
                                        </Row>
                                        {fields.map(({ key, name, ...restField }) => (
                                          <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                            <Col span={qpEnabled ? 5 : 7} data-label={'W × H'}>
                                              <Form.Item {...restField} name={[name, 'size']} rules={[{ required: true }]} noStyle>
                                                <Input placeholder="1024x1024" style={{ width: '100%' }} />
                                              </Form.Item>
                                            </Col>
                                            {qpEnabled ? (
                                              <>
                                                <Col span={4} data-label={t('rate_display.quality_low')}>
                                                  <Form.Item {...restField} name={[name, 'rate_low']} rules={[{ required: true, message: '' }]} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.quality_low')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                  </Form.Item>
                                                </Col>
                                                <Col span={4} data-label={t('rate_display.quality_med')}>
                                                  <Form.Item {...restField} name={[name, 'rate_medium']} rules={[{ required: true, message: '' }]} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.quality_med')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                  </Form.Item>
                                                </Col>
                                                <Col span={4} data-label={t('rate_display.quality_high')}>
                                                  <Form.Item {...restField} name={[name, 'rate_high']} rules={[{ required: true, message: '' }]} noStyle>
                                                    <InputNumber min={0} placeholder={t('rate_display.quality_high')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                  </Form.Item>
                                                </Col>
                                              </>
                                            ) : (
                                              <Col span={6} data-label={t('models.rates')}>
                                                <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                                  <InputNumber min={0} placeholder={t('models.rule_per_image')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                </Form.Item>
                                              </Col>
                                            )}
                                            <Col span={qpEnabled ? 3 : 5} data-label={t('rate_display.img2img_mult')}>
                                              <Form.Item {...restField} name={[name, 'image_ref_multiplier']} noStyle>
                                                <InputNumber placeholder={t('rate_display.img2img_mult')} style={{ width: '100%' }} precision={8} step={0.1} min={0} addonAfter="x" />
                                              </Form.Item>
                                            </Col>
                                            <Col span={3}>
                                              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                                <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                                  <Switch size="small" />
                                                </Form.Item>
                                                <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                              </div>
                                            </Col>
                                          </Row>
                                        ))}
                                        <Button
                                          type="dashed"
                                          onClick={() => add(qpEnabled
                                            ? { size: '', rate: 0, rate_low: 0, rate_medium: 0, rate_high: 0, quality_pricing: true, enabled: true, image_ref_multiplier: 1.0 }
                                            : { size: '', rate: 0, enabled: true, image_ref_multiplier: 1.0 }
                                          )}
                                          block
                                          icon={<PlusOutlined />}
                                          style={{ marginTop: 8, height: '40px' }}
                                        >
                                          {t('models.add_tier')}
                                        </Button>
                                      </>
                                    )}
                                  </Form.List>
                                  <div style={{ marginTop: 16, padding: '12px 16px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                                    <Form.Item name="prompt_extend_multiplier" label={t('rate_display.prompt_extend_mult')} tooltip="prompt_extend = true" style={{ marginBottom: 0 }}>
                                      <InputNumber style={{ width: '100%', maxWidth: 280 }} precision={8} step={0.1} min={0} addonAfter="x" />
                                    </Form.Item>
                                  </div>
                                </RuleContainer>
                              );
                            }}
                          </Form.Item>
                        );
                      }

                      if (rule === 'volc_seedream_pro') {
                        return (
                          <Form.Item noStyle dependencies={['layer_pricing_enabled']}>
                            {({ getFieldValue: gfv }) => {
                              const layerEnabled = gfv('layer_pricing_enabled') === true;
                              return (
                                <RuleContainer
                                  isLight={_isLight}
                                  title={t('models.rule_volc_seedream_pro')}
                                  extra={
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                      <Text style={{ fontSize: 12 }}>{t('rate_display.layer')}</Text>
                                      <Form.Item name="layer_pricing_enabled" valuePropName="checked" style={{ margin: 0 }}>
                                        <Switch size="small" />
                                      </Form.Item>
                                    </div>
                                  }
                                  description={b.extraImage + ' + ' + t('rate_display.output_label') + ' × ' + t('assets.resolution')}
                                >
                                  <Row gutter={16} style={{ marginBottom: 16 }}>
                                    <Col xs={24} sm={12}>
                                      <Form.Item name="prompt_rate" label={b.extraImage} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                        <InputNumber placeholder={b.extraImage} style={{ width: '100%' }} precision={8} min={0} addonAfter={currencyUnit + t('rate_display.per_image')} />
                                      </Form.Item>
                                    </Col>
                                    <Col xs={24} sm={12}>
                                      <Form.Item
                                        name="free_image_count"
                                        label={b.freeImages}
                                        tooltip={b.freeImages}
                                        initialValue={1}
                                        rules={[{ required: true, message: b.freeImages }]}
                                        style={{ marginBottom: 0 }}
                                      >
                                        <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter={t('marketplace.per_image')} />
                                      </Form.Item>
                                    </Col>
                                  </Row>

                                  <Form.Item label={t('models.pricing_tiers')} required style={{ marginBottom: 0 }}>
                                    <Form.List name="pricing_tiers" initialValue={[]}>
                                      {(fields, { add, remove }) => (
                                        <>
                                          <Row className="billing-headings" gutter={8} style={{ marginBottom: 6, opacity: 0.6, fontSize: 11, paddingLeft: layerEnabled ? 45 : 0 }}>
                                            <Col span={layerEnabled ? 8 : 10}>{b.rateLimit + ' (× 10,000 px)'}</Col>
                                            <Col span={layerEnabled ? 12 : 10}>{currencyUnit + t('rate_display.per_image')}</Col>
                                            <Col span={4}>{t('common.status')}</Col>
                                          </Row>
                                          {fields.map(({ key, name, ...restField }) => (
                                            <Row key={key} className="billing-tier" gutter={8} align="middle" style={{
                                              position: 'relative',
                                              paddingLeft: layerEnabled ? 45 : 0,
                                              marginBottom: layerEnabled ? 16 : 12,
                                              paddingTop: layerEnabled ? 10 : 0,
                                              paddingBottom: layerEnabled ? 10 : 0,
                                              borderBottom: layerEnabled ? (_isLight ? '1px dashed #e8e8e8' : '1px dashed #303030') : 'none',
                                            }}>
                                              {layerEnabled && (
                                                <div style={{ position: 'absolute', left: 0, top: 10, display: 'flex', flexDirection: 'column', gap: 8 }}>
                                                  <div style={{ height: 32, display: 'flex', alignItems: 'center' }}>
                                                    <Tag color="success" style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '18px' }}>{t('rate_display.single_image')}</Tag>
                                                  </div>
                                                  <div style={{ height: 32, display: 'flex', alignItems: 'center' }}>
                                                    <Tag color="warning" style={{ margin: 0, fontSize: 10, padding: '0 4px', lineHeight: '18px' }}>{t('rate_display.layer')}</Tag>
                                                  </div>
                                                </div>
                                              )}
                                              <Col span={layerEnabled ? 8 : 10} data-label={'× 10,000 px'}>
                                                <Form.Item {...restField} name={[name, 'max_pixels_wan']} rules={[{ required: true, message: b.rateLimit + ' × 10,000 px' }]} noStyle>
                                                  <InputNumber placeholder="261" style={{ width: '100%' }} precision={2} />
                                                </Form.Item>
                                              </Col>
                                              <Col span={layerEnabled ? 12 : 10}>
                                                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                                                  <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true, message: t('models.rule_per_image') }]} noStyle>
                                                    <InputNumber min={0} placeholder={layerEnabled ? t('rate_display.single_image') : '0.30'} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                  </Form.Item>
                                                  {layerEnabled && (
                                                    <Form.Item {...restField} name={[name, 'layer_rate']} noStyle>
                                                      <InputNumber min={0} placeholder={t('rate_display.layer')} style={{ width: '100%', borderColor: _isLight ? '#ffe7ba' : '#874d00' }} precision={8} addonAfter={t('rate_display.per_image')} />
                                                    </Form.Item>
                                                  )}
                                                </div>
                                              </Col>
                                              <Col span={4}>
                                                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                                  <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                                    <Switch size="small" />
                                                  </Form.Item>
                                                  <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} />
                                                </div>
                                              </Col>
                                            </Row>
                                          ))}
                                          <Button
                                            type="dashed"
                                            onClick={() => add(layerEnabled
                                              ? { max_pixels_wan: 261, rate: 0.30, layer_rate: 0.15, enabled: true }
                                              : { max_pixels_wan: 261, rate: 0.30, enabled: true }
                                            )}
                                            block
                                            icon={<PlusOutlined />}
                                            style={{ marginTop: 8, height: 40 }}
                                          >
                                            {t('models.add_tier')}
                                          </Button>
                                        </>
                                      )}
                                    </Form.List>
                                  </Form.Item>
                                </RuleContainer>
                              );
                            }}
                          </Form.Item>
                        );
                      }

                      if (rule === 'vidu_image') {
                        // 腾讯云 Vidu 图片精确查表
                        const viduImgAttrs = ['text', 'img2img', 'ref_1_3', 'ref_4_7'];
                        const viduImgRes = ['1k', '2k', '4k'];
                        const viduImgAttrLabels: Record<string, string> = { text: b.text, img2img: t('assets.image'), ref_1_3: b.reference + ' 2–3', ref_4_7: b.reference + ' 4–7' };
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_vidu_image')}
                            description={b.tableHint}
                          >
                            <div style={{ padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                              <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 12 }}>{t('rate_display.exact_table') + ' · USD' + t('rate_display.per_image')}</Text>
                              {viduImgAttrs.map(attr => viduImgRes.map(res => {
                                const key = `${attr}|${res}`;
                                const isDisabled = viduImageDisabledKeys.includes(key);
                                return (
                                  <PriceTableRow
                                    key={key}
                                    label={`${viduImgAttrLabels[attr] || attr} / ${res}`}
                                    value={viduImagePriceTable[key]}
                                    isDisabled={isDisabled}
                                    step={0.01}
                                    addonAfter={t('rate_display.per_image')}
                                    onChange={(val) => changeTable(() => setViduImagePriceTable(prev => ({ ...prev, [key]: val })))}
                                    onActiveChange={(checked) => changeTable(() => setViduImageDisabledKeys(prev => checked ? prev.filter(k => k !== key) : [...prev, key]))}
                                  />
                                );
                              })).flat()}
                            </div>
                          </RuleContainer>
                        );
                      }

                      const ruleLabels: Record<string, string> = {
                        fixed: t('models.rule_fixed_rate'),
                        per_image: t('models.rule_per_image'),
                        characters: t('models.rule_characters')
                      };
                      return (
                        <RuleContainer isLight={_isLight} title={ruleLabels[rule] || t('models.rates')}>
                          <Row gutter={16}>
                            <Col xs={24} sm={12}>
                              <Form.Item name="fixed_rate" label={t('models.rates') + ' · USD'} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                                <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter={t(unitKeys[billingUnit('requests', rule)])} />
                              </Form.Item>
                            </Col>
                            {rule === 'per_image' && (
                              <>
                                <Col xs={12} sm={6}>
                                  <Form.Item name="prompt_extend_multiplier" label={t('rate_display.prompt_extend_mult')} tooltip="prompt_extend = true" style={{ marginBottom: 0 }}>
                                    <InputNumber min={0} style={{ width: '100%' }} precision={8} step={0.1} />
                                  </Form.Item>
                                </Col>
                                <Col xs={12} sm={6}>
                                  <Form.Item name="image_ref_multiplier" label={t('rate_display.img2img_mult')} tooltip={t('assets.image') + ' × ' + t('models.ratio')} style={{ marginBottom: 0 }}>
                                    <InputNumber min={0} style={{ width: '100%' }} precision={8} step={0.1} />
                                  </Form.Item>
                                </Col>
                              </>
                            )}
                          </Row>
                        </RuleContainer>
                      );
                    }}
                  </Form.Item>
                </>
              )}

              {billingType === 'duration' && (
                <>
                  <Form.Item noStyle shouldUpdate={(prev, curr) => prev.billing_rule !== curr.billing_rule}>
                    {({ getFieldValue }) => {
                      const rule = getFieldValue('billing_rule');

                      if (rule === 'video_quality') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_video_quality')}
                            description={t('assets.resolution') + ' · USD'}
                          >
                            <Form.List name="pricing_tiers" initialValue={[]}>
                              {(fields, { add, remove }) => (
                                <>
                                  <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                    <Col span={8}>{t('assets.resolution')}</Col>
                                    <Col span={7}>{'FPS'}</Col>
                                    <Col span={6}>{t('models.duration_rate')}</Col>
                                    <Col span={3}>{t('common.status')}</Col>
                                  </Row>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                      <Col span={8} data-label={t('assets.resolution')}>
                                        <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                          <Input placeholder="1080p, 2k, 4k" style={{ width: '100%' }} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={7} data-label={'FPS'}>
                                        <Form.Item {...restField} name={[name, 'fps_range']} rules={[{ required: true }]} noStyle>
                                          <Select placeholder={'FPS'} style={{ width: '100%' }}>
                                            <Select.Option value="<=30">≤30fps</Select.Option>
                                            <Select.Option value=">30">{">"}30fps</Select.Option>
                                          </Select>
                                        </Form.Item>
                                      </Col>
                                      <Col span={6} data-label={t('models.rates')}>
                                        <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('models.duration_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={3}>
                                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                        </div>
                                      </Col>
                                    </Row>
                                  ))}
                                  <Button type="dashed" onClick={() => add({ resolution: '1080p', fps_range: '<=30', rate: 0, enabled: true })} block icon={<PlusOutlined />} style={{ marginTop: 8, height: '40px' }}>
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'video_resolution') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_video_resolution')}
                            description={t('assets.resolution') + ' · USD'}
                          >
                            <Form.List name="pricing_tiers" initialValue={[]}>
                              {(fields, { add, remove }) => (
                                <>
                                  <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                    <Col span={7}>{t('assets.resolution')}</Col>
                                    <Col span={7}>{t('models.duration_rate')}</Col>
                                    <Col span={5}>{t('common.status')}</Col>
                                  </Row>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                      <Col span={7} data-label={t('assets.resolution')}>
                                        <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                          <Input placeholder="720p" style={{ width: '100%' }} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={7} data-label={t('models.rates')}>
                                        <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                          <InputNumber min={0} placeholder={t('models.duration_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={5}>
                                        <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                          <Switch size="small" />
                                        </Form.Item>
                                      </Col>
                                      <Col span={2} style={{ textAlign: 'right' }}>
                                        <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} />
                                      </Col>
                                    </Row>
                                  ))}
                                  <Button type="dashed" onClick={() => add({ resolution: '', rate: 0, enabled: true })} block icon={<PlusOutlined />} style={{ marginTop: 8, height: '40px' }}>
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'minimax_h3') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_minimax_h3')}
                            description={t('models.duration_rate') + ' + ' + b.extraImage}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={b.extraImage} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber placeholder={b.extraImage} style={{ width: '100%' }} precision={8} min={0} addonAfter={currencyUnit + t('rate_display.per_image')} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="free_image_count"
                                  label={b.freeImages}
                                  tooltip={b.freeImages}
                                  initialValue={5}
                                  rules={[{ required: true, message: b.freeImages }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter={t('marketplace.per_image')} />
                                </Form.Item>
                              </Col>
                            </Row>

                            <Form.Item label={t('rate_display.video_duration_res')} required style={{ marginBottom: 0 }}>
                              <Form.List name="pricing_tiers" initialValue={[]}>
                                {(fields, { add, remove }) => (
                                  <>
                                    <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                      <Col span={7}>{t('assets.resolution')}</Col>
                                      <Col span={7}>{t('models.duration_rate')}</Col>
                                      <Col span={5}>{t('common.status')}</Col>
                                    </Row>
                                    {fields.map(({ key, name, ...restField }) => (
                                      <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                        <Col span={7} data-label={t('assets.resolution')}>
                                          <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                            <Input placeholder="2k, 768p" style={{ width: '100%' }} />
                                          </Form.Item>
                                        </Col>
                                        <Col span={7} data-label={t('models.rates')}>
                                          <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                            <InputNumber min={0} placeholder={t('models.duration_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                          </Form.Item>
                                        </Col>
                                        <Col span={5}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                        </Col>
                                        <Col span={2} style={{ textAlign: 'right' }}>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} />
                                        </Col>
                                      </Row>
                                    ))}
                                    <Button
                                      type="dashed"
                                      onClick={() => add({ resolution: '2k', rate: 0.8, enabled: true })}
                                      block
                                      icon={<PlusOutlined />}
                                      style={{ marginTop: 8, height: '40px' }}
                                    >
                                      {t('models.add_tier')}
                                    </Button>
                                  </>
                                )}
                              </Form.List>
                            </Form.Item>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'video_seconds_io') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_video_seconds_io')}
                            description={t('models.duration_rate') + ' + ' + b.extraImage}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item name="prompt_rate" label={b.extraImage} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber placeholder={b.extraImage} style={{ width: '100%' }} precision={8} min={0} addonAfter={currencyUnit + t('rate_display.per_image')} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="free_image_count"
                                  label={b.freeImages}
                                  tooltip={b.freeImages}
                                  initialValue={5}
                                  rules={[{ required: true, message: b.freeImages }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter={t('marketplace.per_image')} />
                                </Form.Item>
                              </Col>
                            </Row>

                            <Form.Item label={t('rate_display.video_seconds_io_title')} required style={{ marginBottom: 0 }}>
                              <Form.List name="pricing_tiers" initialValue={[]}>
                                {(fields, { add, remove }) => (
                                  <>
                                    <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                      <Col span={5}>{t('assets.resolution')}</Col>
                                      <Col span={7}>{t('logs.input') + t('rate_display.per_second')}</Col>
                                      <Col span={7}>{t('logs.output') + t('rate_display.per_second')}</Col>
                                      <Col span={5}>{t('common.status')}</Col>
                                    </Row>
                                    {fields.map(({ key, name, ...restField }) => (
                                      <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                        <Col span={5} data-label={t('assets.resolution')}>
                                          <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                            <Input placeholder="2k, 768p" style={{ width: '100%' }} />
                                          </Form.Item>
                                        </Col>
                                        <Col span={7} data-label={t('rate_display.input_label')}>
                                          <Form.Item {...restField} name={[name, 'input_rate']} rules={[{ required: true }]} noStyle>
                                            <InputNumber min={0} placeholder={t('models.input_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                          </Form.Item>
                                        </Col>
                                        <Col span={7} data-label={t('models.rates')}>
                                          <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                            <InputNumber min={0} placeholder={t('models.output_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                          </Form.Item>
                                        </Col>
                                        <Col span={5}>
                                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                            <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                              <Switch size="small" />
                                            </Form.Item>
                                            <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                          </div>
                                        </Col>
                                      </Row>
                                    ))}
                                    <Button
                                      type="dashed"
                                      onClick={() => add({ resolution: '2k', input_rate: 0, rate: 0.8, enabled: true })}
                                      block
                                      icon={<PlusOutlined />}
                                      style={{ marginTop: 8, height: '40px' }}
                                    >
                                      {t('models.add_tier')}
                                    </Button>
                                  </>
                                )}
                              </Form.List>
                            </Form.Item>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'video_seconds_ref') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_video_seconds_ref')}
                            description={t('models.duration_rate') + ' + ' + b.extraImage}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col span={8}>
                                <Form.Item name="prompt_rate" label={b.extraImage} rules={[{ required: true, message: b.invalidRate }]} style={{ marginBottom: 0 }}>
                                  <InputNumber placeholder={b.extraImage} style={{ width: '100%' }} precision={8} min={0} addonAfter={currencyUnit + t('rate_display.per_image')} />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="free_image_count"
                                  label={b.freeImages}
                                  tooltip={b.freeImages}
                                  initialValue={5}
                                  rules={[{ required: true, message: b.freeImages }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter={t('marketplace.per_image')} />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="enable_video_ref"
                                  label={t('rate_display.dim_video')}
                                  tooltip={t('rate_display.video_seconds_ref_title')}
                                  valuePropName="checked"
                                  initialValue={true}
                                  style={{ marginBottom: 0 }}
                                >
                                  <Switch checkedChildren={t('common.enabled')} unCheckedChildren={t('common.disabled')} />
                                </Form.Item>
                              </Col>
                            </Row>

                            <Form.Item
                              noStyle
                              shouldUpdate={(prev, curr) => prev.enable_video_ref !== curr.enable_video_ref}
                            >
                              {({ getFieldValue: getRefVal }) => {
                                const isRefAware = getRefVal('enable_video_ref') !== false;
                                return (
                                  <Form.Item
                                    label={t(isRefAware ? 'rate_display.video_seconds_ref_title' : 'rate_display.video_seconds_io_title')}
                                    required
                                    style={{ marginBottom: 0 }}
                                  >
                                    <Form.List name="pricing_tiers" initialValue={[]}>
                                      {(fields, { add, remove }) => (
                                        <>
                                          {isRefAware ? (
                                            <>
                                              <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.7, fontSize: 12, fontWeight: 500 }}>
                                                <Col span={6}>{t('assets.resolution')}</Col>
                                                <Col span={5}>{t('rate_display.no_ref')}</Col>
                                                <Col span={5}>{t('rate_display.has_ref') + ' · ' + t('logs.input')}</Col>
                                                <Col span={5}>{t('rate_display.has_ref') + ' · ' + t('logs.output')}</Col>
                                                <Col span={3}>{t('common.status')}</Col>
                                              </Row>
                                              {fields.map(({ key, name, ...restField }) => (
                                                <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                                  <Col span={6} data-label={t('assets.resolution')}>
                                                    <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true, message: t('assets.resolution') }]} noStyle>
                                                      <Input placeholder="720p" style={{ width: '100%' }} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={5} data-label={t('rate_display.no_ref')}>
                                                    <Form.Item {...restField} name={[name, 'rate_no_ref']} rules={[{ required: true, message: b.invalidRate }]} noStyle>
                                                      <InputNumber placeholder={t('models.output_rate')} style={{ width: '100%' }} precision={8} min={0} addonAfter={t('rate_display.per_second')} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={5} data-label={t('rate_display.input_label')}>
                                                    <Form.Item {...restField} name={[name, 'input_rate_ref']} rules={[{ required: true, message: b.invalidRate }]} noStyle>
                                                      <InputNumber placeholder={t('models.input_rate')} style={{ width: '100%' }} precision={8} min={0} addonAfter={t('rate_display.per_second')} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={5} data-label={t('rate_display.has_ref')}>
                                                    <Form.Item {...restField} name={[name, 'rate_ref']} rules={[{ required: true, message: b.invalidRate }]} noStyle>
                                                      <InputNumber placeholder={t('models.output_rate')} style={{ width: '100%' }} precision={8} min={0} addonAfter={t('rate_display.per_second')} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={3}>
                                                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                                      <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                                        <Switch size="small" />
                                                      </Form.Item>
                                                      <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                                    </div>
                                                  </Col>
                                                </Row>
                                              ))}
                                              <Button
                                                type="dashed"
                                                onClick={() => add({
                                                  resolution: '720p',
                                                  rate_no_ref: 1.188,
                                                  input_rate_ref: 0.74,
                                                  rate_ref: 0.74,
                                                  rate: 1.188,
                                                  input_rate: 0.74,
                                                  enabled: true
                                                })}
                                                block
                                                icon={<PlusOutlined />}
                                                style={{ marginTop: 8, height: '40px' }}
                                              >
                                                {t('models.add_tier')}
                                              </Button>
                                            </>
                                          ) : (
                                            <>
                                              <Row className="billing-headings" gutter={12} style={{ marginBottom: 8, opacity: 0.5, fontSize: 12 }}>
                                                <Col span={6}>{t('assets.resolution')}</Col>
                                                <Col span={7}>{t('logs.input') + t('rate_display.per_second')}</Col>
                                                <Col span={7}>{t('logs.output') + t('rate_display.per_second')}</Col>
                                                <Col span={4}>{t('common.status')}</Col>
                                              </Row>
                                              {fields.map(({ key, name, ...restField }) => (
                                                <Row key={key} className="billing-tier" gutter={12} align="middle" style={{ marginBottom: 12 }}>
                                                  <Col span={6} data-label={t('assets.resolution')}>
                                                    <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                                      <Input placeholder="720p" style={{ width: '100%' }} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={7} data-label={t('rate_display.input_label')}>
                                                    <Form.Item {...restField} name={[name, 'input_rate']} rules={[{ required: true }]} noStyle>
                                                      <InputNumber min={0} placeholder={t('models.input_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={7} data-label={t('models.rates')}>
                                                    <Form.Item {...restField} name={[name, 'rate']} rules={[{ required: true }]} noStyle>
                                                      <InputNumber min={0} placeholder={t('models.output_rate')} style={{ width: '100%' }} precision={8} addonAfter={t('rate_display.per_second')} />
                                                    </Form.Item>
                                                  </Col>
                                                  <Col span={4}>
                                                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
                                                      <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ marginBottom: 0 }}>
                                                        <Switch size="small" />
                                                      </Form.Item>
                                                      <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} style={{ marginLeft: 8 }} />
                                                    </div>
                                                  </Col>
                                                </Row>
                                              ))}
                                              <Button
                                                type="dashed"
                                                onClick={() => add({ resolution: '720p', input_rate: 0, rate: 0.8, enabled: true })}
                                                block
                                                icon={<PlusOutlined />}
                                                style={{ marginTop: 8, height: '40px' }}
                                              >
                                                {t('models.add_tier')}
                                              </Button>
                                            </>
                                          )}
                                        </>
                                      )}
                                    </Form.List>
                                  </Form.Item>
                                );
                              }}
                            </Form.Item>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'fal_ref_video') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title="fal H3-MAX"
                            description={t('models.duration_rate') + ' + ' + b.reference + ' · USD / 1K tokens'}
                          >
                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="duration_rate"
                                  label={t('models.duration_rate')}
                                  tooltip="USD / s"
                                  initialValue={0.08}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={8} min={0} addonAfter={currencyUnit + t('rate_display.per_second')} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="free_ref_tokens"
                                  label={b.reference + ' · ' + t('common.free') + ' tokens'}
                                  tooltip="4096 tokens"
                                  initialValue={4096}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter="Token" />
                                </Form.Item>
                              </Col>
                            </Row>

                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="ref_token_rate_per_1k"
                                  label={t('rate_display.extra')}
                                  tooltip="USD / 1,000 tokens"
                                  initialValue={0.02}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={8} min={0} addonAfter={'USD / 1K tokens'} />
                                </Form.Item>
                              </Col>
                              <Col xs={24} sm={12}>
                                <Form.Item
                                  name="image_tokens_default"
                                  label={t('assets.image') + ' · tokens'}
                                  tooltip="1024 × 1024 px"
                                  initialValue={1024}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} step={1} addonAfter={'tokens' + t('rate_display.per_image')} />
                                </Form.Item>
                              </Col>
                            </Row>

                            <Row gutter={16} style={{ marginBottom: 16 }}>
                              <Col span={8}>
                                <Form.Item
                                  name="video_ref_tokens_480p"
                                  label={'480p · tokens/s'}
                                  tooltip="480p · 2886 tokens/s"
                                  initialValue={2886}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} addonAfter="Token/s" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="video_ref_tokens_768p"
                                  label={'768p · tokens/s'}
                                  tooltip="768p · 7459 tokens/s"
                                  initialValue={7459}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} addonAfter="Token/s" />
                                </Form.Item>
                              </Col>
                              <Col span={8}>
                                <Form.Item
                                  name="audio_ref_tokens_per_sec"
                                  label={t('assets.audio') + ' · tokens/s'}
                                  tooltip="80 tokens/s"
                                  initialValue={80}
                                  rules={[{ required: true, message: b.invalidRate }]}
                                  style={{ marginBottom: 0 }}
                                >
                                  <InputNumber style={{ width: '100%' }} precision={0} min={0} addonAfter="Token/s" />
                                </Form.Item>
                              </Col>
                            </Row>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'kling_video') {
                        return (
                          <Form.Item noStyle dependencies={['kling_use_price_table', 'kling_enable_mode', 'kling_enable_sound', 'kling_enable_video_ref']}>
                            {({ getFieldValue }) => {
                              const usePT = getFieldValue('kling_use_price_table');
                              const eMode = getFieldValue('kling_enable_mode') !== false;
                              const eSound = getFieldValue('kling_enable_sound') !== false;
                              const eVideo = getFieldValue('kling_enable_video_ref') === true;

                              return (
                                <RuleContainer
                                  isLight={_isLight}
                                  title={t('models.rule_kling_video')}
                                  extra={
                                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                      <Text style={{ fontSize: 12 }}>{t('rate_display.exact_table')}</Text>
                                      <Form.Item name="kling_use_price_table" valuePropName="checked" style={{ marginBottom: 0 }}>
                                        <Switch size="small" />
                                      </Form.Item>
                                    </div>
                                  }
                                  description={usePT ? b.tableHint : t('rate_display.base_rate') + ' × mode × sound'}
                                >
                                      <Form.Item name="duration_rate" label={t('models.duration_rate')} rules={[{ required: true }]} style={{ marginBottom: 16 }}>
                                        <InputNumber min={0} style={{ width: '200px' }} precision={8} addonAfter="/ s" />
                                      </Form.Item>
                                      <div style={{ display: 'flex', gap: 24, flexWrap: 'wrap', marginBottom: 16, padding: '12px 16px', background: _isLight ? '#f5f5f5' : 'rgba(255,255,255,0.04)', borderRadius: 8 }}>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                          <Text style={{ fontSize: 12 }}>{t('rate_display.dim_mode')}</Text>
                                          <Form.Item name="kling_enable_mode" valuePropName="checked" style={{ margin: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                        </div>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                          <Text style={{ fontSize: 12 }}>{t('rate_display.dim_sound')}</Text>
                                          <Form.Item name="kling_enable_sound" valuePropName="checked" style={{ margin: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                        </div>
                                      {usePT && (
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                                          <Text style={{ fontSize: 12 }}>{t('rate_display.dim_video')}</Text>
                                          <Form.Item name="kling_enable_video_ref" valuePropName="checked" style={{ margin: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                        </div>
                                      )}
                                      </div>

                                {usePT ? (
                                  <>
                                      <div style={{ padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                                        <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 12 }}>{t('rate_display.exact_table') + ' · USD' + t('rate_display.per_second')}</Text>
                                        {(() => {
                                          const modes = eMode ? ['std', 'pro', '2k', '4k'] : ['std'];
                                          const sounds = eSound ? ['off', 'on'] : ['off'];
                                          const videos = eVideo ? ['no', 'yes'] : ['no'];
                                          const modeLabels: Record<string, string> = { std: t('rate_display.mode_std'), pro: t('rate_display.mode_pro'), '2k': '2k', '4k': '4k' };
                                          const soundLabels: Record<string, string> = { off: t('rate_display.without_audio'), on: t('rate_display.with_audio') };
                                          const videoLabels: Record<string, string> = { no: t('rate_display.without_video_input'), yes: t('rate_display.with_video_input') };

                                          return modes.map(m => sounds.map(s => videos.map(v => {
                                            const key = `${m}|${s}|${v}`;
                                            const dimLabels = [modeLabels[m] || m];
                                            if (eSound) dimLabels.push(soundLabels[s] || s);
                                            if (eVideo) dimLabels.push(videoLabels[v] || v);
                                            const isDisabled = klingDisabledKeys.includes(key);
                                            return (
                                              <PriceTableRow
                                                key={key}
                                                label={dimLabels.join(' / ')}
                                                value={klingPriceTable[key]}
                                                isDisabled={isDisabled}
                                                precision={8}
                                                step={0.1}
                                                addonAfter={t('rate_display.per_second')}
                                                onChange={(val) => changeTable(() => setKlingPriceTable(prev => ({ ...prev, [key]: val })))}
                                                onActiveChange={(checked) => changeTable(() => setKlingDisabledKeys(prev => checked ? prev.filter(k => k !== key) : [...prev, key]))}
                                              />
                                            );
                                          }))).flat(2);
                                        })()}
                                      </div>
                                    </>
                                  ) : (
                                    <>
                                      <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 8 }}>{t('rate_display.dim_mode') + ' ×'}</Text>
                                      <Row gutter={16} style={{ marginBottom: 16 }}>
                                        <Col xs={12} sm={6}><Form.Item name="kling_mode_std" label="std" style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                        <Col xs={12} sm={6}><Form.Item name="kling_mode_pro" label="pro" style={{ marginBottom: 0 }}><InputNumber disabled={!eMode} min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                        <Col xs={12} sm={6}><Form.Item name="kling_mode_2k" label="2K" style={{ marginBottom: 0 }}><InputNumber disabled={!eMode} min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                        <Col xs={12} sm={6}><Form.Item name="kling_mode_4k" label="4K" style={{ marginBottom: 0 }}><InputNumber disabled={!eMode} min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                      </Row>
                                      <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 8 }}>{t('rate_display.dim_sound') + ' ×'}</Text>
                                      <Row gutter={16} style={{ marginBottom: 16 }}>
                                        <Col xs={24} sm={12}><Form.Item name="kling_sound_off" label={t('rate_display.without_audio')} style={{ marginBottom: 0 }}><InputNumber min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                        <Col xs={24} sm={12}><Form.Item name="kling_sound_on" label={t('rate_display.with_audio')} style={{ marginBottom: 0 }}><InputNumber disabled={!eSound} min={0} style={{ width: '100%' }} precision={8} step={0.1} addonAfter="x" /></Form.Item></Col>
                                      </Row>

                                    </>
                                  )}
                                </RuleContainer>
                              );
                            }}
                          </Form.Item>
                        );
                      }

                      if (rule === 'kling4_video') {
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_kling4_video')}
                            description={t('rate_display.with_video_input') + ' · max(2 × out, in + out)'}
                          >
                            <Form.List name="kling4_resolutions" initialValue={[
                              { resolution: '720p', enabled: true, with_input: 0.6, no_input: 1.0 },
                              { resolution: '1080p', enabled: true, with_input: 0.9, no_input: 1.5 },
                            ]}>
                              {(fields, { add, remove }) => (
                                <>
                                  {fields.map(({ key, name, ...restField }) => (
                                    <div key={key} style={{ marginBottom: 16, padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: '8px' }}>
                                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 8 }}>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                          <Form.Item {...restField} name={[name, 'resolution']} rules={[{ required: true }]} noStyle>
                                            <Input placeholder="720p, 1080p" style={{ width: 130, maxWidth: '100%' }} size="small" />
                                          </Form.Item>
                                          <Text strong style={{ fontSize: '13px' }}>{t('models.rule_video_resolution')}</Text>
                                        </div>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                          <Form.Item {...restField} name={[name, 'enabled']} valuePropName="checked" style={{ margin: 0 }}>
                                            <Switch size="small" />
                                          </Form.Item>
                                          <Button aria-label={t('common.delete')} type="text" danger icon={<DeleteOutlined />} onClick={() => remove(name)} size="small" />
                                        </div>
                                      </div>
                                      <Form.Item noStyle dependencies={[['kling4_resolutions', name, 'enabled']]}>
                                        {({ getFieldValue }) => {
                                          const isEnabled = getFieldValue(['kling4_resolutions', name, 'enabled']);
                                          const resValue = getFieldValue(['kling4_resolutions', name, 'resolution']) || t('assets.resolution');
                                          return isEnabled ? (
                                            <Row gutter={16} align="middle">
                                              <Col xs={24} sm={12}>
                                                <Form.Item {...restField} name={[name, 'with_input']} label={<Text style={{ fontSize: '12px' }}>{t('rate_display.with_video_input')} · {currencyUnit}{t('rate_display.per_second')}</Text>} rules={[{ required: true, message: '' }]} style={{ marginBottom: 0 }}>
                                                  <InputNumber style={{ width: '100%' }} precision={4} min={0} step={0.1} />
                                                </Form.Item>
                                              </Col>
                                              <Col xs={24} sm={12}>
                                                <Form.Item {...restField} name={[name, 'no_input']} label={<Text style={{ fontSize: '12px' }}>{t('rate_display.without_video_input')} · {currencyUnit}{t('rate_display.per_second')}</Text>} rules={[{ required: true, message: '' }]} style={{ marginBottom: 0 }}>
                                                  <InputNumber style={{ width: '100%' }} precision={4} min={0} step={0.1} />
                                                </Form.Item>
                                              </Col>
                                            </Row>
                                          ) : (
                                            <Text type="secondary" style={{ fontSize: '12px' }}>{resValue} · {t('common.disabled')}</Text>
                                          );
                                        }}
                                      </Form.Item>
                                    </div>
                                  ))}
                                  <Button
                                    type="dashed"
                                    onClick={() => add({ resolution: '', enabled: true, with_input: 0.6, no_input: 1.0 })}
                                    block
                                    icon={<PlusOutlined />}
                                    style={{ marginTop: 8, height: '40px' }}
                                  >
                                    {t('models.add_tier')}
                                  </Button>
                                </>
                              )}
                            </Form.List>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'vidu_video') {
                        const attrs = [
                          { value: 'text', label: b.text },
                          { value: 'image', label: t('assets.image') },
                          { value: 'ref', label: b.reference },
                        ];

                        // 一键同步：将当前选中的分类价格与启用状态复制到所有其他生成类型
                        const copyCurrentToAll = () => {
                          dirtyFields.current.add('price_table');
                          setViduVideoPriceTable(prev => {
                            const next = { ...prev };
                            VIDU_VIDEO_RESOLUTIONS.forEach(r => {
                              const val = prev[`${viduActiveAttr}|${r}`];
                              attrs.forEach(a => {
                                if (val === undefined) delete next[`${a.value}|${r}`];
                              else next[`${a.value}|${r}`] = val;
                              });
                            });
                            return next;
                          });

                          setViduVideoDisabledKeys(prev => {
                            const set = new Set(prev);
                            VIDU_VIDEO_RESOLUTIONS.forEach(r => {
                              const isCurDisabled = set.has(`${viduActiveAttr}|${r}`);
                              attrs.forEach(a => {
                                if (isCurDisabled) set.add(`${a.value}|${r}`);
                                else set.delete(`${a.value}|${r}`);
                              });
                            });
                            return Array.from(set);
                          });

                          message.info(b.copiedPrices);
                        };

                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_vidu_video')}
                            description={b.tableHint}
                          >
                            <Row gutter={16} align="middle" style={{ marginBottom: 12 }}>
                              <Col>
                                <Form.Item name="vidu_offpeak_discount" label={t('rate_display.offpeak')} initialValue={1.0} style={{ marginBottom: 0 }}>
                                  <InputNumber style={{ width: '160px' }} precision={8} step={0.1} min={0} max={1} addonAfter="x" />
                                </Form.Item>
                              </Col>
                              <Col>
                                <Text type="secondary" style={{ fontSize: '12px' }}>
                                  {t('rate_display.offpeak')} · service_tier = flex · {t('assets.resolution')} 540p
                                </Text>
                              </Col>
                            </Row>

                            <div style={{ padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 12, flexWrap: 'wrap', gap: 8 }}>
                                <Segmented
                                  value={viduActiveAttr}
                                  onChange={(val) => setViduActiveAttr(val as string)}
                                  options={attrs}
                                />
                                <Button
                                  type="dashed"
                                  size="small"
                                  icon={<CopyOutlined />}
                                  onClick={copyCurrentToAll}
                                >
                                  {b.copyPrices}
                                </Button>
                              </div>

                              {VIDU_VIDEO_RESOLUTIONS.map(res => {
                                const key = `${viduActiveAttr}|${res}`;
                                const isDisabled = viduVideoDisabledKeys.includes(key);
                                return (
                                  <PriceTableRow
                                    key={key}
                                    label={res === '540p' ? res + ' · ' + t('rate_display.base_rate') : res}
                                    value={viduVideoPriceTable[key]}
                                    isDisabled={isDisabled}
                                    step={0.01}
                                    addonAfter={t('rate_display.per_second')}
                                    onChange={(val) => changeTable(() => setViduVideoPriceTable(prev => ({ ...prev, [key]: val })))}
                                    onActiveChange={(checked) => changeTable(() => setViduVideoDisabledKeys(prev => checked ? prev.filter(k => k !== key) : [...prev, key]))}
                                  />
                                );
                              })}
                            </div>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'volc_enhance_cascade') {
                        // 覆盖极速版/标准版/专业版/大模型版全档位，与转发规则及计费查表一致
                        const volcVersions = ['fast', 'standard', 'pro', 'ai'];
                        const volcRes = ['720p', '1080p', '2k', '4k'];
                        const volcInputs = ['no', 'yes'];

                        const volcVersionLabels: Record<string, string> = {
                          fast: 'fast',
                          standard: 'standard',
                          pro: 'pro',
                          ai: 'ai / vve-gt',
                        };
                        const volcInputLabels: Record<string, string> = {
                          no: t('rate_display.without_video_input'),
                          yes: t('rate_display.with_video_input')
                        };

                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('models.rule_volc_enhance_cascade')}
                            description={b.tableHint}
                          >
                            <div style={{ padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                              <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 12 }}>{t('rate_display.exact_table') + ' · USD' + t('rate_display.per_second')}</Text>
                              {volcVersions.map(ver => volcRes.map(res => volcInputs.map(input => {
                                const key = `${ver}|${res}|${input}`;
                                const isDisabled = volcCascadeDisabledKeys.includes(key);
                                return (
                                  <PriceTableRow
                                    key={key}
                                    label={`${volcVersionLabels[ver]} / ${res} / ${volcInputLabels[input]}`}
                                    value={volcCascadePriceTable[key]}
                                    isDisabled={isDisabled}
                                    step={0.001}
                                    addonAfter={t('rate_display.per_second')}
                                    onChange={(val) => changeTable(() => setVolcCascadePriceTable(prev => ({ ...prev, [key]: val })))}
                                    onActiveChange={(checked) => changeTable(() => setVolcCascadeDisabledKeys(prev => checked ? prev.filter(k => k !== key) : [...prev, key]))}
                                  />
                                );
                              }))).flat(2)}
                            </div>
                          </RuleContainer>
                        );
                      }

                      if (rule === 'volc_audio_gen') {
                        const unitSuffix = t(volcAudioDurationUnit === 'second' ? 'rate_display.per_second' : 'rate_display.per_minute');
                        return (
                          <RuleContainer
                            isLight={_isLight}
                            title={t('rate_display.volc_audio_gen')}
                            description={b.audioUnitHint}
                            extra={
                              <Button
                                size="small"
                                onClick={() => {
                                  dirtyFields.current.add('duration_unit');
                                  dirtyFields.current.add('price_table');
                                  setVolcAudioDurationUnit('minute');
                                  setVolcAudioPriceTable({ ...DEFAULT_VOLC_AUDIO_PRICE_TABLE });
                                  setVolcAudioDisabledKeys([]);
                                }}
                              >
                                {t('common.restore_defaults')}
                              </Button>
                            }
                          >
                            <div style={{ marginBottom: 12, display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
                              <Text style={{ fontSize: 13 }}>{b.durationUnit}</Text>
                              <Radio.Group
                                size="small"
                                buttonStyle="solid"
                                value={volcAudioDurationUnit}
                                onChange={(e) => { dirtyFields.current.add('duration_unit'); setVolcAudioDurationUnit(e.target.value); }}
                              >
                                <Radio.Button value="minute">{t('rate_display.per_minute')}</Radio.Button>
                                <Radio.Button value="second">{t('rate_display.per_second')}</Radio.Button>
                              </Radio.Group>
                            </div>
                            <div style={{ padding: '12px', background: _isLight ? 'rgba(0,0,0,0.02)' : 'rgba(255,255,255,0.02)', borderRadius: 8 }}>
                              <Text strong style={{ fontSize: '13px', display: 'block', marginBottom: 12 }}>{t('rate_display.exact_table')} ({currencyUnit}{unitSuffix})</Text>
                              {VOLC_AUDIO_MODES.map(key => (
                                <PriceTableRow
                                  key={key}
                                  label={t('rate_display.audio_' + key)}
                                  value={volcAudioPriceTable[key]}
                                  isDisabled={volcAudioDisabledKeys.includes(key)}
                                  step={0.01}
                                  addonAfter={unitSuffix}
                                  onChange={(val) => changeTable(() => setVolcAudioPriceTable(prev => ({ ...prev, [key]: val })))}
                                  onActiveChange={(checked) => changeTable(() => setVolcAudioDisabledKeys(prev => checked ? prev.filter(k => k !== key) : [...prev, key]))}
                                />
                              ))}
                            </div>
                          </RuleContainer>
                        );
                      }

                      return (
                        <RuleContainer
                          isLight={_isLight}
                          title={t('models.rule_fixed_duration')}
                          description={t('assets.duration') + ' × ' + t('models.duration_rate')}
                        >
                          <Form.Item name="duration_rate" label={t('models.duration_rate')} rules={[{ required: true }]} style={{ marginBottom: 0 }}>
                            <InputNumber min={0} style={{ width: '100%' }} precision={8} addonAfter="/ s" />
                          </Form.Item>
                        </RuleContainer>
                      );
                    }}
                  </Form.Item>
                </>
              )}


              {/* 按天规划时段倍率：上方默认价 × 当时倍率 */}
              <Form.Item
                noStyle
                dependencies={[
                  ['extended_config', 'enable_time_multipliers'],
                  ['extended_config', 'invert_remainder_multiplier'],
                  ['extended_config', 'time_multipliers'],
                  ['extended_config', 'time_input_tz'],
                ]}
              >
                {({ getFieldValue }) => {
                  const enabled = getFieldValue(['extended_config', 'enable_time_multipliers']);
                  const previewItems = getFieldValue(['extended_config', 'time_multipliers']) || [];
                  const remainderField = getFieldValue(['extended_config', 'invert_remainder_multiplier']);
                  const remainderRaw = remainderField == null || remainderField === '' ? NaN : Number(remainderField);
                  const remainder = Number.isFinite(remainderRaw) && remainderRaw >= 0
                    ? remainderRaw
                    : 1;
                  const timeInputTz = (getFieldValue(['extended_config', 'time_input_tz']) || 'operation') as ScheduleTzMode;
                  const clockTz = scheduleInputTzName(timeInputTz, operationTz, adminTz);
                  return (
                    <RuleContainer
                      isLight={_isLight}
                      title={t('rate_display.time_multiplier_tag')}
                      extra={
                        <div style={{ display: 'flex', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
                          <RealTimeClock
                            defaultTz={clockTz}
                            label={timeInputTz === 'admin_display' ? t('models.admin_time_label') : b.billingTime}
                            enabled={enabled}
                            items={previewItems}
                            remainder={remainder}
                          />
                          <Form.Item name={['extended_config', 'enable_time_multipliers']} valuePropName="checked" style={{ margin: 0 }}>
                            <Switch size="small" />
                          </Form.Item>
                        </div>
                      }
                      description={b.clockHint}
                    >
                      {enabled && (
                        <>
                          <Form.Item name={['extended_config', 'time_input_tz']} initialValue="operation" style={{ marginBottom: 12 }}>
                            <Radio.Group
                              buttonStyle="solid"
                              size="small"
                              onChange={(e) => {
                                const next = e.target.value as ScheduleTzMode;
                                const fromTz = scheduleInputTzName(timeInputTz, operationTz, adminTz);
                                const toTz = scheduleInputTzName(next, operationTz, adminTz);
                                form.setFieldValue(
                                  ['extended_config', 'time_multipliers'],
                                  convertScheduleSlots(previewItems, fromTz, toTz),
                                );
                              }}
                            >
                              <Radio.Button value="operation">{b.billingTime + ' · UTC+8'}</Radio.Button>
                              <Radio.Button value="admin_display">{t('models.admin_tz')}</Radio.Button>
                            </Radio.Group>
                          </Form.Item>
                          <div style={{
                            display: 'flex',
                            alignItems: 'flex-start',
                            justifyContent: 'space-between',
                            gap: 16,
                            marginBottom: 16,
                            flexWrap: 'wrap',
                          }}>
                            <div style={{ flex: 1, minWidth: 'min(100%, 240px)' }}>
                              <Text style={{ fontSize: 13, fontWeight: 500 }}>{b.remainder}</Text>
                              <Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 4 }}>
                                {b.chartHint}
                              </Text>
                            </div>
                            <Form.Item
                              name={['extended_config', 'invert_remainder_multiplier']}
                              style={{ margin: 0 }}
                              rules={[{ required: true, message: b.invalidMultiplier }]}
                            >
                              <MultiplierInput
                                style={{ width: 148 }}
                                addonBefore={b.remainder}
                              />
                            </Form.Item>
                          </div>
                          <Form.List name={['extended_config', 'time_multipliers']} initialValue={[]}>
                            {(fields, { add, remove }) => (
                              <>
                                {fields.map(({ key, name: listName, ...restField }) => {
                                  const row = previewItems[listName] || {};
                                  const allDay = isAllDayMultiplier(row);
                                  const ratio = row.multiplier == null ? 1 : Number(row.multiplier);
                                  const rowDays = normalizeWeekdays(row.days);
                                  const sharesAllDay = rowDays.some((d) =>
                                    (previewItems || []).some((item: any) =>
                                      isAllDayMultiplier(item) && normalizeWeekdays(item.days).includes(d),
                                    ),
                                  );
                                  const selectedRate = Number.isFinite(ratio) ? ratio : 1;
                                  const restRate = remainder;
                                  const daysLabel = isAllWeekdays(row.days)
                                    ? t('models.everyday')
                                    : formatWeekdayRange(row.days, weekdayLabels, t('models.everyday'));
                                  return (
                                    <div
                                      key={key}
                                      style={{
                                        marginBottom: 12,
                                        padding: '12px 12px 8px',
                                        borderRadius: 8,
                                        border: _isLight ? '1px solid #f0f0f0' : '1px solid #303030',
                                      }}
                                    >
                                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, marginBottom: 8 }}>
                                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                          <Text style={{ fontSize: 13 }}>{allDay ? t('models.all_day') : t('models.time_slot')}</Text>
                                          <Form.Item
                                            {...restField}
                                            name={[listName, 'all_day']}
                                            valuePropName="checked"
                                            style={{ margin: 0 }}
                                          >
                                            <Switch size="small" checkedChildren={t('models.all_day')} unCheckedChildren={t('models.time_slot')} />
                                          </Form.Item>
                                        </div>
                                        <Button
                                          type="text"
                                          danger
                                          icon={<DeleteOutlined />}
                                          onClick={() => remove(listName)}
                                          size="small"
                                        />
                                      </div>
                                      {!allDay && (
                                      <Row gutter={12} align="middle">
                                        <Col xs={24} sm={8}>
                                          <Form.Item
                                            {...restField}
                                            name={[listName, 'start']}
                                            rules={allDay ? [] : [{ required: true, message: t('models.select_start_time') }]}
                                            style={{ marginBottom: 8 }}
                                          >
                                            <TimePicker
                                              placeholder={t('models.start_time')}
                                              format="HH:mm"
                                              style={{ width: '100%' }}
                                              allowClear={false}
                                              needConfirm={false}
                                            />
                                          </Form.Item>
                                        </Col>
                                        <Col xs={0} sm={1} style={{ textAlign: 'center', marginBottom: 8 }}>
                                          <Text style={{ opacity: 0.5 }}>{'–'}</Text>
                                        </Col>
                                        <Col xs={24} sm={8}>
                                          <Form.Item
                                            {...restField}
                                            name={[listName, 'end']}
                                            rules={allDay ? [] : [{ required: true, message: t('models.select_end_time') }]}
                                            style={{ marginBottom: 8 }}
                                          >
                                            <TimePicker
                                              placeholder={t('models.end_time')}
                                              format="HH:mm"
                                              style={{ width: '100%' }}
                                              allowClear={false}
                                              needConfirm={false}
                                            />
                                          </Form.Item>
                                        </Col>
                                        <Col xs={24} sm={7}>
                                          <Form.Item
                                            {...restField}
                                            name={[listName, 'multiplier']}
                                            rules={[{ required: true, message: t('models.ratio') }]}
                                            style={{ marginBottom: 8 }}
                                            initialValue={1.0}
                                          >
                                            <MultiplierInput
                                              placeholder={t('models.ratio')}
                                              style={{ width: '100%' }}
                                            />
                                          </Form.Item>
                                        </Col>
                                      </Row>
                                      )}
                                      {allDay && (
                                        <Row gutter={12} align="middle">
                                          <Col xs={24} sm={10}>
                                            <Form.Item
                                              {...restField}
                                              name={[listName, 'multiplier']}
                                              rules={[{ required: true, message: t('models.ratio') }]}
                                              style={{ marginBottom: 8 }}
                                              initialValue={0.6}
                                            >
                                              <MultiplierInput
                                                placeholder={t('models.ratio')}
                                                style={{ width: '100%' }}
                                              />
                                            </Form.Item>
                                          </Col>
                                          <Col xs={24} sm={14} style={{ marginBottom: 8 }}>
                                            <Text type="secondary" style={{ fontSize: 12 }}>00:00–24:00 · UTC+8</Text>
                                          </Col>
                                        </Row>
                                      )}
                                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', marginBottom: 4 }}>
                                        <Text type="secondary" style={{ fontSize: 12, flexShrink: 0 }}>{t('models.weekday_label')}</Text>
                                        <Form.Item
                                          {...restField}
                                          name={[listName, 'days']}
                                          initialValue={[...ALL_WEEKDAYS]}
                                          style={{ marginBottom: 0, flex: 1, minWidth: 0 }}
                                        >
                                          <WeekdayPicker />
                                        </Form.Item>
                                      </div>
                                      <Text type="secondary" style={{ fontSize: 12 }}>
                                        {[daysLabel, allDay ? t('models.all_day') : t('models.time_slot'), multiplierPhrase(selectedRate),
                                           allDay || sharesAllDay ? t('rate_display.all_day_override') : b.remainder + ' ' + multiplierPhrase(restRate)].join(' · ')}
                                      </Text>
                                    </div>
                                  );
                                })}
                                <div className="billing-time-actions" style={{ display: 'flex', gap: 8, marginTop: fields.length > 0 ? 8 : 0 }}>
                                  <Button
                                    type="dashed"
                                    onClick={() => add({ multiplier: 1.0, days: [...ALL_WEEKDAYS], all_day: false })}
                                    block
                                    icon={<PlusOutlined />}
                                  >
                                    {t('models.add_time_slot')}
                                  </Button>
                                  <Button
                                    type="dashed"
                                    onClick={() => {
                                      const used = new Set<number>();
                                      (previewItems || []).forEach((item: any) => {
                                        if (isAllDayMultiplier(item)) {
                                          normalizeWeekdays(item.days).forEach((d) => used.add(d));
                                        }
                                      });
                                      const nextDay = [6, 7, 1, 2, 3, 4, 5].find((d) => !used.has(d)) || 7;
                                      add({ multiplier: nextDay === 7 ? 0.7 : 0.6, days: [nextDay], all_day: true });
                                    }}
                                    block
                                    icon={<PlusOutlined />}
                                  >
                                    {t('models.add_all_day_slot')}
                                  </Button>
                                </div>
                              </>
                            )}
                          </Form.List>
                          {previewItems.length > 0 && (
                            <TimeMultiplierChart items={previewItems} invert remainder={remainder} isLight={_isLight} />
                          )}
                        </>
                      )}
                    </RuleContainer>
                  );
                }}
              </Form.Item>



              <Form.Item style={{ marginTop: 24, textAlign: 'right' }}>
                <Space size={8} wrap>
                  <Button onClick={handleCloseEditor} disabled={saving}>{t('common.cancel')}</Button>
                  <Button type="primary" loading={saving} disabled={!editorReady} onClick={saveAndStay}>{t('common.save')}</Button>
                  {editingItem?.is_system === 1 && (
                    <Button danger onClick={handleRestoreDefault} disabled={saving || !editorReady}>{t('common.restore_defaults')}</Button>
                  )}
                  <Button htmlType="submit" loading={saving} disabled={!editorReady}>{t('common.save_close')}</Button>
                </Space>
              </Form.Item>
            </Form>
          </div>
        </Card>
      )}

    </>
  );
};

export default BillingRules;
