import { usd, usdUnits, validUsd } from './policySettings.ts';

type Mode = 'add' | 'subtract' | 'override';
export interface CreditDraft {
  mode: Mode;
  credit_category?: 'system' | 'gift';
  amount_usd: string;
  reason: string;
}

// Work in 10^-8 USD, the unit used by the NUMERIC(20,8) ledger.
function decimal(units: bigint) {
  const sign = units < 0n ? '-' : '';
  const digits = (units < 0n ? -units : units).toString().padStart(9, '0');
  const fraction = digits.slice(-8).replace(/0+$/, '');
  return sign + digits.slice(0, -8) + (fraction ? '.' + fraction : '');
}

export function quickAmount(value: string | undefined, step: number, mode: Mode) {
  const input = mode === 'override' ? '0' : value?.trim() || '0';
  if (!validUsd(input)) return null;
  const sum = decimal(usdUnits(input) + usdUnits(String(step)));
  return validUsd(sum) ? sum : null;
}

export function adjustmentPreview(current: unknown, draft: Pick<CreditDraft, 'mode' | 'amount_usd'>) {
  if (draft.mode === 'override') return usd(draft.amount_usd);
  const balance = String(current ?? '');
  const abs = balance.replace(/^-/, '');
  if (!validUsd(abs)) return null;
  const units = usdUnits(abs) * (balance.startsWith('-') ? -1n : 1n);
  return decimal(units + usdUnits(draft.amount_usd) * (draft.mode === 'subtract' ? -1n : 1n));
}

export function buildAdjustment(orgID: number, draft: CreditDraft, id: string) {
  const amount = usd(draft.amount_usd);
  if (!Number.isSafeInteger(orgID) || orgID <= 0 || !id || !draft.reason.trim() ||
      !['add', 'subtract', 'override'].includes(draft.mode) || (amount === '0' && draft.mode !== 'override')) {
    throw new Error('Invalid adjustment');
  }
  return {
    org_id: orgID, mode: draft.mode,
    credit_category: draft.mode === 'add' && draft.credit_category === 'gift' ? 'gift' : 'system',
    amount_usd: amount, reason: draft.reason.trim(), idempotency_key: `ui-${orgID}-${id}`,
  };
}

export function adjustmentResult(value: unknown) {
  if (!value || typeof value !== 'object') return 'unknown';
  const reply = value as Record<string, unknown>;
  if (typeof reply.already_applied !== 'boolean' || typeof reply.noop !== 'boolean' ||
      !/^-?\d+(?:\.\d{1,8})?$/.test(String(reply.balance_after))) return 'unknown';
  if (reply.already_applied) return 'replayed';
  return reply.noop ? 'unchanged' : 'applied';
}
