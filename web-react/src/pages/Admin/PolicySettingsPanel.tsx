import { useEffect, useState } from 'react';
import { Alert, Button, Col, Divider, Form, Input, Modal, Row, Space, Spin, Switch, Typography, message } from 'antd';
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import './adminForms.css';
import { useAuthStore } from '../../store/auth';
import { coreApi } from '../../utils/request';
import { isSuperAdminUser } from '../../utils/roles';
import { extractSettings, settingsUpdated } from './adminRuntime';
import {
  bonusExceedsPrincipal, formatPolicyValue, policyConflict, policyDraft, policyFields, policyPatch, validPercent, validUsd,
  type PolicyDraft, type PolicyField, type PolicyPatch, type PolicyState,
} from './policySettings';

async function readPolicies(signal?: AbortSignal) {
  const result = await coreApi.get<unknown, { settings: Record<string, string> }>('/admin/settings', { signal });
  return extractSettings(result, [...policyFields, 'email_verification_enabled']) as PolicyState;
}

export default function PolicySettingsPanel() {
  const { t } = useTranslation();
  const canEdit = useAuthStore((state) => isSuperAdminUser(state.user));
  const [form] = Form.useForm<PolicyDraft>();
  const [original, setOriginal] = useState<PolicyState | null>(null);
  const [review, setReview] = useState<PolicyPatch | null>(null);
  const [saving, setSaving] = useState(false);
  const [version, setVersion] = useState(0);
  const [problem, setProblem] = useState('');
  useAdminFormLanguage(form, canEdit && Boolean(original));
  const valueLabels = { enabled: t('common.enabled'), disabled: t('common.disabled'), noBonus: t('ui_admin.policy_no_bonus') };
  const reload = () => { setReview(null); setOriginal(null); setVersion((v) => v + 1); };
  const labels: Record<PolicyField, string> = {
    require_stepup_for_keys: t('ui_admin.policy_verify'),
    new_user_grant_usd: t('ui_admin.policy_signup'),
    invite_grant_usd: t('ui_admin.policy_invitation'),
    recharge_bonus_tiers: t('ui_admin.policy_tiers'),
  };
  const grantHint = t('ui_admin.policy_signup_help');
  const tierHint = t('ui_admin.policy_tiers_help');
  const verifyHint = t('ui_admin.policy_verify_help');
  const verificationWarning = t('ui_admin.policy_verify_warning');
  const usdRule = { validator: async (_: unknown, value: unknown) => {
    if (!validUsd(value)) throw new Error(t('ui_admin.policy_usd_error'));
  } };

  useEffect(() => {
    if (!canEdit) return;
    const controller = new AbortController();
    const { signal } = controller;
    setProblem('');
    readPolicies(signal)
      .then((state) => {
        if (signal.aborted) return;
        const draft = policyDraft(state);
        form.setFieldsValue(draft);
        setOriginal(state);
      })
      .catch(() => {
        if (!signal.aborted) setProblem('ui_admin.policy_load_error');
      });
    return () => controller.abort();
  }, [canEdit, form, version]);

  const preview = (draft: PolicyDraft) => {
    if (!canEdit || !original || saving || problem) return;
    try {
      const changes = policyPatch(original, draft);
      if (!Object.keys(changes).length) {
        message.info(t('ui_admin.policy_no_changes'));
        return;
      }
      setReview(changes);
    } catch (error) {
      const reason = error instanceof Error ? error.message : '';
      if (reason === 'duplicate') message.error(t('ui_admin.policy_duplicate'));
      else if (reason === 'sum') message.error(t('ui_admin.policy_sum'));
      else message.error(t('ui_admin.policy_check'));
    }
  };

  const save = async () => {
    if (!canEdit || !original || !review || saving || problem) return;
    setSaving(true);
    try {
      const current = await readPolicies();
      if (policyConflict(original, current, review)) {
        setReview(null);
        setProblem('ui_admin.policy_conflict');
        return;
      }
      const result = await coreApi.put<unknown, { updated: number }>('/admin/settings', review);
      if (!settingsUpdated(result, review)) {
        setReview(null);
        setProblem('ui_admin.policy_incomplete');
        return;
      }
      message.success(t('settings.save_success'));
      reload();
    } catch {
      // The interceptor reports the HTTP error. Keep the review open for a retry.
    } finally {
      setSaving(false);
    }
  };

  if (!canEdit) return null;
  const reviewingGrants = review && ('new_user_grant_usd' in review || 'invite_grant_usd' in review);
  return (
    <div className="admin-localized" style={{ maxWidth: 760 }}>
      {problem && <Alert type="error" title={t(problem)} action={<Button onClick={reload}>{t('common.refresh')}</Button>} />}
      <Spin spinning={!original && !problem}>
        <Form form={form} layout="vertical" autoComplete="off" onFinish={preview}
          disabled={!original || Boolean(problem) || saving || Boolean(review)}>
          <Form.Item name="require_stepup_for_keys" label={labels.require_stepup_for_keys}
            valuePropName="checked" extra={verifyHint}>
            <Switch />
          </Form.Item>
          <Divider />
          <Typography.Title level={5}>{t('ui_admin.policy_signup_title')}</Typography.Title>
          <Typography.Paragraph type="secondary">{grantHint}</Typography.Paragraph>
          {original?.email_verification_enabled === 'false' && (
            <Alert type="warning" title={verificationWarning} style={{ marginBottom: 12 }} />
          )}
          <Row gutter={16}>
            {(['new_user_grant_usd', 'invite_grant_usd'] as const).map((name) => (
              <Col key={name} xs={24} sm={12}>
                <Form.Item label={labels[name]} name={name} rules={[usdRule]}>
                  <Input inputMode="decimal" suffix="USD" />
                </Form.Item>
              </Col>
            ))}
          </Row>
          <Divider />
          <Typography.Title level={5}>{labels.recharge_bonus_tiers}</Typography.Title>
          <Typography.Paragraph type="secondary">{tierHint}</Typography.Paragraph>
          <Form.List name="tiers">
            {(fields, { add, remove }) => (
              <>
                {fields.map(({ name, key }) => (
                  <Row key={key} className="admin-tier" gutter={10} align="top">
                    <Col flex="1 1 0" style={{ minWidth: 0 }}>
                      <Form.Item label={t('ui_admin.policy_minimum')} name={[name, 'min_usd']} rules={[usdRule]}>
                        <Input inputMode="decimal" suffix="USD" />
                      </Form.Item>
                    </Col>
                    <Col flex="1 1 0" style={{ minWidth: 0 }}>
                      <Form.Item label={t('ui_admin.policy_rate')} name={[name, 'percent']}
                        rules={[{ validator: async (_, v) => {
                          if (!validPercent(v)) throw new Error(t('ui_admin.policy_rate_error'));
                        } }]}>
                        <Input inputMode="decimal" suffix="%" placeholder="5" />
                      </Form.Item>
                    </Col>
                    <Col flex="none">
                      <Button style={{ marginTop: 30 }} type="text" danger icon={<DeleteOutlined />}
                        aria-label={t('common.delete') + ' · ' + (name + 1)} onClick={() => remove(name)} />
                    </Col>
                  </Row>
                ))}
                <Button icon={<PlusOutlined />} onClick={() => add({ min_usd: '', percent: '' })}>
                  {t('ui_admin.policy_add')}
                </Button>
              </>
            )}
          </Form.List>
          <Divider />
          <Button type="primary" htmlType="submit">{t('ui_admin.policy_review')}</Button>
        </Form>
      </Spin>
      <Modal className="admin-dialog" open={Boolean(review)} title={t('ui_admin.policy_review_title')}
        okText={t('ui_admin.policy_save')} onOk={save} confirmLoading={saving}
        onCancel={() => { if (!saving) setReview(null); }}>
        {original && review && (
          <Space vertical size={16} style={{ width: '100%' }}>
            {policyFields.map((field) => {
              const next = review[field];
              if (next === undefined) return null;
              return (
                <div key={field}>
                  <Typography.Text strong>{labels[field]}</Typography.Text>
                  <Row gutter={[12, 8]} style={{ marginTop: 6, whiteSpace: 'pre-line', overflowWrap: 'anywhere' }}>
                    <Col xs={24} sm={12}>
                      <Typography.Text type="secondary">{t('ui_admin.policy_current')}</Typography.Text>
                      <div>{formatPolicyValue(field, original[field], valueLabels)}</div>
                    </Col>
                    <Col xs={24} sm={12}>
                      <Typography.Text type="secondary">{t('ui_admin.policy_after')}</Typography.Text>
                      <div>{formatPolicyValue(field, next, valueLabels)}</div>
                    </Col>
                  </Row>
                </div>
              );
            })}
            {'require_stepup_for_keys' in review && <Typography.Text type="secondary">{verifyHint}</Typography.Text>}
            {reviewingGrants && <Typography.Text type="secondary">{grantHint}</Typography.Text>}
            {reviewingGrants && original.email_verification_enabled === 'false' && <Alert type="warning" title={verificationWarning} />}
            {'recharge_bonus_tiers' in review && <Typography.Text type="secondary">{tierHint}</Typography.Text>}
            {bonusExceedsPrincipal(review) && (
              <Alert type="warning" title={t('ui_admin.policy_high')} />
            )}
          </Space>
        )}
      </Modal>
    </div>
  );
}
