import { catalogueSymbol } from '../../utils/catalogueCurrency';
import { PortalCurrency } from './portalCurrency';
import { useEffect, useLayoutEffect, useState, type ReactNode } from 'react';
import { Link, useLocation, useNavigationType } from 'react-router-dom';
import { Drawer, Dropdown, Grid } from 'antd';
import { ArrowRight, Globe, LayoutDashboard, LogIn, Menu, Moon, Search, Sun, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { usePortalConsole } from './usePortalConsole';
import ModelSearch from './ModelSearch';
import ModelsNav from './ModelsNav';
import useSettingsStore from '../../store/settings';
import { useThemeStore } from '../../store/theme';
import {
  LANG_NAME_MAP,
  availableLanguages,
  normalizeLanguage,
  persistUserLanguagePreference,
} from '../../utils/language';
import LaiaiBrandMark from '../../components/LaiaiBrandMark';
import { usePortalCraftCopy } from './portalCraftCopy';
import { portalNavigation } from './portalNavigation';
import './portalStyles.css';

export type PortalNavKey = typeof portalNavigation[number]['key'] | 'partners' | 'contact' | 'auth';

interface PortalLayoutProps {
  activeKey: PortalNavKey;
  title?: string;
  hasInlineSearch?: boolean;
  children: ReactNode;
}

export function PortalLayout({ activeKey, title, hasInlineSearch, children }: PortalLayoutProps) {
  const { pathname, hash, state } = useLocation();
  const authOrigin = activeKey === 'auth' && state?.from ? { from: state.from } : undefined;
  const navigation = useNavigationType();
  const screens = Grid.useBreakpoint();
  const { t, i18n } = useTranslation();
  const { lang, copy } = usePortalCraftCopy();
  const { themeMode, toggleTheme } = useThemeStore();
  const site = useSettingsStore(state => state.settings?.site);
  const { isLoggedIn, consolePath } = usePortalConsole();
  const symbol = useSettingsStore(state => catalogueSymbol(state.settings?.currency));
  const [mobileOpen, setMobileOpen] = useState(false);
  const [scrolled, setScrolled] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const siteName = site?.name || 'LAIAI';
  const siteLogo = site?.logo;
  const wideMenu = (lang === 'es' || lang === 'pt' || lang === 'vi') ? screens.xl : screens.lg;
  const legalSuffix = lang.startsWith('zh') ? '.html' : '_en.html';
  const onCover = activeKey === 'home' && !scrolled;
  const isDocs = activeKey === 'docs';
  const floatingNav = activeKey === 'home' || activeKey === 'models' || isDocs;

  useLayoutEffect(() => {
    if (navigation === 'PUSH' && !hash) window.scrollTo({ top: 0, behavior: 'instant' });
  }, [pathname, hash, navigation]);

  useEffect(() => {
    // Document and model detail pages own their titles, including deep links.
    if (activeKey === 'models' || activeKey === 'docs') return;
    const pageTitle = activeKey === 'auth' ? title : copy.nav[activeKey];
    document.title = activeKey === 'home' || !pageTitle
      ? site?.title?.trim() && site.title !== siteName + ' AI Gateway'
        ? site.title : siteName + ' · ' + copy.footer.tagline
      : pageTitle + ' - ' + siteName;
  }, [activeKey, copy.nav, copy.footer.tagline, site?.title, siteName, title]);

  useEffect(() => {
    const root = document.documentElement;
    root.classList.add('portal-editorial-active');
    // Trackpad bounce near the boundary shouldn't toggle the floating frame.
    const onScroll = () => {
      const y = window.scrollY;
      setScrolled(compact => compact ? y > 12 : y > 36);
    };
    onScroll();
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      window.removeEventListener('scroll', onScroll);
      root.classList.remove('portal-editorial-active');
    };
  }, []);

  useEffect(() => {
    if (isDocs) return;
    function onKey(event: KeyboardEvent) {
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k' || event.isComposing) return;
      if (document.querySelector('dialog[open], .ant-modal-wrap:not([style*="display: none"]), .ant-drawer-open')) return;
      event.preventDefault();
      const field = document.getElementById('gateway-search');
      if (field && field.getBoundingClientRect().top > 80) field.focus();
      else setSearchOpen(true);
    }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [isDocs]);

  const supportedLanguages = availableLanguages(site);
  const langMenuItems = supportedLanguages.filter(lng => LANG_NAME_MAP[lng]).map(lng => ({
    key: lng,
    label: LANG_NAME_MAP[lng],
    onClick: () => {
      persistUserLanguagePreference(lng);
      void i18n.changeLanguage(normalizeLanguage(lng));
      setMobileOpen(false);
    },
  }));
  const languagePicker = langMenuItems.length > 1 && (
    <Dropdown trigger={['click']} placement="bottomRight"
      menu={{ items: langMenuItems, selectable: true, selectedKeys: [lang],
        style: { maxHeight: 'min(68svh, 440px)', overflowY: 'auto' } }}>
      <button type="button" className="ed-btn-icon" aria-label={t('header.language', '切换语言')}
        title={LANG_NAME_MAP[lang]}>
        <Globe size={18} aria-hidden />
      </button>
    </Dropdown>
  );
  const closeMenu = () => setMobileOpen(false);
  const compactLabel = isLoggedIn ? copy.nav.dashboard : copy.nav.login;
  const primaryAction = isLoggedIn
    ? { to: consolePath, label: copy.nav.dashboard }
    : { to: '/register', label: copy.nav.register };
  const primaryLink = (
    <Link to={primaryAction.to} state={authOrigin} className="ed-btn-primary" onClick={closeMenu}>
      {primaryAction.label}<ArrowRight size={15} aria-hidden />
    </Link>
  );

  const links = (
    <nav className="ed-nav-links" aria-label={copy.nav.navigation}>
      {portalNavigation.map(({ key, to }) => key === 'models' && wideMenu ?
        <ModelsNav key={key} to={to} active={activeKey === key}/> : (
        <Link key={key} to={to} className="ed-nav-link" onClick={closeMenu}
          aria-current={activeKey === key ? 'page' : undefined}>
          {copy.nav[key]}
        </Link>
      ))}
    </nav>
  );
  const brand = (
    <Link to="/home" className="ed-brand-link" aria-label={siteName} onClick={closeMenu}>
      {siteLogo ? <img src={siteLogo} alt="" width={27} height={27} /> : <LaiaiBrandMark size={27} />}
      <span className="ed-brand-word">{siteName}</span>
    </Link>
  );

  return (
    <PortalCurrency.Provider value={symbol}>
    <div className="portal-editorial-shell" data-page={activeKey} data-floating-nav={floatingNav}>
      <div className={scrolled ? 'ed-nav-wrap is-scrolled' : 'ed-nav-wrap'}>
        <header className="ed-nav">
          {brand}
          {wideMenu && links}
          <div className="ed-nav-actions">
            {hasInlineSearch ? (
              wideMenu && <span className="ed-search-space" aria-hidden="true" />
            ) : (
              <button type="button" aria-label={copy.nav.searchTrigger}
                aria-keyshortcuts={isDocs ? undefined : 'Meta+k Control+k'}
                title={copy.nav.searchTrigger} onClick={() => setSearchOpen(true)}
                className="ed-btn-icon ed-find-trigger" data-covered={onCover && !searchOpen}>
                <Search size={18} />
              </button>
            )}
            {site?.enable_theme_toggle !== false && (
              <button type="button" aria-label={copy.nav.themeSwitchTitle}
                title={copy.nav.themeSwitchTitle} onClick={toggleTheme} className="ed-btn-icon">
                {themeMode === 'light' ? <Moon size={18} /> : <Sun size={18} />}
              </button>
            )}
            {languagePicker}
            {wideMenu ? (
              <div className="ed-account-links">
                {!isLoggedIn && <Link to="/login" state={authOrigin} className="ed-signin">{copy.nav.login}</Link>}
                {primaryLink}
              </div>
            ) : (
              <>
                <Link state={authOrigin} className="ed-compact-login" data-console={isLoggedIn}
                  aria-label={compactLabel} title={compactLabel} to={isLoggedIn ? consolePath : '/login'}>
                  {isLoggedIn ? <LayoutDashboard size={18} aria-hidden /> : <LogIn size={18} aria-hidden />}
                  <span>{compactLabel}</span>
                </Link>
                <button type="button" aria-label={copy.nav.menu} aria-expanded={mobileOpen}
                  onClick={() => setMobileOpen(true)} className="ed-btn-icon">
                  <Menu size={21} />
                </button>
              </>
            )}
          </div>
        </header>
      </div>

      <ModelSearch open={searchOpen} onClose={() => setSearchOpen(false)} />
      {!wideMenu && (
        <Drawer open={mobileOpen} onClose={closeMenu} size="min(340px, 91vw)"
          rootClassName="ed-menu" title={brand} closeIcon={<X size={18} />} destroyOnHidden>
          {links}
          <div className="ed-menu-account">
            {primaryLink}
            {!isLoggedIn && <Link to="/login" state={authOrigin} className="ed-btn-secondary" onClick={closeMenu}>{copy.nav.login}</Link>}
          </div>
        </Drawer>
      )}

      <main className="portal-editorial-main">{children}</main>
      <footer className="ed-footer">
        <div className="ed-wrap ed-footer-row">
          <div className="ed-footer-signature">
            {brand}
            <span>{site?.copyright?.trim() || '© ' + new Date().getFullYear() + ' ' + siteName}</span>
          </div>
          <div className="ed-footer-legal">
            <a href={'/legal/terms' + legalSuffix} target="_blank" rel="noreferrer">{copy.footer.terms}</a>
            <a href={'/legal/privacy' + legalSuffix} target="_blank" rel="noreferrer">{copy.footer.privacy}</a>
          </div>
        </div>
      </footer>
    </div>
    </PortalCurrency.Provider>
  );
}

export default PortalLayout;
