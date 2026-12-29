import { decimal, display, type Decimal } from './moneyDecimal.ts';

export type Currency = 'USD' | 'CNY';
export type MoneyValue = number | string | null | undefined;
export interface CurrencyScope { userId: string; orgId: string }
export interface CurrencyConfig { currency_display_enabled?: boolean; cny_per_usd?: string }
export interface CurrencyPreference { display_currency?: Currency; currency_display_available?: boolean }
export interface CurrencyAccount extends CurrencyPreference { user_id?: string | number; org_id?: string | number }
export interface CurrencyOffer { currency: Currency; available: boolean; cnyPerUsd: string | null }

export const usdOnly: CurrencyOffer = { currency: 'USD', available: false, cnyPerUsd: null };

// The ledger stores up to eight decimals. Keep the significant digits even for
// a tiny charge or a large balance that cannot round-trip through Number.
export function walletPlaces(input: MoneyValue) {
  const source = String(input ?? '');
  const value = source.length <= 256 && decimal(source.replace(/^-/, ''));
  if (!value) return 2;
  const digits = display(value).split('.')[1]?.length ?? 0;
  return Math.max(2, Math.min(8, digits));
}

export function currencyScope(enabled: boolean, authenticated: boolean, userId?: string | number | null, orgId?: number) {
  if (!enabled || !authenticated || !userId || !orgId) return null;
  return { userId: String(userId), orgId: String(orgId) };
}

// Mirrors parseCNYPerUSD in core/internal/server/currency.go. Never substitute a
// local exchange rate when the server has not offered the conversion.
function validRate(rate?: string | null): rate is string {
  if (typeof rate !== 'string' || rate.length > 16 || !/^(0|[1-9]\d*)(\.\d{1,8})?$/.test(rate)) return false;
  const ratio = decimal(rate);
  return Boolean(ratio && ratio.units * 100n >= ratio.scale && ratio.units <= ratio.scale * 100n);
}

export function currencyOffer(config: CurrencyConfig, me: CurrencyAccount, scope: CurrencyScope): CurrencyOffer {
  if (String(me.user_id) !== scope.userId || String(me.org_id) !== scope.orgId) {
    throw new Error('Currency identity mismatch');
  }
  if (config.currency_display_enabled !== true || me.currency_display_available !== true) return usdOnly;
  if (!validRate(config.cny_per_usd)) throw new Error('Missing display rate');
  return {
    currency: me.display_currency === 'CNY' ? 'CNY' : 'USD',
    cnyPerUsd: config.cny_per_usd,
    available: true,
  };
}

function rounded(value: Decimal, precision: number) {
  const places = 10n ** BigInt(precision);
  const units = (2n * value.units * places + value.scale) / (2n * value.scale);
  // Do not render a positive usage charge as a zero.
  const below = units === 0n && value.units !== 0n;
  return { below, text: display({ units: below ? 1n : units, scale: places }, precision) };
}

export function currencyFormatter(currency: Currency, cnyPerUsd: string | null) {
  const rate = currency === 'CNY' && validRate(cnyPerUsd) ? decimal(cnyPerUsd) : null;
  const symbol: '$' | '¥' = rate ? '¥' : '$';
  const parse = (input: MoneyValue) => {
    if (input == null) return null;
    const source = String(input);
    if (source.length > 256 || /^-[+-]/.test(source)) return null;
    const magnitude = decimal(source.replace(/^-/, ''));
    if (!magnitude) return null;
    const value = rate
      ? { units: magnitude.units * rate.units, scale: magnitude.scale * rate.scale }
      : magnitude;
    return { source, value, negative: Boolean(value.units && source.startsWith('-')) };
  };

  function convert(input: MoneyValue): string | null {
    const parsed = parse(input);
    if (!parsed) return null;
    if (!rate) return parsed.source;
    return (parsed.negative ? '-' : '') + display(parsed.value);
  }

  function format(input: MoneyValue, precision?: number, signed = false): string {
    const parsed = parse(input);
    if (!parsed) return '—';
    const { value, negative } = parsed;
    const places = precision ?? (!value.units || value.units >= value.scale ? 2 : value.units * 10000n >= value.scale ? 4 : 6);
    if (!Number.isInteger(places) || places < 0 || places > 12) return '—';
    const sign = negative ? '−' : signed && value.units ? '+' : '';
    const { below, text } = rounded(value, places);
    return sign + (below ? '<' : '') + symbol + text;
  }

  return { symbol, convert, format };
}
