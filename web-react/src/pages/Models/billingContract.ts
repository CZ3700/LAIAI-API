// The relay and native Ark settlement paths both use UTC+08:00, independently of site display settings.
export const BILLING_ZONE = 'Asia/Shanghai';

type Draft = Record<string, any>;
const strategies: Record<string, string[]> = {
  tokens: ['standard', 'tiered', 'seedance2.0', 'seedance1.5pro', 'seedance1.0', 'doubao_chat',
    'kimi_chat', 'multimodal', 'gpt_billing', 'claude', 'glm_5_3'],
  requests: ['fixed', 'standard', 'per_image', 'image_resolution', 'image_resolution_io',
    'image_size_pixel', 'vidu_image', 'characters', 'volc_seedream_pro'],
  duration: ['fixed', 'standard', 'video_resolution', 'minimax_h3', 'video_seconds_io',
    'video_seconds_ref', 'fal_ref_video', 'video_quality', 'kling_video', 'kling4_video',
    'vidu_video', 'volc_enhance_cascade', 'volc_audio_gen'],
};
export const tierRules = new Set(['tiered', 'doubao_chat', 'image_resolution', 'image_resolution_io',
  'image_size_pixel', 'video_resolution', 'video_quality', 'volc_seedream_pro', 'minimax_h3',
  'video_seconds_io', 'video_seconds_ref']);
const tableRules = ['vidu_image', 'vidu_video', 'volc_enhance_cascade', 'volc_audio_gen'];
const rates = ['prompt_rate', 'completion_rate', 'cached_rate', 'claude_cache_creation_rate',
  'claude_cache_read_rate', 'fixed_rate', 'duration_rate'];
const metadata = ['name', 'provider_id', 'type_id', 'pricing_type', 'sort_order', 'is_active'];
const extraImageRates = ['volc_seedream_pro', 'minimax_h3', 'video_seconds_io', 'video_seconds_ref'];

// Only share rule metadata and scheduling between strategies. An input token price is not an image price.
export function switchBillingDraft(
  drafts: Map<string, Draft>, current: Draft, previousKey: string, nextKey: string, freeImages: number,
) {
  const defaults: Draft = {
    ...Object.fromEntries(rates.map(name => [name, 0])),
    enable_cached_rate: false,
    pricing_tiers: [],
    free_image_count: freeImages,
  };
  const snapshot = { ...defaults };
  for (const field of Object.keys(defaults)) {
    if (current[field] !== undefined) snapshot[field] = current[field];
  }
  drafts.set(previousKey, snapshot);
  return drafts.get(nextKey) || defaults;
}

const sharedFields = new Set([...metadata, 'supported_models', 'time_multipliers', 'web_search_rate']);

export function switchBillingChanges(
  drafts: Map<string, Set<string>>, dirty: Set<string>, previousKey: string, nextKey: string,
) {
  drafts.set(previousKey, dirty);
  const next = new Set(drafts.get(nextKey));
  for (const field of dirty) if (sharedFields.has(field)) next.add(field);
  return next;
}

export function billingRuleKey(type: string, rule: string) {
  if (type === 'requests' && rule === 'standard') return 'fixed';
  if (type === 'duration' && rule === 'fixed') return 'standard';
  return rule;
}

export function billingUnit(type: string, rule: string, durationUnit?: string) {
  if (type === 'tokens') return 'millionTokens';
  if (type === 'duration') return rule === 'volc_audio_gen' && durationUnit === 'minute' ? 'perMinute' : 'perSecond';
  if (rule === 'characters') return 'tenThousandChars';
  return billingRuleKey(type, rule) === 'fixed' ? 'perRequest' : 'perImage';
}

export function billingClock(raw: unknown): [number, number] | null {
  if (typeof raw !== 'string') return null;
  const match = /^([01]?\d|2[0-3]):([0-5]\d)$/.exec(raw.trim());
  return match ? [Number(match[1]), Number(match[2])] : null;
}

export function safeMultiplier(raw: unknown) {
  if ((typeof raw !== 'number' && typeof raw !== 'string') || String(raw).trim() === '') return 1;
  const num = Number(raw);
  return Number.isFinite(num) && num >= 0 ? num : 1;
}

