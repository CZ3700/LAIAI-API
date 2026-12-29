import { create } from 'zustand';
import { preferences } from '../utils/preferences';
import { createJSONStorage, persist } from 'zustand/middleware';

type ThemePreference = 'light' | 'dark' | 'system';
export type ThemeMode = 'light' | 'dark';

interface ThemeState {
  themePreference: ThemePreference;
  themeMode: ThemeMode;
  setThemePreference: (pref: ThemePreference) => void;
  toggleTheme: () => void;
  setTheme: (mode: ThemeMode) => void;
}

const getSystemTheme = (): ThemeMode => {
  if (typeof window !== 'undefined' && window.matchMedia) {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  return 'light';
};

export const useThemeStore = create<ThemeState>()(
  persist(
    (set, get) => ({
      themePreference: 'light',
      themeMode: 'light',
      setThemePreference: (pref) => {
        const mode = pref === 'system' ? getSystemTheme() : pref;
        set({ themePreference: pref, themeMode: mode });
      },
      toggleTheme: () => {
        const nextMode = get().themeMode === 'light' ? 'dark' : 'light';
        set({ themePreference: nextMode, themeMode: nextMode });
      },
      setTheme: (mode) => set({ themePreference: mode, themeMode: mode }),
    }),
    {
      name: 'laiai-theme-storage',
      storage: createJSONStorage(() => preferences),
      onRehydrateStorage: () => (state) => {
        if (state && state.themePreference === 'system') {
          state.themeMode = getSystemTheme();
        }
      },
    },
  ),
);
