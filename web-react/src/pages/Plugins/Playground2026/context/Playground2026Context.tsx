import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { App } from 'antd';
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

interface HandoffPayload {
  homeMode?: string;
  prompt?: string;
  modelMid?: string;
  videoMode?: string;
  paramValues?: Record<string, any>;
  sourceAsset?: PGAsset;
  firstFrame?: PGAsset;
  lastFrame?: PGAsset;
  referenceAssets?: PGAsset[];
  referenceUrls?: string[];
  audioSubMode?: 'generate' | 'tts';
  voiceId?: string;
  ratio?: string;
  resolution?: string;
  duration?: number;
  format?: string;
  skillId?: string;
  editImageUrl?: string;
  autoSubmit?: boolean;
  nonce: number;
}

interface PG26ContextValue {
  loadingConfig: boolean;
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
  handoff: HandoffPayload | null;
  consumeHandoff: () => HandoffPayload | null;
  setHandoff: (h: Omit<HandoffPayload, 'nonce'>) => void;
  refreshAlbums: () => Promise<void>;
  refreshStorageStats: () => Promise<void>;
  toggleFavoriteModel: (mid: string) => Promise<void>;
  updatePrefs: (patch: Partial<PGUserPrefs>) => Promise<void>;
  recordRecentModule: (moduleKey: string) => void;
  modelsByType: (type: PGMediaType | 'chat') => PlaygroundModel[];
  assetsVersion: number;
  bumpAssetsVersion: () => void;
  registerPendingTask: (asset: PGAsset) => void;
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
  const { message } = App.useApp();
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [models, setModels] = useState<PlaygroundModel[]>([]);
  const [navModules, setNavModules] = useState<UserNavModule[]>(defaultUserNavModules());
  const [promptPresets, setPromptPresets] = useState<PGPromptPreset[]>([]);
  const [storageConfigured, setStorageConfigured] = useState(false);
  const [promptOptimizeEnabled, setPromptOptimizeEnabled] = useState(true);
  const [errorMappings, setErrorMappings] = useState<PGErrorMapping[]>([]);
  const [skills, setSkills] = useState<PGSkill[]>([]);
  const [skillCategories, setSkillCategories] = useState<PGSkillCategory[]>([]);
  const [prefs, setPrefs] = useState<PGUserPrefs>({});
  const [albums, setAlbums] = useState<PGAlbum[]>([]);
  const [storageStats, setStorageStats] = useState<PGStorageStats>({
    used_bytes: 0,
    quota_bytes: 100 * 1024 * 1024,
    file_count: 0,
    storage_configured: false,
  });
  const [handoff, setHandoffState] = useState<HandoffPayload | null>(null);
  const handoffRef = useRef<HandoffPayload | null>(null);
  const [assetsVersion, setAssetsVersion] = useState(0);
  const pendingMapRef = useRef<Map<string, PGAsset>>(new Map());

  const bumpAssetsVersion = useCallback(() => setAssetsVersion((v) => v + 1), []);

  const refreshAlbums = useCallback(async () => {
    try {
      const res = await pgApi.listAlbums();
      setAlbums(Array.isArray(res?.data) ? res.data : []);
    } catch {
      // ignore
    }
  }, []);

  const refreshStorageStats = useCallback(async () => {
    try {
      const res = await pgApi.getStorageStats();
      if (res) setStorageStats(res);
    } catch {
      // ignore
    }
  }, []);

  const refreshSkills = useCallback(async () => {
    try {
      const [cats, sk] = await Promise.all([
        pgApi.listSkillCategories().catch(() => ({ data: [] })),
        pgApi.listSkills().catch(() => ({ data: [] })),
      ]);
      setSkillCategories(Array.isArray(cats?.data) ? cats.data : []);
      setSkills(Array.isArray(sk?.data) ? sk.data : []);
    } catch {
      // ignore
    }
  }, []);

  const loadBootstrap = useCallback(async () => {
    setLoadingConfig(true);
    try {
      const [cfg, prefRes, albRes, statsRes, pendingRes] = await Promise.all([
        pgApi.getPublicConfig(),
        pgApi.getPrefs().catch(() => ({ prefs: {} })),
        pgApi.listAlbums().catch(() => ({ data: [] })),
        pgApi.getStorageStats().catch(() => null),
        pgApi.listAssets({ source: 'work', per_page: 30 }).catch(() => ({ data: [] })),
      ]);
      setModels(Array.isArray(cfg?.models) ? cfg.models : []);
      setNavModules(normalizeUserNavModules(cfg?.user_nav_modules));
      setPromptPresets(Array.isArray(cfg?.prompt_presets) ? cfg.prompt_presets : []);
      setStorageConfigured(Boolean(cfg?.storage_configured));
      setPromptOptimizeEnabled(cfg?.prompt_optimize_enabled !== false);
      setErrorMappings(Array.isArray(cfg?.error_mappings) ? cfg.error_mappings : []);
      setPrefs(prefRes?.prefs || {});
      setAlbums(Array.isArray(albRes?.data) ? albRes.data : []);
      if (statsRes) setStorageStats(statsRes);
      void refreshSkills();
      for (const a of pendingRes?.data || []) {
        if (a.status === 'pending' && a.upstream_task_id) {
          pendingMapRef.current.set(a.upstream_task_id, a);
        }
      }
    } catch (e: any) {
      message.error(e?.message || '加载创作中心配置失败');
    } finally {
      setLoadingConfig(false);
    }
  }, [message]);

