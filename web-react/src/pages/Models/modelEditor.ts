import type { ModelModel } from '../../types';

// The form submits JSON numbers. Check both PostgreSQL scale and the JSON
// round trip before accepting a decimal (including scientific notation).
function boundedDecimal(value: unknown, whole: number, scale: number): number | null {
  if (typeof value !== 'number' && typeof value !== 'string') return null;
  const raw = String(value).trim();
  const parts = /^\+?(\d*)(?:\.(\d*))?(?:e([+-]?\d+))?$/i.exec(raw);
  if (!parts || !(parts[1] || parts[2])) return null;
  const fraction = parts[2] || '';
  const digits = (parts[1] + fraction).replace(/^0+/, '');
  if (!digits) return 0;
  const significant = digits.replace(/0+$/, '');
  const point = digits.length - fraction.length + Number(parts[3] || 0);
  if (point > whole || significant.length - point > scale) return null;
  const amount = Number(raw);
  const serialized = amount.toExponential().split('e')[0].replace('.', '');
  return significant === serialized ? amount : null;
}

export function preDeduction(value: unknown): number | null {
  return boundedDecimal(value, 12, 8);
}

export function hasLegacySchedule(source?: string): boolean {
  if (!source?.trim()) return false;
  // Older clients serialized a disabled schedule even when never configured.
  function configured(value: unknown): boolean {
    if (Array.isArray(value)) return value.length > 0;
    if (value && typeof value === 'object') {
      return Object.entries(value).some(([key, child]) => key !== 'edit_tz' && configured(child));
    }
    return Boolean(value);
  }
  try {
    return configured(JSON.parse(source));
  } catch {
    return true;
  }
}

export function copyModelId(source: string, existing: string[]): string {
  const base = source.trim() + '-copy';
  const known = new Set(existing);
  let id = base;
  let suffix = 2;
  while (known.has(id)) id = base + '-' + suffix++;
  return id;
}

// The resolver breaks equal path scores in selection order. Do not sort or
// discard inactive rules just because a filtered picker cannot render them.
export function readForwardIds(raw: unknown): number[] {
  if (typeof raw === 'string') {
    try { raw = JSON.parse(raw); } catch { return []; }
  }
  if (!Array.isArray(raw)) return [];
  return [...new Set(raw.filter(id => Number.isSafeInteger(id) && id > 0))];
}

export function toggleForwardId(ids: number[], id: number) {
  return ids.includes(id) ? ids.filter(item => item !== id) : [...ids, id];
}

export function keepUnchangedRules(
  fields: Record<string, unknown>, model: Pick<ModelModel, 'billing_rule_id' | 'forward_rule_ids'> | null,
) {
  if (!model) return { ...fields, create_only: true };
  const patch = { ...fields };
  if (patch.billing_rule_id === model.billing_rule_id) delete patch.billing_rule_id;
  const current = readForwardIds(model.forward_rule_ids);
  const selected = readForwardIds(patch.forward_rule_ids);
  if (selected.length === current.length && selected.every((id, i) => current[i] === id)) {
    delete patch.forward_rule_ids;
  }
  return patch;
}

export function parseForwardConfig(raw: string): Record<string, unknown> | null {
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

// UIDs are reused after deleting the last model. Preserve the editor's
// original identity on every mutation, including bulk and inline updates.
export function modelWritePath(
  model: Pick<ModelModel, 'id' | 'model_id' | 'mid'>,
  action: '' | 'copy' | 'unlist' | 'relist' = '',
): string {
  if (!model.model_id?.trim() || !Number.isSafeInteger(model.id) || model.id <= 0) {
    throw new Error('Missing model identity');
  }
  const params = new URLSearchParams({ expected_model_id: model.model_id });
  if (model.mid) params.set('expected_mid', model.mid);
  return '/models/' + model.id + (action ? '/' + action : '') + '?' + params.toString();
}

// Refresh only after the last sibling finishes, even on partial failure.
export async function finishModelWrites(requests: Promise<unknown>[]) {
  const results = await Promise.allSettled(requests);
  const error = results.find(result => result.status === 'rejected');
  if (error) throw error.reason;
}

interface ModelFactors {
  site_discount_enabled?: boolean | number;
  global_discount_enabled?: boolean | number;
  site_discount?: string | number;
  global_discount?: string | number;
}

// PostgreSQL numeric(12,6). Reject unrepresentable values before a save
// silently rounds a tiny multiplier to zero (which the relay ignores).
export function validMultiplier(value: unknown): boolean {
  return (boundedDecimal(value, 6, 6) ?? 0) > 0;
}

export function activeFactor(enabled: unknown, value: unknown): number {
  const n = Number(value);
  return Number(enabled) === 1 && n > 0 && Number.isFinite(n) ? n : 1;
}

// Mirrors pricing.ModelRuleBinding.EffectiveDiscount. Group and BYOK
// factors vary by caller and are applied separately.
export function modelMultiplier(model?: ModelFactors | null) {
  const site = activeFactor(model?.site_discount_enabled, model?.site_discount);
  const global = activeFactor(model?.global_discount_enabled, model?.global_discount);
  return Number((site * global).toPrecision(15));
}

export function changedSurcharge(next: ModelFactors, prev?: ModelFactors | null) {
  if (modelMultiplier(next) > 1 && modelMultiplier(next) !== modelMultiplier(prev)) return true;
  return (['site', 'global'] as const).some(key => {
    const enabled = `${key}_discount_enabled` as const;
    const rate = `${key}_discount` as const;
    const factor = activeFactor(next[enabled], next[rate]);
    return factor > 1 && factor !== activeFactor(prev?.[enabled], prev?.[rate]);
  });
}
