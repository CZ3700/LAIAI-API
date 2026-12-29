import { useEffect, useRef, useState } from 'react';
import type React from 'react';
import { AutoComplete, Button, Form, Input, Radio, Select, type FormInstance } from 'antd';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { QueryGuard } from '../../utils/queryGuard';
import { getStorageProvider, STORAGE_PROVIDERS, storageCity, storagePayload, tosOptionIdFromSaved } from './providers';
import type { ListedStorageBucket, StorageProviderMeta, TestConnectionResult } from './types';
import './storage.css';

export interface StorageConfigPanelProps {
  form: FormInstance;
  namePrefix?: (string | number)[];
  standalone?: boolean;
  pluginName?: string;
  onSaveStandalone?: () => Promise<void>;
  savingStandalone?: boolean;
  maskedSecrets?: Record<string, string>;
  extraBottomContent?: React.ReactNode;
  /** 站点存储已配置时传入，插件页展示「跟随站点设置」卡片（只读） */
  globalSnapshot?: {
    provider: string;
    bucket: string;
    endpoint?: string;
    pathPrefix?: string;
    region?: string;
  };
  siteSettingsHref?: string;
}

const emptyMasks: Record<string, string> = {};
const defaultPrefix = ['storage'];
const endpointUrl = (value: string) => /^https?:\/\//i.test(value) ? value : 'https://' + value;

export function StorageConfigPanel({
  form, namePrefix = defaultPrefix, standalone, onSaveStandalone, savingStandalone,
  pluginName, maskedSecrets = emptyMasks, extraBottomContent, globalSnapshot, siteSettingsHref,
}: StorageConfigPanelProps) {
  const { t } = useTranslation();
  const watched = Form.useWatch(namePrefix, { form, preserve: true });
  const values: Record<string, string> = watched ?? (namePrefix.length ? form.getFieldValue(namePrefix) : form.getFieldsValue(true)) ?? {};
  const name = (key: string) => t(key === 'tos' ? 'ui_shared.storage_tos' : 'ui_shared.storage_cos');
  const choices = [
    ...(globalSnapshot ? [{ value: 'global', label: t('storage_follow_site') }] : []),
    ...STORAGE_PROVIDERS.map(p => ({ value: p.key, label: name(p.key) })),
  ];
  const [chosen, setChosen] = useState<string>();
  const selected = choices.find(o => o.value === (chosen || values.default_provider))?.value || 'tos';
  const provider = getStorageProvider(selected);
  const panel = (
    <div className="storage-panel">
      <Form.Item name={[...namePrefix, 'default_provider']} label={t('storage_default_label')}>
        <Select options={[{ value: 'none', label: t('storage_default_none') }, ...choices]}
          onChange={value => { if (value !== 'none') setChosen(value); }} />
      </Form.Item>
      <div className="storage-providers" role="group" aria-label={t('storage_providers_title')}>
        {choices.map(option => {
          const ready = option.value === 'global' || getStorageProvider(option.value).isConfigured(values, maskedSecrets);
          return (
            <button key={option.value} type="button" aria-pressed={selected === option.value}
              onClick={() => setChosen(option.value)}>
              <strong>{option.label}</strong>
              <span>
                {t(ready ? 'storage_configured' : 'storage_unconfigured')}
                {values.default_provider === option.value && <> · {t('storage_badge_default')}</>}
              </span>
            </button>
          );
        })}
      </div>
      {selected === 'global' && globalSnapshot ? (
        <section>
          <h3>{name(globalSnapshot.provider)}</h3>
          <p>{t('storage_current_bucket', { bucket: globalSnapshot.bucket })}</p>
          <code>{globalSnapshot.region} {globalSnapshot.endpoint}</code>
          <p>{globalSnapshot.pathPrefix}</p>
          {siteSettingsHref && <a href={siteSettingsHref}>{t('storage_site_settings_link')}</a>}
        </section>
      ) : (
        <ProviderEditor key={selected} form={form} provider={provider} values={values}
          prefix={namePrefix} masks={maskedSecrets} pluginName={pluginName} />
      )}
      {extraBottomContent}
      {standalone && onSaveStandalone && (
        <Button type="primary" onClick={onSaveStandalone} loading={savingStandalone}>{t('storage_save_btn')}</Button>
      )}
    </div>
  );
  return standalone ? <Form form={form} layout="vertical" requiredMark={false}>{panel}</Form> : panel;
}

type StoreProps = {
  form: FormInstance;
  provider: StorageProviderMeta;
  values: Record<string, string>;
  prefix: (string | number)[];
  masks: Record<string, string>;
  pluginName?: string;
};

