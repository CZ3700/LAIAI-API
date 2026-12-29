import { preferences } from '../../utils/preferences';
import React, { useEffect, useState } from 'react';
import { Form, Input, Spin } from 'antd';
import { ArrowLeft, LockKeyhole, Mail, UserRound } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import useSettingsStore from '../../store/settings';
import { fetchAdminInitStatus } from '../../utils/freshSetup';
import AuthEditorialShell, { AuthSubmit } from './AuthEditorialShell';
import { useLogin, type Credentials } from './useLogin';

export const AdminLogin: React.FC = () => {
  const { t } = useTranslation();
  const { settings } = useSettingsStore();

  const [initialized, setInitialized] = useState<boolean>(true);
  const [checking, setChecking] = useState(true);
  const adminPath = settings?.site?.admin_path || preferences.getItem('laiai_admin_path') || 'admin';
  const { login, loading, errorText, verification, rememberChoice } = useLogin({ adminPath });

  useEffect(() => {
    fetchAdminInitStatus()
      .then((init) => setInitialized(init))
      .catch(() => setInitialized(true))
      .finally(() => setChecking(false));
  }, []);

  return (
    <AuthEditorialShell
      admin
      title={verification ? t('auth.twofa_title') : initialized ? t('admin.login_title') : t('admin.init_title')}
      subtitle={verification ? t('auth.twofa_hint') : initialized ? t('admin.login_subtitle') : t('admin.init_hint')}
      bottomSlot={
        <Link to="/login">
          <ArrowLeft size={15} aria-hidden />
          {t('admin.back_user_login')}
        </Link>
      }
    >
      {checking ? (
        <div className="auth-checking"><Spin /></div>
      ) : verification || (
        <Form key="login" layout="vertical" onFinish={(values: Credentials) => login(values, !initialized)} size="large">
          {!initialized && (
            <Form.Item name="display_name" label={t('auth.display_name')}>
              <Input prefix={<UserRound size={17} />} placeholder={t('menu.role_admin')} />
            </Form.Item>
          )}
          <Form.Item
            name="email"
            label={t('auth.email')}
            rules={[{ required: true, message: t('auth.email_required') }]}
          >
            <Input inputMode="email" prefix={<Mail size={17} />} placeholder="admin@company.com" autoComplete="email" />
          </Form.Item>
          <Form.Item
            name="password"
            label={t('auth.password')}
            rules={[{ required: true, message: t('auth.password_required') }]}
          >
            <Input.Password
              prefix={<LockKeyhole size={17} />}
              placeholder={t('auth.login_password_placeholder')}
              autoComplete={initialized ? 'current-password' : 'new-password'}
            />
          </Form.Item>
          {initialized && rememberChoice}
          {errorText}
          <AuthSubmit loading={loading}>
            {initialized ? t('admin.enter') : t('admin.create_superadmin')}
          </AuthSubmit>
        </Form>
      )}
    </AuthEditorialShell>
  );
};

export default AdminLogin;
