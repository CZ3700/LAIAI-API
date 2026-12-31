import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { App } from 'antd';
import i18n from 'i18next';
import useAuthStore, { currentRequestToken } from '../../../../store/auth';
import { useResource, type ResourceState } from '../media/useResource';
import { usePendingTasks } from '../media/usePendingTasks';
import type { PendingVideo } from '../services/taskSettlement';
import { wasCanceled } from '../services/mediaResults';
import { useNavigate } from 'react-router-dom';
import { createHandoff, type HandoffPayload } from './handoff';
import type { PlaygroundModel } from '../../components/scheme/types';
import { defaultUserNavModules, normalizeUserNavModules, type UserNavModule } from '../../components/scheme/userNavModules';
import {
  pgApi,
  type PGAlbum,
  type PGAsset,
  type PGErrorMapping,
  type PGMediaType,
  type PGPromptPreset,
  type PGSkill,
  type PGSkillCategory,
  type PGStorageStats,
  type PGUserPrefs,
} from '../services/pg2026Api';

export type { HandoffPayload } from './handoff';

interface PG26ContextValue {
  loadingConfig: boolean;
  configError: boolean;
  catalogUnavailable: boolean;
  reloadConfig: () => void;
  prefsState: ResourceState;
  albumsState: ResourceState;
  storageState: ResourceState;
  skillsState: ResourceState;
  pendingState: ResourceState;
  linkingVideo: boolean;
  refreshPendingTasks: () => void;
  forgetPendingTask: (asset: PGAsset) => void;
  getSessionSignal: () => AbortSignal;
  models: PlaygroundModel[];
  navModules: UserNavModule[];
  promptPresets: PGPromptPreset[];
  storageConfigured: boolean;
  promptOptimizeEnabled: boolean;
  errorMappings: PGErrorMapping[];
  skills: PGSkill[];
  skillCategories: PGSkillCategory[];
  refreshSkills: () => Promise<void>;
  prefs: PGUserPrefs;
  albums: PGAlbum[];
  storageStats: PGStorageStats;
  favoriteModelMids: Set<string>;
  openTool: (path: string, data: Omit<HandoffPayload, 'nonce'>) => void;
  consumeHandoff: ReturnType<typeof createHandoff>['consume'];
  refreshAlbums: () => Promise<void>;
  refreshStorageStats: () => Promise<void>;
  toggleFavoriteModel: (mid: string) => Promise<void>;
  updatePrefs: (patch: Partial<PGUserPrefs>) => Promise<void>;
  recordRecentModule: (moduleKey: string) => void;
  modelsByType: (type: PGMediaType | 'chat') => PlaygroundModel[];
  assetsVersion: number;
  bumpAssetsVersion: () => void;
  registerPendingTask: (asset: PendingVideo) => void;
}

const PG26Context = createContext<PG26ContextValue | null>(null);

export const usePlayground2026 = (): PG26ContextValue => {
  const ctx = useContext(PG26Context);
  if (!ctx) {
    throw new Error('usePlayground2026 must be used inside Playground2026Provider');
  }
  return ctx;
};

export const Playground2026Provider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const account = useAuthStore(state => [state.user?.org_id, state.user?.id].join(':'));
  return <StudioSession key={account}>{children}</StudioSession>;
};

const emptyStorage: PGStorageStats = { used_bytes: 0, quota_bytes: 0, file_count: 0, storage_configured: false };

async function loadConfig(signal: AbortSignal) {
  const config = await pgApi.getPublicConfig(signal);
  if (!Array.isArray(config?.models)) throw new Error();
  return config;
}

async function loadSkills(signal: AbortSignal) {
  const [categories, skills] = await Promise.all([pgApi.listSkillCategories(signal), pgApi.listSkills({}, signal)]);
  if (!Array.isArray(categories?.data) || !Array.isArray(skills?.data)) throw new Error();
  return { categories: categories.data, skills: skills.data };
}

async function loadAlbums(signal: AbortSignal) {
  const response = await pgApi.listAlbums(signal);
  if (!Array.isArray(response?.data)) throw new Error();
  return response.data;
}

async function loadStorage(signal: AbortSignal) {
  const stats = await pgApi.getStorageStats(signal);
  if (!stats || typeof stats.used_bytes !== 'number') throw new Error();
  return stats;
}