function parseJSON(raw: unknown, fallback: unknown) {
  if (raw == null || (typeof raw === 'string' && !raw.trim())) return fallback;
  return typeof raw === 'string' ? JSON.parse(raw) : raw;
}

const isObject = (v: unknown): v is Draft => !!v && typeof v === 'object' && !Array.isArray(v);

export function decodeConfig(raw: unknown): Draft {
  const config = parseJSON(raw, {});
  if (!isObject(config)) throw new Error('invalidConfig');
  return config;
}

export function decodeTiers(raw: unknown): Draft[] {
  const tiers = parseJSON(raw, []);
  if (!Array.isArray(tiers) || !tiers.every(isObject)) throw new Error('invalidConfig');
  return tiers;
}

// Create, update and restore all return the editable record under "rule".
export function billingReceipt(response: any, expectedId?: number) {
  const rule = response?.rule;
  if (!rule?.name || !rule.billing_type || !rule.billing_rule || !Number.isSafeInteger(rule.id) || rule.id <= 0) return null;
  if ([expectedId, response.id, response.updated].some(id => id != null && id !== rule.id)) return null;
  return rule;
}

export function billingCopy(source: Draft, name: string): Draft {
  if (!name.trim()) throw new Error('nameRequired');
  decodeConfig(source.extended_config);
  decodeTiers(source.pricing_tiers);
  const copy: Draft = { billing_type: source.billing_type, billing_rule: source.billing_rule,
    pricing_tiers: source.pricing_tiers || [], extended_config: source.extended_config || {} };
  for (const key of [...metadata, ...rates]) if (source[key] !== undefined) copy[key] = source[key];
  copy.name = name.trim();
  return copy;
}

const configFields: Record<string, string[]> = {
  supported_models: ['supported_models'], rule_remark: ['rule_remark'], web_search_rate: ['web_search_rate'],
  time_multipliers: ['enable_time_multipliers', 'time_multipliers', 'time_input_tz', 'invert_time_multipliers', 'invert_remainder_multiplier'],
  price_table: ['price_table', 'price_table_disabled'],
  sd2_resolutions: ['resolution_rates'], kling4_resolutions: ['resolution_rates'],
  volc_audio_rate: ['audio_rate'], volc_base_rate: ['base_rate'], volc_offline_discount: ['offline_discount'],
  s1_online_rate: ['online_rate'], s1_offline_rate: ['offline_rate'], vidu_offpeak_discount: ['offpeak_discount'],
  video_ref_tokens_480p: ['video_ref_tokens_per_sec'], video_ref_tokens_768p: ['video_ref_tokens_per_sec'],
  kling_enable_mode: ['enable_mode'], kling_enable_sound: ['enable_sound'], kling_enable_video_ref: ['enable_video_ref'],
  kling_use_price_table: ['price_table', 'price_table_disabled', 'mode_multipliers', 'sound_multipliers',
    'enable_mode', 'enable_sound', 'enable_video_ref'],
  claude_cache_creation_1h_rate: ['claude_cache_creation_1h_rate'],
};

function changedConfig(source: Draft, draft: Draft, dirty: Set<string>): Draft | undefined {
  const keys = new Set<string>();
  for (const key of dirty) {
    if (key === 'extended_config') Object.keys(draft).forEach(k => keys.add(k));
    else if (key.startsWith('gpt_')) keys.add('gpt_config');
    else if (key.startsWith('kling_mode_')) keys.add('mode_multipliers');
    else if (key.startsWith('kling_sound_')) keys.add('sound_multipliers');
    else if (Object.hasOwn(configFields, key)) configFields[key].forEach(k => keys.add(k));
    else if (Object.hasOwn(draft, key)) keys.add(key);
  }
  if (!keys.size) return;
  const config = { ...decodeConfig(source.extended_config) };
  for (const key of keys) {
    if (draft[key] === undefined) delete config[key];
    else config[key] = draft[key];
  }
  return config;
}

