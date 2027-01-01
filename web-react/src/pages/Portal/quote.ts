import type { PortalModelItem } from './usePortalData';
import { modelRateNumber } from '../../utils/modelRateNumber.ts';

type BaseQuote =
  | { unit: 'tokens'; input: string | null; output: string | null }
  | { unit: 'request' | 'image' | 'second'; price: string };

function readRate(raw: unknown) {
  if (typeof raw === 'string' && /^\d+(?:\.\d+)?$/.test(raw.trim())) raw = Number(raw);
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0) return null;
  return raw > 0 && raw < 1e-20 ? null : raw;
}

// The API normally serializes these fields as JSON. Malformed data must never
// turn a conditional price into an unconditional one.
function hasSimplePrice(tiers: unknown, config: unknown): boolean {
  if (typeof tiers === 'string') {
    if (!/^\s*\[\s*\]\s*$/.test(tiers)) return false;
  } else if (tiers !== undefined && (!Array.isArray(tiers) || tiers.length)) return false;
  if (config === undefined) return true;
  if (typeof config === 'string') {
    try { config = JSON.parse(config); } catch { return false; }
  }
  if (!config || typeof config !== 'object' || Array.isArray(config)) return false;
  // BillingRules also persists the defaults when optional charges are disabled.
  return Object.entries(config).every(([key, value]) => {
    switch (key) {
      case 'web_search_rate': return readRate(value) === 0;
      case 'enable_time_multipliers':
      case 'invert_time_multipliers': return value === false;
      case 'time_multipliers': return Array.isArray(value) && !value.length;
      default: return false;
    }
  });
}

// 公开目录已经以站点币种计价，只报单个方案的基础价。不推算分组、折扣、阶梯或可变参数的结算价。
export function quote(model: PortalModelItem, language = 'en-US'): BaseQuote | null {
  const billing = model.billing;
  if (!billing || model.billing_invalid) return null;
  if ((model.variant_count ?? 0) > 1 || (model.variants?.length ?? 0) > 1) return null;
  const { billing_type: type, billing_rule: rule, pricing_tiers: tiers, extended_config: ext } = billing;
  if (!hasSimplePrice(tiers, ext)) return null;
  const amount = modelRateNumber(language);

  if (type === 'tokens' && rule === 'standard') {
    const input = readRate(billing.prompt_rate);
    const output = readRate(billing.completion_rate);
    if (input === null || output === null || (!input && !output)) return null;
    return {
      unit: 'tokens',
      input: input ? amount(input) : null,
      output: output ? amount(output) : null,
    };
  }
  if (type === 'requests' && ['standard', 'fixed', 'per_image'].includes(rule)) {
    const rate = readRate(billing.fixed_rate);
    return rate ? { unit: rule === 'per_image' ? 'image' : 'request', price: amount(rate) } : null;
  }
  if (type === 'duration' && ['standard', 'fixed', 'per_second'].includes(rule)) {
    const rate = readRate(billing.duration_rate);
    return rate ? { unit: 'second', price: amount(rate) } : null;
  }
  return null;
}
