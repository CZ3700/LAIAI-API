import { ALL_WEEKDAYS, buildDayMultiplierSegments, formatClockMinutes, normalizeWeekdays } from '../../../utils/timeMultipliers.ts';
import { resolveFreeImageCount } from '../../../utils/billingFreeImages.ts';

// The request calculator counts one call for fixed/standard rules, including
// image models. Only the following rules use image counts.
const imageRules = new Set([
  'per_image', 'image_resolution', 'image_resolution_io', 'image_size_pixel', 'vidu_image', 'volc_seedream_pro',
]);

export function requestUnitKey(rule: string) {
  if (rule === 'characters') return 'unit_per_10k_chars';
  return imageRules.has(rule) ? 'unit_per_image' : 'unit_per_request';
}

export function durationUnitKey(rule: string, unit?: unknown) {
  return rule === 'volc_audio_gen' && typeof unit === 'string' && unit.trim().toLowerCase() === 'minute'
    ? 'unit_per_minute' : 'unit_per_second';
}

// Match pricing.parseJSONDecimal for the decimal strings stored in extended_config.
export function decimal(value: unknown) {
  if (typeof value === 'string' && /^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(value.trim())) value = Number(value);
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null;
}

type Config = Record<string, unknown>;

// These strategies add input images beyond the free allowance, even when
// there is no resolution tier or the base output rate is zero.
export function extraImagePrice(billing: Config, ext: Config) {
  const rule = String(billing.billing_rule);
  const supported = billing.billing_type === 'requests' && rule === 'volc_seedream_pro'
    || billing.billing_type === 'duration' && ['minimax_h3', 'video_seconds_io', 'video_seconds_ref'].includes(rule);
  const price = decimal(billing.prompt_rate);
  if (!supported || !price) return null;
  const free = resolveFreeImageCount(decimal(ext.free_image_count) ?? undefined, rule);
  return { price, start: free + 1 };
}

// fal_ref_video bills reference tokens beyond the allowance in addition to output seconds.
export function falReferenceRates(ext: Config) {
  return {
    free: decimal(ext.free_ref_tokens) ?? 4096,
    rate: decimal(ext.ref_token_rate_per_1k) ?? 0.02,
  };
}

export interface PublicGroupPricing {
  groups?: string[];
  effective_group_ratios?: Record<string, number>;
}

export function modelGroupRatio(model: PublicGroupPricing, group?: { name: string; ratio_num: number }) {
  if (!group || !model.groups?.includes(group.name)) return 1;
  return decimal(model.effective_group_ratios?.[group.name]) || decimal(group.ratio_num) || 1;
}

export interface MarketplaceDiscount {
  binding_discount?: number;
  global_discount?: number;
  global_discount_enabled?: number | boolean;
  site_discount?: number;
  site_discount_enabled?: number | boolean;
  base_global_discount?: number;
  base_site_discount?: number;
  discount_schedule?: string;
  resolution_discounts?: Record<string, number>;
}

export function getEffectiveMarketplaceDiscount(model?: MarketplaceDiscount | null): number | null {
  if (!model) return null;
  if (model.binding_discount != null) {
    const factor = Number(model.binding_discount);
    return Number.isFinite(factor) && factor > 0 && Math.abs(factor - 1) > 1e-6 ? factor : null;
  }

  // evaluateMarketplaceDiscount can replace both legacy fields with a
  // promotion. EffectiveDiscount only reads the original positive factors.
  const schedule = model.discount_schedule?.trim();
  if ((schedule && schedule !== '{}') || model.resolution_discounts ||
      model.base_site_discount != null || model.base_global_discount != null) {
    const site = Number(model.site_discount_enabled) === 1 ? decimal(model.base_site_discount) : 1;
    const global = Number(model.global_discount_enabled) === 1 ? decimal(model.base_global_discount) : 1;
    if (site == null || global == null) return null;
    const factor = (site || 1) * (global || 1);
    return Math.abs(factor - 1) > 1e-6 ? factor : null;
  }

  // Preserve the original floor semantics for older, non-campaign catalogs.
  const floor = Number(model.site_discount_enabled) === 1 ? decimal(model.site_discount) : null;
  const global = Number(model.global_discount_enabled) === 1 ? decimal(model.global_discount) : null;
  if (!global) return floor !== null && floor > 1 + 1e-6 ? floor : null;
  const factor = Math.max(global, floor ?? 0);
  return Math.abs(factor - 1) > 1e-6 ? factor : null;
}

// pricing/duration.go applies these defaults per resolution even if duration_rate is zero.
export function kling4Rates(ext: Config) {
  const raw = ext.resolution_rates;
  const rates = raw && typeof raw === 'object' && !Array.isArray(raw) ? Object.entries(raw) : [];
  if (!rates.length) rates.push(['720p', {}]);
  return rates.map(([resolution, tier]) => ({
    resolution,
    withInput: decimal(tier?.with_input) ?? 0.6,
    noInput: decimal(tier?.no_input) ?? 1,
  }));
}

// Both synchronous relay and asynchronous tasks evaluate rule windows in UTC+8.
export function billingTimeZone(hasRuleWindows: boolean, siteZone?: string) {
  return hasRuleWindows ? 'Asia/Shanghai' : siteZone?.trim() || 'Asia/Shanghai';
}

// Group equal periods only after applying overnight, all-day and inverted
// windows. A single fallback multiplier can be wrong on other weekdays.
type BillingPeriod = { startMin: number; endMin: number; rate: number; days: number[] };