// Only submit fields the administrator edited. Go preserves missing fields, and ignores null rates.
export function billingPayload(draft: Draft, source?: Draft | null, dirty = new Set<string>()): Draft {
  const type = draft.billing_type;
  const rule = draft.billing_rule;
  const legacyClaude = type === 'tokens' && source?.billing_rule === 'standard' && rule === 'claude'
    && !dirty.has('billing_rule') && (source.claude_cache_creation_rate > 0 || source.claude_cache_read_rate > 0);
  const changed = !source || type !== source.billing_type ||
    (!legacyClaude && billingRuleKey(type, rule) !== billingRuleKey(type, source.billing_rule));
  const result: Draft = {};
  for (const key of metadata) {
    if (source && !dirty.has(key) && !changed) continue;
    const raw = source && !dirty.has(key) ? source[key] : draft[key];
    if (key === 'name') result.name = String(raw ?? '').trim();
    else if (key === 'is_active') result.is_active = raw === false || Number(raw) === 0 ? 0 : 1;
    else if (key === 'sort_order') result.sort_order = raw ?? 0;
    else if (key === 'pricing_type') result.pricing_type = raw || 'custom';
    else result[key] = raw || null;
  }
  if (changed) {
    result.billing_type = type;
    result.billing_rule = rule;
    const relevant = new Set(type === 'tokens' ? rates.slice(0, 5) : [type === 'requests' ? 'fixed_rate' : 'duration_rate']);
    if (extraImageRates.includes(rule)) relevant.add('prompt_rate');
    for (const key of rates) result[key] = relevant.has(key) && draft[key] !== undefined ? draft[key] : 0;
    result.extended_config = draft.extended_config || {};
    result.pricing_tiers = tierRules.has(rule) ? draft.pricing_tiers || [] : [];
  } else {
    for (const key of rates) if (dirty.has(key)) result[key] = draft[key];
    if (dirty.has('enable_cached_rate')) result.cached_rate = draft.cached_rate;
    if (rule === 'gpt_billing') {
      if (dirty.has('gpt_input_text_rate')) result.prompt_rate = draft.prompt_rate;
      if (dirty.has('gpt_output_image_rate')) result.completion_rate = draft.completion_rate;
    }
    if (rule === 'volc_audio_gen' && dirty.has('price_table')) result.duration_rate = draft.duration_rate;
    if (tierRules.has(rule) && ['pricing_tiers', 'doubao_fast_enabled', 'layer_pricing_enabled',
      'enable_video_ref', 'quality_pricing_enabled'].some(key => dirty.has(key))) result.pricing_tiers = draft.pricing_tiers;
    const config = changedConfig(source, draft.extended_config || {}, dirty);
    if (config) result.extended_config = config;
  }
  return result;
}

export function isValidRate(value: unknown) {
  if (typeof value === 'number') return Number.isFinite(value) && value >= 0 && value < 1e12 && Number(value.toFixed(8)) === value;
  return typeof value === 'string' && /^\d{1,12}(?:\.\d{1,8})?$/.test(value.trim());
}

const normalizedKey = (v: unknown) => typeof v === 'string' ? v.trim().toLowerCase() : '';

function tierError(rule: string, tiers: Draft[]) {
  const tokenTiers = ['tiered', 'doubao_chat'].includes(rule);
  const active = tiers.filter(tier => tokenTiers || tier.enabled !== false);
  if (!active.length) return 'tiersRequired';
  const keys = new Set<string>();
  for (const tier of active) {
    let key: string;
    const required = tokenTiers ? ['prompt_rate', 'completion_rate'] : ['rate'];
    if (tokenTiers) {
      if (!isValidRate(tier.max_prompt_tokens) || !isValidRate(tier.max_completion_tokens ?? 0)) return 'invalidTier';
      key = Number(tier.max_prompt_tokens) + '/' + Number(tier.max_completion_tokens ?? 0);
    } else if (rule === 'volc_seedream_pro') {
      if (!isValidRate(tier.max_pixels_wan)) return 'invalidTier';
      key = String(Number(tier.max_pixels_wan));
    } else if (rule === 'image_size_pixel') {
      key = normalizedKey(tier.size);
      if (tier.quality_pricing) required.splice(0, 1, 'rate_low', 'rate_medium', 'rate_high');
    } else {
      key = normalizedKey(tier.resolution);
      if (rule === 'video_quality') {
        const fps = normalizedKey(tier.fps_range).replaceAll(' ', '');
        if (!key || !['<=30', '<30', '>30'].includes(fps)) return 'invalidTier';
        key += fps === '>30' ? '/high' : '/low';
      }
      if (['video_seconds_io', 'image_resolution_io'].includes(rule)) required.push('input_rate');
    }
    if (!key) return 'invalidTier';
    if (keys.has(key)) return 'duplicateTier';
    keys.add(key);
    if (required.some(field => !isValidRate(tier[field]))) return 'invalidRate';
    if (Object.entries(tier).some(([field, rate]) => /(^rate_|_rate$|_multiplier$)/.test(field) && rate != null && !isValidRate(rate))) return 'invalidRate';
  }
  return null;
}

