import { useEffect, useRef, useState } from 'react';
import { Button, Checkbox, Form, Input, message } from 'antd';
import { ShieldCheck } from 'lucide-react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import { SKIP_ERR } from '../../utils/apiErr';
import { clearAwaitingFreshSetup } from '../../utils/freshSetup';
import { defaultAdminEntryPath } from '../../utils/roles';
import useAuthStore from '../../store/auth';
import { loadLoginUser } from './session';
import { AuthSubmit } from './AuthEditorialShell';
import { accountError, loginStep, type LoginResponse } from './accountApi';
import { accountCopy } from './accountCopy';

export interface Credentials { email: string; password: string; display_name?: string }

export function useLogin(options: { adminPath?: string; from?: string }) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const setAuth = useAuthStore(state => state.setAuth);
  const pending = useRef<AbortController | null>(null);
  const [loading, setLoading] = useState(false);
  const [challenge, setChallenge] = useState('');
  const [error, setError] = useState('');
  const [sessionOnly] = useState(() => {
    try { return sessionStorage.getItem('laiai_session_only') === '1'; } catch { return true; }
  });
  const [remember, setRemember] = useState(!sessionOnly);
  const copy = accountCopy(i18n.language);
  useEffect(() => () => pending.current?.abort(), []);

  const submit = async (endpoint: '/auth/login' | '/auth/2fa' | '/auth/init-admin', payload: object) => {
    if (pending.current) return;
    const controller = new AbortController();
    const { signal } = controller;
    pending.current = controller;
    setLoading(true);
    setError('');
    try {
      const response = await request.post<unknown, LoginResponse>(endpoint, payload, { ...SKIP_ERR, signal });
      const result = await loginStep(response, token => loadLoginUser(token, signal), Boolean(options.adminPath));
      if (signal.aborted) return;
      if (result.kind === 'challenge') {
        setChallenge(result.token);
        return;
      }
      if (result.kind === 'denied') {
        setChallenge('');
        setError(t('admin.not_admin'));
        return;
      }
      const initializing = endpoint === '/auth/init-admin';
      if (initializing) clearAwaitingFreshSetup();
      setAuth(result.user, result.token, !remember);
      message.success(t(initializing ? 'admin.init_success' : 'auth.login_success'));
      const next = options.adminPath ? defaultAdminEntryPath(options.adminPath, result.user) : options.from || '/dashboard';
      navigate(next, { replace: true });
    } catch (cause) {
      if (signal.aborted) return;
      const reason = accountError(cause, t('common.action_failed'));
      if (endpoint === '/auth/2fa' && reason !== 'invalid code') setChallenge('');
      if (reason === 'invalid credentials') setError(copy.invalidLogin);
      else if (reason === 'invalid code' || reason === 'invalid or expired 2fa session') setError(copy.invalidCode);
      else setError(reason);
    } finally {
      pending.current = null;
      if (!signal.aborted) setLoading(false);
    }
  };

  const login = (values: Credentials, initialize = false) => submit(initialize ? '/auth/init-admin' : '/auth/login', {
    email: values.email.trim(),
    password: values.password,
    ...(initialize ? { display_name: values.display_name?.trim() || 'Administrator' } : {}),
  });

  const errorText = error && <div className="auth-error" role="alert">{error}</div>;
  const rememberChoice = !sessionOnly && (
    <Checkbox className="auth-remember" checked={remember} disabled={loading}
      onChange={event => setRemember(event.target.checked)}>{copy.remember}</Checkbox>
  );
  const verification = challenge && (
    <Form key="twofa" layout="vertical" size="large" onFinish={({ code }: { code: string }) =>
      submit('/auth/2fa', { token: challenge, code: code.trim() })}>
      <Form.Item name="code" rules={[{ required: true, whitespace: true, message: t('auth.code_required') }]}>
        <Input
          autoComplete="one-time-code"
          aria-label={t('auth.twofa_title')}
          autoFocus
          prefix={<ShieldCheck size={18} />}
          placeholder={t('auth.totp_placeholder')}
        />
      </Form.Item>
      {errorText}
      <AuthSubmit loading={loading}>{t('auth.verify_2fa')}</AuthSubmit>
      <Button type="text" block className="auth-back" disabled={loading} onClick={() => {
        setChallenge('');
        setError('');
      }}>
        {t('auth.back_to_login')}
      </Button>
    </Form>
  );
  return { login, loading, errorText, verification, remember, rememberChoice };
}
