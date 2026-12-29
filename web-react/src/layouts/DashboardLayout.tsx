import React, { useEffect, useMemo, useState } from 'react';
import {
  Avatar,
  Badge,
  Button,
  ConfigProvider,
  Divider,
  Drawer,
  Dropdown,
  Grid,
  Layout,
  List,
  Menu,
  Popover,
  Select,
  Space,
  Tag,
  Tooltip,
  Typography,
  theme,
} from 'antd';
import type { MenuProps } from 'antd';
import {
  ApiOutlined,
  AuditOutlined,
  BellOutlined,
  BookOutlined,
  CloudServerOutlined,
  ControlOutlined,
  CreditCardOutlined,
  CustomerServiceOutlined,
  DashboardOutlined,
  DatabaseOutlined,
  DollarOutlined,
  ExperimentOutlined,
  FileTextOutlined,
  FundOutlined,
  GiftOutlined,
  GlobalOutlined,
  HomeOutlined,
  InfoCircleOutlined,
  KeyOutlined,
  LineChartOutlined,
  LogoutOutlined,
  MailOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MoonOutlined,
  NodeIndexOutlined,
  NotificationOutlined,
  PayCircleOutlined,
  PictureOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  ShopOutlined,
  SlidersOutlined,
  SunOutlined,
  SwapOutlined,
  TeamOutlined,
  UnorderedListOutlined,
  UserOutlined,
  VideoCameraOutlined,
  WalletOutlined,
} from '@ant-design/icons';
import { Outlet, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import useAuthStore from '../store/auth';
import useSettingsStore from '../store/settings';
import { useThemeStore } from '../store/theme';
import request, { coreApi } from '../utils/request';
import { LANG_NAME_MAP, persistUserLanguagePreference, resolveContentLang } from '../utils/language';
import { getAnnouncementDisplayTime } from '../utils/announcement';
import { formatApiDateTime } from '../utils/timedisplay';
import {
  UNIFIED_ROLE_META,
  canAccessAdminConsole,
  defaultAdminEntryPath,
  isFullAdminUser,
  isSupportOnlyUser,
  resolvePlatformRole,
} from '../utils/roles';
import { getSiderMenuTokens, solidAccent } from '../theme/tokens';
import LaiaiBrandMark from '../components/LaiaiBrandMark';
import type { Announcement } from '../types';

const { Header, Sider, Content } = Layout;
const { useBreakpoint } = Grid;

interface OrgOption {
  id: number;
  name: string;
  role?: string;
}

interface DashboardLayoutProps {
  mode: 'user' | 'admin';
}

export const DashboardLayout: React.FC<DashboardLayoutProps> = ({ mode }) => {
  const { token: antdToken } = theme.useToken();
  const { themeMode, toggleTheme } = useThemeStore();
  const { settings, fetchSettings } = useSettingsStore();
  const { user, setUser, setToken, logout } = useAuthStore();
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const screens = useBreakpoint();
  const isMobile =
    typeof screens.md === 'boolean'
      ? !screens.md
      : typeof window !== 'undefined' && window.innerWidth < 768;

  const [collapsed, setCollapsed] = useState(() =>
    typeof window !== 'undefined' ? window.innerWidth < 768 : false,
  );
  const [orgs, setOrgs] = useState<OrgOption[]>([]);

  useEffect(() => {
    if (isMobile) {
      setCollapsed(true);
    }
  }, [isMobile, location.pathname]);

  useEffect(() => {
    window.scrollTo(0, 0);
  }, [location.pathname, location.search]);
  const [switchingOrg, setSwitchingOrg] = useState(false);
  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [announceOpen, setAnnounceOpen] = useState(false);
  const [userPopoverOpen, setUserPopoverOpen] = useState(false);

  const adminPath = settings?.site?.admin_path || localStorage.getItem('laiai_admin_path') || 'admin';
  const siteName = settings?.site?.name || 'LAIAI';
  const platRole = resolvePlatformRole(user);
  const isFullAdmin = isFullAdminUser(user);
  const isSupportOnly = isSupportOnlyUser(user);
  const canAccessAdmin = canAccessAdminConsole(user);
  const roleBadge = UNIFIED_ROLE_META[platRole];
  const isLight = themeMode === 'light';
  const accent = solidAccent(isLight ? 'light' : 'dark');
  const siderMenuTokens = useMemo(() => getSiderMenuTokens(isLight ? 'light' : 'dark'), [isLight]);

  useEffect(() => {
    void fetchSettings();
  }, [fetchSettings]);

  useEffect(() => {
    let alive = true;
    request
      .get('/console/bootstrap')
      .then((res: any) => {
        if (!alive) return;
        if (res?.user) {
          setUser(res.user);
        }
        if (Array.isArray(res?.announcements)) {
          setAnnouncements(res.announcements);
        }
      })
      .catch(() => {
        request
          .get('/announcements/public')
          .then((list: any) => {
            if (alive && Array.isArray(list)) setAnnouncements(list);
          })
          .catch(() => {});
      });

    coreApi
      .get('/orgs')
      .then((res: any) => {
        if (!alive) return;
        const rows = Array.isArray(res?.orgs) ? res.orgs : Array.isArray(res) ? res : [];
        setOrgs(rows);
      })
      .catch(() => {});

    return () => {
      alive = false;
    };
  }, [setUser]);

  const handleSwitchOrg = async (orgId: number) => {
    if (!orgId || orgId === user?.org_id) return;
    setSwitchingOrg(true);
    try {
      const res: any = await coreApi.post('/auth/switch', { org_id: orgId });
      const nextTok = res?.token || res?.access_token;
      if (nextTok) {
        setToken(nextTok);
      }
      const boot: any = await request.get('/console/bootstrap');
      if (boot?.user) {
        setUser(boot.user);
      }
      window.location.reload();
    } catch {
      // handled by interceptor
    } finally {
      setSwitchingOrg(false);
    }
  };

  const handleLogout = () => {
    logout();
    navigate(mode === 'admin' ? `/${adminPath}` : '/login');
  };

  const userMenuItems: MenuProps['items'] = useMemo(
    () => [
      { key: '/dashboard', icon: <DashboardOutlined />, label: t('menu.dashboard', '概览') },
      { key: '/playground-2026/home', icon: <ExperimentOutlined />, label: t('menu.playground_2026', '创作中心') },
      { key: '/apikeys', icon: <KeyOutlined />, label: t('menu.apikeys', 'API 令牌') },
      {
        key: 'grp-user-logs',
        type: 'group',
        label: collapsed ? undefined : t('menu.usage_group', '日志与任务'),
        children: [
          { key: '/logs', icon: <UnorderedListOutlined />, label: t('menu.logs', '调用日志') },
          { key: '/task-logs', icon: <VideoCameraOutlined />, label: t('menu.task_logs', '异步任务') },
          { key: '/tickets', icon: <CustomerServiceOutlined />, label: t('menu.tickets', '客服工单') },
        ],
      },
      {
        key: 'grp-user-billing',
        type: 'group',
        label: collapsed ? undefined : t('menu.billing_group', '账务与组织'),
        children: [
          { key: '/wallet', icon: <WalletOutlined />, label: t('menu.wallet', '钱包与资金明细') },
          { key: '/team', icon: <TeamOutlined />, label: t('menu.team', '团队与 BYOK') },
          { key: '/profile', icon: <UserOutlined />, label: t('menu.profile', '个人设置') },
        ],
      },
      {
        key: 'grp-user-resources',
        type: 'group',
        label: collapsed ? undefined : t('menu.resources', '模型与文档'),
        children: [
          { key: '/home/models', icon: <ShopOutlined />, label: t('menu.marketplace', '模型广场') },
          { key: '/ark-video-monitor', icon: <VideoCameraOutlined />, label: t('menu.ark_video_monitor', '方舟视频监控') },
          { key: '/docs/quickstart/doc0003', icon: <BookOutlined />, label: t('menu.docs', '接口文档') },
        ],
      },
    ],
    [collapsed, t],
  );

  const adminBase = `/${adminPath}`;
  const adminMenuItems: MenuProps['items'] = useMemo(() => {
    const supportOnlyItems: MenuProps['items'] = [
      { key: `${adminBase}/tickets`, icon: <CustomerServiceOutlined />, label: t('menu.tickets', '客服工单') },
      { key: `${adminBase}/logs`, icon: <UnorderedListOutlined />, label: t('menu.admin_logs', '日志记录') },
      { key: `${adminBase}/task-logs`, icon: <VideoCameraOutlined />, label: t('menu.admin_task_logs', '任务列表') },
    ];
    if (isSupportOnly) {
      return supportOnlyItems;
    }
    return [
      { key: `${adminBase}/dashboard`, icon: <DashboardOutlined />, label: t('menu.admin_dashboard', '系统概览') },
      { key: `${adminBase}/apikeys`, icon: <KeyOutlined />, label: t('menu.tokens', '令牌管理') },
      ...supportOnlyItems,
      {
        key: 'sub-channels',
        icon: <CloudServerOutlined />,
        label: t('menu.channel_management', '渠道管理'),
        children: [
          { key: `${adminBase}/channels`, icon: <CloudServerOutlined />, label: t('menu.channel_list', '渠道列表') },
          { key: `${adminBase}/channel-configs`, icon: <SlidersOutlined />, label: t('menu.channel_configs', '渠道配置') },
          { key: `${adminBase}/payment-channels`, icon: <CreditCardOutlined />, label: t('admin.payment_channels', '支付通道') },
          { key: `${adminBase}/ark-monitor`, icon: <VideoCameraOutlined />, label: t('menu.ark_monitor', '火山方舟监控') },
          { key: `${adminBase}/volc-assets`, icon: <PictureOutlined />, label: t('menu.volc_assets', '火山素材转换') },
        ],
      },
      {
        key: 'sub-models',
        icon: <ApiOutlined />,
        label: t('menu.model_management', '模型管理'),
        children: [
          { key: `${adminBase}/models`, icon: <ApiOutlined />, label: t('menu.model_list', '模型列表') },
          { key: `${adminBase}/billing-rules`, icon: <DollarOutlined />, label: t('menu.billing_rules', '计费规则') },
          { key: `${adminBase}/forward-rules`, icon: <NodeIndexOutlined />, label: t('menu.forward_rules', '转发规则') },
        ],
      },
      {
        key: 'sub-marketing',
        icon: <NotificationOutlined />,
        label: t('menu.marketing_group', '营销通知'),
        children: [
          { key: `${adminBase}/marketing/announcements`, icon: <NotificationOutlined />, label: t('menu.announcements', '系统公告') },
          { key: `${adminBase}/marketing/redemptions`, icon: <GiftOutlined />, label: t('menu.redemptions', '兑换券管理') },
        ],
      },
      {
        key: 'sub-users',
        icon: <TeamOutlined />,
        label: t('menu.user_management', '用户管理'),
        children: [
          { key: `${adminBase}/users`, icon: <UserOutlined />, label: t('menu.user_list', '普通用户列表') },
          { key: `${adminBase}/admins`, icon: <SafetyCertificateOutlined />, label: t('menu.admin_list', '管理员列表') },
          { key: `${adminBase}/group-ratios`, icon: <DollarOutlined />, label: t('admin.group_ratios', '分组倍率') },
          { key: `${adminBase}/user-analytics`, icon: <LineChartOutlined />, label: t('menu.user_analytics', '用户数据分析') },
        ],
      },
      {
        key: 'sub-finance',
        icon: <FundOutlined />,
        label: t('menu.finance_management', '财务管理'),
        children: [
          { key: `${adminBase}/finance/recharges`, icon: <WalletOutlined />, label: t('menu.recharge_records', '充值与调账记录') },
          { key: `${adminBase}/finance/orders`, icon: <CreditCardOutlined />, label: t('menu.order_details', '充值订单明细') },
          { key: `${adminBase}/finance/analysis`, icon: <LineChartOutlined />, label: t('menu.finance_analysis', '财务数据分析') },
        ],
      },
      {
        key: 'sub-settings',
        icon: <SettingOutlined />,
        label: t('menu.site_settings', '站点设置'),
        children: [
          { key: `${adminBase}/settings`, icon: <SettingOutlined />, label: t('menu.system_settings', '基础与安全设置') },
          { key: `${adminBase}/playground-config`, icon: <ExperimentOutlined />, label: t('menu.playground_config', '创作中心配置') },
          { key: `${adminBase}/payment-settings`, icon: <PayCircleOutlined />, label: t('menu.payment_settings', '收款支付设置') },
          { key: `${adminBase}/message-notification`, icon: <MailOutlined />, label: t('menu.message_notification', '消息通知配置') },
          { key: `${adminBase}/oauth-settings`, icon: <SafetyCertificateOutlined />, label: t('menu.oauth_settings', '第三方登录(OAuth)') },
          { key: `${adminBase}/settings?tab=database`, icon: <DatabaseOutlined />, label: t('menu.database_settings', '存储设置') },
          { key: `${adminBase}/docs-manager`, icon: <FileTextOutlined />, label: t('admin.docs', 'API文档管理') },
          { key: `${adminBase}/audit-logs`, icon: <AuditOutlined />, label: t('admin.audit_logs', '审计日志') },
          { key: `${adminBase}/about`, icon: <InfoCircleOutlined />, label: t('menu.about', '关于系统') },
        ],
      },
    ];
  }, [adminBase, isSupportOnly, t]);

  const items = mode === 'admin' ? adminMenuItems : userMenuItems;

  const selectedKey = useMemo(() => {
    const p = location.pathname;
    if (mode === 'admin') {
      if (p.includes('/tickets')) return `${adminBase}/tickets`;
      if (p.includes('/dashboard')) return `${adminBase}/dashboard`;
      if (p.includes('/apikeys')) return `${adminBase}/apikeys`;
      if (p.includes('/task-logs')) return `${adminBase}/task-logs`;
      if (p.includes('/audit-logs')) return `${adminBase}/audit-logs`;
      if (p.includes('/logs')) return `${adminBase}/logs`;
      if (p.includes('/channel-configs')) return `${adminBase}/channel-configs`;
      if (p.includes('/payment-channels')) return `${adminBase}/payment-channels`;
      if (p.includes('/ark-monitor')) return `${adminBase}/ark-monitor`;
      if (p.includes('/volc-assets')) return `${adminBase}/volc-assets`;
      if (p.includes('/channels')) return `${adminBase}/channels`;
      if (p.includes('/billing-rules')) return `${adminBase}/billing-rules`;
      if (p.includes('/forward-rules')) return `${adminBase}/forward-rules`;
      if (p.includes('/models')) return `${adminBase}/models`;
      if (p.includes('/announcements')) return `${adminBase}/marketing/announcements`;
      if (p.includes('/marketing/redemptions')) return `${adminBase}/marketing/redemptions`;
      if (p.includes('/admins')) return `${adminBase}/admins`;
      if (p.includes('/user-analytics')) return `${adminBase}/user-analytics`;
      if (p.includes('/users')) return `${adminBase}/users`;
      if (p.includes('/group-ratios')) return `${adminBase}/group-ratios`;
      if (p.includes('/recharges') || p.includes('/finance/recharges')) return `${adminBase}/finance/recharges`;
      if (p.includes('/finance/orders')) return `${adminBase}/finance/orders`;
      if (p.includes('/finance/analysis')) return `${adminBase}/finance/analysis`;
      if (p.includes('/docs')) return `${adminBase}/docs-manager`;
      if (p.includes('/playground-config')) return `${adminBase}/playground-config`;
      if (p === `${adminBase}/settings`) {
        const tab = new URLSearchParams(location.search).get('tab');
        if (tab === 'database' || tab === 'storage' || tab === 'cleanup') {
          return `${adminBase}/settings?tab=database`;
        }
        return `${adminBase}/settings`;
      }
      return p;
    }
    if (p.startsWith('/dashboard')) return '/dashboard';
    if (p.startsWith('/tickets')) return '/tickets';
    if (p.startsWith('/task-logs')) return '/task-logs';
    if (p.startsWith('/logs')) return '/logs';
    return p;
  }, [adminBase, location.pathname, location.search, mode]);

  const activeSubKey = useMemo(() => {
    if (mode !== 'admin') return '';
    if (selectedKey.includes('/channels') || selectedKey.includes('/channel-configs') || selectedKey.includes('/payment-channels') || selectedKey.includes('/ark-monitor') || selectedKey.includes('/volc-assets')) {
      return 'sub-channels';
    }
    if (selectedKey.includes('/models') || selectedKey.includes('/billing-rules') || selectedKey.includes('/forward-rules')) {
      return 'sub-models';
    }
    if (selectedKey.includes('/marketing/')) return 'sub-marketing';
    if (
      selectedKey.includes('/users') ||
      selectedKey.includes('/admins') ||
      selectedKey.includes('/group-ratios') ||
      selectedKey.includes('/user-analytics')
    ) return 'sub-users';
    if (selectedKey.includes('/finance/')) return 'sub-finance';
    if (
      selectedKey.includes('/settings') ||
      selectedKey.includes('/playground-config') ||
      selectedKey.includes('/payment-settings') ||
      selectedKey.includes('/message-notification') ||
      selectedKey.includes('/oauth-settings') ||
      selectedKey.includes('/docs-manager') ||
      selectedKey.includes('/audit-logs') ||
      selectedKey.includes('/about')
    ) {
      return 'sub-settings';
    }
    return '';
  }, [mode, selectedKey]);

  const [openKeys, setOpenKeys] = useState<string[]>(() => (activeSubKey ? [activeSubKey] : []));

  useEffect(() => {
    if (activeSubKey) {
      setOpenKeys((prev) => (prev.includes(activeSubKey) ? prev : [...prev, activeSubKey]));
    }
  }, [activeSubKey]);

  const activeLangCode = resolveContentLang(i18n.language);
  const langMenu: MenuProps['items'] = Object.entries(LANG_NAME_MAP).map(([code, label]) => ({
    key: code,
    label,
    onClick: () => {
      persistUserLanguagePreference(code);
      void i18n.changeLanguage(code === 'zh-TW' ? 'zhTW' : code);
    },
  }));

  const outletCtx = useMemo(
    () => ({
      announcements,
      notifyConsolePageReady: () => {},
    }),
    [announcements],
  );

  return (
    <Layout className="laiai-console-shell" style={{ minHeight: '100dvh', background: antdToken.colorBgLayout, overflowX: 'hidden' }}>
      <Sider
        className="custom-sider"
        theme={isLight ? 'light' : 'dark'}
        collapsible
        collapsed={collapsed}
        onCollapse={setCollapsed}
        trigger={null}
        width={244}
        collapsedWidth={isMobile ? 0 : 68}
        style={{
          background: antdToken.colorBgContainer,
          borderRight: isMobile && collapsed ? 'none' : `1px solid ${antdToken.colorBorderSecondary}`,
          position: isMobile ? 'fixed' : 'sticky',
          left: 0,
          top: 0,
          bottom: isMobile ? 0 : undefined,
          height: isMobile ? '100dvh' : '100vh',
          overflowY: isMobile && collapsed ? 'hidden' : 'auto',
          zIndex: isMobile ? 1050 : 10,
          boxShadow: isMobile && !collapsed ? '4px 0 24px rgba(0, 0, 0, 0.22)' : 'none',
        }}
      >
        <div
          onClick={() => {
            navigate(mode === 'admin' ? `${adminBase}/dashboard` : '/dashboard');
            if (isMobile) setCollapsed(true);
          }}
          style={{
            height: isMobile ? 48 : 60,
            padding: collapsed ? '0 14px' : '0 18px',
            display: 'flex',
            alignItems: 'center',
            justifyContent: collapsed ? 'center' : 'flex-start',
            gap: 10,
            cursor: 'pointer',
            borderBottom: `1px solid ${antdToken.colorBorderSecondary}`,
          }}
        >
          {settings?.site?.logo ? (
            <img
              src={settings.site.logo}
              alt={siteName}
              style={{ width: 24, height: 24, objectFit: 'contain', borderRadius: 6, flexShrink: 0 }}
            />
          ) : (
            <LaiaiBrandMark size={24} />
          )}
          {!collapsed && (
            <Typography.Text strong ellipsis style={{ fontSize: 16, fontWeight: 700, letterSpacing: '-0.02em', minWidth: 0 }}>
              {siteName}
            </Typography.Text>
          )}
        </div>

        {isMobile && !collapsed && orgs.length > 1 && (
          <div style={{ padding: '10px 12px', borderBottom: `1px solid ${antdToken.colorBorderSecondary}` }}>
            <Select
              size="small"
              loading={switchingOrg}
              value={user?.org_id}
              onChange={(val) => {
                void handleSwitchOrg(val);
              }}
              style={{ width: '100%' }}
              suffixIcon={<SwapOutlined />}
              options={orgs.map((o: any) => ({
                value: o.org_id ?? o.id,
                label: o.name,
              }))}
            />
          </div>
        )}

        <div style={{ flex: 1, minHeight: 0, overflowY: 'auto', overflowX: 'hidden' }}>
          <ConfigProvider theme={{ components: { Menu: siderMenuTokens } }}>
            <Menu
              theme={isLight ? 'light' : 'dark'}
              mode="inline"
              selectedKeys={[selectedKey]}
              openKeys={collapsed ? undefined : openKeys}
              onOpenChange={(keys) => setOpenKeys(keys)}
              items={items}
              onClick={({ key }) => {
                if (typeof key === 'string' && key.startsWith('/')) {
                  navigate(key);
                  if (isMobile) setCollapsed(true);
                }
              }}
              style={{ borderInlineEnd: 'none', padding: '8px 4px', background: 'transparent' }}
            />
          </ConfigProvider>
        </div>
      </Sider>

      {isMobile && !collapsed && (
        <div
          aria-hidden="true"
          onClick={() => setCollapsed(true)}
          style={{
            position: 'fixed',
            inset: 0,
            background: 'rgba(0, 0, 0, 0.45)',
            zIndex: 1040,
          }}
        />
      )}

      <Layout style={{ background: antdToken.colorBgLayout, minWidth: 0 }}>
        <Header
          className="dashboard-top-nav-glass"
          style={{
            height: isMobile ? 48 : 60,
            lineHeight: 'normal',
            padding: isMobile ? '0 8px 0 10px' : '0 20px',
            gap: isMobile ? 6 : 12,
            background: isLight ? 'rgba(255, 255, 255, 0.88)' : 'rgba(18, 18, 20, 0.84)',
            borderBottom: `1px solid ${antdToken.colorBorderSecondary}`,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            position: 'sticky',
            top: 0,
            zIndex: 40,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: isMobile ? 6 : 10, minWidth: 0, flexShrink: 1, overflow: 'hidden' }}>
            <Button
              type="text"
              aria-label={t('menu.toggle_sidebar', '切换侧栏')}
              icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={() => setCollapsed((v) => !v)}
              style={isMobile ? { width: 32, height: 32, padding: 0, flexShrink: 0 } : { flexShrink: 0 }}
            />
            {isMobile ? (
              <div
                role="button"
                tabIndex={0}
                onClick={() => navigate(mode === 'admin' ? `${adminBase}/dashboard` : '/dashboard')}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    navigate(mode === 'admin' ? `${adminBase}/dashboard` : '/dashboard');
                  }
                }}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 6,
                  minWidth: 0,
                  overflow: 'hidden',
                  cursor: 'pointer',
                }}
              >
                {settings?.site?.logo ? (
                  <img
                    src={settings.site.logo}
                    alt={siteName}
                    style={{ width: 20, height: 20, objectFit: 'contain', borderRadius: 4, flexShrink: 0 }}
                  />
                ) : (
                  <LaiaiBrandMark size={20} />
                )}
                <Typography.Text strong ellipsis style={{ fontSize: 15, fontWeight: 700, letterSpacing: '-0.02em', minWidth: 0 }}>
                  {siteName}
                </Typography.Text>
              </div>
            ) : (
              <Space size={8}>
                <Button type="text" icon={<HomeOutlined />} onClick={() => navigate('/home')}>
                  {t('menu.portal_home', '首页')}
                </Button>
                <Button type="text" icon={<ShopOutlined />} onClick={() => navigate('/home/models')}>
                  {t('menu.marketplace', '模型广场')}
                </Button>
                <Button type="text" icon={<BookOutlined />} onClick={() => navigate('/docs/quickstart/doc0003')}>
                  {t('menu.docs', '接口文档')}
                </Button>
                {canAccessAdmin && (
                  <Button
                    type="default"
                    size="small"
                    icon={<ControlOutlined />}
                    onClick={() =>
                      navigate(mode === 'admin' ? '/dashboard' : defaultAdminEntryPath(adminPath, user))
                    }
                  >
                    {mode === 'admin'
                      ? t('menu.back_user_console', '用户控制台')
                      : isSupportOnly
                        ? t('menu.enter_support_admin', '客服工作台')
                        : t('menu.enter_admin', '管理后台')}
                  </Button>
                )}
              </Space>
            )}
          </div>

          <Space size={isMobile ? 2 : 10} style={{ flexShrink: 0 }}>
            {isMobile && (
              <>
                <Button
                  type="text"
                  aria-label={t('menu.marketplace', '模型广场')}
                  title={t('menu.marketplace', '模型广场')}
                  icon={<ShopOutlined />}
                  onClick={() => navigate('/home/models')}
                  style={{ width: 32, height: 32, padding: 0 }}
                />
                <Button
                  type="text"
                  aria-label={t('menu.docs', '接口文档')}
                  title={t('menu.docs', '接口文档')}
                  icon={<BookOutlined />}
                  onClick={() => navigate('/docs/quickstart/doc0003')}
                  style={{ width: 32, height: 32, padding: 0 }}
                />
              </>
            )}

            {!isMobile && orgs.length > 1 && (
              <Select
                size="small"
                loading={switchingOrg}
                value={user?.org_id}
                onChange={handleSwitchOrg}
                style={{ minWidth: 150 }}
                suffixIcon={<SwapOutlined />}
                options={orgs.map((o: any) => ({
                  value: o.org_id ?? o.id,
                  label: o.name,
                }))}
              />
            )}

            <Tooltip title={t('menu.announcements', '系统公告')}>
              <Badge count={announcements.length} size="small" offset={[-4, 4]}>
                <Button
                  type="text"
                  aria-label={t('menu.announcements', '系统公告')}
                  icon={<BellOutlined />}
                  onClick={() => setAnnounceOpen(true)}
                  style={isMobile ? { width: 32, height: 32, padding: 0 } : undefined}
                />
              </Badge>
            </Tooltip>

            <Tooltip title={isLight ? t('theme.dark', '深色模式') : t('theme.light', '浅色模式')}>
              <Button
                type="text"
                aria-label={isLight ? t('theme.dark', '深色模式') : t('theme.light', '浅色模式')}
                icon={isLight ? <MoonOutlined /> : <SunOutlined />}
                onClick={toggleTheme}
                style={isMobile ? { width: 32, height: 32, padding: 0 } : undefined}
              />
            </Tooltip>

            <Dropdown menu={{ items: langMenu, selectable: true, selectedKeys: [activeLangCode] }} placement="bottomRight">
              <Button
                type="text"
                aria-label={t('header.language', '切换语言')}
                icon={<GlobalOutlined />}
                style={isMobile ? { width: 32, height: 32, padding: 0 } : undefined}
              />
            </Dropdown>

            <Popover
              open={userPopoverOpen}
              onOpenChange={setUserPopoverOpen}
              trigger="click"
              placement="bottomRight"
              arrow={false}
              content={
                <div style={{ width: 'min(268px, calc(100vw - 24px))', padding: 4 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 12, paddingBottom: 10 }}>
                    <Avatar
                      size={44}
                      src={user?.avatar || undefined}
                      style={{ backgroundColor: accent.background, color: accent.color, fontWeight: 600, flexShrink: 0 }}
                    >
                      {(user?.nickname || user?.username || user?.email || 'U').slice(0, 1).toUpperCase()}
                    </Avatar>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                        <Typography.Text strong style={{ fontSize: 15, maxWidth: 132 }} ellipsis>
                          {user?.nickname || user?.username || user?.email || 'User'}
                        </Typography.Text>
                        <Tag color={roleBadge.color} style={{ margin: 0, fontSize: 11, lineHeight: '18px' }}>
                          {roleBadge.label}
                          {isSupportOnly ? ' (只读)' : ''}
                        </Tag>
                      </div>
                      {user?.email && user.email !== (user?.nickname || user?.username) && (
                        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }} ellipsis>
                          {user.email}
                        </Typography.Text>
                      )}
                      <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
                        UID: {user?.uid || user?.id || '-'}
                      </Typography.Text>
                    </div>
                  </div>
                  {isMobile && orgs.length > 1 && (
                    <>
                      <Divider style={{ margin: '4px 0 8px' }} />
                      <div style={{ padding: '0 4px 6px' }}>
                        <Typography.Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 4 }}>
                          {t('menu.current_org', '当前组织')}
                        </Typography.Text>
                        <Select
                          size="small"
                          loading={switchingOrg}
                          value={user?.org_id}
                          onChange={(val) => {
                            setUserPopoverOpen(false);
                            void handleSwitchOrg(val);
                          }}
                          style={{ width: '100%' }}
                          suffixIcon={<SwapOutlined />}
                          options={orgs.map((o: any) => ({
                            value: o.org_id ?? o.id,
                            label: o.name,
                          }))}
                        />
                      </div>
                    </>
                  )}
                  <Divider style={{ margin: '4px 0 6px' }} />
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                    {isMobile && (
                      <Button
                        type="text"
                        block
                        icon={<HomeOutlined />}
                        style={{ justifyContent: 'flex-start' }}
                        onClick={() => {
                          setUserPopoverOpen(false);
                          navigate('/home');
                        }}
                      >
                        {t('menu.portal_home', '返回官网首页')}
                      </Button>
                    )}
                    <Button
                      type="text"
                      block
                      icon={<UserOutlined />}
                      style={{ justifyContent: 'flex-start' }}
                      onClick={() => {
                        setUserPopoverOpen(false);
                        navigate('/profile');
                      }}
                    >
                      {t('menu.profile_settings', '账号详情与设置')}
                    </Button>
                    {mode === 'user' && (
                      <Button
                        type="text"
                        block
                        icon={<WalletOutlined />}
                        style={{ justifyContent: 'flex-start' }}
                        onClick={() => {
                          setUserPopoverOpen(false);
                          navigate('/wallet');
                        }}
                      >
                        {t('menu.wallet_ledger', '钱包流水')}
                      </Button>
                    )}
                    {canAccessAdmin && (
                      <Button
                        type="text"
                        block
                        icon={<ControlOutlined />}
                        style={{ justifyContent: 'flex-start' }}
                        onClick={() => {
                          setUserPopoverOpen(false);
                          navigate(mode === 'admin' ? '/dashboard' : defaultAdminEntryPath(adminPath, user));
                        }}
                      >
                        {mode === 'admin'
                          ? t('menu.back_user_console', '返回用户控制台')
                          : isSupportOnly
                            ? t('menu.enter_support_admin', '进入客服工作台')
                            : t('menu.enter_admin', '进入管理后台')}
                      </Button>
                    )}
                    <Divider style={{ margin: '6px 0' }} />
                    <Button
                      type="text"
                      danger
                      block
                      icon={<LogoutOutlined />}
                      style={{ justifyContent: 'flex-start' }}
                      onClick={() => {
                        setUserPopoverOpen(false);
                        handleLogout();
                      }}
                    >
                      {t('menu.logout', '退出登录')}
                    </Button>
                  </div>
                </div>
              }
            >
              <div
                role="button"
                tabIndex={0}
                aria-label="User details"
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: isMobile ? 2 : 3,
                  borderRadius: '50%',
                  cursor: 'pointer',
                }}
              >
                <Avatar
                  size={isMobile ? 28 : 32}
                  src={user?.avatar || undefined}
                  style={{ backgroundColor: accent.background, color: accent.color, fontWeight: 600, flexShrink: 0 }}
                >
                  {(user?.nickname || user?.username || user?.email || 'U').slice(0, 1).toUpperCase()}
                </Avatar>
              </div>
            </Popover>
          </Space>
        </Header>

        <Content style={{ padding: isMobile ? '8px 10px 16px' : 16, width: '100%', minWidth: 0, overflowX: 'hidden' }}>
          <Outlet context={outletCtx} />
        </Content>
      </Layout>

      <Drawer
        title={t('menu.announcements', '系统公告')}
        open={announceOpen}
        onClose={() => setAnnounceOpen(false)}
        size={420}
        styles={isMobile ? { wrapper: { width: '100vw', maxWidth: '100vw' } } : undefined}
      >
        <List
          dataSource={announcements}
          locale={{ emptyText: t('common.no_announcements', '暂无公告') }}
          renderItem={(item) => (
            <List.Item>
              <List.Item.Meta
                title={
                  <Space>
                    {item.is_pinned ? <Tag color="indigo">{t('menu.pinned', '置顶')}</Tag> : null}
                    <Typography.Text strong>{item.title}</Typography.Text>
                  </Space>
                }
                description={
                  <div>
                    <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 6 }}>
                      {item.content}
                    </Typography.Paragraph>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {formatApiDateTime(getAnnouncementDisplayTime(item))}
                    </Typography.Text>
                  </div>
                }
              />
            </List.Item>
          )}
        />
      </Drawer>
    </Layout>
  );
};

export default DashboardLayout;
