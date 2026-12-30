import type { ImageSpecialParamsConfig, PlaygroundModel, SchemeParam } from '../../components/scheme/types';
import type { UserNavModule } from '../../components/scheme/userNavModules';
import type { PGErrorMapping } from '../services/pg2026Api';

export const endpoints = {
  image: ['/v1/images/generations', '/v1/images/edits', '/api/v1/tools-sync/enhance-image', '/api/v1/tools-sync/remove-image-background'],
  video: ['/v1/video/generations'],
  video_enhance: ['/api/v1/tools/enhance-video', '/api/v1/tools/enhance-video-fast', '/api/v1/tools/enhance-video-generative'],
  audio: ['/v1/audio/speech', '/v1/audio/generations', '/v1/audio/transcriptions'],
  chat: ['/v1/chat/completions'],
};

export type VoiceLibrary = NonNullable<PlaygroundModel['voice_library']>;
export type SchemeType = keyof typeof endpoints;
export type Scheme = {
  id: string;
  name: string;
  description?: string;
  type: SchemeType;
  endpoint: string;
  poll_endpoint?: string;
  max_reference_images?: number;
  is_system?: boolean;
  params: SchemeParam[];
  image_special_params?: ImageSpecialParamsConfig;
  voice_library?: VoiceLibrary;
};
export type Grant = {
  user_id: number;
  email: string;
  name: string;
  user_uid: string;
  quota_mb: number;
  remark: string;
};
export type ModelRow = {
  mid: string;
  model: string;
  display_name: string;
  type_name: string;
  provider_name: string;
  enabled: boolean;
  scheme_id: string;
  sort_order: number;
  is_default: boolean;
};
export type Override = Partial<Pick<ModelRow, 'enabled' | 'is_default' | 'scheme_id' | 'sort_order'>> & {
  prompt_optimize_enabled?: boolean;
  feature_keys?: string[];
  image_special_params?: ImageSpecialParamsConfig;
  voice_library?: VoiceLibrary;
};
export type StudioConfig = {
  models: ModelRow[];
  schemes: Scheme[];
  space_grants: Grant[];
  model_overrides: Record<string, Override>;
  user_nav_modules: UserNavModule[];
  prompt_optimize: { enabled: boolean; model_id: string; system_prompt: string };
  error_mappings: PGErrorMapping[];
  default_quota_mb: number;
};

const object = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value);
export const positiveInt = (value: unknown): value is number => Number.isSafeInteger(value) && Number(value) > 0;
// The API converts MiB to a signed 64-bit byte count.
export const validQuota = (n: unknown): n is number => positiveInt(n) && n < 2 ** 43;
const withStringId = (item: unknown) => object(item) && typeof item.id === 'string' && !!item.id;

// A malformed read must not be replaced with an editable, empty configuration.
export function isConfig(value: unknown): value is StudioConfig {
  if (!object(value)) return false;
  return Array.isArray(value.models) && value.models.every(m => object(m) && !!m.mid && !!m.model)
    && Array.isArray(value.schemes) && value.schemes.every(s => withStringId(s) && typeof s.name === 'string')
    && Array.isArray(value.space_grants) && value.space_grants.every(g => positiveInt(g?.user_id))
    && Array.isArray(value.user_nav_modules) && value.user_nav_modules.every(withStringId)
    && Array.isArray(value.error_mappings) && value.error_mappings.every(m =>
      typeof m?.pattern === 'string' && typeof m.message === 'string')
    && object(value.model_overrides) && Object.values(value.model_overrides).every(object)
    && object(value.prompt_optimize) && typeof value.prompt_optimize.enabled === 'boolean'
    && validQuota(value.default_quota_mb);
}

// Schemes and grants have independent endpoints. A config save must never
// overwrite an unrelated collection or discard a draft in another tab.
export function changedSettings(saved: StudioConfig, draft: StudioConfig) {
  const keys = ['model_overrides', 'user_nav_modules', 'prompt_optimize', 'error_mappings', 'default_quota_mb'] as const;
  return Object.fromEntries(keys
    .filter(key => saved[key] !== draft[key] && JSON.stringify(saved[key]) !== JSON.stringify(draft[key]))
    .map(key => [key, draft[key]]));
}

export function currentOverride(config: StudioConfig, row: ModelRow): Override {
  const overrides = config.model_overrides;
  if (Object.hasOwn(overrides, row.mid)) return overrides[row.mid];
  if (Object.hasOwn(overrides, row.model)) return overrides[row.model];
  return {};
}

export function advancedChanges(keys: string[], image?: ImageSpecialParamsConfig, voice?: VoiceLibrary): Override {
  const features = [...new Set(keys.map(key => key.trim()).filter(Boolean))];
  const library = voice && { ...voice };
  if (library?.allowlist?.length && library.default && !library.allowlist.includes(library.default)) {
    delete library.default;
  }
  return {
    feature_keys: features.length ? features : undefined,
    image_special_params: image,
    voice_library: library,
  };
}

