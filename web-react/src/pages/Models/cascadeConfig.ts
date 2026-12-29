// Corresponds to forward/cascade_config.go and task/cascade.go. In v1,
// res_limit counts tasks. In v2 concurrency and pixels are separate maps.
export type RuleConfig = Record<string, unknown>;
type Tier = { base: string; pixels: number; multiplier: number };
const tiers: Record<string, Tier> = {
  '480p': { base: '480p', pixels: 480, multiplier: 1.5 },
  '720p': { base: '480p', pixels: 720, multiplier: 2.15 },
  '1080p': { base: '720p', pixels: 1080, multiplier: 2.25 },
  '2k': { base: '1080p', pixels: 1440, multiplier: 2.5 },
  '4k': { base: '1080p', pixels: 2160, multiplier: 4 },
};
export const resolutions = Object.keys(tiers);
const modes: Record<string, string> = {
  standard: 'standard', 'vve-sd': 'standard', fast: 'fast', 'vve-ft': 'fast',
  pro: 'pro', professional: 'pro', 'vve-pf': 'pro', ai: 'ai', generative: 'ai', 'vve-gt': 'ai',
};
const truthy = (value: unknown) => ['true', '1'].includes(String(value).toLowerCase());
export const cascadeEnabled = (config: RuleConfig) => truthy(config.is_cascade);
const isMap = (value: unknown): value is RuleConfig =>
  typeof value === 'object' && value !== null && !Array.isArray(value);
const normalized = (value: unknown) => String(value ?? '').trim().toLowerCase();
const positiveInt = (value: unknown) => Number.isSafeInteger(value) && Number(value) >= 1;

export function canonicalRatio(input: string): string {
  if (!/^\d+:\d+$/.test(input.trim())) return '';
  const [width, height] = input.split(':').map(Number);
  if (!width || !height || width > 65535 || height > 65535) return '';
  let a = width, b = height;
  while (b) [a, b] = [b, a % b];
  return width / a + ':' + height / a;
}

function canonicalTier(input: string): string {
  const [res, ...suffix] = normalized(input).split('@');
  if (!resolutions.includes(res.trim())) return '';
  if (!suffix.length) return res;
  const ratio = canonicalRatio(suffix.join('@'));
  return ratio ? res.trim() + '@' + ratio : '';
}

export function updateConfig(config: RuleConfig, key: string, value: unknown): RuleConfig {
  const next = { ...config };
  if (value == null || value === '') delete next[key];
  else next[key] = value;
  return next;
}

const checkedMaps = {
  res_base: (v: unknown) => resolutions.includes(normalized(v)),
  res_enhance: (v: unknown) => Object.hasOwn(modes, normalized(v)),
  res_enhance_enabled: (v: unknown) => v === null || ['true', '1', 'false', '0'].includes(normalized(v)),
  res_mul: (v: unknown) => typeof v === 'number' && Number.isFinite(v) && v > 0,
  res_short_edge_px: (v: unknown) => positiveInt(v) && Number(v) <= 16384,
  res_concurrency: positiveInt,
};
export type TierKey = keyof typeof checkedMaps | 'res_limit';

export function toggleCascade(config: RuleConfig, enabled: boolean): RuleConfig {
  const next = { ...config };
  if (enabled) {
    next.is_cascade = true;
    if (next.cascade_version == null && !next.res_limit && !next.res_limit_fallback) next.cascade_version = 2;
  } else {
    // v2 cannot be submitted in a disabled state. The editor keeps a
    // reversible draft of this section until the user explicitly saves.
    for (const field of ['is_cascade', 'cascade_version', 'cascade_engine', 'cascade_s2_model',
      'res_base_default', 'res_scene', 's2_timeout_mins', 'res_limit', 'res_limit_fallback',
      ...Object.keys(checkedMaps)]) delete next[field];
  }
  return next;
}