  useEffect(() => {
    void loadBootstrap();
  }, [loadBootstrap]);

  // Background poller for async video/media tasks (persists result on completion)
  useEffect(() => {
    const timer = window.setInterval(async () => {
      const entries = Array.from(pendingMapRef.current.entries());
      if (entries.length === 0) return;
      for (const [taskId, asset] of entries) {
        try {
          const st = await pgApi.getTaskStatus(taskId);
          const status = String(st?.status || '').toLowerCase();
          if (status === 'succeeded' || status === 'success' || status === 'completed') {
            pendingMapRef.current.delete(taskId);
            const resultUrl =
              st?.result_url ||
              st?.output?.video_url ||
              st?.data?.video_url ||
              st?.url ||
              '';
            if (resultUrl) {
              const persisted = await pgApi
                .persistAsset({
                  asset_id: asset.id,
                  source_url: resultUrl,
                  media_type: asset.media_type,
                })
                .catch(() => null);
              await pgApi.patchAssetRecord(asset.id, {
                status: 'done',
                file_url: persisted?.file_url || resultUrl,
                file_size: persisted?.file_size || 0,
              });
            } else {
              await pgApi.patchAssetRecord(asset.id, { status: 'done' });
            }
            bumpAssetsVersion();
            void refreshStorageStats();
          } else if (status === 'failed' || status === 'error' || status === 'cancelled' || status === 'canceled') {
            pendingMapRef.current.delete(taskId);
            await pgApi.patchAssetRecord(asset.id, {
              status: 'error',
              error_message: st?.fail_reason || st?.error || '生成失败',
            });
            bumpAssetsVersion();
          }
        } catch {
          // transient error, retry next tick
        }
      }
    }, 4000);
    return () => window.clearInterval(timer);
  }, [bumpAssetsVersion, refreshStorageStats]);

  const registerPendingTask = useCallback((asset: PGAsset) => {
    if (asset.upstream_task_id) {
      pendingMapRef.current.set(asset.upstream_task_id, asset);
    }
    bumpAssetsVersion();
  }, [bumpAssetsVersion]);

  const updatePrefs = useCallback(async (patch: Partial<PGUserPrefs>) => {
    setPrefs((prev) => {
      const next = { ...prev, ...patch };
      void pgApi.putPrefs(next).catch(() => {});
      return next;
    });
  }, []);

  const favoriteModelMids = useMemo(() => new Set(prefs.favorite_models || []), [prefs.favorite_models]);

  const toggleFavoriteModel = useCallback(
    async (mid: string) => {
      const current = new Set(prefs.favorite_models || []);
      if (current.has(mid)) current.delete(mid);
      else current.add(mid);
      await updatePrefs({ favorite_models: Array.from(current) });
    },
    [prefs.favorite_models, updatePrefs],
  );

  const recordRecentModule = useCallback(
    (moduleKey: string) => {
      setPrefs((prev) => {
        const list = [moduleKey, ...(prev.recent_modules || []).filter((k) => k !== moduleKey)].slice(0, 6);
        const next = { ...prev, recent_modules: list };
        void pgApi.putPrefs(next).catch(() => {});
        return next;
      });
    },
    [],
  );

  const modelsByType = useCallback(
    (type: PGMediaType | 'chat') => models.filter((m) => m.scheme_type === type),
    [models],
  );

  const setHandoff = useCallback((h: Omit<HandoffPayload, 'nonce'>) => {
    const next: HandoffPayload = { ...h, nonce: Date.now() };
    handoffRef.current = next;
    setHandoffState(next);
  }, []);

  const consumeHandoff = useCallback(() => {
    const cur = handoffRef.current;
    if (!cur) return null;
    handoffRef.current = null;
    setHandoffState(null);
    return cur;
  }, []);

  const value: PG26ContextValue = {
    loadingConfig,
    models,
    navModules,
    promptPresets,
    storageConfigured,
    promptOptimizeEnabled,
    errorMappings,
    skills,
    skillCategories,
    refreshSkills,
    prefs,
    albums,
    storageStats,
    favoriteModelMids,
    handoff,
    consumeHandoff,
    setHandoff,
    refreshAlbums,
    refreshStorageStats,
    toggleFavoriteModel,
    updatePrefs,
    recordRecentModule,
    modelsByType,
    assetsVersion,
    bumpAssetsVersion,
    registerPendingTask,
  };

  return <PG26Context.Provider value={value}>{children}</PG26Context.Provider>;
};
