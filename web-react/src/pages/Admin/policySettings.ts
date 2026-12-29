export const policyFields = [
  'require_stepup_for_keys', 'new_user_grant_usd', 'invite_grant_usd', 'recharge_bonus_tiers',
] as const;

export type PolicyField = typeof policyFields[number];
export type PolicyState = Record<PolicyField, string> & { email_verification_enabled?: string };
export type PolicyPatch = Partial<Record<PolicyField, string>>;
export interface TierDraft { min_usd: string; percent: string }
export interface PolicyDraft {
  require_stepup_for_keys: boolean;
  new_user_grant_usd: string;
  invite_grant_usd: string;
  tiers: TierDraft[];
}

// ledger_accounts.posted_balance and ledger_journals.delta are NUMERIC(20,8).
export function validUsd(value: unknown): value is string {
  return typeof value === 'string' && /^\d{1,12}(?:\.\d{1,8})?$/.test(value.trim());
}

export function validPercent(value: unknown): value is string {
  return typeof value === 'string' && /^\d+(?:\.\d+)?$/.test(value.trim());
}

function normalizeDecimal(value: string) {
  const [whole, fraction = ''] = value.trim().split('.');
  const digits = whole.replace(/^0+(?=\d)/, '');
  const tail = fraction.replace(/0+$/, '');
  return tail ? digits + '.' + tail : digits;
}

export function usd(value: string) {
  if (!validUsd(value)) throw new Error('usd');
  return normalizeDecimal(value);
}

export function usdUnits(value: string) {
  const [whole, fraction = ''] = usd(value).split('.');
  return BigInt(whole + fraction.padEnd(8, '0'));
}

// Move the decimal point in text. An unchanged policy must survive a round trip exactly.
function shiftRate(value: string, shift: 2 | -2) {
  if (!validPercent(value)) throw new Error('rate');
  const [whole, fraction = ''] = value.trim().split('.');
  const digits = '00' + whole + fraction + '00';
  const point = 2 + whole.length + shift;
  return normalizeDecimal(digits.slice(0, point) + '.' + digits.slice(point));
}

function sortedTiers(tiers: TierDraft[]): TierDraft[] {
  const seen = new Set<string>();
  return tiers.map((tier) => {
    const threshold = usd(tier?.min_usd);
    if (seen.has(threshold)) throw new Error('duplicate');
    seen.add(threshold);
    if (!validPercent(tier.percent)) throw new Error('rate');
    return { min_usd: threshold, percent: normalizeDecimal(tier.percent) };
  }).sort((a, b) => usdUnits(a.min_usd) < usdUnits(b.min_usd) ? -1 : 1);
}

function readTiers(raw: string) {
  if (raw === '') return [];
  const source = JSON.parse(raw);
  if (!Array.isArray(source)) throw new Error('tiers');
  return sortedTiers(source.map((item) => {
    if (!item || typeof item !== 'object' || Object.keys(item).some((k) => k !== 'min_usd' && k !== 'rate')) {
      throw new Error('tiers');
    }
    return { min_usd: item.min_usd, percent: shiftRate(item.rate, 2) };
  }));
}

function writeTiers(rows: TierDraft[]) {
  return rows.length ? JSON.stringify(sortedTiers(rows).map(({ min_usd, percent }) => ({
    min_usd, rate: shiftRate(percent, -2),
  }))) : '';
}

export function policyDraft(settings: PolicyState): PolicyDraft {
  if (!['true', 'false'].includes(settings.require_stepup_for_keys)) throw new Error('stepup');
  return {
    require_stepup_for_keys: settings.require_stepup_for_keys === 'true',
    new_user_grant_usd: usd(settings.new_user_grant_usd || '0'),
    invite_grant_usd: usd(settings.invite_grant_usd || '0'),
    tiers: readTiers(settings.recharge_bonus_tiers),
  };
}

export function policyPatch(settings: PolicyState, draft: PolicyDraft): PolicyPatch {
  const original = policyDraft(settings);
  const patch: PolicyPatch = {};
  if (typeof draft.require_stepup_for_keys !== 'boolean') throw new Error('stepup');
  if (draft.require_stepup_for_keys !== original.require_stepup_for_keys) {
    patch.require_stepup_for_keys = String(draft.require_stepup_for_keys);
  }
  for (const key of ['new_user_grant_usd', 'invite_grant_usd'] as const) {
    const amount = usd(draft[key]);
    if (amount !== original[key]) patch[key] = amount;
  }
  if (usdUnits(draft.new_user_grant_usd) + usdUnits(draft.invite_grant_usd) >= 10n ** 20n) {
    throw new Error('sum');
  }
  const tiers = writeTiers(draft.tiers);
  if (tiers !== writeTiers(original.tiers)) patch.recharge_bonus_tiers = tiers;
  return patch;
}

export function policyConflict(before: PolicyState, current: PolicyState, changes: PolicyPatch) {
  if (policyFields.some((key) => key in changes && before[key] !== current[key])) return true;
  // These two amounts can be granted together on the same registration.
  if ('new_user_grant_usd' in changes || 'invite_grant_usd' in changes) {
    return before.new_user_grant_usd !== current.new_user_grant_usd ||
      before.invite_grant_usd !== current.invite_grant_usd ||
      before.email_verification_enabled !== current.email_verification_enabled;
  }
  return false;
}

export function formatPolicyValue(
  key: PolicyField,
  value: string,
  labels: { enabled: string; disabled: string; noBonus: string },
) {
  if (key === 'require_stepup_for_keys') {
    return value === 'true' ? labels.enabled : labels.disabled;
  }
  if (key === 'recharge_bonus_tiers') {
    const tiers = readTiers(value);
    return tiers.length ? tiers.map((row) => '≥ USD ' + row.min_usd + ' → ' + row.percent + '%').join('\n')
      : labels.noBonus;
  }
  return 'USD ' + usd(value || '0');
}

export function bonusExceedsPrincipal(changes: PolicyPatch) {
  if (!changes.recharge_bonus_tiers) return false;
  return readTiers(changes.recharge_bonus_tiers).some(({ percent }) => {
    const [whole, digits] = percent.split('.');
    return BigInt(whole) > 100n || (whole === '100' && Boolean(digits));
  });
}