// Go looks up price-table keys and disabled entries case-insensitively.
// Keep disabled amounts in price_table for re-enabling them later.
export function enabledPrices(config: Draft, rule: string) {
  const disabled = new Set<string>(
    Array.isArray(config.price_table_disabled) ? config.price_table_disabled.map(normalizedKey) : [],
  );
  const prices: number[] = [];
  for (const [key, value] of Object.entries(config.price_table || {})) {
    if (disabled.has(normalizedKey(key))) continue;
    if (rule === 'kling_video') {
      const [mode, sound, video] = normalizedKey(key).split('|');
      if (config.enable_mode === false && mode !== 'std') continue;
      if (config.enable_sound === false && sound !== 'off') continue;
      if (config.enable_video_ref !== true && video !== 'no') continue;
    }
    prices.push(isValidRate(value) ? Number(value) : Number.NaN);
  }
  return prices;
}

export function billingRuleError(rule: Draft) {
  if (!String(rule.name || '').trim()) return 'nameRequired';
  const key = rule.billing_rule;
  if (!strategies[rule.billing_type]?.includes(key)) return 'unsupported';
  if (rates.some(k => Object.hasOwn(rule, k) && !isValidRate(rule[k]))) return 'invalidRate';
  if (rule.sort_order != null && (!Number.isInteger(rule.sort_order) || Math.abs(rule.sort_order) > 2147483647)) return 'invalidSort';
  try {
    const config = decodeConfig(rule.extended_config);
    const tiers = decodeTiers(rule.pricing_tiers);
    if (tierRules.has(key)) {
      const error = tierError(key, tiers);
      if (error) return error;
    }
    if (['seedance2.0', 'kling4_video'].includes(key)) {
      const rows = Object.entries<Draft>(config.resolution_rates || {});
      if (!rows.length) return 'tiersRequired';
      const required = key === 'seedance2.0' ? ['with_video', 'without_video'] : ['with_input', 'no_input'];
      if (rows.some(([res, row]) => !res.trim() || required.some(k => !isValidRate(row?.[k])))) return 'invalidRate';
    }
    if (key === 'gpt_billing') {
      const rows = Object.values<Draft>(config.gpt_config || {}).filter(row => row?.enabled === true);
      if (!rows.length) return 'tiersRequired';
      if (rows.some(row => !isValidRate(row.rate))) return 'invalidRate';
    }
    if (tableRules.includes(key) || (key === 'kling_video' && config.price_table)) {
      const active = enabledPrices(config, key);
      if (!active.length) return 'tiersRequired';
      if (active.some(value => !Number.isFinite(value))) return 'invalidRate';
    }
    if (key === 'kling_video' && [config.mode_multipliers, config.sound_multipliers].some(
      group => Object.values(group || {}).some(value => !isValidRate(value)),
    )) return 'invalidMultiplier';
    if (Object.entries(config).some(([key, value]) => /_(rate|multiplier|discount)$/.test(key) && value != null && !isValidRate(value))) return 'invalidRate';
  } catch {
    return 'invalidConfig';
  }
  return null;
}

