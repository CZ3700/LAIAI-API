import React, { useEffect, useRef, useState } from 'react';
import { Button, Form, Input, Select, Space, message } from 'antd';
import { ChevronDown, LockKeyhole, Mail, ShieldCheck, UserRound, Users } from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { SKIP_ERR } from '../../utils/apiErr';
import useSettingsStore from '../../store/settings';
import AuthEditorialShell, { AuthSubmit } from './AuthEditorialShell';
import { registrationIssue, registrationPayload, registrationPrefill, type RegistrationValues } from './accountApi';
import { accountCopy } from './accountCopy';

interface PublicTeam {
  org_id: number;
  name: string;
  member_count: number;
  max_members: number;
}

export const Register: React.FC = () => {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from || '/dashboard';
  const copy = accountCopy(i18n.language);
  const prefill = registrationPrefill(location.search);
  const { settings, initialSettingsLoaded, fetchSettings } = useSettingsStore();
  const [form] = Form.useForm<RegistrationValues>();
  const joinCode = Form.useWatch('team_join_code', form)?.trim();
  const pending = useRef<AbortController | null>(null);

  const [loading, setLoading] = useState(false);
  const [codeStatus, setCodeStatus] = useState('');
  const [problem, setProblem] = useState('');
  const details = useRef<HTMLDetailsElement>(null);
  const [sendingCode, setSendingCode] = useState(false);
  const [publicTeams, setPublicTeams] = useState<PublicTeam[]>([]);
  const [teamsError, setTeamsError] = useState(false);
  const [refreshTeams, setRefreshTeams] = useState(0);

  const emailVerification = Boolean(settings?.registration?.email_verification_enabled);
  const closed = settings?.registration?.enable_email_registration === false;

  useEffect(() => () => pending.current?.abort(), []);

  useEffect(() => {
    if (closed || !settings || !initialSettingsLoaded) return;
    const controller = new AbortController();
    setTeamsError(false);
    request.get<unknown, { orgs?: PublicTeam[] }>('/orgs/public', { ...SKIP_ERR, signal: controller.signal })
      .then(res => {
        if (!controller.signal.aborted) setPublicTeams(Array.isArray(res?.orgs) ? res.orgs : []);
      })
      .catch(() => { if (!controller.signal.aborted) setTeamsError(true); });
    return () => controller.abort();
  }, [closed, initialSettingsLoaded, settings, refreshTeams]);

  const onSendCode = async () => {
    if (sendingCode || pending.current || closed) return;
    const values = await form.validateFields(['email']).catch(() => null);
    if (!values || pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    const email = values.email.trim();
    setSendingCode(true);
    setProblem('');
    setCodeStatus('');
    try {
      await request.post('/auth/send-code', { email }, { ...SKIP_ERR, signal: controller.signal });
      if (controller.signal.aborted) return;
      form.setFieldValue('code', '');
      setCodeStatus('auth.code_sent');
      form.focusField('code');
    } catch (error) {
      if (!controller.signal.aborted) setCodeStatus(registrationIssue(error, 'send'));
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setSendingCode(false);
    }
  };

  const onFinish = async (values: RegistrationValues) => {
    if (pending.current || closed) return;
    const controller = new AbortController();
    pending.current = controller;
    setProblem('');
    setLoading(true);
    try {
      // /auth/register creates a user and a personal org. Login (including
      // two-factor verification) is a separate operation.
      const result = await request.post<unknown, { user_id?: number; org_id?: number }>(
        '/auth/register', registrationPayload(values), { ...SKIP_ERR, signal: controller.signal },
      );
      if (controller.signal.aborted) return;
      if (!result?.user_id || !result.org_id) {
        message.error(t('common.action_failed'));
        return;
      }
      message.success(t('auth.register_success', '注册成功，请登录'));
      navigate('/login', { replace: true, state: { from } });
    } catch (error) {
      if (controller.signal.aborted) return;
      const key = registrationIssue(error, 'register');
      if (key === 'auth.code_expired') {
        setCodeStatus(key);
        form.scrollToField('code', { block: 'center' });
      } else {
        if (key === 'auth.team_rejected') {
          if (details.current) details.current.open = true;
          if (emailVerification) {
            form.setFieldValue('code', '');
            setCodeStatus('auth.new_code_needed');
          }
        }
        setProblem(key);
      }
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setLoading(false);
    }
  };

  return (
    <AuthEditorialShell
      title={t('auth.register_title')}
      subtitle={
        <>
          {t('auth.has_account')}{' '}
          <Link to="/login" state={{ from }}>{t('auth.login_now')}</Link>
        </>
      }
    >
      {!initialSettingsLoaded ? <div className="auth-checking">{t('common.loading')}</div>
        : !settings ? <Button block onClick={() => void fetchSettings(true)}>{t('common.try_again')}</Button>
        : closed ? <p role="status">{copy.closed}</p>
        : (
          <Form form={form} layout="vertical" initialValues={prefill} onFinish={onFinish} size="large" disabled={loading}
            scrollToFirstError={{ block: 'center', focus: true }}
            onValuesChange={changes => {
              setProblem('');
              if ('email' in changes) {
                form.setFieldValue('code', '');
                setCodeStatus('');
              } else if ('code' in changes && codeStatus !== 'auth.code_sent') {
                setCodeStatus('');
              }
            }}
          >
            <Form.Item
              name="email"
              label={t('auth.email', '邮箱')}
              rules={[
                { required: true, message: t('auth.email_required', '请输入邮箱') },
                { type: 'email', message: t('auth.email_invalid', '邮箱格式不正确') },
              ]}
            >
              <Input readOnly={sendingCode} inputMode="email" prefix={<Mail size={17} />} placeholder="you@example.com" autoComplete="email" />
            </Form.Item>

            {emailVerification && (
              <Form.Item label={t('auth.verification_code', '邮箱验证码')} htmlFor="code"
                extra={codeStatus ? <span className={codeStatus === 'auth.code_sent' ? 'auth-code-sent' : 'auth-error'} role="status">{t(codeStatus)}</span> : null}
              >
                <Space.Compact style={{ width: '100%' }}>
                  <Form.Item name="code" noStyle normalize={v => v.trim()} validateTrigger="onBlur"
                    rules={[{ required: true, message: t('auth.code_required') }, { pattern: /^\d{6}$/, message: t('auth.code_digits') }]}
                  >
                    <Input readOnly={sendingCode} inputMode="numeric" maxLength={6} autoComplete="one-time-code" prefix={<ShieldCheck size={18} />} placeholder={t('auth.code_placeholder', '6 位验证码')} />
                  </Form.Item>
                  <Button className="auth-send" loading={sendingCode} onClick={onSendCode}>
                    {t(codeStatus ? 'auth.send_again' : 'auth.send_code')}
                  </Button>
                </Space.Compact>
              </Form.Item>
            )}

            <Form.Item
              name="password"
              label={t('auth.password', '密码')}
              rules={[
                { required: true, message: t('auth.password_required', '请输入密码') },
                { min: 8, message: t('auth.password_min', '至少 8 位字符') },
              ]}
            >
              <Input.Password prefix={<LockKeyhole size={17} />} placeholder={t('auth.password_min_placeholder', '请输入至少 8 位密码')} autoComplete="new-password" />
            </Form.Item>

            <details ref={details} className="auth-options" open={Boolean(prefill.team_join_code || prefill.inviter_code)}>
              <summary>
                {t('auth.profile_options')}
                <ChevronDown size={16} aria-hidden="true" />
              </summary>
              <Form.Item name="display_name" label={t('auth.display_name', '昵称')}>
                <Input autoComplete="nickname" prefix={<UserRound size={17} />} placeholder={t('auth.display_name_placeholder', '可选')} />
              </Form.Item>

              <Form.Item name="inviter_code" label={copy.referralCode}>
                <Input autoComplete="off" />
              </Form.Item>

              {teamsError && (
                <Button type="link" onClick={() => setRefreshTeams(n => n + 1)}>
                  {t('auth.join_public_team')} · {t('common.try_again')}
                </Button>
              )}

              {publicTeams.length > 0 && (
                <Form.Item name="team_org_id" label={t('auth.join_public_team', '加入开放团队组织（可选）')}>
                  <Select
                    allowClear
                    placeholder={t('auth.join_public_team_placeholder', '注册即加入指定团队（个人独立账户仍保留）')}
                    disabled={Boolean(joinCode) || loading}
                    options={publicTeams.map(team => ({
                      value: team.org_id,
                      label: `${team.name} (${t('auth.team_members_label', '成员')} ${team.member_count}${team.max_members > 0 ? '/' + team.max_members : ''})`,
                    }))}
                  />
                </Form.Item>
              )}

              <Form.Item name="team_join_code" label={t('auth.team_join_code', '团队加入码（可选）')}
                extra={joinCode && publicTeams.length > 0 ? copy.teamCodePriority : undefined}
              >
                <Input prefix={<Users size={17} />} placeholder={t('auth.team_join_code_placeholder', '如 TM-XXXXXXXX，填写后自动加入对应团队')} />
              </Form.Item>
            </details>

            {problem && <div role="alert" className="auth-error">{t(problem)}</div>}
            <AuthSubmit loading={loading || sendingCode}>{t('auth.create_account_btn')}</AuthSubmit>
          </Form>
        )}
    </AuthEditorialShell>
  );
};

export default Register;