export function applyModelChange(config: StudioConfig, row: ModelRow, patch: Override): StudioConfig {
  const previous = currentOverride(config, row);
  const override = { ...previous, ...patch };
  for (const key of Object.keys(patch) as (keyof Override)[]) {
    if (patch[key] === undefined) delete override[key];
  }
  if (JSON.stringify(override) === JSON.stringify(previous)) return config;
  return {
    ...config,
    model_overrides: { ...config.model_overrides, [row.mid]: override },
    models: config.models.map(model => model.mid === row.mid ? { ...model, ...patch } : model),
  };
}

// Reseeding can make previously unmatched models available. Keep the open
// form, including pending changes to individual bindings, while accepting
// the server's new automatic matches.
export function refreshBindings(draft: StudioConfig, fresh: StudioConfig): StudioConfig {
  const models = fresh.models.map(row => {
    const override = currentOverride(draft, row);
    return {
      ...row,
      enabled: override.enabled ?? row.enabled,
      scheme_id: override.scheme_id || row.scheme_id,
      is_default: override.is_default ?? row.is_default,
      sort_order: override.sort_order ?? row.sort_order,
    };
  });
  return { ...draft, models, schemes: fresh.schemes };
}

export function readScheme(config: StudioConfig, row: ModelRow) {
  return config.schemes.find(item => item.id === row.scheme_id);
}

export function promptOptions(config: StudioConfig) {
  return config.models.flatMap(row => {
    if (!row.enabled) return [];
    const scheme = readScheme(config, row);
    if (scheme?.type !== 'chat' || scheme.endpoint !== endpoints.chat[0]) return [];
    return [{ label: row.display_name + ' · ' + row.model, value: row.model }];
  });
}

export function promptSelection(config: StudioConfig) {
  const id = config.prompt_optimize.model_id || '';
  const current = config.models.find(row => row.mid === id)?.model || id;
  const options = promptOptions(config);
  const missing = config.prompt_optimize.enabled && !!current && !options.some(option => option.value === current);
  return { options, current, missing };
}

export const createSchemeDraft = (scheme?: Scheme) => ({
  id: scheme?.id ?? '',
  name: scheme?.name ?? '',
  type: scheme?.type ?? 'image' as SchemeType,
  endpoint: scheme?.endpoint ?? endpoints.image[0],
  poll: scheme?.poll_endpoint ?? '',
  description: scheme?.description ?? '',
  refs: scheme?.max_reference_images,
  params: JSON.stringify(scheme?.params ?? [], null, 2),
  image: scheme?.image_special_params ? JSON.stringify(scheme.image_special_params, null, 2) : '',
  voice: scheme?.voice_library ? JSON.stringify(scheme.voice_library, null, 2) : '',
});
export type SchemeDraft = ReturnType<typeof createSchemeDraft>;

function parameters(raw: unknown): raw is SchemeParam[] {
  if (!Array.isArray(raw)) return false;
  const keys = new Set<string>();
  for (const item of raw) {
    if (typeof item?.key !== 'string' || !item.key.trim() || keys.has(item.key)) return false;
    if (!['radio', 'select', 'switch', 'number', 'input', 'slider'].includes(item.type)) return false;
    if (item.options != null && (!Array.isArray(item.options)
      || !item.options.every((value: unknown) => ['number', 'string', 'boolean'].includes(typeof value)))) return false;
    if (item.min != null && item.max != null && item.min > item.max) return false;
    if (item.step != null && !(item.step > 0)) return false;
    keys.add(item.key);
  }
  return true;
}

export function compileScheme(draft: SchemeDraft, schemes: Scheme[], source?: Scheme) {
  const id = draft.id.trim();
  const name = draft.name.trim();
  if (!id || (source && id !== source.id) || (!source && /[/?#\s]/.test(id))) return { error: 'invalidId' } as const;
  if (!name) return { error: 'invalidName' } as const;
  if (!source && schemes.some(item => item.id === id)) return { error: 'duplicateId' } as const;
  if (!endpoints[draft.type]?.includes(draft.endpoint)) return { error: 'invalidEndpoint' } as const;
  if (draft.refs !== undefined && (!Number.isSafeInteger(draft.refs) || draft.refs < 0)) return { error: 'invalidParams' } as const;
  try {
    const params: unknown = JSON.parse(draft.params);
    const image = draft.image.trim() ? JSON.parse(draft.image) : undefined;
    const voice = draft.voice.trim() ? JSON.parse(draft.voice) : undefined;
    if (!parameters(params) || (image !== undefined && !object(image)) || (voice !== undefined && !object(voice))) {
      return { error: 'invalidParams' } as const;
    }
    const scheme: Scheme = {
      ...source, id, name, type: draft.type, endpoint: draft.endpoint, params,
    };
    if (draft.description || source?.description !== undefined) scheme.description = draft.description.trim();
    if (draft.refs !== undefined) scheme.max_reference_images = draft.refs;
    else delete scheme.max_reference_images;
    if (draft.poll) scheme.poll_endpoint = draft.poll.trim();
    else delete scheme.poll_endpoint;
    if (image) scheme.image_special_params = image;
    else delete scheme.image_special_params;
    if (voice) scheme.voice_library = voice;
    else delete scheme.voice_library;
    return { scheme } as const;
  } catch {
    return { error: 'invalidParams' } as const;
  }
}
