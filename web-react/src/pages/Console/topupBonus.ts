import { compare, decimal, display, type Decimal } from './moneyDecimal.ts';

export interface BonusTier {
  min: Decimal;
  rate: Decimal;
  minUsd: string;
  percent: string;
}

// Mirrors payment.go rechargeBonusFromTiers. Go rejects an entire list on a
// JSON type mismatch, but skips individual malformed or negative decimals.
export function readBonusTiers(raw?: string): BonusTier[] {
  if (!raw || typeof raw !== 'string') return [];
  let rows: unknown;
  try { rows = JSON.parse(raw); } catch { return []; }
  if (!Array.isArray(rows)) return [];
  const tiers = new Map<string, BonusTier>();
  for (const row of rows) {
    if (row === null) continue;
    if (typeof row !== 'object' || Array.isArray(row)) return [];
    if ([row.min_usd, row.rate].some(value => value != null && typeof value !== 'string')) return [];
    const min = decimal(row.min_usd ?? '');
    const rate = decimal(row.rate ?? '');
    if (!min || !rate) continue;
    const minUsd = display(min);
    if (!tiers.has(minUsd)) {
      tiers.set(minUsd, { min, minUsd, rate, percent: display({ units: rate.units * 100n, scale: rate.scale }) });
    }
  }
  return Array.from(tiers.values()).sort((a, b) => compare(a.min, b.min));
}

function credit(amount: Decimal, bonus: Decimal) {
  // Positive amounts only. Round the bonus half up, never the principal.
  const cents = (bonus.units * 200n + bonus.scale) / (2n * bonus.scale);
  return {
    amount: display(amount, 2),
    bonus: display({ units: cents, scale: 100n }, 2),
    total: display({ units: amount.units * 100n + cents * amount.scale, scale: amount.scale * 100n }, 2),
  };
}

export function estimateCredit(raw: string | number | null | undefined, tiers: BonusTier[]) {
  const amount = decimal(String(raw));
  if (!amount?.units) return null;
  const tier = tiers.findLast(item => compare(amount, item.min) >= 0);
  const bonus = tier
    ? { units: amount.units * tier.rate.units, scale: amount.scale * tier.rate.scale }
    : { units: 0n, scale: 1n };
  return { ...credit(amount, bonus), threshold: tier?.minUsd };
}

// /payment/create recomputes bonus_usd and omits it when there is no bonus.
// Never carry a stale pre-order estimate over to the checkout step.
export function checkoutCredit(raw: string | number, bonusUsd?: string) {
  const amount = decimal(String(raw));
  const bonus = decimal(bonusUsd ?? '0');
  return amount?.units && bonus ? credit(amount, bonus) : null;
}
