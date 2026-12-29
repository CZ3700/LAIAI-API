import React, { useEffect, useRef, useState } from 'react';
import { Alert, Button, Form, Spin, message } from 'antd';
import { useTranslation } from 'react-i18next';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import './adminForms.css';
import { useAuthStore } from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { coreApi } from '../../utils/request';
import { isSuperAdminUser } from '../../utils/roles';
import { buildSettingsPatch, extractSettings, settingsUpdated } from './adminRuntime';

interface Props {
  fields: readonly string[];
  children: (configured: Set<string>) => React.ReactNode;
}

/** Each form owns a small named patch of GET/PUT /api/admin/settings. */
export default function RuntimeSettingsForm({ fields, children }: Props) {
  const { t } = useTranslation();
  const canEdit = useAuthStore((s) => isSuperAdminUser(s.user));
  const [form] = Form.useForm();
  const initial = useRef<Record<string, string>>({});
  const [configured, setConfigured] = useState<Set<string>>(new Set());
  const [loadState, setLoadState] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [version, setVersion] = useState(0);
  const [saving, setSaving] = useState(false);
  useAdminFormLanguage(form, canEdit && loadState === 'ready');

  useEffect(() => {
    if (!canEdit) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoadState('loading');
    coreApi.get<unknown, { settings: Record<string, string> }>('/admin/settings', { signal })
      .then((response) => {
        if (signal.aborted) return;
        initial.current = extractSettings(response, fields);
        form.setFieldsValue(initial.current);
        setConfigured(new Set(fields.filter((key) => response.settings[key])));
        setLoadState('ready');
      })
      .catch(() => {
        if (!signal.aborted) setLoadState('failed');
      });
    return () => controller.abort();
  }, [canEdit, fields, form, version]);

  const save = async (values: Record<string, unknown>) => {
    if (!canEdit || saving || loadState !== 'ready') return;
    const patch = buildSettingsPatch(values, fields, initial.current);
    if (Object.keys(patch).length === 0) {
      message.info(t('ui_admin.policy_no_changes'));
      return;
    }
    setSaving(true);
    try {
      const response = await coreApi.put<unknown, { updated: number }>('/admin/settings', patch);
      if (!settingsUpdated(response, patch)) {
        message.error(t('ui_admin.policy_incomplete'));
        return;
      }
      setLoadState('loading');
      setVersion((v) => v + 1);
      void useSettingsStore.getState().fetchSettings(true);
      message.success(t('settings.save_success'));
    } catch {
      // The request interceptor displays the server error. Keep the edit available for retry.
    } finally {
      setSaving(false);
    }
  };

  if (!canEdit) {
    return <Alert type="info" showIcon title={t('ui_admin.runtime_restricted')} />;
  }
  return (
    <Spin spinning={loadState === 'loading'}>
      {loadState === 'failed' && (
        <Alert type="error" showIcon title={t('ui_admin.settings_load_failed')}
          action={<Button onClick={() => setVersion((v) => v + 1)}>{t('common.refresh')}</Button>} />
      )}
      <Form className="admin-localized" form={form} layout="vertical" scrollToFirstError={{ focus: true, block: "center" }} autoComplete="off" style={{ maxWidth: 620, paddingTop: 12 }}
        disabled={loadState !== 'ready' || saving} onFinish={save}>
        {children(configured)}
        <Button type="primary" htmlType="submit" loading={saving}>{t('common.save')}</Button>
      </Form>
    </Spin>
  );
}