// Detect empty inputs before serializing form arrays into keyed price maps.
export function billingDraftError(draft: Draft) {
  const key = draft.billing_rule;
  if (supportsWebSearch(draft.billing_type, key) && draft.extended_config?.web_search_rate === null) return 'invalidRate';
  if (key === 'claude' && Number(draft.claude_cache_creation_1h_rate) > 0 &&
    !(Number(draft.claude_cache_creation_rate) > 0)) return 'cacheFive';
  if (key === 'kling_video' && !draft.kling_use_price_table &&
    Object.entries(draft).some(([field, value]) => /^kling_(mode|sound)_/.test(field) && !isValidRate(value))) return 'invalidMultiplier';
  if (key === 'seedance2.0' || key === 'kling4_video') {
    const rows = (key === 'seedance2.0' ? draft.sd2_resolutions : draft.kling4_resolutions) || [];
    const fields = key === 'seedance2.0' ? ['with_video', 'without_video'] : ['no_input', 'with_input'];
    const keys = new Set<string>();
    for (const row of rows) {
      if (!row?.enabled) continue;
      const res = normalizedKey(row.resolution);
      if (!res) return 'invalidTier';
      if (keys.has(res)) return 'duplicateTier';
      keys.add(res);
      if (fields.some(k => !isValidRate(row[k]))) return 'invalidRate';
    }
    if (!keys.size) return 'tiersRequired';
  }
  if (key === 'gpt_billing') {
    const active = Object.keys(draft).filter(k => k.startsWith('gpt_') && k.endsWith('_enabled') && draft[k]);
    if (!active.length) return 'tiersRequired';
    if (active.some(k => !isValidRate(draft[k.replace(/_enabled$/, '_rate')]))) return 'invalidRate';
  }
  if (key === 'video_seconds_ref') {
    const fields = draft.enable_video_ref === false ? ['rate', 'input_rate'] : ['rate_no_ref', 'rate_ref', 'input_rate_ref'];
    if (draft.pricing_tiers?.some((row: Draft) => row.enabled !== false && fields.some(k => row[k] === null))) return 'invalidRate';
  }
  if (extraImageRates.includes(key) && draft.free_image_count != null &&
    (!Number.isSafeInteger(draft.free_image_count) || draft.free_image_count < 0)) return 'invalidTier';
  return null;
}

// Keep displayed cache fallback rates aligned with pricing/tokens.go.
export function cachePrices(rule: Draft, config: Draft, claude = rule.billing_rule === 'claude') {
  if (rule.billing_rule === 'kimi_chat') {
    const base = Number(rule.prompt_rate) || 0;
    const readRate = Number(rule.cached_rate) || Math.round(base * 100_000) / 1_000_000;
    const write5m = Number(config.cache_write_rate) || base;
    const write1h = Number(config.cache_write_1h_rate) || Math.round(write5m * 2_000_000) / 1_000_000;
    return { readRate, write5m, write1h };
  }
  const readRate = Number(claude ? rule.claude_cache_read_rate : rule.cached_rate) || 0;
  const write5m = claude ? Number(rule.claude_cache_creation_rate) || 0 : 0;
  const write1h = write5m > 0 ? Number(config.claude_cache_creation_1h_rate) || write5m * 1.5 : 0;
  return { readRate, write5m, write1h };
}

const multiplierFormat = new Intl.NumberFormat('en-US', {
  useGrouping: false, minimumFractionDigits: 2, maximumFractionDigits: 8,
});
export const formatBillingMultiplier = (rate: number) => multiplierFormat.format(safeMultiplier(rate));


export function supportsWebSearch(type: string, rule: string) {
  return type === 'tokens' && rule !== 'glm_5_3' && rule !== 'gpt_billing';
}

const displayPrice = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 12 });
export function billingAmount(value: number | string | null | undefined, currency?: { symbol: string; exchange_rate: number }) {
  if (value == null || value === '' || !Number.isFinite(Number(value))) return '-';
  if (currency && Number.isFinite(Number(currency.exchange_rate)) && currency.exchange_rate > 0) {
    return currency.symbol + displayPrice.format(Number(value) * currency.exchange_rate);
  }
  return '$' + (typeof value === 'string' && isValidRate(value) ? value.trim() : displayPrice.format(Number(value)));
}