export function billingSchedule(ext?: Config): BillingPeriod[] {
  const rules = ext?.time_multipliers;
  if (ext?.enable_time_multipliers !== true || !Array.isArray(rules) || !rules.length ||
      rules.some(rule => !rule || typeof rule !== 'object')) return [];
  const periods = new Map<string, BillingPeriod>();
  const invert = ext.invert_time_multipliers === true;
  const remainder = decimal(ext.invert_remainder_multiplier);
  for (const day of ALL_WEEKDAYS) {
    for (const segment of buildDayMultiplierSegments(rules, invert, day, remainder)) {
      const key = [segment.startMin, segment.endMin, segment.rate].join('/');
      const period = periods.get(key);
      if (period) period.days.push(day);
      else periods.set(key, { ...segment, days: [day] });
    }
  }
  return Array.from(periods.values());
}

// Present the configured windows in order and fold the rest into one
// standard rate only when this represents the entire weekly schedule exactly.
export function displaySchedule(ext: Config) {
  const periods = billingSchedule(ext);
  const row = (period: BillingPeriod) => ({ windows: [period], rate: period.rate, standard: false });
  const remaining = new Set(periods);
  const rows = [];
  if (!periods.length || !Array.isArray(ext.time_multipliers)) return [];
  for (const rule of ext.time_multipliers) {
    const days = normalizeWeekdays(rule.days);
    const period = periods.find(p => remaining.has(p) && p.days.length === days.length &&
      p.days.every((day, i) => day === days[i]) && (rule.all_day
        ? p.startMin === 0 && p.endMin === 1440
        : rule.start === formatClockMinutes(p.startMin) && rule.end === formatClockMinutes(p.endMin)));
    // Overlaps, overnight windows and weekday-dependent fallbacks must
    // retain the expanded breakdown calculated by the billing contract.
    if (!period) return periods.map(row);
    remaining.delete(period);
    rows.push(row(period));
  }
  if (remaining.size) {
    const windows = [...remaining];
    const rate = windows[0].rate;
    if (windows.some(p => p.rate !== rate)) return periods.map(row);
    rows.push({ windows, rate, standard: true });
  }
  return rows;
}

const tableRules = new Set(['vidu_image', 'vidu_video', 'kling_video', 'volc_enhance_cascade', 'volc_audio_gen']);
const tierRules = new Set([
  'tiered', 'doubao_chat', 'image_resolution', 'image_resolution_io', 'image_size_pixel', 'volc_seedream_pro',
  'video_resolution', 'minimax_h3', 'video_seconds_io', 'video_seconds_ref', 'video_quality',
]);

export function usesPricingTiers(rule: string) {
  return tierRules.has(rule);
}

export function videoSecondPrices(tier: Config, rule: string, ext: Config): [string, number | null][] {
  if (rule === 'video_seconds_ref' && ext.enable_video_ref !== false &&
    (tier.rate_no_ref != null || tier.input_rate_ref != null || tier.rate_ref != null)) {
    return [
      ['no_ref_generation', decimal(tier.rate_no_ref ?? tier.rate)],
      ['with_ref_input', decimal(tier.input_rate_ref ?? tier.input_rate)],
      ['with_ref_generation', decimal(tier.rate_ref ?? tier.rate)],
    ];
  }
  return [['video_input', decimal(tier.input_rate)], ['video_generation', decimal(tier.rate)]];
}

export function tableRates(ext: Config, rule: string): [string, number][] {
  if (!tableRules.has(rule)) return [];
  const table = ext.price_table;
  if (!table || typeof table !== 'object' || Array.isArray(table)) return [];
  const disabled = new Set(Array.isArray(ext.price_table_disabled)
    ? ext.price_table_disabled.map(key => String(key).toLowerCase()) : []);
  const rates: [string, number][] = [];
  for (const [key, value] of Object.entries(table)) {
    const normalized = key.toLowerCase();
    if (disabled.has(normalized)) continue;
    if (rule === 'kling_video') {
      const [mode, sound, reference] = normalized.split('|');
      if (ext.enable_mode === false && mode !== 'std') continue;
      if (ext.enable_sound === false && sound !== 'off') continue;
      if (reference === 'yes' && ext.enable_video_ref !== true) continue;
    }
    const rate = decimal(value);
    if (rate !== null) rates.push([key, rate]);
  }
  return rates;
}

// Without a price-table match, kling_video multiplies the mode and sound
// factors only. An omitted factor is neutral, so omit it from the price sheet.
export function klingMultipliers(ext: Config): [string, number][] {
  const entries: [string, number][] = [];
  const add = (label: string, group: unknown, key: string) => {
    if (!group || typeof group !== 'object') return;
    const value = decimal((group as Config)[key]);
    if (value !== null) entries.push([label, value]);
  };
  add('standard_mode_multiplier', ext.mode_multipliers, 'std');
  if (ext.enable_mode !== false) {
    add('pro_mode_multiplier', ext.mode_multipliers, 'pro');
    add('resolution_2k_multiplier', ext.mode_multipliers, '2k');
    add('resolution_4k_multiplier', ext.mode_multipliers, '4k');
  }
  if (ext.enable_sound !== false) add('sound_on_multiplier', ext.sound_multipliers, 'on');
  add('sound_off_multiplier', ext.sound_multipliers, 'off');
  return entries;
}