const StudioSession: React.FC<React.PropsWithChildren> = ({ children }) => {
  const { message } = App.useApp();
  const session = useRef(new AbortController());
  const getSessionSignal = useCallback(() => session.current.signal, []);
  useEffect(() => {
    if (session.current.signal.aborted) session.current = new AbortController();
    const active = session.current;
    return () => active.abort();
  }, []);

  const config = useResource(loadConfig, null);
  const { data: albums, state: albumsState, refresh: refreshAlbums } = useResource(loadAlbums, []);
  const { data: storageStats, state: storageState, refresh: refreshStorageStats } = useResource(loadStorage, emptyStorage);
  const { data: library, state: skillsState, refresh: refreshSkills } = useResource(loadSkills, { categories: [], skills: [] });
  const storageConfigured = Boolean(config.data?.storage_configured);
  const catalogUnavailable = Boolean(config.data?.catalog_unavailable);
  const models = useMemo(() => config.data?.models || [], [config.data]);
  const navModules = useMemo(() => config.data
    ? normalizeUserNavModules(config.data.user_nav_modules) : defaultUserNavModules(), [config.data]);

  const navigate = useNavigate();
  const [handoff] = useState(createHandoff);
  const [assetsVersion, setAssetsVersion] = useState(0);
  const bumpAssetsVersion = useCallback(() => setAssetsVersion(v => v + 1), []);
  const pending = usePendingTasks(config.data ? storageConfigured : undefined, bumpAssetsVersion, refreshStorageStats);

  const prefsRef = useRef<PGUserPrefs | null>(null);
  const saved = useRef<PGUserPrefs>({});
  const pendingModule = useRef('');
  const writes = useRef(Promise.resolve());
  const loadPrefs = useCallback(async (signal: AbortSignal) => {
    const { prefs } = await pgApi.getPrefs(signal);
    signal.throwIfAborted();
    if (!prefs || typeof prefs !== 'object' || Array.isArray(prefs)) throw new Error();
    prefsRef.current = saved.current = prefs;
    return prefs;
  }, []);
  const { data: prefs, setData: setPrefs, state: prefsState, refresh: refreshPrefs } = useResource(loadPrefs, {});

  const updatePrefs = useCallback(async (patch: Partial<PGUserPrefs>) => {
    const signal = getSessionSignal();
    if (!prefsRef.current || signal.aborted) {
      if (!signal.aborted) message.warning(i18n.t('studio:media.prefsUnavailable'));
      return;
    }
    const next = { ...prefsRef.current, ...patch };
    prefsRef.current = next;
    setPrefs(next);
    // PUT replaces the complete document. Serializing prevents a slower
    // earlier response from erasing a more recent favourite or navigation.
    const token = currentRequestToken();
    writes.current = writes.current.then(async () => {
      if (signal.aborted || token !== currentRequestToken()) return;
      try {
        const response = await pgApi.putPrefs(next, signal);
        saved.current = response.prefs || next;
      } catch (error) {
        if (signal.aborted || wasCanceled(error) || prefsRef.current !== next) return;
        prefsRef.current = saved.current;
        setPrefs(saved.current);
        message.error(i18n.t('studio:media.saveFailed'));
      }
    });
    await writes.current;
  }, [getSessionSignal, message, setPrefs]);

  const favoriteModelMids = useMemo(() => new Set<string>(prefs.favorite_models || []), [prefs.favorite_models]);
  const toggleFavoriteModel = useCallback(async (mid: string) => {
    const next = new Set(prefsRef.current?.favorite_models || []);
    if (next.has(mid)) next.delete(mid);
    else next.add(mid);
    await updatePrefs({ favorite_models: Array.from(next) });
  }, [updatePrefs]);

  const recordRecentModule = useCallback((key: string) => {
    if (!prefsRef.current) {
      pendingModule.current = key;
      return;
    }
    pendingModule.current = '';
    const recent = prefsRef.current.recent_modules || [];
    if (recent[0] === key) return;
    void updatePrefs({ recent_modules: [key, ...recent.filter(k => k !== key)].slice(0, 6) });
  }, [updatePrefs]);

  useEffect(() => {
    if (prefsState === 'ready' && pendingModule.current) recordRecentModule(pendingModule.current);
  }, [prefsState, recordRecentModule]);

  const reloadConfig = () => {
    if (prefsState === 'error') void refreshPrefs();
    if (storageState === 'error') void refreshStorageStats();
    if (albumsState === 'error') void refreshAlbums();
    if (skillsState === 'error') void refreshSkills();
    if (pending.pendingState === 'error') pending.refreshPendingTasks();
    if (config.state === 'error' || (catalogUnavailable && config.state !== 'loading')) void config.refresh();
  };

  const modelsByType = useCallback(
    (type: PGMediaType | 'chat') => models.filter((m) => m.scheme_type === type),
    [models],
  );

  const openTool = useCallback((path: string, data: Omit<HandoffPayload, 'nonce'>) => {
    navigate(path, { state: handoff.prepare(path, data) });
  }, [handoff, navigate]);

  const value: PG26ContextValue = {
    // Keep the mounted editor and any unsaved inputs while retrying the catalog.
    loadingConfig: !config.data && config.state === 'loading',
    configError: !config.data && config.state === 'error',
    catalogUnavailable,
    reloadConfig,
    getSessionSignal,
    prefsState,
    albumsState,
    storageState,
    skillsState,
    ...pending,
    models,
    navModules,
    promptPresets: config.data?.prompt_presets || [],
    storageConfigured,
    promptOptimizeEnabled: config.data?.prompt_optimize_enabled !== false,
    errorMappings: config.data?.error_mappings || [],
    skills: library.skills,
    skillCategories: library.categories,
    refreshSkills,
    prefs,
    albums,
    storageStats,
    favoriteModelMids,
    openTool,
    consumeHandoff: handoff.consume,
    refreshAlbums,
    refreshStorageStats,
    toggleFavoriteModel,
    updatePrefs,
    recordRecentModule,
    modelsByType,
    assetsVersion,
    bumpAssetsVersion,
  };

  return <PG26Context.Provider value={value}>{children}</PG26Context.Provider>;
};
