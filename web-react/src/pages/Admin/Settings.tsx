import React, { useEffect, useRef, useState } from 'react';
import { Alert, Button, Card, Col, DatePicker, Descriptions, Divider, Form, Input, InputNumber, Popconfirm, Radio, Row, Select, Space, Spin, Switch, Tag, TimePicker, Typography, Upload, message } from 'antd';
import { HolderOutlined, UploadOutlined } from '@ant-design/icons';
import { useAuthStore } from '../../store/auth';
import { isSuperAdminUser } from '../../utils/roles';
import RuntimeSettingsForm from './RuntimeSettingsForm';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import AdminSectionTabs from './AdminSectionTabs';
import './adminForms.css';
import PolicySettingsPanel from './PolicySettingsPanel';
import { RegionFlagSvg } from './CurrencySettingsTab';
import { useTranslation } from 'react-i18next';
import { LANG_NAME_MAP, resolveContentLang, uiLanguages } from '../../utils/language';
import { useSearchParams, useNavigate } from 'react-router-dom';
import request, { coreApi } from '../../utils/request';
import useSettingsStore from '../../store/settings';
import { toCalendarDateParam } from '../../utils/dateRangeParams';
import { STORAGE_PROVIDERS, StorageConfigPanel } from '../../components/Storage';
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from '@dnd-kit/core';
import {
  SortableContext,
  arrayMove,
  rectSortingStrategy,
  sortableKeyboardCoordinates,
  useSortable,
} from '@dnd-kit/sortable';
import { CSS } from '@dnd-kit/utilities';
import dayjs from 'dayjs';

const { Text } = Typography;

function liveUtcMs(anchor: { utcMs: number; localMs: number } | null, nowMs: number) {
  if (!anchor) return nowMs;
  return anchor.utcMs + (nowMs - anchor.localMs);
}

function clockParts(ms: number, timeZone: string) {
  const fmt = new Intl.DateTimeFormat('en-US', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
    timeZone,
    timeZoneName: 'shortOffset',
  });
  return Object.fromEntries(fmt.formatToParts(new Date(ms)).map((p) => [p.type, p.value]));
}

function formatClockBody(p: Record<string, string>) {
  const hour = p.hour === '24' ? '00' : p.hour;
  return `${p.year}-${p.month}-${p.day} ${hour}:${p.minute}:${p.second}`;
}

function formatUtcClock(anchor: { utcMs: number; localMs: number } | null, nowMs: number) {
  return formatClockBody(clockParts(liveUtcMs(anchor, nowMs), 'UTC'));
}

function formatTzClock(anchor: { utcMs: number; localMs: number } | null, nowMs: number, tz?: string) {
  const name = tz?.trim();
  if (!name) return '—';
  try {
    const p = clockParts(liveUtcMs(anchor, nowMs), name);
    let offset = p.timeZoneName || 'UTC';
    if (offset.startsWith('GMT')) offset = offset.replace('GMT', 'UTC');
    if (offset === 'UTC') offset = 'UTC+0';
    return `${formatClockBody(p)} (${offset})`;
  } catch {
    return '—';
  }
}

const ALL_LANGUAGES = uiLanguages.map(code => ({ code, name: LANG_NAME_MAP[code] }));

const SortableLanguageTag: React.FC<{
  lang: (typeof ALL_LANGUAGES)[number];
  index: number;
  isDefault: boolean;
  disabled: boolean;
  onUncheck: () => void;
}> = ({ lang, index, isDefault, disabled, onUncheck }) => {
  const { t } = useTranslation();
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
    id: lang.code, disabled,
  });
  return (
    <span
      ref={setNodeRef}
      onPointerDown={(event) => listeners?.onPointerDown?.(event)}
      title={disabled ? undefined : t('settings.drag_language')}
      style={{
        display: 'inline-flex',
        transform: CSS.Transform.toString(transform),
        transition,
        opacity: isDragging ? 0.5 : 1,
        zIndex: isDragging ? 10 : undefined,
        alignItems: 'center',
        maxWidth: '100%',
      }}
    >
      <button type="button" className="admin-lang-grip" ref={setActivatorNodeRef} {...attributes}
        aria-label={lang.name + " · " + t('settings.drag_language')} disabled={disabled}
        onKeyDown={(event) => listeners?.onKeyDown?.(event)}>
        <HolderOutlined />
      </button>
      <Tag.CheckableTag
        checked={true}
        disabled={disabled}
        onChange={() => onUncheck()}
        style={{
          margin: 0,
          padding: '2px 8px',
          fontSize: 12,
          cursor: disabled ? 'default' : isDragging ? 'grabbing' : 'grab',
          userSelect: 'none',
          border: '1px solid transparent',
          display: 'inline-flex',
          alignItems: 'center',
          gap: 4,
        }}
      >
        <span style={{ opacity: 0.75, fontSize: 11 }}>{index + 1}.</span>
        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
          <RegionFlagSvg code={lang.code} />
          <span>{lang.name} {isDefault && '(' + t('settings.default_label') + ')'}</span>
        </span>
      </Tag.CheckableTag>
    </span>
  );
};

const timezoneOptions = (() => {
  const timezones = Intl.supportedValuesOf ? Intl.supportedValuesOf('timeZone') : [
    'Asia/Shanghai', 'Asia/Tokyo', 'America/New_York', 'Europe/London'
  ];

  const grouped: Record<string, { value: string, label: string }[]> = {};

  timezones.forEach(tz => {
    const parts = tz.split('/');
    if (parts.length >= 2) {
      const group = parts[0];
      const city = parts.slice(1).join('/').replace(/_/g, ' ');

      const date = new Date();
      const str = date.toLocaleString('en-US', { timeZone: tz, timeZoneName: 'shortOffset' });
      const match = str.match(/(GMT|UTC)([+-]\d{1,2}(:\d{2})?)/);
      let offset = '';
      if (match) {
        offset = ` (UTC${match[2]})`;
      } else if (str.includes('GMT') || str.includes('UTC')) {
        offset = ' (UTC+0)';
      }

      if (!grouped[group]) grouped[group] = [];
      grouped[group].push({ value: tz, label: `${tz.replace(/_/g, ' ')}${offset}` });
    }
  });

  return Object.entries(grouped)
    .map(([group, options]) => ({
      label: group,
      options: options.sort((a, b) => a.label.localeCompare(b.label))
    }))
    .sort((a, b) => a.label.localeCompare(b.label));
})();


