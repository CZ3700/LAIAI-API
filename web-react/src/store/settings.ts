import { preferences } from '../utils/preferences';
import { create } from 'zustand';
import type { AllSettings } from '../types';
import i18n from '../i18n';
import request from '../utils/request';
import { getUserLanguagePreference, normalizeLanguage, preferredLanguage } from '../utils/language';
import { useThemeStore } from './theme';

interface SettingsState {
  settings: AllSettings | null;
  initialSettingsLoaded: boolean;
  fetchSettings: (force?: boolean) => Promise<void>;
  updateStoreSettings: (settings: AllSettings) => void;
}

const applySiteSettings = (site?: AllSettings['site']) => {
  if (!site) return;
  if (site.title) {
    document.title = site.title;
    preferences.setItem('laiai_site_title', site.title);
  }
  if (site.admin_path) {
    preferences.setItem('laiai_admin_path', site.admin_path);
  }
  const themeStore = useThemeStore.getState();
  const storedTheme = preferences.getItem('laiai-theme-storage');
  if (!storedTheme && site.default_theme) {
    themeStore.setTheme(site.default_theme);
  }
  const target = preferredLanguage(site, getUserLanguagePreference() || (!site.default_language ? i18n.language : undefined));
  if (normalizeLanguage(i18n.language) !== target) {
    void i18n.changeLanguage(target);
  }
};

const cachedTitle = preferences.getItem('laiai_site_title');
if (cachedTitle) document.title = cachedTitle;

let _fetchingPromise: Promise<void> | null = null;

const useSettingsStore = create<SettingsState>((set, get) => ({
  settings: null,
  initialSettingsLoaded: false,
  fetchSettings: async (force = false) => {
    if (!force && get().settings) return;
    if (_fetchingPromise) return _fetchingPromise;
    _fetchingPromise = (async () => {
      try {
        const response = (await request.get('/settings')) as AllSettings;
        applySiteSettings(response?.site);
        set({ settings: response });
      } catch (error) {
        console.error('Failed to fetch settings:', error);
      } finally {
        _fetchingPromise = null;
        set({ initialSettingsLoaded: true });
      }
    })();
    return _fetchingPromise;
  },
  updateStoreSettings: (settings) => {
    applySiteSettings(settings.site);
    set({ settings, initialSettingsLoaded: true });
  },
}));

export default useSettingsStore;