function ProviderEditor({ form, provider, values, prefix, masks, pluginName }: StoreProps) {
  const { t } = useTranslation();
  const keys = provider.fieldKeys;
  const path = (key: string) => [...prefix, key];
  const current = storagePayload(provider, values);
  const secret = masks[keys.keySecret];
  const region = current[keys.region] || '';
  const endpoint = current[keys.endpoint] || '';
  const [network, setNetwork] = useState<'external' | 'internal'>(() => provider.detectNetworkType(endpoint));
  const [buckets, setBuckets] = useState<ListedStorageBucket[]>([]);
  const [bucketMessage, setBucketMessage] = useState('');
  const [test, setTest] = useState<'pass' | 'fail' | 'incomplete'>();
  const [loading, setLoading] = useState<'buckets' | 'test'>();
  const query = useRef(new QueryGuard());

  // Results describe the credentials and target that were actually checked.
  // Switching provider unmounts this editor, while leaving both drafts in Form.
  useEffect(() => {
    const guard = query.current;
    setLoading(undefined);
    setTest(undefined);
    return () => guard.dispose();
  }, [values[keys.keyId], values[keys.keySecret], secret, region, endpoint,
    values[keys.bucket], values[keys.pathPrefix], values[keys.customDomain]]);
  useEffect(() => {
    setBucketMessage('');
    setBuckets([]);
  }, [values[keys.keyId], values[keys.keySecret], secret]);
  useEffect(() => {
    if (endpoint) setNetwork(provider.detectNetworkType(endpoint));
  }, [endpoint, provider]);

  const requestURL = (action: 'test' | 'buckets') => pluginName
    ? `/plugins/${pluginName}/${action === 'test' ? 'test-connection' : 'list-buckets'}`
    : `/settings/storage/${action}`;

  const listBuckets = async () => {
    setBuckets([]);
    if (!current[keys.keyId] || !(current[keys.keySecret] || secret)) {
      setBucketMessage('storage_fill_keys_first');
      return;
    }
    const signal = query.current.begin();
    setLoading('buckets');
    setBucketMessage('');
    const input = {
      provider: provider.key,
      [keys.keyId]: current[keys.keyId],
      [keys.keySecret]: current[keys.keySecret],
      [keys.endpoint]: endpoint,
    };
    try {
      const result = await request.post<unknown, { success: boolean; buckets?: ListedStorageBucket[] }>(
        requestURL('buckets'), input, { signal, handleErrorInline: true },
      );
      if (signal.aborted) return;
      if (!result.success || !Array.isArray(result.buckets)) setBucketMessage('storage_list_buckets_failed');
      else if (!result.buckets.length) setBucketMessage('storage_no_buckets');
      else setBuckets(result.buckets);
    } catch {
      if (!signal.aborted) setBucketMessage('storage_list_buckets_failed');
    } finally {
      if (!signal.aborted) setLoading(undefined);
    }
  };

  const testConnection = async () => {
    if (!provider.isConfigured(values, masks)) return setTest('incomplete');
    const signal = query.current.begin();
    setLoading('test');
    setTest(undefined);
    try {
      const result = await request.post<unknown, TestConnectionResult>(
        requestURL('test'), current, { signal, handleErrorInline: true },
      );
      if (!signal.aborted) setTest(result.success ? 'pass' : 'fail');
    } catch {
      if (!signal.aborted) setTest('fail');
    } finally {
      if (!signal.aborted) setLoading(undefined);
    }
  };

  const applyBucket = (item: ListedStorageBucket) => {
    form.setFieldValue(path(keys.bucket), item.name);
    form.setFieldValue(path(keys.region), item.location);
    const host = network === 'internal' ? item.intranet_endpoint : item.extranet_endpoint;
    const next = host ? endpointUrl(host) : provider.resolveEndpoint(item.location, network, endpoint);
    form.setFieldValue(path(keys.endpoint), next);
  };
  const groups = provider.regionGroups.map((group, index) => ({
    label: provider.key === 'tos' ? (index ? 'BytePlus' : 'Volcengine') : t(index ? 'ui_shared.region_other' : 'ui_shared.region_mainland'),
    options: group.regions.map(item => ({
      value: item.id ?? item.region,
      label: `${t('ui_shared.city_' + storageCity(item.region))} · ${item.region}`,
    })),
  }));
  const applyNetwork = (next: 'external' | 'internal') => {
    setNetwork(next);
    const bucket = buckets.find(item => item.name === current[keys.bucket] && item.location === region);
    const host = next === 'internal' ? bucket?.intranet_endpoint : bucket?.extranet_endpoint;
    const option = provider.key === 'tos' ? tosOptionIdFromSaved(region, endpoint) : region;
    const url = host ? endpointUrl(host) : provider.resolveEndpoint(option || '', next, endpoint);
    if (url) form.setFieldValue(path(keys.endpoint), url);
  };
  const directory = (current[keys.pathPrefix] || '').replace(/^\/+|\/+$/g, '');
  const directoryPath = (folder: string) => directory ? directory + '/' + folder : folder;

  return (
    <>
      <section>
        <div className="storage-heading">
          <h3>{t('storage_credentials_title')}</h3>
          {provider.docUrl && <a target="_blank" rel="noreferrer" href={provider.docUrl}>
            {provider.shortName} {t('storage_console_link')}
          </a>}
        </div>
        <div className="storage-pair">
          <Form.Item name={path(keys.keyId)} label={keys.keyIdLabel}>
            <Input autoComplete="off" autoCapitalize="off" spellCheck={false} />
          </Form.Item>
          <Form.Item name={path(keys.keySecret)} label={keys.keySecretLabel}
            extra={secret ? t('storage_current_masked_secret', { masked: secret }) : undefined}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        </div>
      </section>
      <section>
        <div className="storage-heading">
          <h3>{t('storage_bucket_region_title')}</h3>
          <Button loading={loading === 'buckets'} disabled={loading === 'test'} onClick={listBuckets}>
            {t('storage_fetch_buckets_btn')}
          </Button>
        </div>
        {bucketMessage && <p role="status" className="storage-warning">
          {t(bucketMessage, { idLabel: keys.keyIdLabel, secretLabel: keys.keySecretLabel })}
        </p>}
        {buckets.length > 0 && (
          <div className="storage-buckets" role="group" aria-label={t('storage_bucket_title')}>
            {buckets.map(b => (
              <button key={b.name} type="button" aria-pressed={b.name === current[keys.bucket]} onClick={() => applyBucket(b)}>
                <b>{b.name}</b><span>{b.location}</span>
              </button>
            ))}
          </div>
        )}
        <div className="storage-pair">
          <Form.Item name={path(keys.bucket)} label={t('storage_bucket_title')}>
            <Input autoComplete="off" spellCheck={false} autoCapitalize="off" />
          </Form.Item>
          <Form.Item name={path(keys.region)} label={t('storage_region_label')}>
            <AutoComplete options={groups} popupMatchSelectWidth={false} allowClear
              showSearch={{ filterOption: (input, option) => String(option?.label ?? '').toLowerCase().includes(input.toLowerCase()) }}
              onSelect={choice => {
                const option = provider.allRegions.find(item => (item.id ?? item.region) === choice);
                if (!option) return;
                form.setFieldValue(path(keys.region), option.region);
                form.setFieldValue(path(keys.endpoint), provider.resolveEndpoint(choice, network));
              }} />
          </Form.Item>
        </div>
        <div className="storage-pair">
          <Form.Item label={t('storage_network_type')}
            extra={network === 'internal' ? t(provider.key === 'tos' ? 'storage_internal_net_hint_tos' : 'storage_internal_net_hint_cos') : undefined}>
            <Radio.Group value={network} onChange={event => applyNetwork(event.target.value)}>
              <Radio value="external">{t('storage_net_external')}</Radio>
              <Radio value="internal">{t('storage_net_internal')}</Radio>
            </Radio.Group>
          </Form.Item>
          <Form.Item name={path(keys.endpoint)} label={t('storage_endpoint_label')}>
            <Input type="url" autoCapitalize="off" spellCheck={false} />
          </Form.Item>
        </div>
      </section>
      <section>
        <h3>{t('storage_domain_path_title')}</h3>
        <div className="storage-pair">
          <Form.Item name={path(keys.pathPrefix)} label={t('storage_path_prefix_label')}>
            <Input placeholder={t('storage_path_prefix_ph')} />
          </Form.Item>
          <Form.Item name={path(keys.customDomain)} label={t('storage_custom_domain_label')}>
            <Input autoCapitalize="off" spellCheck={false} placeholder={t('storage_custom_domain_ph')} />
          </Form.Item>
        </div>
        <div className="storage-check">
          <Button onClick={testConnection} loading={loading === 'test'} disabled={loading === 'buckets'}>
            {t('storage_test_btn')}
          </Button>
          {test && <span role="status" className={test === 'pass' ? 'storage-success' : 'storage-warning'}>
            {test === 'incomplete' ? t('ui_shared.storage_missing') : t(test === 'pass' ? 'storage_test_succ' : 'storage_test_failed')}
          </span>}
        </div>
      </section>
      <details>
        <summary>{t('storage_dir_guide_title')}</summary>
        <p>{t('ui_shared.storage_guide')}</p>
        {pluginName ? <code>{directoryPath('')}</code> : (
          <dl>
            <dt><code>{directoryPath('users/{UID}/kyc/')}</code></dt><dd>{t('ui_shared.storage_documents')}</dd>
            <dt><code>{directoryPath('settings/')}</code></dt><dd>{t('ui_shared.storage_site_images')}</dd>
          </dl>
        )}
      </details>
    </>
  );
}
