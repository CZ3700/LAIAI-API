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

export interface PortalModelItem {
  id: number;
  mid?: string;
  name: string;
  model_id: string;
  provider_name?: string;
  provider_name_en?: string;
  type_name?: string;
  type_name_en?: string;
  description?: string;
  description_en?: string;
  groups?: string[];
  variant_count?: number;
}

export interface PortalGroupItem {
  name: string;
  display_name: string;
  description?: string;
  ratio: string;
  ratio_num: number;
  is_default?: boolean;
  model_count?: number;
}

export interface PortalCatalogSnapshot {
  loading: boolean;
  totalModels: number;
  groupTotal: number;
  providers: PortalProviderItem[];
  types: PortalTypeItem[];
  featuredModels: PortalModelItem[];
  publicGroups: PortalGroupItem[];
}

const CATALOG_CACHE_TTL_MS = 15_000;

export function usePortalData(): PortalCatalogSnapshot {
  const [state, setState] = useState<PortalCatalogSnapshot>({
    loading: true,
    totalModels: 0,
    groupTotal: 0,
    providers: [],
    types: [],
    featuredModels: [],
    publicGroups: [],
  });

  useEffect(() => {
    let active = true;

    const load = async () => {
      try {
        const [mktRes, grpRes] = await Promise.all([
          coalesceAsync(
            'portal:marketplace-public',
            () => request.get('/marketplace/public', { skipErrorHandler: true } as any) as Promise<any>,
            { recentMs: CATALOG_CACHE_TTL_MS },
          ).catch(() => null),
          coalesceAsync(
            'portal:groups-public',
            () => request.get('/groups/public', { skipErrorHandler: true } as any) as Promise<any>,
            { recentMs: CATALOG_CACHE_TTL_MS },
          ).catch(() => null),
        ]);

        if (!active) return;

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
        const endpointGroups: PortalGroupItem[] = Array.isArray(grpRes?.data) ? grpRes.data : [];

        // Prefer marketplace groups (which carry model_count), enriched or supplemented by /groups/public
        const mergedGroups = mktGroups.length > 0 ? mktGroups : endpointGroups;
        const totalModels = typeof mktRes?.total === 'number' ? mktRes.total : rawModels.length;
        const groupTotal = typeof mktRes?.group_total === 'number' ? mktRes.group_total : rawModels.length;

        setState({
          loading: false,
          totalModels,
          groupTotal,
          providers,
          types,
          featuredModels: rawModels.slice(0, 6),
          publicGroups: mergedGroups,
        });
      } catch {
        if (!active) return;
        setState((prev) => ({ ...prev, loading: false }));
      }
    };

    void load();
    return () => {
      active = false;
    };
  }, []);

  return state;
}