export function cascadeIssue(config: RuleConfig): string | undefined {
  const version = config.cascade_version ?? 0;
  if (![0, 1, 2].includes(Number(version)) || typeof version !== 'number') return 'cascade_version';
  if (config.res_scene != null && typeof config.res_scene !== 'string') return 'res_scene';
  if (cascadeEnabled(config) && normalized(config.cascade_engine) === 'tencent') return 'cascade_engine';
  if (version < 2) {
    if (config.res_base_default || [config.res_short_edge_px, config.res_concurrency]
      .some(field => isMap(field) && Object.keys(field).length)) return 'cascade_version';
    return;
  }
  if (!cascadeEnabled(config)) return 'is_cascade';
  if (isMap(config.res_limit) && Object.keys(config.res_limit).length) return 'res_limit';
  if (config.res_limit_fallback) return 'res_limit_fallback';
  if (config.res_base_default && !resolutions.includes(normalized(config.res_base_default))) return 'res_base_default';
  const timeout = config.s2_timeout_mins;
  if (timeout != null && (!Number.isInteger(timeout) || Number(timeout) < 0 || Number(timeout) > 10080)) return 's2_timeout_mins';
  for (const [field, valid] of Object.entries(checkedMaps)) {
    const map = config[field];
    if (map == null) continue;
    if (!isMap(map)) return field;
    const seen = new Set<string>();
    for (const [raw, value] of Object.entries(map)) {
      const key = canonicalTier(raw);
      if (!key || seen.has(key) || !valid(value)) return field;
      seen.add(key);
    }
  }
}

function keyFor(config: RuleConfig, key: string) {
  return config.cascade_version === 2 ? canonicalTier(key) : normalized(key);
}

export function changeTier(config: RuleConfig, key: string, field: TierKey, value: unknown): RuleConfig {
  const raw = config[field];
  const map = isMap(raw) ? { ...raw } : {};
  const target = keyFor(config, key);
  if (!target) return config;
  const existing = Object.keys(map).find(name => keyFor(config, name) === target);
  const next = updateConfig(map, existing || target, value);
  return updateConfig(config, field, Object.keys(next).length ? next : undefined);
}

export function cascadeRatios(config: RuleConfig, res: string) {
  const ratios = new Set<string>();
  for (const field of config.cascade_version === 2 ? Object.keys(checkedMaps) : ['res_limit']) {
    const map = config[field];
    if (!isMap(map)) continue;
    for (const name of Object.keys(map)) {
      const [tier, ratio] = keyFor(config, name).split('@');
      if (tier === res && ratio) ratios.add(ratio);
    }
  }
  return Array.from(ratios);
}

export function cascadeSettings(config: RuleConfig, target: string) {
  const version2 = config.cascade_version === 2;
  const key = keyFor(config, target);
  const res = key.split('@')[0];
  const defaults = tiers[res] || tiers['720p'];
  const explicit = new Set<TierKey>();
  const read = (field: TierKey) => {
    const map = config[field];
    if (!isMap(map)) return;
    const name = Object.keys(map).find(raw => keyFor(config, raw) === key);
    if (name && (version2 || key === res || field === 'res_limit')) {
      explicit.add(field);
      return map[name];
    }
    const fallback = Object.keys(map).find(raw => keyFor(config, raw) === res);
    if (fallback) return map[fallback];
  };
  const enabled = read('res_enhance_enabled');
  const mode = normalized(read('res_enhance'));
  return {
    base: normalized(read('res_base')) || (version2 && normalized(config.res_base_default)) || defaults.base,
    multiplier: Number(read('res_mul') ?? defaults.multiplier),
    enhance: enabled === undefined ? res !== '480p' : truthy(enabled),
    mode: modes[mode] || 'standard',
    pixels: version2 ? Number(read('res_short_edge_px') ?? defaults.pixels) : defaults.pixels,
    concurrency: Number(read(version2 ? 'res_concurrency' : 'res_limit')) || null,
    explicit,
  };
}
