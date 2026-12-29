import { useEffect, useRef, useState } from 'react';
import { Alert, Button, Checkbox, Form, Input, Skeleton, Space, Switch, Tag, Typography, message } from 'antd';
import { isAxiosError } from 'axios';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';
import { teamErrorText } from './teamCopy';
import { managementDenied, webhookFieldChange } from './teamInteraction';
import { teamWrite } from './teamRequest';
import { notificationCopy } from './notificationCopy';
import {
  confirmNotificationSave, notificationEvents, notificationFields, notificationIssue,
  notificationPayload, readNotificationSettings,
  type NotificationFields, type NotificationSettings as SavedSettings,
} from './notificationSettings';

const endpoint = '/org/notify-settings';

interface TeamNotificationProps {
  canManage: boolean;
  saving: boolean;
  onSavingChange: (saving: boolean) => void;
  onAccessLost: () => void;
}

export function TeamNotificationPanel({ canManage, saving, onSavingChange, onAccessLost }: TeamNotificationProps) {
  const { i18n, t } = useTranslation();
  const copy = notificationCopy(i18n.language);
  const [saved, setSaved] = useState<SavedSettings>();
  const [draft, setDraft] = useState<NotificationFields>();
  const [loadFailed, setLoadFailed] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [reload, setReload] = useState(0);
  const [confirmRemoval, setConfirmRemoval] = useState(false);
  const request = useRef<AbortController | null>(null);

  function restore(value: SavedSettings) {
    setSaved(value);
    setDraft(notificationFields(value));
    setConfirmRemoval(false);
    setSaveError('');
  }

  useEffect(() => {
    const controller = new AbortController();
    request.current = controller;
    setLoadFailed(false);
    coreApi.get<unknown, unknown>(endpoint, { signal: controller.signal })
      .then(readNotificationSettings)
      .then(settings => { if (!controller.signal.aborted) restore(settings); })
      .catch(() => { if (!controller.signal.aborted) setLoadFailed(true); })
      .finally(() => { if (request.current === controller) request.current = null; });
    return () => request.current?.abort();
  }, [reload]);

  if (loadFailed) return (
    <Alert type="warning" title={t('common.fetch_failed')}
      action={<Button onClick={() => setReload(n => n + 1)}>{t('common.try_again')}</Button>} />
  );
  if (!saved || !draft) return <Skeleton active paragraph={{ rows: 3 }} />;

  const hasWebhook = Boolean(draft.webhook_url.trim());
  const removing = Boolean(saved.webhook_url || saved.webhook_configured) && !hasWebhook;
  const issue = notificationIssue(draft, saved);
  const changed = draft.email_enabled !== saved.email_enabled || draft.webhook_url.trim() !== saved.webhook_url
    || Boolean(draft.webhook_secret?.trim()) || draft.events.length !== saved.events.length
    || draft.events.some(event => !saved.events.includes(event));
  const ready = canManage && changed && !issue && (!removing || confirmRemoval);
  const labels = { 'task.completed': copy.completed, 'task.failed': copy.failed, 'balance.low': copy.low };

  const change = (fields: Partial<NotificationFields>) => {
    setSaveError('');
    setDraft({ ...draft, ...fields });
  };

  const save = async () => {
    if (!ready || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    onSavingChange(true);
    setSaveError('');
    try {
      const payload = notificationPayload(draft, saved);
      const result = await teamWrite<unknown>(controller.signal, 'put', endpoint, payload);
      restore(confirmNotificationSave(result, payload));
      message.success(t('common.saved'));
    } catch (cause) {
      if (!controller.signal.aborted && !isAxiosError(cause)) {
        const reason = cause instanceof Error ? cause.message : '';
        const text = teamErrorText(i18n.language, reason, t('common.request_failed'));
        if (managementDenied(reason)) {
          message.error(text);
          onAccessLost();
        } else setSaveError(text);
      }
    } finally {
      if (request.current === controller) request.current = null;
      if (!controller.signal.aborted) onSavingChange(false);
    }
  };

  return (
    <Form layout="vertical" onFinish={save} disabled={!canManage || saving}>
      <Form.Item label={<span id="team-events-label">{copy.events}</span>}>
        <Checkbox.Group role="group" aria-labelledby="team-events-label"
          className="team-notice-events"
          disabled={!canManage || saving}
          options={notificationEvents.map(value => ({ label: labels[value], value }))}
          value={draft.events}
          onChange={events => change({ events })}
        />
      </Form.Item>
      <Form.Item extra={copy.owners}>
        <div className="team-email-toggle">
          <Switch id="team-email" aria-label={copy.email} disabled={!canManage || saving} checked={draft.email_enabled}
            onChange={email_enabled => change({ email_enabled })} />
          <label htmlFor="team-email">{copy.email}</label>
        </div>
      </Form.Item>
      {canManage ? (
        <>
          <Form.Item label={copy.webhook} htmlFor="team-webhook" validateStatus={issue === 'invalidWebhook' ? 'error' : undefined}
            help={issue === 'invalidWebhook' ? copy.invalidWebhook : undefined}>
            <Input id="team-webhook" inputMode="url" autoComplete="off" placeholder="https://" allowClear
              value={draft.webhook_url} onChange={({ target: { value } }) => {
                setConfirmRemoval(false);
                change(webhookFieldChange(draft, value));
              }} />
          </Form.Item>
          {hasWebhook && (
            <Form.Item label={copy.secret} htmlFor="team-webhook-secret" required={!saved.webhook_configured}
              extra={saved.webhook_configured ? copy.retain : copy.secretRequired}>
              <Input.Password id="team-webhook-secret" autoComplete="new-password"
                value={draft.webhook_secret} onChange={event => change({ webhook_secret: event.target.value })} />
            </Form.Item>
          )}
          {removing && (
            <Form.Item>
              <Checkbox checked={confirmRemoval} onChange={event => setConfirmRemoval(event.target.checked)}>
                {copy.remove}
              </Checkbox>
            </Form.Item>
          )}
          {Boolean(draft.events.length) !== (draft.email_enabled || hasWebhook) && (
            <Typography.Paragraph type="secondary">{copy.inactive}</Typography.Paragraph>
          )}
          {saveError && <Typography.Paragraph type="danger" role="alert">{saveError}</Typography.Paragraph>}
          <Space wrap>
            <Button type="primary" htmlType="submit" loading={saving} disabled={!ready}>{t('common.save')}</Button>
            {changed && <Button onClick={() => restore(saved)}>{t('common.cancel')}</Button>}
          </Space>
        </>
      ) : (
        <>
          <Space wrap>
            <Typography.Text>Webhook</Typography.Text>
            <Tag>{t(saved.webhook_configured && saved.webhook_url ? 'common.enabled' : 'common.disabled')}</Tag>
          </Space>
          <Typography.Paragraph type="secondary">{copy.readonly}</Typography.Paragraph>
        </>
      )}
    </Form>
  );
}
