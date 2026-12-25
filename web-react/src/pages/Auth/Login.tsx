import React, { useEffect, useState } from 'react';
import { Button, Form, Input, Space, message } from 'antd';
import { LockOutlined, MailOutlined, SafetyCertificateOutlined } from '@ant-design/icons';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import useAuthStore from '../../store/auth';
import AuthEditorialShell from './AuthEditorialShell';

export const Login: React.FC = () => {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const { setAuth } = useAuthStore();

  const [loading, setLoading] = useState(false);
  const [twofaToken, setTwofaToken] = useState<string | null>(null);
  const [totpCode, setTotpCode] = useState('');

  const from = (location.state as { from?: string } | null)?.from || '/dashboard';

  useEffect(() => {
    const params = new URLSearchParams(location.search);
    if (params.get('impersonate') !== '1') return;
    const handoffKey = params.get('handoff');
    if (!handoffKey) return;
    let tok = sessionStorage.getItem(handoffKey);
    if (!tok) {
      tok = localStorage.getItem(handoffKey);
      if (tok) {
        sessionStorage.setItem(handoffKey, tok);
        localStorage.removeItem(handoffKey);
      }
    }
    if (!tok) {
      message.error(t('auth.impersonate_expired', '模拟登录凭证已失效，请重新从后台发起'));
      return;
    }
    let cancelled = false;
    setLoading(true);
    setAuth(null, tok, true);
    request
      .get('/console/bootstrap')
      .then((boot: any) => {
        if (cancelled) return;
        sessionStorage.removeItem(handoffKey);
        if (boot?.user) {
          setAuth(boot.user, tok, true);
        }
        message.success(t('auth.impersonate_success', '已切换至模拟登录用户视图（仅当前标签页有效）'));
        navigate('/dashboard', { replace: true });
      })
      .catch(() => {
        if (!cancelled) {
          sessionStorage.removeItem(handoffKey);
          message.error(t('auth.impersonate_failed', '模拟登录会话加载失败'));
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [location.search, navigate, setAuth, t]);

  const onFinish = async (values: { email: string; password: string }) => {
    setLoading(true);
    try {
      const res: any = await request.post('/auth/login', {
        email: values.email.trim(),
        password: values.password,
      });
      if (res?.requires_2fa && res?.token) {
        setTwofaToken(res.token);
        message.info(t('auth.enter_2fa', '请输入两步验证码'));
        return;
      }
      if (res?.token) {
        setAuth(res.user ?? null, res.token);
        message.success(t('auth.login_success', '登录成功'));
        navigate(from, { replace: true });
      }
    } catch {
      // handled by interceptor
    } finally {
      setLoading(false);
    }
  };

  const onVerify2FA = async () => {
    if (!twofaToken || !totpCode.trim()) return;
    setLoading(true);
    try {
      const res: any = await request.post('/auth/2fa', {
        token: twofaToken,
        code: totpCode.trim(),
      });
      const tok = res?.access_token || res?.token;
      if (tok) {
        setAuth(res.user ?? null, tok);
        const boot: any = await request.get('/console/bootstrap');
        if (boot?.user) {
          setAuth(boot.user, tok);
        }
        message.success(t('auth.login_success', '登录成功'));
        navigate(from, { replace: true });
      }
    } catch {
      // handled by interceptor
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthEditorialShell
      title={!twofaToken ? t('auth.sign_in', '登录') : t('auth.twofa_title', '两步验证')}
      subtitle={
        !twofaToken
          ? t('auth.login_subtitle', '使用邮箱和密码登录您的账户')
          : t('auth.enter_2fa', '请输入两步验证码完成登录')
      }
      bottomSlot={
        <>
          {t('auth.no_account', '还没有账号？')}{' '}
          <Link to="/register" className="auth-accent-link">
            {t('auth.register_now', '立即注册')}
          </Link>
        </>
      }
    >
      {!twofaToken ? (
        <Form layout="vertical" onFinish={onFinish} size="large">
          <Form.Item
            name="email"
            label={t('auth.email', '邮箱')}
            rules={[{ required: true, message: t('auth.email_required', '请输入邮箱') }]}
          >
            <Input prefix={<MailOutlined />} placeholder="you@example.com" autoComplete="email" />
          </Form.Item>
          <Form.Item
            name="password"
            label={t('auth.password', '密码')}
            rules={[{ required: true, message: t('auth.password_required', '请输入密码') }]}
          >
            <Input.Password prefix={<LockOutlined />} placeholder={t('auth.login_password_placeholder', '请输入密码')} autoComplete="current-password" />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={loading} block>
            {t('auth.sign_in', '登录')}
          </Button>
        </Form>
      ) : (
        <Space orientation="vertical" size={12} style={{ width: '100%' }}>
          <Input
            size="large"
            prefix={<SafetyCertificateOutlined />}
            placeholder={t('auth.totp_placeholder', '输入 6 位 TOTP 或恢复码')}
            value={totpCode}
            onChange={(e) => setTotpCode(e.target.value)}
            onPressEnter={onVerify2FA}
          />
          <Button type="primary" size="large" loading={loading} block onClick={onVerify2FA}>
            {t('auth.verify_2fa', '验证并登录')}
          </Button>
          <Button type="text" block onClick={() => setTwofaToken(null)}>
            {t('common.back', '返回')}
          </Button>
        </Space>
      )}
    </AuthEditorialShell>
  );
};

export default Login;
