import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { App, Button, Spin, Tabs, Typography } from 'antd';
import { Check, RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useOutletContext } from 'react-router-dom';
import { pgApi } from '../services/pg2026Api';
import { normalizeUserNavModules } from '../../components/scheme/userNavModules';
import { changedSettings, isConfig, validQuota, promptSelection, refreshBindings, type StudioConfig } from './settings';
import { ErrorRules, ModelBindings, NavigationSettings, PromptSettings } from './Tools';
import { Grants, Schemes } from './Resources';
import './studioSettings.css';

export interface Panel {
  config: StudioConfig;
  update: (patch: Partial<StudioConfig>) => void;
}

type LeaveCheck = () => Promise<boolean>;

export default function StudioSettings() {
  const { t } = useTranslation('studio');
  const { modal } = App.useApp();
  const navigate = useNavigate();
  const outlet = useOutletContext<{ leaveCheck?: React.MutableRefObject<LeaveCheck | undefined> }>();
  const [draft, setDraft] = useState<StudioConfig>();
  const [saved, setSaved] = useState<StudioConfig>();
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [problem, setProblem] = useState('');
  const [success, setSuccess] = useState(false);
  const [tab, setTab] = useState('models');
  const version = useRef(0);
  const writes = useRef(false);
  const changes = useMemo(() => saved && draft ? changedSettings(saved, draft) : {}, [saved, draft]);
  const dirty = Object.keys(changes).length > 0;

  const load = useCallback(async () => {
    const request = ++version.current;
    setLoading(true);
    setProblem('');
    setSuccess(false);
    try {
      const config = await pgApi.getAdminConfig();
      if (!isConfig(config)) throw new Error();
      if (request !== version.current) return;
      const base = { ...config, user_nav_modules: normalizeUserNavModules(config.user_nav_modules) };
      setSaved(base);
      setDraft(base);
    } catch {
      if (request === version.current) setProblem('admin.loadFailed');
    } finally {
      if (request === version.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    return () => { version.current++; };
  }, [load]);

  const allowDiscard = useCallback(async () => {
    if (writes.current) return false;
    if (!dirty) return true;
    return Boolean(await modal.confirm({
      title: t('admin.discard'), okText: t('admin.discardAction'), cancelText: t('shell.cancel'),
      okButtonProps: { danger: true }, autoFocusButton: 'cancel',
    }));
  }, [dirty, modal, t]);

  useEffect(() => {
    const check = outlet?.leaveCheck;
    if (check) check.current = allowDiscard;
    const concern = (event: BeforeUnloadEvent) => { if (dirty || writes.current) event.preventDefault(); };
    window.addEventListener('beforeunload', concern);
    return () => {
      window.removeEventListener('beforeunload', concern);
      if (check?.current === allowDiscard) check.current = undefined;
    };
  }, [outlet, dirty, allowDiscard]);

  const save = async () => {
    if (!draft || !dirty || writes.current || loading) return;
    if ((changes.prompt_optimize || changes.model_overrides) && promptSelection(draft).missing) {
      setTab('prompt');
      setProblem('admin.missingModel');
      return;
    }
    if (draft.error_mappings.some(rule => !rule.pattern.trim() || !rule.message.trim())) {
      setTab('errors');
      setProblem('admin.invalidRules');
      return;
    }
    if (!validQuota(draft.default_quota_mb)) {
      setTab('storage');
      setProblem('admin.invalidQuota');
      return;
    }
    writes.current = true;
    setSaving(true);
    setProblem('');
    setSuccess(false);
    try {
      const result = await pgApi.saveAdminConfig(changes);
      if (!result?.saved) throw new Error();
      setSaved(draft);
      setSuccess(true);
    } catch {
      setProblem('shell.error');
    } finally {
      setSaving(false);
      writes.current = false;
    }
  };

  function update(patch: Partial<StudioConfig>) {
    setProblem('');
    setSuccess(false);
    setDraft(previous => previous && { ...previous, ...patch });
  }

  const refreshCatalog = async () => {
    const request = version.current;
    const fresh = await pgApi.getAdminConfig();
    if (!isConfig(fresh)) throw new Error();
    if (request !== version.current) return;
    setSaved(previous => previous && refreshBindings(previous, fresh));
    setDraft(previous => previous && refreshBindings(previous, fresh));
  };

  const panel = draft && { config: draft, update };
  const tabs = panel && [
    { key: 'models', count: panel.config.models.length, node: <ModelBindings {...panel} /> },
    { key: 'schemes', count: panel.config.schemes.length, node: <Schemes {...panel} saved={saved!} refreshCatalog={refreshCatalog} /> },
    { key: 'navigation', node: <NavigationSettings {...panel} /> },
    { key: 'storage', node: <Grants {...panel} /> },
    { key: 'prompt', node: <PromptSettings {...panel} /> },
    { key: 'errors', node: <ErrorRules {...panel} /> },
  ];
  return (
    <div className="studio-settings">
      <header>
        <Typography.Title level={3}>{t('admin.title')}</Typography.Title>
        <div className="studio-admin-actions">
          <span className="studio-save-status" role="status">
            {dirty ? t('admin.dirty') : success && <><Check size={15} />{t('admin.saved')}</>}
          </span>
          <Button disabled={saving} onClick={async () => {
            if (await allowDiscard()) navigate('/playground-2026/home');
          }}>{t('admin.open')}</Button>
          <Button icon={<RefreshCw size={15} />} loading={loading} disabled={saving}
            aria-label={t('admin.reload')} title={t('admin.reload')}
            onClick={async () => { if (await allowDiscard()) void load(); }} />
          <Button type="primary" disabled={!dirty || loading} loading={saving} onClick={() => void save()}>
            {t('admin.save')}
          </Button>
        </div>
      </header>
      {problem && (
        <div role="alert" className="studio-settings-error">
          {t(problem)}
          {problem === 'admin.loadFailed' &&
            <Button size="small" onClick={async () => { if (await allowDiscard()) void load(); }}>{t('shell.retry')}</Button>}
        </div>
      )}
      {tabs ? (
        <div inert={loading || saving} aria-busy={loading || saving}>
          <Tabs activeKey={tab} onChange={setTab} items={tabs.map(({ key, count, node }) => ({
            key, label: <>{t('admin.' + key)}{count !== undefined && <small>{count}</small>}</>, children: node,
          }))} />
        </div>
      ) : loading && <div className="studio-settings-loading" role="status" aria-label={t('shell.loading')}><Spin /></div>}
    </div>
  );
}
