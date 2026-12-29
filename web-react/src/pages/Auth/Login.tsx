import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Button, Form, Input, Spin, message } from 'antd';
import { LockKeyhole, Mail } from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';
import { SKIP_ERR } from '../../utils/apiErr';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import AuthEditorialShell, { AuthSubmit } from './AuthEditorialShell';
import { loginStep, oauthProviders, oauthReturn, providerLabels, type OAuthProvider } from './accountApi';
import { useLogin, type Credentials } from './useLogin';
import { loadLoginUser } from './session';

const oauthReturnKey = 'laiai_oauth_return';

function OAuthLinks({ from, remember }: { from: string; remember: boolean }) {
  const [providers, setProviders] = useState<OAuthProvider[]>([]);
  const lookup = useRef<Promise<OAuthProvider[]> | null>(null);
  useEffect(() => {
    let active = true;
    lookup.current ??= coreApi.get<unknown, { providers?: string[] }>('/auth/oauth', { ...SKIP_ERR, timeout: 8000 })
      .then(oauthProviders).catch(() => []);
    void lookup.current.then(available => { if (active) setProviders(available); });
    return () => { active = false; };
  }, []);
  if (!providers.length) return null;
  return (
    <div className="auth-providers">
      {providers.map(name => (
        <Button key={name} href={coreApi.getUri({ url: `/auth/oauth/${name}/start` })}
          onClick={() => {
            try { sessionStorage.setItem(oauthReturnKey, JSON.stringify({ from, remember })); } catch { /* Default to this tab. */ }
          }}>
          {providerLabels[name]}
        </Button>
      ))}
    </div>
  );
}

async function readHandoff(oauth: boolean, query: string) {
  const params = new URLSearchParams(query);
  let token = '';
  let destination = oauthReturn(null);
  if (oauth) {
    token = params.get('token') || '';
    try {
      destination = oauthReturn(sessionStorage.getItem(oauthReturnKey));
      sessionStorage.removeItem(oauthReturnKey);
    } catch { /* Storage is optional for the return path. */ }
  } else {
    const key = params.get('handoff');
    if (key?.startsWith('imp_handoff_')) {
      token = sessionStorage.getItem(key) || localStorage.getItem(key) || '';
      sessionStorage.removeItem(key);
      localStorage.removeItem(key);
    }
  }
  if (!token) return null;
  const session = await loginStep({ token }, loadLoginUser);
  return session.kind === 'session' ? { ...session, ...destination } : null;
}

function LoginHandoff({ oauth }: { oauth: boolean }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const setAuth = useAuthStore(state => state.setAuth);
  const pending = useRef<{ key: string; result: ReturnType<typeof readHandoff> } | null>(null);

  useLayoutEffect(() => {
    let active = true;
    // Strip callback parameters before rendering the portal or loading any user data.
    if (pending.current?.key !== location.key) {
      window.history.replaceState(window.history.state, '', '/login');
      pending.current = { key: location.key, result: readHandoff(oauth, location.search) };
    }
    void pending.current.result.then(session => {
      if (!active) return;
      if (!session) {
        message.error(t(oauth ? 'common.action_failed' : 'auth.impersonate_expired'));
        navigate('/login', { replace: true });
        return;
      }
      setAuth(session.user, session.token, session.sessionOnly);
      message.success(t(oauth ? 'auth.login_success' : 'auth.impersonate_success'));
      navigate(session.target, { replace: true });
    }).catch(() => {
      if (!active) return;
      message.error(t(oauth ? 'common.fetch_failed' : 'auth.impersonate_failed'));
      navigate('/login', { replace: true });
    });
    return () => { active = false; };
  }, [location.key, location.search, navigate, oauth, setAuth, t]);

  return <div className="auth-checking"><Spin /></div>;
}

export const Login: React.FC = () => {
  const { t } = useTranslation();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from || '/dashboard';
  const { loading, login, errorText, verification, remember, rememberChoice } = useLogin({ from });
  const canRegister = useSettingsStore(state => state.settings?.registration?.enable_email_registration !== false);
  const oauth = location.pathname === '/oauth';
  if (oauth || new URLSearchParams(location.search).get('impersonate') === '1') return <LoginHandoff oauth={oauth} />;

  return (
    <AuthEditorialShell
      title={verification ? t('auth.twofa_title') : t('auth.login_title')}
      subtitle={verification ? t('auth.twofa_hint') : canRegister && (
        <>
          {t('auth.no_account')}{' '}
          <Link to="/register" state={{ from }}>{t('auth.register_now')}</Link>
        </>
      )}
    >
      {verification || (
        <>
          <Form key="login" layout="vertical" onFinish={(values: Credentials) => login(values)} size="large">
            <Form.Item
              name="email"
              label={t('auth.email')}
              rules={[{ required: true, whitespace: true, message: t('auth.email_required') }]}
            >
              <Input inputMode="email" prefix={<Mail size={17} />} placeholder="you@example.com" autoComplete="email" />
            </Form.Item>
            <Form.Item
              name="password"
              label={t('auth.password')}
              rules={[{ required: true, message: t('auth.password_required') }]}
            >
              <Input.Password prefix={<LockKeyhole size={17} />} placeholder={t('auth.login_password_placeholder')} autoComplete="current-password" />
            </Form.Item>
            {rememberChoice}
            {errorText}
            <AuthSubmit loading={loading}>{t('auth.sign_in')}</AuthSubmit>
          </Form>
          <OAuthLinks from={from} remember={remember} />
        </>
      )}
    </AuthEditorialShell>
  );
};

export default Login;
