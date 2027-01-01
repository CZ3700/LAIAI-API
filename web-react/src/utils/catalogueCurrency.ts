// Marketplace rates are already expressed in the site's billing unit. The
// console wallet's USD display preference does not apply to this endpoint.
export function catalogueSymbol(currency?: { currency_symbol?: string } | null) {
  return currency?.currency_symbol?.trim() || '¥';
}

export function marketplaceAmount(
  value: number,
  symbol: string,
  digits: 4 | 6,
  auxiliary?: { symbol: string; exchange_rate: number },
) {
  const exchange = Number(auxiliary?.exchange_rate);
  if (auxiliary?.symbol && Number.isFinite(exchange) && exchange > 0) {
    symbol = auxiliary.symbol;
    value *= exchange;
  }
  if (!Number.isFinite(value) || value < 0) return '—';
  const amount = Number(value.toFixed(digits));
  // Never label a paid sub-cent rate as zero.
  return symbol + (amount === 0 && value > 0 ? Number(value.toPrecision(digits)) : amount);
}
