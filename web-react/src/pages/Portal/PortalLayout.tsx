import React, { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { Drawer, Dropdown, Grid, Input } from 'antd';
import { ArrowRight, Globe, LayoutDashboard, Menu, Moon, Search, Sun, X } from 'lucide-react';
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
import LaiaiBrandMark from '../../components/LaiaiBrandMark';
import { usePortalCraftCopy } from './portalCraftCopy';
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
  const { isEn, copy } = usePortalCraftCopy();
  const { themeMode, toggleTheme } = useThemeStore();
  const { settings } = useSettingsStore();
  const { user, token } = useAuthStore();

  const [mobileOpen, setMobileOpen] = useState(false);
  const [searchValue, setSearchValue] = useState('');
  const [scrolled, setScrolled] = useState(false);

  // Scope Warm Paper & Terracotta styles strictly while Portal pages are mounted
  useEffect(() => {
    const root = document.documentElement;
    root.classList.add('portal-editorial-active');
    return () => {
      root.classList.remove('portal-editorial-active');
    };
  }, []);

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 36);
    onScroll();
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => window.removeEventListener('scroll', onScroll);
  }, []);

  const isLight = themeMode === 'light';
  const site = settings?.site;
  const siteName = site?.name || 'LAIAI';
  const siteLogo = site?.logo || '';

  useEffect(() => {
    const baseTitle = site?.title?.trim() || `${siteName} AI Gateway`;
    if (activeKey === 'about') {
      document.title = `${copy.nav.about} - ${siteName}`;
    } else if (activeKey === 'contact') {
      document.title = `${copy.nav.contact} - ${siteName}`;
    } else if (activeKey === 'partners') {
      document.title = `${copy.nav.partners} - ${siteName}`;
    } else {
      document.title = baseTitle;
    }
  }, [activeKey, copy.nav.about, copy.nav.contact, copy.nav.partners, site?.title, siteName]);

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

  const currentLang = resolveContentLang(i18n.language);
  const currentLangLabel = LANG_NAME_MAP[currentLang] || '简体中文';

  const desktopNavItems: { key: PortalNavKey; label: string; to: string }[] = [
    { key: 'models', label: copy.nav.models, to: '/home/models' },
    { key: 'docs', label: copy.nav.docs, to: '/docs' },
    { key: 'partners', label: copy.nav.partners, to: '/home/partners' },
    { key: 'about', label: copy.nav.about, to: '/home/about' },
    { key: 'contact', label: copy.nav.contact, to: '/home/contact' },
  ];

  const mobileNavItems: { key: PortalNavKey; label: string; to: string }[] = [
    { key: 'home', label: copy.nav.home, to: '/home' },
    ...desktopNavItems,
  ];

  const handleSearchSubmit = () => {
    const q = searchValue.trim();
    setMobileOpen(false);
    navigate(q ? `/home/models?q=${encodeURIComponent(q)}` : '/home/models');
  };

  const termsUrl = isEn ? '/legal/terms_en.html' : '/legal/terms.html';
  const privacyUrl = isEn ? '/legal/privacy_en.html' : '/legal/privacy.html';
  const copyrightText = site?.copyright?.trim() || `© 2026 ${siteName}`;

  return (
    <div className="portal-editorial-shell">
      {/* Centered Floating Frosted-Pill Topbar */}
      <div className="ed-nav-wrap">
        <header className={`ed-nav ${scrolled ? 'is-scrolled' : ''}`}>
          <Link to="/home" className="ed-brand-link" aria-label={siteName}>
            {siteLogo ? (
              <img
                src={siteLogo}
                alt={siteName}
                width={24}
                height={24}
                style={{ width: 24, height: 24, borderRadius: 6, objectFit: 'contain' }}
              />
            ) : (
              <LaiaiBrandMark size={24} />
            )}
            <span className="ed-brand-word">{siteName}</span>
          </Link>

          {screens.lg && (
            <nav className="ed-nav-links" aria-label="Portal Navigation">
              {desktopNavItems.map((item) => (
                <Link
                  key={item.key}
                  to={item.to}
                  className={`ed-nav-link ${activeKey === item.key ? 'is-active' : ''}`}
                >
                  {item.label}
                </Link>
              ))}
            </nav>
          )}

          <div className="ed-nav-actions">
            {enableThemeToggle && (
              <button
                type="button"
                aria-label={copy.nav.themeSwitchTitle}
                title={copy.nav.themeSwitchTitle}
                onClick={toggleTheme}
                className="ed-btn-icon"
              >
                {isLight ? <Sun size={15} /> : <Moon size={15} />}
              </button>
            )}

            {enableMultilingual && langMenuItems.length > 0 && screens.sm && (
              <Dropdown menu={{ items: langMenuItems }} placement="bottomRight">
                <button
                  type="button"
                  className="ed-btn-icon"
                  aria-label="Switch language"
                  title={currentLangLabel}
                >
                  <Globe size={15} />
                </button>
              </Dropdown>
            )}

            {screens.lg && (
              <>
                {token && user ? (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                    <button
                      type="button"
                      onClick={() => navigate(consolePath)}
                      className="ed-btn-primary is-nav"
                    >
                      <LayoutDashboard size={14} />
                      <span>{copy.nav.dashboard}</span>
                    </button>
                    <UserAvatarMenu isUserEnd={!isAdmin} agreement={settings?.agreement} />
                  </div>
                ) : (
                  <Link to="/login" className="ed-btn-primary is-nav">
                    <span>{copy.nav.login}</span>
                    <ArrowRight size={14} />
                  </Link>
                )}
              </>
            )}

            {!screens.lg && (
              <button
                type="button"
                aria-label="Open navigation menu"
                onClick={() => setMobileOpen(true)}
                className="ed-btn-icon"
              >
                <Menu size={16} />
              </button>
            )}
          </div>
        </header>
      </div>

      {/* Mobile Navigation Drawer */}
      <Drawer
        open={mobileOpen}
        onClose={() => setMobileOpen(false)}
        closeIcon={<X size={16} style={{ color: 'var(--ed-fg)' }} />}
        size={300}
        styles={{
          header: {
            background: 'var(--ed-surface)',
            color: 'var(--ed-fg)',
            borderBottom: '1px solid var(--ed-border)',
          },
          body: {
            background: 'var(--ed-bg)',
            color: 'var(--ed-fg)',
          },
        }}
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 9 }}>
            {siteLogo ? (
              <img
                src={siteLogo}
                alt={siteName}
                width={22}
                height={22}
                style={{ width: 22, height: 22, borderRadius: 6, objectFit: 'contain' }}
              />
            ) : (
              <LaiaiBrandMark size={22} />
            )}
            <span className="ed-brand-word">{siteName}</span>
          </div>
        }
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
          <Input
            value={searchValue}
            onChange={(e) => setSearchValue(e.target.value)}
            onPressEnter={handleSearchSubmit}
            placeholder={copy.nav.searchPlaceholder}
            prefix={<Search size={14} />}
            allowClear
          />

          <nav style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            {mobileNavItems.map((item) => (
              <Link
                key={item.key}
                to={item.to}
                onClick={() => setMobileOpen(false)}
                className={`ed-nav-link ${activeKey === item.key ? 'is-active' : ''}`}
                style={{ padding: '10px 14px' }}
              >
                {item.label}
              </Link>
            ))}
          </nav>

          {enableMultilingual && langMenuItems.length > 0 && (
            <div className="ed-choice-row" style={{ paddingTop: 12, borderTop: '1px solid var(--ed-border)' }}>
              {langMenuItems.map((item) => (
                <button
                  key={item.key}
                  type="button"
                  onClick={() => item.onClick?.()}
                  className={`ed-choice-btn ${currentLang === item.key ? 'is-active' : ''}`}
                >
                  {item.label}
                </button>
              ))}
            </div>
          )}

          <div
            style={{
              display: 'flex',
              flexDirection: 'column',
              gap: 10,
              paddingTop: 12,
              borderTop: '1px solid var(--ed-border)',
            }}
          >
            {token && user ? (
              <button
                type="button"
                onClick={() => {
                  setMobileOpen(false);
                  navigate(consolePath);
                }}
                className="ed-btn-primary"
                style={{ width: '100%' }}
              >
                <LayoutDashboard size={14} />
                <span>{copy.nav.dashboard}</span>
              </button>
            ) : (
              <>
                <button
                  type="button"
                  onClick={() => {
                    setMobileOpen(false);
                    navigate('/register');
                  }}
                  className="ed-btn-primary"
                  style={{ width: '100%' }}
                >
                  <span>{copy.nav.register}</span>
                  <ArrowRight size={14} />
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setMobileOpen(false);
                    navigate('/login');
                  }}
                  className="ed-btn-secondary"
                  style={{ width: '100%' }}
                >
                  {copy.nav.login}
                </button>
              </>
            )}
          </div>
        </div>
      </Drawer>

      {/* Main Content */}
      <main className="portal-editorial-main">{children}</main>

      {/* Single-Row Editorial Footer */}
      <footer className="ed-footer">
        <div className="ed-wrap">
          <div className="ed-footer-row">
            <div className="ed-footer-brand">
              {siteLogo ? (
                <img
                  src={siteLogo}
                  alt={siteName}
                  width={18}
                  height={18}
                  style={{ width: 18, height: 18, borderRadius: 4, objectFit: 'contain' }}
                />
              ) : (
                <LaiaiBrandMark size={18} />
              )}
              <strong style={{ color: 'var(--ed-fg)', fontWeight: 600 }}>{siteName}</strong>
              <span>·</span>
              <span>{copy.footer.tagline}</span>
            </div>

            <div className="ed-footer-links">
              <Link to="/home/models">{copy.nav.models}</Link>
              <Link to="/docs">{copy.nav.docs}</Link>
              <Link to="/home/partners">{copy.nav.partners}</Link>
              <Link to="/home/about">{copy.nav.about}</Link>
              <Link to="/home/contact">{copy.nav.contact}</Link>
              <a href={termsUrl} target="_blank" rel="noreferrer">
                {copy.footer.terms}
              </a>
              <a href={privacyUrl} target="_blank" rel="noreferrer">
                {copy.footer.privacy}
              </a>
              <span style={{ color: 'var(--ed-fg-60)' }}>{copyrightText}</span>
            </div>
          </div>
        </div>
      </footer>
    </div>
  );
};

export default PortalLayout;
