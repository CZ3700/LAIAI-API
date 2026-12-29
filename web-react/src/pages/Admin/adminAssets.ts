export type AssetNamespace = 'asset_manager' | 'asset_manager_intl';

export interface AssetConfigFields {
  volc_access_key: string;
  volc_secret_key: string;
  volc_group_id: string;
  volc_project_name: string;
  volc_region: string;
}

interface AssetConfig {
  namespace: AssetNamespace;
  hasSecret: boolean;
  fields: AssetConfigFields;
}

// A late response for a different region must never fill the current form.
export function normalizeAssetConfig(namespace: AssetNamespace, data: unknown): AssetConfig | null {
  if (!data || typeof data !== 'object') return null;
  const { ns, volc_access_key, volc_secret_mask, volc_group_id, volc_project_name, volc_region } = data as Record<string, unknown>;
  if (ns !== namespace || typeof volc_access_key !== 'string' || typeof volc_secret_mask !== 'string' ||
      typeof volc_group_id !== 'string' || typeof volc_project_name !== 'string' || typeof volc_region !== 'string') {
    return null;
  }
  return {
    namespace,
    hasSecret: Boolean(volc_secret_mask),
    fields: { volc_access_key, volc_secret_key: '', volc_group_id, volc_project_name, volc_region },
  };
}

// The PUT acknowledges the namespace. Verify the publicly readable fields
// separately, as the service persists each field independently.
export function savedAssetConfig(
  namespace: AssetNamespace,
  response: { ok?: boolean; ns?: string } | null,
  submitted: AssetConfigFields,
  loaded: AssetConfig | null,
): boolean {
  if (response?.ok !== true || response.ns !== namespace || loaded?.namespace !== namespace || !loaded.hasSecret) return false;
  const { fields } = loaded;
  return fields.volc_access_key === submitted.volc_access_key.trim() &&
    fields.volc_group_id === (submitted.volc_group_id?.trim() || '') &&
    fields.volc_project_name === (submitted.volc_project_name?.trim() || 'default') &&
    fields.volc_region === (submitted.volc_region?.trim() || 'cn-beijing');
}
