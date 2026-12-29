import { publicModel, publicProvider } from './providerBrand';
import { useEffect, useState } from 'react';
import request from '../../utils/request';
import { coalesceAsync } from '../../utils/coalesceAsync';
import { setLobeIconVersions } from '../../components/SmartSvgIcon';

export interface PortalProviderItem {
  id: number;
  name: string;
  name_en?: string;
  logo?: string;
  model_count?: number;
}

export interface PortalTypeItem {
  id: number;
  name: string;
  name_en?: string;
  model_count?: number;
}

export interface PortalBilling {
  billing_type: string;
  billing_rule: string;
  pricing_type?: string;
  prompt_rate?: number | string;
  completion_rate?: number | string;
  fixed_rate?: number | string;
  duration_rate?: number | string;
  pricing_tiers?: string | unknown[];
  extended_config?: string | Record<string, unknown>;
}

export interface PortalModelItem {
  type_id?: number | string;
  original_id?: string;
  variants?: PortalModelItem[];
  id: number;
  mid?: string;
  name: string;
  model_id: string;
  logo?: string;
  provider_id?: number | string;
  provider_logo?: string;
  provider_name?: string;
  provider_name_en?: string;
  type_name?: string;
  type_name_en?: string;
  description?: string;
  description_en?: string;
  model_description?: string;
  context_length?: number;
  feature_attributes?: string;
  feature_keys?: string[];
  billing?: PortalBilling | null;
  billing_invalid?: boolean;
  groups?: string[];
  variant_count?: number;
}

export function modelHref(model: PortalModelItem, panel?: 'api' | 'pricing') {
  const id = model.model_id || model.original_id || model.mid || String(model.id);
  return '/home/models?tab=models&model=' + encodeURIComponent(id) + (panel ? '&panel=' + panel : '');
}

export function modelBrand(model: Pick<PortalModelItem, 'model_id' | 'name' | 'provider_name' | 'provider_name_en'>, provider = false) {
  const vendor = [model.provider_name_en, model.provider_name].filter(Boolean).join(' ');
  return provider && vendor ? vendor : [vendor, model.model_id, model.name].filter(Boolean).join(' ');
}

export interface PortalGroupItem {
  name: string;
  display_name: string;
  display_name_en?: string;
  description?: string;
  ratio: string;
  ratio_num: number;
  is_default?: boolean;
  model_count?: number;
}

export interface PortalCatalogSnapshot {
  loading: boolean;
  unavailable: boolean;
  totalModels: number;
  groupTotal: number;
  providers: PortalProviderItem[];
  types: PortalTypeItem[];
  models: PortalModelItem[];
  publicGroups: PortalGroupItem[];
}

const CATALOG_CACHE_TTL_MS = 15_000;

export function usePortalData(refresh = false): PortalCatalogSnapshot {
  const [state, setState] = useState<PortalCatalogSnapshot>({
    loading: true,
    unavailable: false,
    totalModels: 0,
    groupTotal: 0,
    providers: [],
    types: [],
    models: [],
    publicGroups: [],
  });

  useEffect(() => {
    let active = true;
    let lastVersion: string | undefined;

    const load = async () => {
      try {
        const mktRes = await coalesceAsync(
          'portal:marketplace-public',
          () => request.get('/marketplace/public', { skipErrorHandler: true } as any) as Promise<any>,
          { recentMs: CATALOG_CACHE_TTL_MS },
        );

        if (!active) return;

        if (!mktRes) throw new Error('Missing public catalog');
        // Avoid restarting the active route animation on unchanged responses.
        if (refresh) {
          const version = JSON.stringify([mktRes.grouped_models, mktRes.models, mktRes.providers, mktRes.types, mktRes.icon_versions]);
          if (version === lastVersion) return;
          lastVersion = version;
        }
        if (mktRes?.icon_versions && typeof mktRes.icon_versions === 'object') {
          setLobeIconVersions(mktRes.icon_versions, true);
        }

        const rawModels: PortalModelItem[] = Array.isArray(mktRes?.grouped_models) && mktRes.grouped_models.length > 0
          ? mktRes.grouped_models
          : Array.isArray(mktRes?.models)
            ? mktRes.models
            : [];
        const providers: PortalProviderItem[] = Array.isArray(mktRes?.providers) ? mktRes.providers : [];
        const types: PortalTypeItem[] = Array.isArray(mktRes?.types) ? mktRes.types : [];
        const mktGroups: PortalGroupItem[] = Array.isArray(mktRes?.groups) ? mktRes.groups : [];
        const totalModels = typeof mktRes?.total === 'number' ? mktRes.total : rawModels.length;
        const groupTotal = typeof mktRes?.group_total === 'number' ? mktRes.group_total : rawModels.length;

        setState({
          loading: false,
          unavailable: false,
          totalModels,
          groupTotal,
          providers: providers.map(publicProvider),
          types,
          models: rawModels.map(publicModel),
          publicGroups: mktGroups,
        });
      } catch {
        if (!active) return;
        setState(prev => lastVersion ? prev : { ...prev, loading: false, unavailable: true });
      }
    };

    const reload = () => { if (!document.hidden) void load(); };
    void load();
    if (!refresh) return () => { active = false; };
    const timer = window.setInterval(reload, 60000);
    document.addEventListener('visibilitychange', reload);
    window.addEventListener('focus', reload);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', reload);
      window.removeEventListener('focus', reload);
      active = false;
    };
  }, [refresh]);

  return state;
}
