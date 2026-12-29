import React, { useEffect, useRef, useState } from 'react';
import type { AxiosRequestConfig } from 'axios';
import {
  Alert,
  Button,
  Form,
  Input,
  Modal,
  QRCode,
  Segmented,
  Space,
  Typography,
  message,
} from 'antd';
import { KeyRound, ShieldCheck } from 'lucide-react';
import { resolvePlatformRole } from '../../utils/roles';
import '../Shared/consoleFlow.css';
import './accountPages.css';
import { useTranslation } from 'react-i18next';
import request, { coreApi } from '../../utils/request';
import useAuthStore, { type User } from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { SKIP_ERR } from '../../utils/apiErr';
import { accountCopy } from '../Auth/accountCopy';
import { accountError, passwordPayload, referralDetails } from '../Auth/accountApi';
import { recoveryCodes, setupDetails } from './profileVerification';
import { useDisplayCurrency, type Currency } from './useDisplayCurrency';
import { currencyCopy } from './currencyCopy';

const localErrors: AxiosRequestConfig & typeof SKIP_ERR = SKIP_ERR;
type VerificationDialog =
  | { kind: 'disable' | 'renew' }
  | { kind: 'setup'; details: ReturnType<typeof setupDetails> }
  | { kind: 'codes'; codes: string[] };

function RegistrationInvitations() {
  const { t, i18n } = useTranslation();
  const copy = accountCopy(i18n.language);
  const orgId = useAuthStore(state => state.user?.org_id);
  const closed = useSettingsStore(state => state.settings?.registration?.enable_email_registration === false);
  const [details, setDetails] = useState<ReturnType<typeof referralDetails>>();
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    if (!orgId) return;
    const controller = new AbortController();
    setFailed(false);
    setDetails(undefined);
    coreApi.get<unknown, Parameters<typeof referralDetails>[0]>('/affiliate', { ...SKIP_ERR, signal: controller.signal })
      .then(referralDetails)
      .then(result => { if (!controller.signal.aborted) setDetails(result); })
      .catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [orgId, reload]);

  if (!failed && (!details || (!details.code && !details.invited))) return null;
  return (
    <section className="profile-section" aria-labelledby="registration-invites">
      <h2 id="registration-invites">{copy.registrationInvites}</h2>
      {failed ? (
        <Alert type="warning" title={t('common.fetch_failed')}
          action={<Button onClick={() => setReload(n => n + 1)}>{t('common.try_again')}</Button>} />
      ) : details && (
        <div className="profile-body">
          <dl className="profile-fields">
            <div>
              <dt>{copy.referred}</dt>
              <dd>{details.invited}</dd>
            </div>
            {!closed && details.code && <>
              <div>
                <dt>{copy.referralCode}</dt>
                <dd><Typography.Text code copyable>{details.code}</Typography.Text></dd>
              </div>
              <div>
                <dt>{copy.referralLink}</dt>
                <dd><Typography.Text copyable>{window.location.origin + details.path}</Typography.Text></dd>
              </div>
            </>}
          </dl>
          {closed && <Typography.Text type="secondary">{copy.closed}</Typography.Text>}
        </div>
      )}
    </section>
  );
}

function DisplayCurrencySettings() {
  const { t, i18n } = useTranslation();
  const copy = currencyCopy(i18n.language);
  const preference = useDisplayCurrency();
  const [choice, setChoice] = useState<Currency>();
  const [failed, setFailed] = useState(false);
  if (!preference.available) return null;

  const save = async () => {
    if (!choice || preference.saving) return;
    setFailed(false);
    if (await preference.save(choice)) {
      setChoice(undefined);
      message.success(t('common.saved'));
    } else {
      setFailed(true);
    }
  };

  return (
    <section className="profile-section" aria-labelledby="profile-currency">
      <h2 id="profile-currency">{copy.display}</h2>
      <div className="profile-body">
        <Form onFinish={save} layout="inline" className="profile-currency">
          <Segmented<Currency>
            aria-label={copy.display}
            options={['USD', 'CNY']}
            value={choice ?? preference.currency}
            onChange={next => { setChoice(next); setFailed(false); }}
            disabled={preference.loading || preference.saving}
          />
          <Button type="primary" htmlType="submit" disabled={!choice || choice === preference.currency || preference.loading}
            loading={preference.saving}>{t('common.save')}</Button>
        </Form>
        <span className="profile-state">1 USD ≈ {preference.cnyPerUsd} CNY · {copy.reference}</span>
        {failed && <Typography.Text role="alert" type="danger">{t('common.request_failed')}</Typography.Text>}
      </div>
    </section>
  );
}

