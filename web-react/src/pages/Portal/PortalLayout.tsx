import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { Button, Drawer, Dropdown, Grid, Input, Popover, Tooltip } from 'antd';
import {
  ArrowRightOutlined,
  CheckCircleFilled,
  CloseOutlined,
  CompassOutlined,
  DashboardOutlined,
  GlobalOutlined,
  MenuOutlined,
  MoonOutlined,
  RocketOutlined,
  SearchOutlined,
  SunOutlined,
} from '@ant-design/icons';
import { Terminal } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { useThemeStore } from '../../store/theme';
import {
  LANG_NAME_MAP,
  persistUserLanguagePreference,
  resolveContentLang,
} from '../../utils/language';
import UserAvatarMenu from '../../components/UserAvatarMenu';
import { usePortalI18n } from './portalI18n';
import './portalStyles.css';

const { useBreakpoint } = Grid;

export type PortalNavKey = 'home' | 'models' | 'docs' | 'partners' | 'about' | 'contact';

interface PortalLayoutProps {
  activeKey: PortalNavKey;
  children: React.ReactNode;
}

export const PortalLayout: React.FC<PortalLayoutProps> = ({ activeKey, children }) => {
  const navigate = useNavigate();
  const screens = useBreakpoint();
  const { i18n } = useTranslation();
  const { pt, isEn } = usePortalI18n();
  const { themeMode, toggleTheme } = useThemeStore();
  const { settings } = useSettingsStore();
  const { user, token } = useAuthStore();

  const [mobileOpen, setMobileOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchValue, setSearchValue] = useState('');
  const [scrolled, setScrolled] = useState(false);

  useEffect(() => {
    const onScroll = () => {
      setScrolled(window.scrollY >= 80);
    };
    onScroll();
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => window.removeEventListener('scroll', onScroll);
  }, []);

  const isLight = themeMode === 'light';
  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';
  const siteLogo = site?.logo || '';
  const enableThemeToggle = site?.enable_theme_toggle !== false;
  const enableMultilingual = site?.enable_multilingual !== false;
  const adminPath = site?.admin_path || localStorage.getItem('laiai_admin_path') || 'admin';
  const isAdmin =
    user?.role === 'admin' || user?.plat_role === 'admin' || user?.plat_role === 'superadmin';
  const consolePath = isAdmin ? `/${adminPath}/dashboard` : '/dashboard';

  const supportedLanguages = site?.supported_languages?.length
    ? site.supported_languages
    : ['zh', 'zh-TW', 'en'];
  const implementedLangs = i18n.options.resources
    ? Object.keys(i18n.options.resources)
    : ['zh', 'zh-TW', 'en'];

  const langMenuItems = useMemo(
    () =>
      supportedLanguages
        .filter((lng) => implementedLangs.includes(lng) || lng === 'zh-TW')
        .map((lng) => ({
          key: lng,
          label: LANG_NAME_MAP[lng] || lng,
          onClick: () => {
            const normalized = lng === 'zh-TW' ? 'zh-TW' : lng;
            void i18n.changeLanguage(normalized);
            persistUserLanguagePreference(lng);
          },
        })),
    [i18n, implementedLangs, supportedLanguages],
  );

  const currentLangLabel = LANG_NAME_MAP[resolveContentLang(i18n.language)] || '简体中文';

  // 5 Balanced Center Links matching RelayRouter cadence
  const navItems: { key: PortalNavKey; label: string; to: string }[] = [
    { key: 'home', label: pt('nav_home'), to: '/home' },
    { key: 'models', label: pt('nav_models'), to: '/home/models' },
    { key: 'docs', label: pt('nav_docs'), to: '/docs' },
    { key: 'partners', label: pt('nav_partners'), to: '/home/partners' },
    { key: 'about', label: pt('nav_about'), to: '/home/about' },
  ];

  const handleSearchSubmit = () => {
    const q = searchValue.trim();
    setMobileOpen(false);
    setSearchOpen(false);
    if (q) {
      navigate(`/home/models?q=${encodeURIComponent(q)}`);
    } else {
      navigate('/home/models');
    }
  };

  const scrollToTop = () => {
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  const termsUrl = isEn ? '/legal/terms_en.html' : '/legal/terms.html';
  const privacyUrl = isEn ? '/legal/privacy_en.html' : '/legal/privacy.html';
  const footerDesc = site?.intro?.trim() || site?.description?.trim() || pt('footer_desc_default');
  const copyrightText = site?.copyright?.trim() || `© 2026 ${siteName}. All rights reserved.`;

  const searchPopoverContent = (
    <div style={{ width: 260, padding: 4 }}>
      <Input
        autoFocus
        value={searchValue}
        onChange={(e) => setSearchValue(e.target.value)}
        onPressEnter={handleSearchSubmit}
        placeholder={pt('nav_search_placeholder')}
        prefix={<SearchOutlined />}
        allowClear
      />
    </div>
  );

  return (
    <div className="portal-shell">
      {/* Scroll-Morphing 3-Column Header */}
      <header className={`portal-nav-outer ${scrolled ? 'is-scrolled' : ''}`}>
        <div className="portal-nav-inner">
          {/* Col 1 (Left): Brand Orbital Logo */}
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-start', minWidth: 0 }}>
            <Link
              to="/home"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 10,
                textDecoration: 'none',
                color: '#f8fafc',
                flexShrink: 0,
              }}
            >
              {siteLogo ? (
                <img
                  src={siteLogo}
                  alt={siteName}
                  style={{ width: 26, height: 26, objectFit: 'contain', borderRadius: 6 }}
                />
              ) : (
                <span
                  style={{
                    width: 30,
                    height: 30,
                    borderRadius: 9,
                    display: 'inline-flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    background: 'linear-gradient(135deg, #2559f6, #06b6d4)',
                    color: '#fff',
                    boxShadow: '0 0 18px rgba(37, 89, 246, 0.45)',
                  }}
                >
                  <Terminal size={15} />
                </span>
              )}
              <span
                style={{
                  fontSize: 17,
                  fontWeight: 800,
                  letterSpacing: '-0.03em',
                  whiteSpace: 'nowrap',
                }}
              >
                {siteName}
              </span>
            </Link>
          </div>

          {/* Col 2 (Center): 5 Primary Nav Links */}
          {screens.md && (
            <nav
              aria-label="Portal Primary Navigation"
              style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', gap: 4 }}
            >
              {navItems.map((item) => (
                <Link
                  key={item.key}
                  to={item.to}
                  className={`portal-nav-link ${activeKey === item.key ? 'is-active' : ''}`}
                >
                  {item.label}
                </Link>
              ))}
            </nav>
          )}

          {/* Col 3 (Right): Compact Controls + Auth CTA */}
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'flex-end', gap: 6, flexShrink: 0 }}>
            {screens.md && (
              <Popover
                content={searchPopoverContent}
                trigger="click"
                open={searchOpen}
                onOpenChange={setSearchOpen}
                placement="bottomRight"
              >
                <Tooltip title={pt('nav_search_trigger')}>
                  <Button
                    type="text"
                    shape="circle"
                    aria-label={pt('nav_search_trigger')}
                    icon={<SearchOutlined />}
                    style={{ color: 'rgba(226,232,240,0.82)' }}
                  />
                </Tooltip>
              </Popover>
            )}

            {enableThemeToggle && (
              <Tooltip title={isLight ? 'Switch to Dark' : 'Switch to Light'}>
                <Button
                  type="text"
                  shape="circle"
                  aria-label="Toggle theme"
                  icon={isLight ? <MoonOutlined /> : <SunOutlined />}
                  onClick={toggleTheme}
                  style={{ color: 'rgba(226,232,240,0.82)' }}
                />
              </Tooltip>
            )}

            {enableMultilingual && langMenuItems.length > 0 && screens.sm && (
              <Dropdown menu={{ items: langMenuItems }} placement="bottomRight">
                <Button
                  type="text"
                  icon={<GlobalOutlined />}
                  style={{
                    color: 'rgba(226,232,240,0.86)',
                    fontSize: 13,
                    padding: '0 10px',
                    borderRadius: 999,
                  }}
                >
                  {screens.xl ? currentLangLabel : undefined}
                </Button>
              </Dropdown>
            )}

            {screens.md && (
              <>
                {token && user ? (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginLeft: 4 }}>
                    <Button
                      type="primary"
                      icon={<DashboardOutlined />}
                      onClick={() => navigate(consolePath)}
                      style={{
                        borderRadius: 999,
                        fontWeight: 600,
                        fontSize: 13,
                        background: '#2559f6',
                        borderColor: '#2559f6',
                        color: '#fff',
                      }}
                    >
                      {pt('nav_dashboard')}
                    </Button>
                    <UserAvatarMenu isUserEnd={!isAdmin} agreement={settings?.agreement} />
                  </div>
                ) : (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginLeft: 4 }}>
                    <Button
                      type="text"
                      onClick={() => navigate('/login')}
                      style={{ fontWeight: 500, fontSize: 13, color: '#e2e8f0' }}
                    >
                      {pt('nav_login')}
                    </Button>
                    <Button
                      type="primary"
                      onClick={() => navigate('/register')}
                      icon={<ArrowRightOutlined />}
                      iconPlacement="end"
                      style={{
                        borderRadius: 999,
                        fontWeight: 600,
                        fontSize: 13,
                        background: '#2559f6',
                        borderColor: '#2559f6',
                        color: '#fff',
                        boxShadow: '0 4px 16px rgba(37, 89, 246, 0.45)',
                      }}
                    >
                      {pt('nav_register')}
                    </Button>
                  </div>
                )}
              </>
            )}

            {!screens.md && (
              <Button
                type="text"
                icon={<MenuOutlined />}
                aria-label="Open navigation menu"
                onClick={() => setMobileOpen(true)}
                style={{ color: '#f8fafc' }}
              />
            )}
          </div>
        </div>
      </header>

      {/* Mobile Navigation Drawer */}
      <Drawer
        open={mobileOpen}
        onClose={() => setMobileOpen(false)}
        closeIcon={<CloseOutlined />}
        size={300}
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <CompassOutlined style={{ color: '#2559f6' }} />
            <span>{siteName}</span>
          </div>
        }
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
          <Input
            value={searchValue}
            onChange={(e) => setSearchValue(e.target.value)}
            onPressEnter={handleSearchSubmit}
            placeholder={pt('nav_search_placeholder')}
            prefix={<SearchOutlined />}
            allowClear
          />

          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            {[...navItems, { key: 'contact' as PortalNavKey, label: pt('nav_contact'), to: '/home/contact' }].map(
              (item) => (
                <Link
                  key={item.key}
                  to={item.to}
                  onClick={() => setMobileOpen(false)}
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    padding: '10px 14px',
                    borderRadius: 12,
                    textDecoration: 'none',
                    fontWeight: activeKey === item.key ? 700 : 500,
                    color: activeKey === item.key ? '#2559f6' : 'var(--p-ink)',
                    background: activeKey === item.key ? 'var(--p-accent-soft)' : 'transparent',
                  }}
                >
                  <span>{item.label}</span>
                  <ArrowRightOutlined style={{ fontSize: 12, opacity: 0.6 }} />
                </Link>
              ),
            )}
          </div>

          <div
            style={{
              borderTop: '1px solid var(--p-border)',
              paddingTop: 16,
              display: 'flex',
              flexDirection: 'column',
              gap: 10,
            }}
          >
            {enableMultilingual && langMenuItems.length > 0 && (
              <Dropdown menu={{ items: langMenuItems }}>
                <Button icon={<GlobalOutlined />} block>
                  {currentLangLabel}
                </Button>
              </Dropdown>
            )}
            {token && user ? (
              <Button
                type="primary"
                icon={<DashboardOutlined />}
                block
                onClick={() => {
                  setMobileOpen(false);
                  navigate(consolePath);
                }}
              >
                {pt('nav_dashboard')}
              </Button>
            ) : (
              <>
                <Button
                  block
                  onClick={() => {
                    setMobileOpen(false);
                    navigate('/login');
                  }}
                >
                  {pt('nav_login')}
                </Button>
                <Button
                  type="primary"
                  block
                  onClick={() => {
                    setMobileOpen(false);
                    navigate('/register');
                  }}
                >
                  {pt('nav_register')}
                </Button>
              </>
            )}
          </div>
        </div>
      </Drawer>

      <main style={{ flex: 1 }}>{children}</main>

      {/* Deep Cosmos Footer with Glowing Blue Orbs & Back-to-Top */}
      <footer
        style={{
          position: 'relative',
          overflow: 'hidden',
          backgroundColor: '#070910',
          color: '#f8fafc',
          borderTop: '1px solid rgba(59, 130, 246, 0.22)',
          boxShadow: '0 -12px 36px rgba(37, 89, 246, 0.14)',
        }}
      >
        {/* Subtle Cosmic Orbs */}
        <div
          aria-hidden="true"
          style={{
            position: 'absolute',
            left: '-8%',
            bottom: '-30%',
            width: 420,
            height: 420,
            borderRadius: '50%',
            background: 'radial-gradient(circle, rgba(37,89,246,0.22), transparent 65%)',
            filter: 'blur(36px)',
            pointerEvents: 'none',
          }}
        />
        <div
          aria-hidden="true"
          style={{
            position: 'absolute',
            right: '-6%',
            top: '-25%',
            width: 380,
            height: 380,
            borderRadius: '50%',
            background: 'radial-gradient(circle, rgba(124,246,248,0.14), transparent 65%)',
            filter: 'blur(36px)',
            pointerEvents: 'none',
          }}
        />

        <div className="portal-container" style={{ position: 'relative', zIndex: 1, paddingTop: 64, paddingBottom: 36 }}>
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))',
              gap: 36,
              marginBottom: 48,
            }}
          >
            {/* Brand Column */}
            <div style={{ gridColumn: screens.md ? 'span 2' : 'span 1', maxWidth: 400 }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginBottom: 14 }}>
                {siteLogo ? (
                  <img
                    src={siteLogo}
                    alt={siteName}
                    style={{ width: 26, height: 26, objectFit: 'contain', borderRadius: 6 }}
                  />
                ) : (
                  <span
                    style={{
                      width: 28,
                      height: 28,
                      borderRadius: 7,
                      display: 'inline-flex',
                      alignItems: 'center',
                      justifyContent: 'center',
                      background: 'linear-gradient(135deg, #2559f6, #06b6d4)',
                      color: '#fff',
                    }}
                  >
                    <Terminal size={14} />
                  </span>
                )}
                <span style={{ fontSize: 17, fontWeight: 800, color: '#ffffff' }}>{siteName}</span>
              </div>
              <p
                style={{
                  color: '#94a3b8',
                  fontSize: 14,
                  lineHeight: 1.7,
                  margin: '0 0 18px',
                }}
              >
                {footerDesc}
              </p>
              <div
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  gap: 8,
                  fontSize: 12,
                  color: '#34d399',
                  background: 'rgba(16, 185, 129, 0.1)',
                  border: '1px solid rgba(16, 185, 129, 0.24)',
                  padding: '5px 13px',
                  borderRadius: 999,
                  fontWeight: 600,
                }}
              >
                <CheckCircleFilled style={{ fontSize: 12 }} />
                <span>{pt('footer_status_ok')}</span>
              </div>
            </div>

            {/* Col 1: Models & Dev */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 11 }}>
              <div style={footerHeaderStyle}>{pt('footer_col_product')}</div>
              <Link to="/home" style={footerLinkStyle}>
                {pt('nav_home')}
              </Link>
              <Link to="/home/models" style={footerLinkStyle}>
                {pt('nav_models')}
              </Link>
              <Link to="/docs" style={footerLinkStyle}>
                {pt('nav_docs')}
              </Link>
            </div>

            {/* Col 2: Partners & Company */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 11 }}>
              <div style={footerHeaderStyle}>{pt('footer_col_company')}</div>
              <Link to="/home/partners" style={footerLinkStyle}>
                {pt('nav_partners')}
              </Link>
              <Link to="/home/about" style={footerLinkStyle}>
                {pt('nav_about')}
              </Link>
              <Link to="/home/contact" style={footerLinkStyle}>
                {pt('nav_contact')}
              </Link>
            </div>

            {/* Col 3: Support */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 11 }}>
              <div style={footerHeaderStyle}>{pt('footer_col_support')}</div>
              <Link to={token ? consolePath : '/login'} style={footerLinkStyle}>
                {token ? pt('nav_dashboard') : pt('nav_login')}
              </Link>
              <Link to="/register" style={footerLinkStyle}>
                {pt('nav_register')}
              </Link>
              {site?.support_email && (
                <a href={`mailto:${site.support_email}`} style={footerLinkStyle}>
                  {site.support_email}
                </a>
              )}
            </div>

            {/* Col 4: Legal */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 11 }}>
              <div style={footerHeaderStyle}>{pt('footer_col_legal')}</div>
              <a href={termsUrl} target="_blank" rel="noopener noreferrer" style={footerLinkStyle}>
                {pt('footer_terms')}
              </a>
              <a href={privacyUrl} target="_blank" rel="noopener noreferrer" style={footerLinkStyle}>
                {pt('footer_privacy')}
              </a>
              {site?.icp_number && (
                <a
                  href="https://beian.miit.gov.cn/"
                  target="_blank"
                  rel="noopener noreferrer"
                  style={footerLinkStyle}
                >
                  {site.icp_number}
                </a>
              )}
            </div>
          </div>

          {/* Footer Bottom + Centered Back-to-Top Rocket Pill */}
          <div
            style={{
              borderTop: '1px solid rgba(255, 255, 255, 0.08)',
              paddingTop: 22,
              display: 'flex',
              flexWrap: 'wrap',
              justifyContent: 'space-between',
              alignItems: 'center',
              gap: 14,
              fontSize: 13,
              color: '#64748b',
            }}
          >
            <span>{copyrightText}</span>

            <button
              type="button"
              onClick={scrollToTop}
              aria-label="Back to top"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 6,
                padding: '6px 16px',
                borderRadius: 999,
                border: '1px solid rgba(59, 130, 246, 0.35)',
                background: 'rgba(37, 89, 246, 0.14)',
                color: '#7cf6f8',
                fontSize: 12,
                fontWeight: 700,
                letterSpacing: '0.08em',
                cursor: 'pointer',
              }}
            >
              <RocketOutlined />
              <span>{pt('footer_back_top')}</span>
            </button>

            <span>{site?.title || `${siteName} AI Gateway`}</span>
          </div>
        </div>
      </footer>
    </div>
  );
};

const footerHeaderStyle: React.CSSProperties = {
  fontSize: 13.5,
  fontWeight: 700,
  color: '#60a5fa',
  marginBottom: 4,
};

const footerLinkStyle: React.CSSProperties = {
  color: '#94a3b8',
  fontSize: 13.5,
  textDecoration: 'none',
  transition: 'color 0.16s ease',
};

export default PortalLayout;
