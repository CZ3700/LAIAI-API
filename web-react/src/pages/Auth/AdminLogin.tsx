import React, { useEffect, useState } from 'react';
import { Alert, Button, Form, Input, Spin, message } from 'antd';
import { LockOutlined, MailOutlined, UserOutlined } from '@ant-design/icons';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import request from '../../utils/request';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { clearAwaitingFreshSetup, fetchAdminInitStatus } from '../../utils/freshSetup';
import { canAccessAdminConsole, defaultAdminEntryPath } from '../../utils/roles';
import AuthEditorialShell from './AuthEditorialShell';

export const AdminLogin: React.FC = () => {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { setAuth } = useAuthStore();
  const { settings } = useSettingsStore();

  const [initialized, setInitialized] = useState<boolean>(true);
  const [checking, setChecking] = useState(true);
  const [loading, setLoading] = useState(false);

  const adminPath = settings?.site?.admin_path || 'admin';

  useEffect(() => {
    fetchAdminInitStatus()
      .then((init) => setInitialized(init))
      .catch(() => setInitialized(true))
      .finally(() => setChecking(false));
  }, []);

  const onFinish = async (values: { email: string; password: string; display_name?: string }) => {
    setLoading(true);
    try {
      if (!initialized) {
        const res: any = await request.post('/auth/init-admin', {
          email: values.email.trim(),
          password: values.password,
          display_name: values.display_name?.trim() || 'Administrator',
        });
        if (res?.token) {
          clearAwaitingFreshSetup();
          setAuth(res.user ?? null, res.token);
          message.success(t('admin.init_success', '超级管理员初始化成功'));
          navigate(`/${adminPath}/dashboard`, { replace: true });
        }
        return;
      }

      const res: any = await request.post('/auth/login', {
        email: values.email.trim(),
        password: values.password,
      });
      if (res?.token) {
        const u = res.user;
        if (!canAccessAdminConsole(u)) {
          message.error(t('admin.not_admin', '该账号没有管理后台权限'));
          return;
        }
        setAuth(u, res.token);
        message.success(t('auth.login_success', '登录成功'));
        navigate(defaultAdminEntryPath(adminPath, u), { replace: true });
      }
    } catch {
      // handled
    } finally {
      setLoading(false);
    }
  };

  return (
    <AuthEditorialShell
      title={initialized ? t('admin.login_title', '管理后台登录') : t('admin.init_title', '初始化超级管理员')}
      subtitle={
        initialized
          ? t('admin.login_subtitle', '使用管理员邮箱与密码进入平台控制台')
          : t('admin.init_hint', '检测到平台尚未创建管理员账号，请创建首个超级管理员。')
      }
      asideBadge="ADMIN CONSOLE"
      asideHeadline={t('admin.aside_headline', '高可用调度与企业级治理控制台')}
      asideDescription={t(
        'admin.aside_desc',
        '统一管理多云上游渠道、模型计费规则、组织财务账本与实时拨测监控。',
      )}
      bottomSlot={
        <Link to="/login" className="auth-accent-link">
          {t('admin.back_user_login', '返回用户登录')}
        </Link>
      }
    >
      {checking ? (
        <div style={{ display: 'flex', justifyContent: 'center', padding: '48px 0' }}>
          <Spin size="large" />
        </div>
      ) : (
        <>
          {!initialized && (
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: 16 }}
              title={t('admin.init_hint', '检测到平台尚未创建管理员账号，请创建首个超级管理员。')}
            />
          )}

          <Form layout="vertical" onFinish={onFinish} size="large">
            {!initialized && (
              <Form.Item name="display_name" label={t('auth.display_name', '管理员名称')} initialValue="Administrator">
                <Input prefix={<UserOutlined />} />
              </Form.Item>
            )}
            <Form.Item
              name="email"
              label={t('auth.email', '管理员邮箱')}
              rules={[{ required: true, message: t('auth.email_required', '请输入邮箱') }]}
            >
              <Input prefix={<MailOutlined />} placeholder="admin@company.com" autoComplete="email" />
            </Form.Item>
            <Form.Item
              name="password"
              label={t('auth.password', '密码')}
              rules={[{ required: true, message: t('auth.password_required', '请输入密码') }]}
            >
              <Input.Password prefix={<LockOutlined />} placeholder={t('auth.login_password_placeholder', '请输入密码')} autoComplete="current-password" />
            </Form.Item>
            <Button type="primary" htmlType="submit" loading={loading} block>
              {initialized ? t('admin.enter', '进入管理后台') : t('admin.create_superadmin', '创建并登录')}
            </Button>
          </Form>
        </>
      )}
    </AuthEditorialShell>
  );
};

export default AdminLogin;