export const ProfilePage: React.FC = () => {
  const { t, i18n } = useTranslation();
  const copy = accountCopy(i18n.language);
  const { user, setUser } = useAuthStore();
  const [profile, setProfile] = useState<User | null>(user);
  const [profileError, setProfileError] = useState(false);
  const [editPassword, setEditPassword] = useState(false);
  const [dialog, setDialog] = useState<VerificationDialog | null>(null);
  const [saving2FA, setSaving2FA] = useState(false);
  const [savingProfile, setSavingProfile] = useState(false);
  const [savingPwd, setSavingPwd] = useState(false);
  const [totpCode, setTotpCode] = useState('');
  const [verificationError, setVerificationError] = useState('');
  const [profileForm] = Form.useForm();
  const [pwdForm] = Form.useForm();
  const profileRequest = useRef<AbortController | null>(null);

  const loadProfile = async () => {
    profileRequest.current?.abort();
    const controller = new AbortController();
    profileRequest.current = controller;
    try {
      const res = await request.get<unknown, User>('/user/profile', { signal: controller.signal });
      if (controller.signal.aborted) return;
      if (!res?.id || typeof res.totp_enabled !== 'boolean') throw new Error('Invalid profile');
      setProfileError(false);
      setProfile(res);
      setUser(res);
      profileForm.setFieldsValue({ display_name: res?.display_name || res?.username });
    } catch {
      if (!controller.signal.aborted) setProfileError(true);
    }
  };

  useEffect(() => {
    void loadProfile();
    return () => profileRequest.current?.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const onSaveProfile = async (vals: { display_name: string }) => {
    if (savingProfile) return;
    profileRequest.current?.abort();
    const controller = new AbortController();
    profileRequest.current = controller;
    setSavingProfile(true);
    try {
      const res = await request.put<unknown, User>('/user/profile', { display_name: vals.display_name.trim() }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      if (!res?.id || typeof res.totp_enabled !== 'boolean') {
        setProfileError(true);
        return;
      }
      setProfileError(false);
      setProfile(res);
      setUser(res);
      profileForm.setFieldValue('display_name', res.display_name || res.username);
      message.success(t('common.saved', '个人资料已更新'));
    } catch {
      // The request interceptor reports the failure. Keep the editable value.
    } finally {
      setSavingProfile(false);
    }
  };

  const onChangePassword = async (vals: { old_password: string; new_password: string }) => {
    if (savingPwd) return;
    setSavingPwd(true);
    try {
      // A wrong current password returns 401 without expiring the current session.
      const res = await coreApi.post<unknown, { ok: boolean }>('/me/password', passwordPayload(vals), localErrors);
      if (!res?.ok) throw new Error('Password not updated');
      setEditPassword(false);
      message.success(t('profile.password_changed', '密码已更新'));
    } catch (err) {
      const reason = accountError(err, t('common.action_failed'));
      if (reason === 'current password is incorrect') {
        pwdForm.setFields([{ name: 'old_password', errors: [copy.invalidPassword] }]);
      } else {
        message.error(reason);
      }
    } finally {
      setSavingPwd(false);
    }
  };

  const onSetup2FA = async () => {
    if (saving2FA || profile?.totp_enabled !== false) return;
    setSaving2FA(true);
    try {
      const res = await coreApi.post<unknown, Parameters<typeof setupDetails>[0]>('/me/2fa/setup', undefined, localErrors);
      setDialog({ kind: 'setup', details: setupDetails(res) });
    } catch (err) {
      message.error(accountError(err, t('common.action_failed')));
    } finally {
      setSaving2FA(false);
    }
  };

  const close2FA = () => {
    setDialog(null);
    setVerificationError('');
    setTotpCode('');
  };

  const onConfirm2FA = async () => {
    const code = totpCode.trim();
    if (!code || saving2FA || !dialog || dialog.kind === 'codes') return;
    setVerificationError('');
    setSaving2FA(true);
    try {
      const action = dialog.kind === 'renew' ? 'backup-codes' : dialog.kind === 'setup' ? 'enable' : 'disable';
      const res = await coreApi.post<unknown, { enabled?: boolean; backup_codes?: string[] }>(
        `/me/2fa/${action}`, { code }, localErrors,
      );
      if (dialog.kind === 'disable') {
        if (res?.enabled !== false) throw new Error('2FA not disabled');
        close2FA();
        message.success(t('profile.2fa_disabled'));
      } else {
        const codes = recoveryCodes(res);
        setDialog({ kind: 'codes', codes });
        setTotpCode('');
      }
      if (dialog.kind !== 'renew') await loadProfile();
    } catch (err) {
      const reason = accountError(err, t('common.action_failed'));
      setVerificationError(reason === 'invalid code' ? copy.invalidCode : reason);
    } finally {
      setSaving2FA(false);
    }
  };

  const role = resolvePlatformRole(profile);
  const uid = profile?.uid || profile?.id;
  const enabled = Boolean(profile?.totp_enabled);
  const disableOpen = dialog?.kind === 'disable';
  const setupData = dialog?.kind === 'setup' ? dialog.details : null;

  return (
    <div className="account-page profile-page">
      <header className="flow-bar"><h1>{t('menu.profile')}</h1></header>
      {profileError && <Alert type="error" title={t('common.fetch_failed')} action={
        <Button onClick={loadProfile}>{t('common.try_again')}</Button>
      } />}
      <section className="profile-section" aria-labelledby="profile-details">
        <h2 id="profile-details">{t('profile.basic_info')}</h2>
        <div className="profile-body">
          <dl className="profile-fields">
            <div>
              <dt>{t('auth.email')}</dt>
              <dd>{profile?.email || t('common.not_set')}</dd>
            </div>
            <div>
              <dt>{t('profile.uid')}</dt>
              <dd>{uid ? <Typography.Text copyable={{ text: String(uid) }} code>{uid}</Typography.Text> : '—'}</dd>
            </div>
            <div>
              <dt>{t('common.role')}</dt>
              <dd>{t(`menu.role_${role === 'user' ? 'member' : role}`)}</dd>
            </div>
          </dl>
          <Form form={profileForm} className="profile-name" layout="vertical" onFinish={onSaveProfile}>
            <Form.Item name="display_name" label={t('auth.display_name')} rules={[{ required: true, whitespace: true }]}>
              <Input autoComplete="nickname" />
            </Form.Item>
            <Button type="primary" htmlType="submit" loading={savingProfile}>
              {t('common.save')}
            </Button>
          </Form>
        </div>
      </section>

      <DisplayCurrencySettings key={user?.org_id} />

      <section className="profile-section" aria-labelledby="profile-security">
        <h2 id="profile-security">{t('profile.security_settings')}</h2>
        <div className="profile-body">
          <div className="profile-action">
            <KeyRound size={18} aria-hidden />
            <strong>{t('profile.change_password')}</strong>
            <Button onClick={() => setEditPassword(true)}>{t('profile.edit')}</Button>
          </div>
          <div className="profile-action">
            <ShieldCheck size={18} aria-hidden />
            <div>
              <strong>{t('profile.2fa_title')}</strong>
              <span className="profile-state" data-enabled={enabled}>
                {enabled ? t('common.enabled') : t('common.not_enabled')}
              </span>
            </div>
            {enabled ? (
              <Space wrap>
                <Button disabled={saving2FA || profileError} onClick={() => setDialog({ kind: 'renew' })}>{copy.renew}</Button>
                <Button danger disabled={saving2FA || profileError} onClick={() => setDialog({ kind: 'disable' })}>{t('profile.disable_2fa')}</Button>
              </Space>
            ) : (
              <Button disabled={profileError || profile?.totp_enabled !== false} loading={saving2FA && !dialog} onClick={onSetup2FA}>{t('profile.setup_2fa')}</Button>
            )}
          </div>
        </div>
      </section>

      <RegistrationInvitations />

      <Modal
        title={t('profile.change_password')}
        open={editPassword}
        okText={t('profile.update_password')}
        onOk={() => pwdForm.submit()}
        confirmLoading={savingPwd}
        onCancel={() => { if (!savingPwd) setEditPassword(false); }}
        afterClose={() => pwdForm.resetFields()}
      >
        <Form form={pwdForm} layout="vertical" onFinish={onChangePassword}>
          <Form.Item name="old_password" label={t('profile.current_password')} rules={[{ required: true }]}>
            <Input.Password autoComplete="current-password" />
          </Form.Item>
          <Form.Item name="new_password" label={t('profile.new_password')} rules={[{ required: true }, { min: 8 }]}>
            <Input.Password autoComplete="new-password" onPressEnter={event => { event.preventDefault(); pwdForm.submit(); }} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={disableOpen ? t('profile.disable_2fa') : dialog?.kind === 'renew' ? copy.renew : t('profile.setup_2fa')}
        open={Boolean(dialog && dialog.kind !== 'codes')}
        onCancel={() => { if (!saving2FA) close2FA(); }}
        onOk={onConfirm2FA}
        confirmLoading={saving2FA}
        okButtonProps={{ danger: disableOpen, disabled: !totpCode.trim() }}
        okText={disableOpen ? t('profile.disable_2fa') : t('common.confirm')}
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          {disableOpen ? (
            <Typography.Text>{t('profile.enter_2fa_disable')}</Typography.Text>
          ) : dialog?.kind === 'renew' ? <Typography.Text>{copy.renewHint}</Typography.Text> : setupData && (
            <>
              <Alert type="info" message={t('profile.2fa_hint')} />
              {setupData.uri && <QRCode value={setupData.uri} bgColor="#fff" color="#111" style={{ marginInline: 'auto' }} />}
              <Typography.Paragraph copyable code style={{ overflowWrap: 'anywhere' }}>
                {setupData.secret}
              </Typography.Paragraph>
            </>
          )}
          <Input
            aria-label={t('auth.enter_2fa')}
            placeholder={t('auth.enter_2fa')}
            autoComplete="one-time-code"
            inputMode="numeric"
            value={totpCode}
            onChange={(e) => { setTotpCode(e.target.value); setVerificationError(''); }}
            onPressEnter={onConfirm2FA}
          />
          {verificationError && <Typography.Text type="danger" role="alert">{verificationError}</Typography.Text>}
        </Space>
      </Modal>
      <Modal
        title={copy.backup}
        open={dialog?.kind === 'codes'}
        closable={false}
        keyboard={false}
        mask={{ closable: false }}
        footer={<Button type="primary" onClick={close2FA}>{t('common.close')}</Button>}
        destroyOnHidden
      >
        {dialog?.kind === 'codes' && (
          <Space orientation="vertical" size={14}>
            <Typography.Text>{copy.backupHint}</Typography.Text>
            <Typography.Paragraph code copyable={{ text: dialog.codes.join('\n') }} style={{ whiteSpace: 'pre-wrap' }}>
              {dialog.codes.join('\n')}
            </Typography.Paragraph>
          </Space>
        )}
      </Modal>
    </div>
  );
};

export default ProfilePage;
