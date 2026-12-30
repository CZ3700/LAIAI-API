import { preferences } from '../utils/preferences';
import React, { useEffect, useMemo, useState } from 'react';
import {
  Avatar, Button, ConfigProvider, Divider, Drawer, Dropdown, Grid, Layout,
  Menu, Popover, Select, Spin, message, Tooltip,
} from 'antd';
import type { MenuProps } from 'antd';
import {
  ArrowLeftRight, CircleUserRound, Globe, LogOut, LucideProvider, Menu as MenuIcon,
  Moon, PanelLeftClose, PanelLeftOpen, Sun, Wallet,
} from 'lucide-react';
import { Link, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { switchOrganization } from '../pages/Auth/session';
import useAuthStore, { currentRequestToken } from '../store/auth';
import { switchConfirmed } from '../pages/Console/teamInteraction';
import useSettingsStore from '../store/settings';
import { useThemeStore } from '../store/theme';
import request, { coreApi } from '../utils/request';
import {
  availableLanguages, LANG_NAME_MAP, normalizeLanguage, persistUserLanguagePreference, resolveContentLang,
} from '../utils/language';
import { sortAnnouncements } from '../utils/announcement';
import { activeAnnouncements } from '../utils/announcementSession';
import AnnouncementCenter from '../components/AnnouncementPopupModal';
import {
  canAccessAdminConsole,
  defaultAdminEntryPath,
  isSupportOnlyUser,
  resolvePlatformRole,
} from '../utils/roles';
import { getSiderMenuTokens, solidAccent } from '../theme/tokens';
import LaiaiBrandMark from '../components/LaiaiBrandMark';
import type { Announcement } from '../types';
import { usePortalCraftCopy } from '../pages/Portal/portalCraftCopy';

import ConsoleSearch from './ConsoleSearch';
import { consoleMenu, currentPage, menuPages, type Destination } from './consoleNavigation';
import './dashboardLayout.css';

interface OrgOption {
  id: number;
  org_id?: number;
  name: string;
  role?: string;
}

interface DashboardLayoutProps {
  mode: 'user' | 'admin';
  workspace?: {
    title: string;
    items: ReturnType<typeof consoleMenu>;
    currentKey: string;
    compact?: boolean;
    onCompactChange?: (value: boolean) => void;
    shortcuts?: Destination[];
    onAction: (key: string) => boolean;
    beforeLeave: () => Promise<boolean>;
    footer?: React.ReactNode;
    children: React.ReactNode;
  };
}

export const DashboardLayout: React.FC<DashboardLayoutProps> = ({ mode, workspace }) => {
  const { themeMode, toggleTheme } = useThemeStore();
  const { settings, fetchSettings } = useSettingsStore();
  const { user, token, setUser, setAuth, logout } = useAuthStore();
  const { t, i18n } = useTranslation(['translation', 'console']);
  const { copy: { nav } } = usePortalCraftCopy();
  const navigate = useNavigate();
  const location = useLocation();
  const screens = Grid.useBreakpoint();
  const isMobile =
    typeof screens.md === 'boolean'
      ? !screens.md
      : typeof window !== 'undefined' && window.innerWidth < 768;

  const navList = React.useRef<HTMLElement>(null);
  const [compact, setCompact] = useState<boolean>();
  const [navOpen, setNavOpen] = useState(false);
  const collapsed = !isMobile && (compact ?? workspace?.compact ?? !(screens.lg ?? window.innerWidth >= 992));
  const [orgs, setOrgs] = useState<OrgOption[]>([]);

  useEffect(() => {
    setNavOpen(false);
  }, [isMobile, location.pathname, location.search]);

  useEffect(() => {
    // Changing a tab or a filter in the current view should keep it in sight.
    window.scrollTo(0, 0);
  }, [location.pathname]);

  const [switchingOrg, setSwitchingOrg] = useState(false);
  const [announcements, setAnnouncements] = useState<Announcement[]>([]);
  const [userPopoverOpen, setUserPopoverOpen] = useState(false);

  const adminPath = settings?.site?.admin_path || preferences.getItem('laiai_admin_path') || 'admin';
  const siteName = settings?.site?.name || 'LAIAI';
  const platRole = resolvePlatformRole(user);
  const isSupportOnly = isSupportOnlyUser(user);
  const canAccessAdmin = canAccessAdminConsole(user);
  const isLight = themeMode === 'light';
  const accent = solidAccent(themeMode);
  const menuTheme = useMemo(() => ({
    components: {
      Menu: {
        ...getSiderMenuTokens(themeMode),
        itemMarginInline: 12,
        itemHeight: isMobile ? 44 : 38,
        itemBorderRadius: 6,
        collapsedWidth: 68,
        collapsedIconSize: 18,
        iconSize: 18,
        subMenuItemBg: 'transparent',
        subMenuItemSelectedColor: 'var(--ui-ink)',
      },
    },
  }), [isMobile, themeMode]);

  useEffect(() => {
    void fetchSettings();
  }, [fetchSettings]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const isCurrent = () => !signal.aborted && token === currentRequestToken();
    setAnnouncements([]);
    setOrgs([]);
    request
      .get('/console/bootstrap', { signal })
      .then((res: any) => {
        if (!isCurrent()) return;
        if (res?.user) {
          setUser(res.user);
        }
        if (Array.isArray(res?.announcements)) {
          setAnnouncements(sortAnnouncements(activeAnnouncements(res.announcements)));
        }
      })
      .catch(() => {
        if (!isCurrent()) return;
        request
          .get('/announcements/public', { signal })
          .then((list: any) => {
            if (isCurrent()) setAnnouncements(sortAnnouncements(activeAnnouncements(list)));
          })
          .catch(() => {});
      });

    let orgRequest = 0;
    const refreshOrgs = async () => {
      const current = ++orgRequest;
      try {
        const data = await coreApi.get<unknown, { orgs?: OrgOption[] } | OrgOption[]>('/orgs', { signal });
        if (isCurrent() && current === orgRequest) setOrgs(Array.isArray(data) ? data : data.orgs ?? []);
      } catch {
        // Retain the current selection if refreshing the list failed.
      }
    };
    void refreshOrgs();
    window.addEventListener('laiai:orgs-changed', refreshOrgs);
    return () => {
      controller.abort();
      window.removeEventListener('laiai:orgs-changed', refreshOrgs);
    };
  }, [setUser, token]);

  const leaveCheck = React.useRef<(() => Promise<boolean>) | undefined>(undefined);
  const beforeLeave = workspace?.beforeLeave ?? (() => leaveCheck.current?.() ?? Promise.resolve(true));
  const orgSwitch = React.useRef<AbortController | null>(null);
  useEffect(() => () => orgSwitch.current?.abort(), []);

  const handleSwitchOrg = async (orgId: number) => {
    if (!orgId || orgId === user?.org_id || orgSwitch.current) return;
    const controller = new AbortController();
    orgSwitch.current = controller;
    setSwitchingOrg(true);
    try {
      if ((workspace || leaveCheck.current) && !await beforeLeave()) return;
      if (controller.signal.aborted || token !== currentRequestToken()) return;
      const session = await switchOrganization(orgId, controller.signal);
      if (controller.signal.aborted) return;
      if (token !== currentRequestToken()) return;
      if (!switchConfirmed(user, orgId, session.user)) throw new Error('Unexpected organization');
      setAuth(session.user, session.token);
      setNavOpen(false);
    } catch {
      if (!controller.signal.aborted) message.error(t('common.action_failed'));
    } finally {
      orgSwitch.current = null;
      setSwitchingOrg(false);
    }
  };

  const handleLogout = async () => {
    if ((workspace || leaveCheck.current) && !await beforeLeave()) return;
    logout();
    navigate(mode === 'admin' ? `/${adminPath}` : '/login');
  };

  const adminBase = mode === 'admin' ? `/${adminPath}` : '';
  const adminEntry = defaultAdminEntryPath(adminPath, user);
  const standardItems = useMemo(() => consoleMenu(t, adminBase, isSupportOnly, platRole === 'superadmin'), [adminBase, isSupportOnly, platRole, t]);
  const items = workspace?.items ?? standardItems;
  const pages = useMemo(() => menuPages(items), [items]);
  const searchPages = workspace
    ? [
      ...pages,
      ...menuPages(standardItems).filter(page => !page.key.startsWith('/playground-2026/')),
      ...(workspace.shortcuts ?? []),
    ]
    : pages;
  const current = workspace ? pages.find(page => page.key === workspace.currentKey)
    : currentPage(pages, location.pathname, location.search, adminBase);
  const [openKeys, setOpenKeys] = useState<string[]>(() => current?.parent ? [current.parent] : []);

  useEffect(() => {
    document.title = current?.label ? current.label + ' - ' + siteName : siteName;
  }, [current?.label, siteName, settings?.site]);

  useEffect(() => {
    const parent = current?.parent;
    if (parent) setOpenKeys(keys => keys.includes(parent) ? keys : [...keys, parent]);
  }, [current?.parent, current?.key]);

  // Keep deep links visible without moving the document or resetting manual sidebar scrolling.
  useEffect(() => {
    if (isMobile && !navOpen) return;
    const frame = requestAnimationFrame(() => {
      const list = navList.current;
      const selected = list?.querySelector('.ant-menu-item-selected')
        ?? list?.querySelector('.ant-menu-submenu-selected > .ant-menu-submenu-title');
      if (!list || !selected) return;
      const bounds = list.getBoundingClientRect();
      const row = selected.getBoundingClientRect();
      if (row.top < bounds.top || row.bottom > bounds.bottom) {
        list.scrollTop += row.top - bounds.top - (bounds.height - row.height) / 2;
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [current?.key, collapsed, isMobile, navOpen]);

  const activeLangCode = resolveContentLang(i18n.language);
  const langMenu: MenuProps['items'] = availableLanguages(settings?.site).map(code => ({
    key: code,
    label: LANG_NAME_MAP[code],
    onClick: () => {
      persistUserLanguagePreference(code);
      void i18n.changeLanguage(normalizeLanguage(code));
    },
  }));

  const outletCtx = useMemo(
    () => ({
      announcements,
      leaveCheck,
      notifyConsolePageReady: () => {},
    }),
    [announcements],
  );

  const switchLabel = mode === 'admin'
    ? t('menu.back_user_console', '用户控制台')
    : isSupportOnly ? t('menu.enter_support_admin', '客服工作台') : t('menu.enter_admin', '管理后台');
  const footerLabel = workspace ? t('menu.back_user_console') : switchLabel;
  const switchPath = mode === 'admin' ? '/dashboard' : adminEntry;
  const context = workspace?.title || current?.section || (mode === 'admin' ? t('menu.badge_admin') : t('menu.badge_console'));
  const themeLabel = isLight ? t('theme.dark', '深色模式') : t('theme.light', '浅色模式');
  const userName = user?.nickname || user?.username || user?.email || t('dashboard.recent_activity_user');
  const roleLabel = isSupportOnly
    ? t('menu.role_support', '客服支持（只读）')
    : t(`menu.role_${platRole === 'user' ? 'member' : platRole}`);

  const go = async (path: string) => {
    if ((workspace || leaveCheck.current) && !await beforeLeave()) return;
    setUserPopoverOpen(false);
    setNavOpen(false);
    if (!workspace?.onAction(path)) navigate(path);
  };

  const followLink = (event: React.MouseEvent<HTMLAnchorElement>) => {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
    event.preventDefault();
    void go(event.currentTarget.pathname);
  };

  const brand = (
    <Link
      className="console-brand"
      to="/home"
      aria-label={`${siteName} · ${nav.home}`}
      title={nav.home}
      onClick={followLink}
    >
      {settings?.site?.logo ? <img src={settings.site.logo} alt="" /> : <LaiaiBrandMark size={26} />}
      {!collapsed && <span>{siteName}</span>}
    </Link>
  );

  const orgSelect = orgs.length > 1 && (
    <Select
      aria-label={t('menu.current_org', '当前组织')}
      loading={switchingOrg}
      disabled={switchingOrg}
      value={user?.org_id}
      onChange={handleSwitchOrg}
      style={{ width: '100%' }}
      options={orgs.map(org => ({ value: org.org_id ?? org.id, label: org.name }))}
    />
  );

  const navigation = (
    <LucideProvider size={18} strokeWidth={1.7}>
      <div className="console-nav" data-compact={collapsed}>
        {!isMobile && brand}
        {orgSelect && !collapsed && <div className="console-org">{orgSelect}</div>}
        <nav ref={navList} aria-label={mode === 'admin' ? t('menu.enter_admin') : t('menu.back_user_console')}>
          <ConfigProvider theme={menuTheme}>
            <Menu
              theme={themeMode}
              mode="inline"
              inlineIndent={12}
              inlineCollapsed={collapsed}
              selectedKeys={current ? [current.key] : []}
              openKeys={collapsed ? undefined : openKeys}
              onOpenChange={keys => { if (!collapsed) setOpenKeys(keys); }}
              items={items}
              onClick={({ key }) => go(key)}
              style={{ background: 'transparent', borderInlineEnd: 'none' }}
            />
          </ConfigProvider>
        </nav>
        {!collapsed && workspace?.footer}
        {(workspace || canAccessAdmin) && (
          <div className="console-nav-footer">
            <Tooltip title={collapsed ? footerLabel : null} placement="right">
              <Link to={workspace ? '/dashboard' : switchPath} aria-label={footerLabel} onClick={followLink}>
                <ArrowLeftRight size={17} />
                {!collapsed && <span>{footerLabel}</span>}
              </Link>
            </Tooltip>
          </div>
        )}
      </div>
    </LucideProvider>
  );

  const avatar = (size: number) => (
    <Avatar size={size} src={user?.avatar || undefined} style={{ backgroundColor: accent.background, color: accent.color, fontWeight: 600 }}>
      {userName.slice(0, 1).toUpperCase()}
    </Avatar>
  );

  const profileMenu = (
    <div className="console-account">
      <div className="console-identity">
        {avatar(40)}
        <div>
          <strong title={userName}>{userName}</strong>
          {user?.email && user.email !== userName && <span title={user.email}>{user.email}</span>}
          <span>{roleLabel} · {t('profile.uid')} {user?.uid || user?.id || '-'}</span>
        </div>
      </div>
      {(isMobile || collapsed) && orgSelect}
      <Divider style={{ margin: '8px 0' }} />
      <Button type="text" icon={<CircleUserRound size={16} />} onClick={() => go('/profile')}>
        {t('menu.profile_settings', '账号详情与设置')}
      </Button>
      {mode === 'user' && (
        <Button type="text" icon={<Wallet size={16} />} onClick={() => go('/wallet')}>
          {t('menu.wallet_ledger', '钱包流水')}
        </Button>
      )}
      {canAccessAdmin && (
        <Button type="text" icon={<ArrowLeftRight size={16} />} onClick={() => go(switchPath)}>
          {switchLabel}
        </Button>
      )}
      <Divider style={{ margin: '6px 0' }} />
      <Button type="text" danger icon={<LogOut size={16} />} onClick={handleLogout}>
        {t('menu.logout', '退出登录')}
      </Button>
    </div>
  );

  return (
    <Layout hasSider={!isMobile} className="laiai-console-shell" data-workspace={workspace ? true : undefined}>
      {isMobile ? (
        <Drawer
          placement="left"
          title={brand}
          size="min(300px, 88vw)"
          open={navOpen}
          onClose={() => setNavOpen(false)}
          destroyOnHidden
          focusable={{ trap: true, focusTriggerAfterClose: true }}
          closable={{ placement: 'end' }}
          styles={{ body: { padding: 0 }, header: { padding: '8px 20px' } }}
        >
          {navigation}
        </Drawer>
      ) : (
        <aside className="console-sidebar" data-compact={collapsed}>{navigation}</aside>
      )}
      <Layout style={{ minWidth: 0, background: 'transparent' }}>
        <LucideProvider size={18} strokeWidth={1.7}>
          <header className="console-header">
            <button
              type="button"
              className="console-icon"
              aria-label={t('menu.toggle_sidebar', '切换侧栏')}
              aria-expanded={isMobile ? navOpen : !collapsed}
              onClick={() => {
                if (isMobile) setNavOpen(!navOpen);
                else {
                  setCompact(!collapsed);
                  workspace?.onCompactChange?.(!collapsed);
                }
              }}
            >
              {isMobile ? <MenuIcon /> : collapsed ? <PanelLeftOpen /> : <PanelLeftClose />}
            </button>
            {isMobile ? brand : (
              <div className="console-context">
                {context !== current?.label && <span>{context}</span>}
                {current && context !== current.label && (
                  <svg className="console-route" key={current.key} viewBox="0 0 30 10" width="30" height="10" aria-hidden>
                    <path d="M1 5H27" stroke="currentColor" strokeDasharray="1 3" />
                    <circle cx="27" cy="5" r="2.5" fill="var(--ui-accent)" />
                  </svg>
                )}
                <strong>{current?.label}</strong>
              </div>
            )}
            <div className="console-tools">
              <ConsoleSearch currentKey={current?.key} pages={searchPages} onSelect={go} />
              <AnnouncementCenter
                key={user?.id}
                account={String(user?.id || '')}
                announcements={announcements}
                overview={location.pathname.replace(/\/$/, '') === `${adminBase}/dashboard` && !navOpen && !userPopoverOpen && !switchingOrg}
              />
              <Tooltip title={themeLabel}>
                <button type="button" className="console-icon" aria-label={themeLabel} onClick={toggleTheme}>
                  {isLight ? <Moon /> : <Sun />}
                </button>
              </Tooltip>
              {langMenu.length > 1 && (
                <Dropdown
                  menu={{ items: langMenu, selectable: true, selectedKeys: [activeLangCode] }}
                  placement="bottomRight"
                  trigger={['click']}
                >
                  <button type="button" className="console-icon" aria-label={t('header.language', '切换语言')}>
                    <Globe />
                  </button>
                </Dropdown>
              )}
              <Popover
                open={userPopoverOpen}
                onOpenChange={setUserPopoverOpen}
                trigger="click"
                placement="bottomRight"
                arrow={false}
                content={profileMenu}
              >
                <button
                  type="button"
                  className="console-avatar"
                  aria-label={t('menu.profile_settings')}
                  aria-expanded={userPopoverOpen}
                >
                  {avatar(isMobile ? 28 : 32)}
                </button>
              </Popover>
            </div>
          </header>
        </LucideProvider>

        <Layout.Content className="console-content" aria-label={current?.label}>
          <ConfigProvider drawer={{ classNames: { root: 'console-detail-drawer' } }}>
            <React.Suspense fallback={
              <div role="status" aria-label={t('common.loading')} style={{ paddingBlock: 64, textAlign: 'center' }}>
                <Spin delay={150} />
              </div>
            }>
              {workspace?.children ?? <Outlet context={outletCtx} />}
            </React.Suspense>
          </ConfigProvider>
        </Layout.Content>
      </Layout>


    </Layout>
  );
};

export default DashboardLayout;