function ScheduledTimePicker({ hourField, minuteField }: { hourField: string; minuteField: string }) {
  const form = Form.useFormInstance();
  const hour = Form.useWatch(['log_cleanup', hourField], { form, preserve: true }) ?? 0;
  const minute = Form.useWatch(['log_cleanup', minuteField], { form, preserve: true }) ?? 0;
  return (
    <TimePicker
      format="HH:mm"
      allowClear={false}
      style={{ width: 140 }}
      value={dayjs().hour(hour).minute(minute).second(0)}
      onChange={(time) => {
        if (!time) return;
        form.setFieldValue(['log_cleanup', hourField], time.hour());
        form.setFieldValue(['log_cleanup', minuteField], time.minute());
      }}
    />
  );
}

const emailPolicyFields = ['email_domain_whitelist', 'email_domain_blocklist', 'email_alias_block'];
const channelPolicyFields = ['channel_auto_disable', 'channel_disable_threshold'];

const Settings: React.FC = () => {
  const { t, i18n } = useTranslation();
  const locale = resolveContentLang(i18n.resolvedLanguage);
  const canEdit = useAuthStore((state) => isSuperAdminUser(state.user));
  const { settings } = useSettingsStore();
  const [ready, setReady] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const [version, setVersion] = useState(0);
  const adminPath = settings?.site?.admin_path || 'admin';
  const [searchParams] = useSearchParams();
  const navigate = useNavigate();
  const rawTab = searchParams.get('tab') || 'basic';
  const rawSubTab = searchParams.get('subtab') || searchParams.get('sub_tab');

  const tab = ['storage', 'cleanup', 'database'].includes(rawTab) ? 'database' : 'basic';
  const dbSubTab = rawTab === 'storage' || rawTab === 'cleanup'
    ? rawTab : rawSubTab === 'storage' || rawSubTab === 'cleanup' ? rawSubTab : 'db';
  const allowedTabs = ['login', 'registration', 'agreement', 'security', 'relay'];
  if (canEdit) allowedTabs.push('policies');
  const basicSubTab = rawSubTab && allowedTabs.includes(rawSubTab) ? rawSubTab : 'site';
  const activePanel = tab === 'basic' ? basicSubTab : dbSubTab;
  const editable = !['db', 'agreement', 'login', 'policies'].includes(activePanel);
  const [form] = Form.useForm();
  useAdminFormLanguage(form, ready && editable);
  const langDndSensors = useSensors(
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );
  const enableMultilingual = Form.useWatch('enable_multilingual', form);
  const supportedLanguages: string[] = Form.useWatch('supported_languages', { form, preserve: true }) || uiLanguages;
  const defaultLanguage: string = Form.useWatch('default_language', form) || 'zh';
  const logoUrl = Form.useWatch('logo', form);
  const operationTimezone = Form.useWatch('default_timezone', form);
  const adminDisplayTimezone = Form.useWatch('admin_display_timezone', form);
  const [uploadingLogo, setUploadingLogo] = useState(false);

  const [loading, setLoading] = useState(false);
  const utcAnchorRef = useRef<{ utcMs: number; localMs: number } | null>(null);
  const [clockNow, setClockNow] = useState(() => Date.now());
  const [syncDates, setSyncDates] = useState<[dayjs.Dayjs | null, dayjs.Dayjs | null]>([null, null]);
  const [syncingStats, setSyncingStats] = useState(false);
  const [maintaining, setMaintaining] = useState(false);
  const [dbVerifying, setDbVerifying] = useState(false);
  const [dbInfo, setDbInfo] = useState<any>(null);
  const [dbInfoLoading, setDbInfoLoading] = useState(false);
  const [dbInfoError, setDbInfoError] = useState<string | null>(null);
  const [logStats, setLogStats] = useState<any>(null);
  const [logStatsLoading, setLogStatsLoading] = useState(false);
  const [storageMaskedSecrets, setStorageMaskedSecrets] = useState<Record<string, string>>({});

  const extractStorageMasks = (st: any) => {
    const masks: Record<string, string> = {};
    const isMasked = (v: unknown) =>
      typeof v === 'string' && (v.includes('****') || v.includes('••••'));
    if (isMasked(st?.tos_secret_key)) masks.tos_secret_key = st.tos_secret_key;
    if (isMasked(st?.cos_secret_key)) masks.cos_secret_key = st.cos_secret_key;
    return masks;
  };

  const handleManualSync = async () => {
    const [start, end] = syncDates;
    if (!start || !end) {
      message.warning(t('ui_admin.settings_sync_dates'));
      return;
    }
    
    setSyncingStats(true);
    try {
      const startStr = encodeURIComponent(toCalendarDateParam(start));
      const endStr = encodeURIComponent(toCalendarDateParam(end));
      const r = await (request.post(`/settings/usage-stats/sync?start_date=${startStr}&end_date=${endStr}`) as any);
      if (r?.success === true) {
        message.success(t('ui_admin.settings_sync_started'));
        setSyncDates([null, null]);
      } else {
        message.error(r?.message || t('ui_admin.settings_sync_failed'));
      }
    } catch {
      // The request interceptor displays the error.
    } finally {
      setSyncingStats(false);
    }
  };

  const handleTriggerMaintenance = async () => {
    try {
      setMaintaining(true);
      const res = await (request.post('/settings/cron/trigger-maintenance') as any);
      if (res?.success !== true) {
        message.error(res?.message || t('ui_admin.settings_maintenance_unconfirmed'));
        return;
      }
      message.success(t('ui_admin.settings_maintenance_started'));
      void fetchLogStats();
    } catch {
      // The request interceptor displays the error.
    } finally {
      setMaintaining(false);
    }
  };

  const fetchLogStats = async () => {
    setLogStatsLoading(true);
    try {
      const r = await (coreApi.get('/admin/log-stats') as any);
      setLogStats(r);
    } catch {
      setLogStats(null);
    } finally {
      setLogStatsLoading(false);
    }
  };

  const formatBytes = (bytes?: number) => {
    const n = Number(bytes || 0);
    if (n <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    const idx = Math.min(Math.floor(Math.log(n) / Math.log(1024)), units.length - 1);
    const val = n / Math.pow(1024, idx);
    return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(2)} ${units[idx]}`;
  };

  const handleVerifyDatabase = async () => {
    setDbVerifying(true);
    try {
      const r = await (request.post('/settings/database/verify', {}) as any);
      (r?.success || r?.ok)
        ? message.success(t('ui_admin.settings_db_ok'))
        : message.error(r?.message || t('ui_admin.settings_db_failed'));
    } catch { /* 全局拦截器已统一处理 */ }
    finally { setDbVerifying(false); }
  };

  const fetchDbInfo = async () => {
    setDbInfoLoading(true);
    setDbInfoError(null);
    try {
      const r = await (request.get('/settings/database/info') as any);
      setDbInfo(r);
    } catch (e: any) {
      setDbInfo(null);
      setDbInfoError(e?.response?.data?.error?.message || '');
    } finally {
      setDbInfoLoading(false);
    }
  };

  const getTitle = () => {
    switch (tab) {
      case 'database': return t('menu.database_settings');
      default: return t('menu.basic_settings');
    }
  };

  useEffect(() => {
    if (activePanel !== 'site') return;
    const id = window.setInterval(() => setClockNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [activePanel]);

  useEffect(() => {
    if (tab === 'database' && dbSubTab === 'db') {
      void fetchDbInfo();
    }
    if (tab === 'database' && dbSubTab === 'cleanup') {
      void fetchLogStats();
    }
  }, [tab, dbSubTab]);


  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setReady(false);
    setLoadError(false);
    const load = async () => {
      const response = await request.get<unknown, Record<string, any>>('/settings/full', { signal });
      if (signal.aborted) return;
      const { site, registration, storage, log_cleanup, relay, server_time } = response;
      if (!site || !registration || !storage || !log_cleanup || !relay) throw new Error('Incomplete site settings');
      if (server_time) {
        const parsed = Date.parse(`${String(server_time).trim().replace(' ', 'T')}Z`);
        if (!Number.isNaN(parsed)) {
          utcAnchorRef.current = { utcMs: parsed, localMs: Date.now() };
          setClockNow(Date.now());
        }
      }
      const nextMasks = extractStorageMasks(storage);
      setStorageMaskedSecrets(nextMasks);
      form.setFieldsValue({
        ...site,
        show_timezone: site.show_timezone !== false,
        default_timezone: site?.default_timezone || 'Asia/Shanghai',
        admin_display_timezone: site?.admin_display_timezone || site?.default_timezone || 'Asia/Shanghai',
        admin_path: site?.admin_path || 'admin',
        registration: {
          enable_email_registration: registration.enable_email_registration,
          email_verification_enabled: registration.email_verification_enabled,
        },
        relay: {
          model_rate_limit_enabled: relay.model_rate_limit_enabled,
          model_rate_limit_rpm: Number(relay.model_rate_limit_rpm || 0),
          model_rate_limit_tpm: Number(relay.model_rate_limit_tpm || 0),
        },
        storage: {
          ...(storage || {}),
          default_provider: storage?.default_provider ?? 'none',
          tos_secret_key: nextMasks.tos_secret_key ? '' : (storage?.tos_secret_key || ''),
          cos_secret_key: nextMasks.cos_secret_key ? '' : (storage?.cos_secret_key || ''),
        },
        log_cleanup: {
          log_retention_days: log_cleanup?.log_retention_days ?? 30,
          log_row_retention_days: log_cleanup?.log_row_retention_days ?? 90,
          error_log_retention_days: log_cleanup?.error_log_retention_days ?? 0,
          daily_stats_hour: log_cleanup?.daily_stats_hour ?? 1,
          daily_stats_minute: log_cleanup?.daily_stats_minute ?? 0,
          clean_hour: log_cleanup?.clean_hour ?? 2,
          clean_minute: log_cleanup?.clean_minute ?? 30,
          archive_hour: log_cleanup?.archive_hour ?? 3,
          archive_minute: log_cleanup?.archive_minute ?? 30,
          error_clean_hour: log_cleanup?.error_clean_hour ?? 4,
          error_clean_minute: log_cleanup?.error_clean_minute ?? 0,
          storage_clean_hour: log_cleanup?.storage_clean_hour ?? 4,
          storage_clean_minute: log_cleanup?.storage_clean_minute ?? 30,
          maintenance_hour: log_cleanup?.maintenance_hour ?? 3,
          maintenance_minute: log_cleanup?.maintenance_minute ?? 0,
        },
      });
      setReady(true);
    };
    void load().catch(() => {
      if (!signal.aborted) setLoadError(true);
    });
    return () => controller.abort();
  }, [form, tab, version]);

  const handleSave = async () => {
    if (!canEdit || !ready || loading || !editable) return;
    try {
      await form.validateFields();
      const values = form.getFieldsValue(true);
      const payload: Record<string, any> = {};
      if (activePanel === 'site') {
        payload.site = {
          name: values.name.trim(), title: values.title.trim(), logo: values.logo?.trim() || '',
          enable_multilingual: values.enable_multilingual !== false,
          supported_languages: values.enable_multilingual === false
            ? [values.default_language || 'zh']
            : (values.supported_languages || uiLanguages),
          default_language: values.default_language || 'zh',
          enable_theme_toggle: values.enable_theme_toggle !== false,
          default_theme: values.default_theme || 'light',
          default_timezone: values.default_timezone || settings?.site?.default_timezone || 'Asia/Shanghai',
          admin_display_timezone: values.admin_display_timezone || values.default_timezone || settings?.site?.default_timezone || 'Asia/Shanghai',
          show_timezone: values.show_timezone !== false,
          copyright: values.copyright || '',
          support_email: (values.support_email || '').trim(),
          contact_phone: (values.contact_phone || '').trim(),
          contact_address: (values.contact_address || '').trim(),
        };
      } else if (activePanel === 'security') {
        payload.site = { admin_path: values.admin_path };
      } else if (activePanel === 'registration') {
        payload.registration = values.registration;
      } else if (activePanel === 'relay') {
        payload.relay = values.relay;
      } else if (activePanel === 'storage') {
        const nextStorage = { ...values.storage };
        const target = STORAGE_PROVIDERS.find(provider => provider.key === nextStorage.default_provider);
        if (target && !target.isConfigured(nextStorage, storageMaskedSecrets)) {
          message.error(t('ui_shared.storage_missing'));
          return;
        }
        for (const field of ['tos_secret_key', 'cos_secret_key']) {
          if (storageMaskedSecrets[field] && !String(nextStorage[field] || '').trim()) delete nextStorage[field];
        }
        payload.storage = nextStorage;
      } else if (activePanel === 'cleanup') {
        payload.log_cleanup = values.log_cleanup;
      } else {
        return;
      }

      const oldAdminPath = settings?.site?.admin_path || 'admin';
      setLoading(true);
      const updatedSettings = await (request.post('/settings', payload) as any);
      if (!updatedSettings?.site || !updatedSettings[Object.keys(payload)[0]]) {
        message.error(t('ui_admin.settings_unconfirmed'));
        return;
      }
      message.success(t('settings.save_success'));
      void useSettingsStore.getState().fetchSettings(true);
      if (tab === 'database' && dbSubTab === 'storage') {
        const savedStorage = updatedSettings?.storage || {};
        const refreshedMasks = extractStorageMasks(savedStorage);
        setStorageMaskedSecrets(refreshedMasks);
        form.setFieldsValue({
          storage: {
            ...savedStorage,
            default_provider: savedStorage.default_provider ?? 'none',
            tos_secret_key: refreshedMasks.tos_secret_key ? '' : (savedStorage.tos_secret_key || ''),
            cos_secret_key: refreshedMasks.cos_secret_key ? '' : (savedStorage.cos_secret_key || ''),
          },
        });
        const defProvider = String(savedStorage.default_provider || '').trim().toLowerCase();
        const ready = STORAGE_PROVIDERS.some(provider => provider.isConfigured(savedStorage, refreshedMasks));
        if ((!defProvider || defProvider === 'none') && ready) {
          message.warning(t('ui_admin.settings_storage_disabled'));
        }
      }
      if (payload.site?.title) document.title = payload.site.title;

      const newAdminPath = updatedSettings.site.admin_path || 'admin';
      if (oldAdminPath !== newAdminPath && activePanel === 'security') {
        localStorage.setItem('laiai_admin_path', newAdminPath);
        window.location.replace('/' + newAdminPath + '/settings' + window.location.search);
      }
    } catch (error) {
      const invalid = (error as { errorFields?: { name: string[] }[] } | null)?.errorFields?.[0];
      if (invalid) form.scrollToField(invalid.name, { focus: true, block: "center" });
      // The request interceptor displays HTTP errors.
    } finally {
      setLoading(false);
    }
  };

  const siteSettingsContent = (
    <div style={{ maxWidth: 680 }}>
      <Form.Item label={t('settings.site_name')} name="name" rules={[{ required: true, whitespace: true }]}><Input placeholder="laiai" /></Form.Item>
      <Form.Item label={t('ui_admin.settings_logo')} extra={<Text type="secondary">{t('ui_admin.settings_logo_hint')}</Text>}>
        <Space.Compact style={{ width: '100%' }}>
          <Form.Item name="logo" noStyle>
            <Input placeholder="https://example.com/logo.png" />
          </Form.Item>
          <Upload disabled={!canEdit || !ready || loading}
            accept="image/*"
            showUploadList={false}
            beforeUpload={async (file) => {
              if (!file.type.startsWith('image/')) {
                message.error(t('ui_admin.settings_image_only'));
                return Upload.LIST_IGNORE;
              }
              if (file.size > 5 * 1024 * 1024) {
                message.error(t('ui_admin.settings_image_size'));
                return Upload.LIST_IGNORE;
              }
              try {
                setUploadingLogo(true);
                const formData = new FormData();
                formData.append('file', file);
                formData.append('slot', 'logo');
                
                const res = await (request.post('/settings/upload', formData, {
                  skipErrorHandler: true,
                } as any) as Promise<any>);
                
                if (res?.file_url) {
                  form.setFieldsValue({ logo: res.file_url });
                  message.success(t('ui_admin.settings_logo_uploaded'));
                } else {
                  message.error(t('ui_admin.settings_image_url'));
                }
              } catch (err: any) {
                const errMsg =
                  err.response?.data?.error?.message ||
                  (typeof err.response?.data?.error === 'string' ? err.response.data.error : '') ||
                  err.message ||
                  t('ui_admin.settings_image_failed');
                message.error(errMsg);
              } finally {
                setUploadingLogo(false);
              }
              return Upload.LIST_IGNORE;
            }}
          >
            <Button icon={<UploadOutlined />} loading={uploadingLogo}>{t('ui_admin.settings_upload')}</Button>
          </Upload>
        </Space.Compact>
        {logoUrl && (
          <div style={{ marginTop: 6, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Text type="secondary" style={{ fontSize: 12 }}>{t('ui_admin.settings_preview')}</Text>
            <img src={logoUrl} alt={t('ui_admin.settings_logo')} style={{ height: 26, maxWidth: 100, objectFit: 'contain', borderRadius: 4, border: '1px solid var(--ant-color-border)', padding: '2px', background: '#fff' }} />
          </div>
        )}
      </Form.Item>
      <Form.Item label={t('settings.site_title')} name="title" rules={[{ required: true, whitespace: true }]}><Input placeholder="laiai" /></Form.Item>
      <Form.Item label={t('settings.multilingual')} extra={<Text type="secondary">{t('settings.multilingual_hint')}</Text>}>
        <Form.Item name="enable_multilingual" valuePropName="checked" noStyle>
          <Switch />
        </Form.Item>
      </Form.Item>
      {(() => {
        const enabledLangCodes = supportedLanguages.filter(code => uiLanguages.includes(code));
        const enabledLangObjects = enabledLangCodes
          .map(code => ALL_LANGUAGES.find(l => l.code === code)!)
          .filter(Boolean);
        const disabledLangObjects = ALL_LANGUAGES.filter(l => !enabledLangCodes.includes(l.code));
        const orderedAllLanguages = [...enabledLangObjects, ...disabledLangObjects];
        const defaultLangOptions = (enableMultilingual ? enabledLangObjects : orderedAllLanguages)
          .map(l => ({
            label: (
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                <RegionFlagSvg code={l.code} />
                <span>{l.name}</span>
              </span>
            ),
            value: l.code,
          }));

        const handleLangDragEnd = (event: DragEndEvent) => {
          const { active, over } = event;
          if (!canEdit || !over || active.id === over.id) return;
          const oldIndex = enabledLangCodes.indexOf(String(active.id));
          const newIndex = enabledLangCodes.indexOf(String(over.id));
          if (oldIndex < 0 || newIndex < 0) return;
          form.setFieldsValue({ supported_languages: arrayMove(enabledLangCodes, oldIndex, newIndex) });
        };

        return (
          <div style={{ border: '1px solid var(--border-custom, var(--ant-color-border-secondary, rgba(128,128,128,0.2)))', borderRadius: 6, padding: '12px 14px', marginBottom: 14, marginTop: -4 }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, marginBottom: 8 }}>
              <Text strong style={{ fontSize: 13 }}>{t('settings.languages')}</Text>
              {enableMultilingual && (
                <Space size={12} wrap>
                  <Button size="small" type="link" style={{ padding: 0, height: 'auto' }} onClick={() => {
                    const defaultOrdered = ALL_LANGUAGES
                      .map(l => l.code)
                      .filter(code => enabledLangCodes.includes(code));
                    form.setFieldsValue({ supported_languages: defaultOrdered });
                  }}>{t('settings.reset_order')}</Button>
                  <Button size="small" type="link" style={{ padding: 0, height: 'auto' }} onClick={() => {
                    const remaining = ALL_LANGUAGES
                      .map(l => l.code)
                      .filter(code => !enabledLangCodes.includes(code));
                    form.setFieldsValue({ supported_languages: [...enabledLangCodes, ...remaining] });
                  }}>{t('settings.enable_all')}</Button>
                </Space>
              )}
            </div>
            {enableMultilingual && (
              <div style={{ marginBottom: 10 }}>
                <Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 6 }}>
                  {t('settings.sort_languages')}
                </Text>
                <DndContext sensors={langDndSensors} collisionDetection={closestCenter} onDragEnd={handleLangDragEnd}>
                  <SortableContext items={enabledLangCodes} strategy={rectSortingStrategy}>
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
                      {enabledLangObjects.map((lang, idx) => (
                        <SortableLanguageTag
                          key={lang.code}
                          lang={lang}
                          index={idx}
                          isDefault={defaultLanguage === lang.code}
                          disabled={!canEdit || !ready || loading}
                          onUncheck={() => {
                            if (!canEdit) return;
                            let newLangs = enabledLangCodes.filter((l: string) => l !== lang.code);
                            if (newLangs.length === 0) newLangs = ['zh'];
                            if (defaultLanguage === lang.code) {
                              form.setFieldsValue({ default_language: newLangs[0] });
                            }
                            form.setFieldsValue({ supported_languages: newLangs });
                          }}
                        />
                      ))}
                      {disabledLangObjects.map(lang => {
                        return (
                          <Tag.CheckableTag
                            key={lang.code}
                            checked={false}
                            disabled={!canEdit || !ready || loading}
                            onChange={(checked) => {
                              if (!canEdit || !checked) return;
                              form.setFieldsValue({ supported_languages: [...enabledLangCodes, lang.code] });
                            }}
                            style={{
                              margin: 0,
                              padding: '2px 8px',
                              fontSize: 12,
                              cursor: 'pointer',
                              border: '1px dashed var(--border-custom, rgba(128,128,128,0.3))',
                              display: 'inline-flex',
                              alignItems: 'center',
                              gap: 5,
                            }}
                          >
                            <RegionFlagSvg code={lang.code} />
                            <span>{lang.name}</span>
                          </Tag.CheckableTag>
                        );
                      })}
                    </div>
                  </SortableContext>
                </DndContext>
              </div>
            )}
            <Form.Item label={t('settings.default_language')} name="default_language" style={{ marginBottom: 0 }}>
              <Select
                style={{ width: 220, maxWidth: '100%' }}
                options={defaultLangOptions}
                onChange={(code: string) => {
                  if (!enableMultilingual) {
                    form.setFieldsValue({ supported_languages: [code] });
                  }
                }}
              />
            </Form.Item>
          </div>
        );
      })()}
      <Text type="secondary" style={{ display: 'block', marginBottom: 16, fontSize: 12, lineHeight: 1.6 }}>
        {t('ui_admin.settings_clocks', { v0: formatUtcClock(utcAnchorRef.current, clockNow) })}
      </Text>
      <Form.Item
        label={
          <span>
            {t('ui_admin.settings_site_zone')}
            <Text type="secondary" style={{ fontWeight: 400, marginLeft: 8, fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" }}>
              {formatTzClock(utcAnchorRef.current, clockNow, operationTimezone)}
            </Text>
          </span>
        }
        name="default_timezone"
        extra={
          <Text type="secondary">
            {t('ui_admin.settings_site_zone_hint')}
          </Text>
        }
      >
        <Select
          style={{ width: 320, maxWidth: '100%' }}
          showSearch
          placeholder={t('ui_admin.settings_select_site_zone')}
          options={timezoneOptions}
          filterOption={(input, option: any) =>
            (option?.label as string ?? '').toLowerCase().includes(input.toLowerCase()) ||
            (option?.value as string ?? '').toLowerCase().includes(input.toLowerCase())
          }
        />
      </Form.Item>
      <Form.Item
        label={
          <span>
            {t('ui_admin.settings_admin_zone')}
            <Text type="secondary" style={{ fontWeight: 400, marginLeft: 8, fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" }}>
              {formatTzClock(utcAnchorRef.current, clockNow, adminDisplayTimezone)}
            </Text>
          </span>
        }
        name="admin_display_timezone"
        extra={
          <Text type="secondary">
            {t('ui_admin.settings_admin_zone_hint')}
          </Text>
        }
      >
        <Select
          style={{ width: 320, maxWidth: '100%' }}
          showSearch
          placeholder={t('ui_admin.settings_select_admin_zone')}
          options={timezoneOptions}
          filterOption={(input, option: any) =>
            (option?.label as string ?? '').toLowerCase().includes(input.toLowerCase()) ||
            (option?.value as string ?? '').toLowerCase().includes(input.toLowerCase())
          }
        />
      </Form.Item>
      <Form.Item
        label={t('ui_admin.settings_show_offset')}
        extra={<Text type="secondary">{t('ui_admin.settings_offset_hint')}</Text>}
      >
        <Form.Item name="show_timezone" valuePropName="checked" noStyle>
          <Switch />
        </Form.Item>
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_allow_theme')} extra={<Text type="secondary">{t('ui_admin.settings_theme_hint')}</Text>}>
        <Form.Item name="enable_theme_toggle" valuePropName="checked" noStyle>
          <Switch />
        </Form.Item>
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_theme')} name="default_theme">
        <Radio.Group buttonStyle="solid">
          <Radio.Button value="dark">{t('ui_admin.settings_dark')}</Radio.Button>
          <Radio.Button value="light">{t('ui_admin.settings_light')}</Radio.Button>
        </Radio.Group>
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_copyright')} name="copyright" extra={<Text type="secondary">{t('ui_admin.settings_copyright_hint')}</Text>}>
        <Input placeholder={`© ${new Date().getFullYear()} laiai`} />
      </Form.Item>
      <Form.Item label={t('profile.kyc_personal_email_label')} name="support_email" rules={[{ type: 'email' }]} extra={<Text type="secondary">{t('ui_admin.settings_email_hint')}</Text>}>
        <Input placeholder="support@example.com" />
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_phone')} name="contact_phone" extra={<Text type="secondary">{t('ui_admin.settings_optional_contact')}</Text>}>
        <Input placeholder="+86 400-xxx-xxxx" />
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_address')} name="contact_address" extra={<Text type="secondary">{t('ui_admin.settings_optional_contact')}</Text>}>
        <Input placeholder={t('ui_admin.settings_address_hint')} />
      </Form.Item>
    </div>
  );

  const securitySettingsContent = (
    <div style={{ maxWidth: 680 }}>
      <Form.Item
        label={t('ui_admin.settings_admin_path')}
        name="admin_path"
        rules={[
          { required: true, message: t('ui_admin.settings_admin_path_required') },
          { pattern: /^[a-zA-Z0-9_\-]+$/, message: t('ui_admin.settings_admin_path_chars') },
          {
            validator: (_, value) => {
              const reserved = new Set([
                'app', 'console', 'ark-video-monitor', 'api', 'v1', 'v2', 'mcp', 'tasks', 'ent', 'portal', 'portal-pro', 'home', 'home-pro',
                'devdocs', 'blog', 'zh', 'en', 'ja', 'ko', 'vi', 'assets', 'assets-intl',
                'login', 'register', 'forgot-password', 'legal', 'offers', 'credits', 'orders',
                'promo', 'docs', 'models', 'playground', 'playground-2026', 'dashboard',
                'apikeys', 'tokens', 'logs', 'task-logs', 'wallet', 'profile', 'tickets',
                'affiliate', 'invoices', 'advanced-marketing', 'users', 'admins', 'channels',
                'redemptions', 'user-levels', 'admin-groups', 'finance', 'settings',
                'payment-settings', 'message-notification', 'oauth-settings', 'marketing',
                'about', 'plugins', 'oauth', 'contact', 'partners', 'team', 'es', 'th', 'pt', 'zh-tw',
              ]);
              if (value && reserved.has(String(value).trim().toLowerCase())) {
                return Promise.reject(new Error(t('ui_admin.settings_admin_path_reserved')));
              }
              return Promise.resolve();
            },
          }
        ]}
        extra={<Text type="secondary">{t('ui_admin.settings_admin_path_hint')}</Text>}
      >
        <Input placeholder="admin" />
      </Form.Item>
    </div>
  );

  const registrationSettingsContent = (
    <div style={{ maxWidth: 680 }}>
      <Form.Item label={t('settings.enable_email_reg')} name={['registration', 'enable_email_registration']} valuePropName="checked">
        <Switch />
      </Form.Item>
      <Form.Item label={t('ui_admin.settings_verify_email')}
        name={['registration', 'email_verification_enabled']} valuePropName="checked"
        extra={t('ui_admin.settings_verify_hint')}>
        <Switch />
      </Form.Item>
    </div>
  );

  const relaySettingsContent = (
    <div style={{ maxWidth: 680 }}>
      <Form.Item label={t('ui_admin.settings_rate_limit')}
        name={['relay', 'model_rate_limit_enabled']} valuePropName="checked">
        <Switch />
      </Form.Item>
      {['rpm', 'tpm'].map((key) => (
        <Form.Item key={key} name={['relay', 'model_rate_limit_' + key]}
          label={key === 'rpm' ? t('ui_admin.settings_rpm') : t('ui_admin.settings_tpm')}
          extra={t('ui_admin.settings_unlimited')} rules={[{ required: true, type: 'integer', min: 0 }]}>
          <InputNumber min={0} precision={0} style={{ width: 200, maxWidth: '100%' }} />
        </Form.Item>
      ))}
    </div>
  );

  const dataCleanupContent = (
    <div style={{ maxWidth: 760 }}>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 14 }}
        title={t('ui_admin.settings_retention_help')}
      />

      <div style={{ marginBottom: 16 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 8, alignItems: 'center', marginBottom: 8 }}>
          <Text strong style={{ fontSize: 13 }}>{t('ui_admin.settings_log_summary')}</Text>
          <Button disabled={false} size="small" loading={logStatsLoading} onClick={() => void fetchLogStats()}>
            {t('ui_admin.settings_refresh_stats')}
          </Button>
        </div>
        <Spin spinning={logStatsLoading && !logStats}>
          <Row gutter={[12, 12]}>
            {[
              { key: 'logs', title: t('ui_admin.settings_live_logs'), item: logStats?.logs },
              { key: 'logs_archive', title: t('ui_admin.settings_archive_logs'), item: logStats?.logs_archive },
              { key: 'usage_daily_stats', title: t('ui_admin.settings_daily_stats'), item: logStats?.usage_daily_stats },
              { key: 'invocation_contents', title: t('ui_admin.settings_old_contents'), item: logStats?.invocation_contents },
            ].map((card) => (
              <Col key={card.key} xs={24} sm={12} md={6}>
                <Card size="small" style={{ borderRadius: 8 }} styles={{ body: { padding: '10px 12px' } }}>
                  <Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                    {card.title}
                  </Text>
                  <div style={{ fontSize: 18, fontWeight: 600, fontFamily: 'ui-monospace, monospace', marginTop: 2 }}>
                    {card.item ? Number(card.item.total || 0).toLocaleString(locale) : '—'}
                  </div>
                  <Text type="secondary" style={{ fontSize: 11 }}>
                    {t('ui_admin.settings_size')} {card.item ? formatBytes(card.item.size_bytes) : '—'}
                  </Text>
                </Card>
              </Col>
            ))}
          </Row>
        </Spin>
      </div>

      <div style={{ marginBottom: 12 }}>
        <Text strong style={{ fontSize: 13, display: 'block', marginBottom: 4 }}>{t('ui_admin.settings_retention')}</Text>
        <Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 8 }}>
          {t('ui_admin.settings_retention_hint')}
        </Text>
      </div>

      <Row gutter={16}>
        <Col xs={24} sm={8}>
          <Form.Item
            label={t('ui_admin.settings_detail_days')}
            name={['log_cleanup', 'log_retention_days']}
            rules={[{ required: true, type: 'integer', min: 0, max: 3650 }]}
            extra={<Text type="secondary">{t('ui_admin.settings_detail_default')}</Text>}
          >
            <InputNumber min={0} max={3650} precision={0} style={{ width: '100%' }} addonAfter={t('common.days')} placeholder="30" />
          </Form.Item>
        </Col>
        <Col xs={24} sm={8}>
          <Form.Item
            label={t('ui_admin.settings_archive_days')}
            name={['log_cleanup', 'log_row_retention_days']}
            rules={[{ required: true, type: 'integer', min: 0, max: 3650 }]}
            extra={<Text type="secondary">{t('ui_admin.settings_archive_default')}</Text>}
          >
            <InputNumber min={0} max={3650} precision={0} style={{ width: '100%' }} addonAfter={t('common.days')} placeholder="90" />
          </Form.Item>
        </Col>
        <Col xs={24} sm={8}>
          <Form.Item
            label={t('ui_admin.settings_error_days')}
            name={['log_cleanup', 'error_log_retention_days']}
            rules={[{ required: true, type: 'integer', min: 0, max: 3650 }]}
            extra={<Text type="secondary">{t('ui_admin.settings_error_default')}</Text>}
          >
            <InputNumber min={0} max={3650} precision={0} style={{ width: '100%' }} addonAfter={t('common.days')} placeholder="0" />
          </Form.Item>
        </Col>
      </Row>

      <Divider style={{ margin: '14px 0 16px' }} />

      <div style={{ marginBottom: 16 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: 8, marginBottom: 12 }}>
          <div>
            <Text strong style={{ fontSize: 13, display: 'block', marginBottom: 2 }}>{t('ui_admin.settings_scheduling')}</Text>
            <Text type="secondary" style={{ fontSize: 12 }}>
              {t('ui_admin.settings_schedule_hint')}
            </Text>
          </div>
          <Popconfirm
            title={t('ui_admin.settings_run_confirm')}
            description={t('ui_admin.settings_run_details')}
            onConfirm={handleTriggerMaintenance}
            okText={t('ui_admin.settings_run')}
            cancelText={t('common.cancel')}
          >
            <Button disabled={false} size="small" loading={maintaining}>
              {t('ui_admin.settings_run_now')}
            </Button>
          </Popconfirm>
        </div>

        <Row gutter={[16, 16]}>
          <Col xs={24} sm={12}>
            <Form.Item
              label={t('ui_admin.settings_daily_time')}
              extra={<Text type="secondary">{t('ui_admin.settings_daily_hint')}</Text>}
            >
              <ScheduledTimePicker hourField="daily_stats_hour" minuteField="daily_stats_minute" />
            </Form.Item>
          </Col>
          <Col xs={24} sm={12}>
            <Form.Item
              label={t('ui_admin.settings_detail_time')}
              extra={<Text type="secondary">{t('ui_admin.settings_detail_hint')}</Text>}
            >
              <ScheduledTimePicker hourField="clean_hour" minuteField="clean_minute" />
            </Form.Item>
          </Col>
          <Col xs={24} sm={12}>
            <Form.Item
              label={t('ui_admin.settings_archive_time')}
              extra={<Text type="secondary">{t('ui_admin.settings_archive_hint')}</Text>}
            >
              <ScheduledTimePicker hourField="archive_hour" minuteField="archive_minute" />
            </Form.Item>
          </Col>
          <Col xs={24} sm={12}>
            <Form.Item
              label={t('ui_admin.settings_error_time')}
              extra={<Text type="secondary">{t('ui_admin.settings_error_hint')}</Text>}
            >
              <ScheduledTimePicker hourField="error_clean_hour" minuteField="error_clean_minute" />
            </Form.Item>
          </Col>
          <Col xs={24} sm={12}>
            <Form.Item
              label={t('ui_admin.settings_temp_time')}
              extra={<Text type="secondary">{t('ui_admin.settings_temp_hint')}</Text>}
            >
              <ScheduledTimePicker hourField="storage_clean_hour" minuteField="storage_clean_minute" />
            </Form.Item>
          </Col>
        </Row>
      </div>

      <Divider style={{ margin: '14px 0 16px' }} />

      <div style={{ marginBottom: 16 }}>
        <Text strong style={{ fontSize: 13, display: 'block', marginBottom: 4 }}>{t('ui_admin.settings_backfill')}</Text>
        <Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 8 }}>
          {t('ui_admin.settings_backfill_hint')}
        </Text>
        <Space wrap>
          <DatePicker.RangePicker disabled={false}
            style={{ width: 260, maxWidth: '100%' }}
            value={syncDates}
            onChange={(val) => setSyncDates(val ? [val[0], val[1]] : [null, null])}
            disabledDate={(current) => current && current > dayjs().endOf('day')}
            placeholder={[t('logs.start_date'), t('logs.end_date')]}
          />
          <Button 
            type="primary" 
            onClick={handleManualSync} 
            loading={syncingStats}
            disabled={!syncDates[0] || !syncDates[1]}
          >
            {t('ui_admin.settings_backfill_start')}
          </Button>
        </Space>
      </div>
    </div>
  );

  const storageSettingsContent = canEdit
    ? <StorageConfigPanel form={form} namePrefix={['storage']} maskedSecrets={storageMaskedSecrets} />
    : <Descriptions bordered column={1} items={[
        { key: 'provider', label: t('storage_default_label'), children: ready ? (form.getFieldValue(['storage', 'default_provider']) || '—') : '—' },
      ]} />;

  const dbSettingsContent = (
    <Space vertical size={16} style={{ width: '100%', maxWidth: 640 }}>
      {dbInfoError !== null && <Alert type="warning" showIcon title={dbInfoError || t('ui_admin.settings_db_unavailable')} />}
      <Spin spinning={dbInfoLoading && !dbInfo}>
        <Descriptions bordered size="small" column={1} items={[
          { key: 'driver', label: t('ui_admin.settings_db_driver'), children: dbInfo?.driver || '—' },
        ]} />
      </Spin>
      <Space wrap>
        <Button onClick={handleVerifyDatabase} loading={dbVerifying}>{t('ui_admin.settings_test_db')}</Button>
        <Button onClick={() => void fetchDbInfo()} loading={dbInfoLoading}>{t('common.refresh')}</Button>
      </Space>
    </Space>
  );

  const panels = tab === 'database'
    ? [
        { key: 'db', label: t('ui_admin.settings_db'), content: dbSettingsContent },
        { key: 'storage', label: t('ui_admin.settings_storage'), content: storageSettingsContent },
        { key: 'cleanup', label: t('ui_admin.settings_maintenance'), content: dataCleanupContent },
      ]
    : [
        { key: 'site', label: t('ui_admin.settings_site'), content: siteSettingsContent },
        { key: 'login', label: t('settings.login_title'), content: (
          <Space vertical>
            <Text>{t('ui_admin.settings_sign_in_hint')}</Text>
            {canEdit && <Button onClick={() => navigate('/' + adminPath + '/oauth-settings')}>{t('menu.oauth_settings')}</Button>}
          </Space>
        ) },
        { key: 'registration', label: t('menu.registration_settings'), content: registrationSettingsContent },
        ...(canEdit ? [{ key: 'policies', label: t('ui_admin.settings_verification'), content: null }] : []),
        { key: 'agreement', label: t('ui_admin.settings_legal'), content: (
          <Space vertical>
            <Text type="secondary">{t('ui_admin.settings_legal_hint')}</Text>
            {['terms', 'privacy'].map((name) => (
              <Space key={name} wrap>
                <Typography.Link href={'/legal/' + name + '.html'} target="_blank" rel="noreferrer">{name === 'terms' ? t('common.terms_of_service') : t('common.privacy_policy')} · {LANG_NAME_MAP.zh}</Typography.Link>
                <Typography.Link href={'/legal/' + name + '_en.html'} target="_blank" rel="noreferrer">{name === 'terms' ? t('common.terms_of_service') : t('common.privacy_policy')} · {LANG_NAME_MAP.en}</Typography.Link>
              </Space>
            ))}
          </Space>
        ) },
        { key: 'security', label: t('ui_admin.settings_entry'), content: securitySettingsContent },
        { key: 'relay', label: t('ui_admin.settings_models'), content: relaySettingsContent },
      ];

  const selectPanel = (key: string) => navigate('/' + adminPath + '/settings?tab=' + tab + '&subtab=' + key, { replace: true });
  const booleanOptions = [{ value: 'true', label: t('common.enabled') }, { value: 'false', label: t('common.disabled') }];

  return (
    <Card className="admin-localized admin-settings" bordered={false} title={getTitle()} style={{ borderRadius: 12 }}>
      <style>{`
        .settings-compact-form .ant-form-item {
          margin-bottom: 12px;
        }
        .settings-compact-form .ant-form-item-label {
          padding-bottom: 2px;
        }
        .settings-compact-form .ant-form-item-label > label {
          font-size: 13px;
          font-weight: 500;
        }
        .settings-compact-form .ant-form-item-extra {
          font-size: 12px;
          margin-top: 2px;
          line-height: 1.4;
        }
        .settings-compact-form .ant-card-body {
          padding: 16px 20px;
        }
        .settings-compact-form .ant-tabs-nav {
          margin-bottom: 14px;
        }
      `}</style>
      <AdminSectionTabs label={getTitle()} activeKey={activePanel}
        items={panels.map(({ key, label }) => ({ key, label }))} onChange={selectPanel} />
      {editable && !canEdit && <Alert style={{ marginBottom: 16 }} type="info" showIcon
        title={t('ui_admin.settings_read_only')} />}
      {loadError && editable && <Alert type="error" showIcon title={t('ui_admin.settings_load_failed')}
        action={<Button onClick={() => setVersion((v) => v + 1)}>{t('common.refresh')}</Button>} />}
      <Spin spinning={!ready && !loadError && editable}>
        <Form className="settings-compact-form" form={form} layout="vertical" autoComplete="off"
          disabled={editable && (!canEdit || !ready || loading)}>
          {panels.find((panel) => panel.key === activePanel)?.content}
          {editable && canEdit && (
            <Form.Item style={{ marginTop: 16 }}>
              <Button type="primary" onClick={handleSave} loading={loading}>{t('common.save')}</Button>
            </Form.Item>
          )}
        </Form>
      </Spin>
      {activePanel === 'policies' && canEdit && <PolicySettingsPanel />}
      {activePanel === 'registration' && canEdit && (
        <>
          <Button type="link" style={{ paddingInline: 0 }} onClick={() => navigate('/' + adminPath + '/message-notification')}>{t('settings.smtp_title')}</Button>
          <Divider>{t('ui_admin.settings_email_rules')}</Divider>
          <RuntimeSettingsForm fields={emailPolicyFields}>
            {() => (
              <>
                {['email_domain_whitelist', 'email_domain_blocklist'].map((name, index) => (
                  <Form.Item key={name} name={name}
                    label={index === 0 ? t('ui_admin.settings_allowed_domains') : t('ui_admin.settings_denied_domains')}
                    extra={t('ui_admin.settings_domains_hint')}
                    rules={[{ pattern: /^\s*[-\w]+(?:\.[-\w]+)+(?:\s*,\s*[-\w]+(?:\.[-\w]+)+)*\s*$/, message: t('ui_admin.settings_domains_error') }]}>
                    <Input placeholder="example.org,example.com" />
                  </Form.Item>
                ))}
                <Form.Item name="email_alias_block" label={t('ui_admin.settings_reject_alias')}>
                  <Radio.Group options={booleanOptions} />
                </Form.Item>
              </>
            )}
          </RuntimeSettingsForm>
        </>
      )}
      {activePanel === 'relay' && canEdit && (
        <>
          <Divider>{t('ui_admin.settings_auto_disable')}</Divider>
          <RuntimeSettingsForm fields={channelPolicyFields}>
            {() => (
              <>
                <Form.Item name="channel_auto_disable" label={t('ui_admin.settings_disable_hint')}>
                  <Radio.Group options={booleanOptions} />
                </Form.Item>
                <Form.Item name="channel_disable_threshold" label={t('ui_admin.settings_consecutive')}
                  rules={[{ required: true, pattern: /^[1-9]\d*$/ }]}>
                  <Input inputMode="numeric" />
                </Form.Item>
              </>
            )}
          </RuntimeSettingsForm>
        </>
      )}
    </Card>
  );
};

export default Settings;
