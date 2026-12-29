// Keep thresholds, percentages and USD as decimal values throughout.
// Number('20.10') * 0.05 can round $1.005 down instead of up.
export type Decimal = { units: bigint; scale: bigint };

export function decimal(input: string): Decimal | null {
  const match = /^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(input);
  if (!match) return null;
  const [, sign, whole, fraction = '', exponent = '0'] = match;
  if (!whole && !fraction) return null;
  const digits = fraction.length - Number(exponent);
  // Reject unreasonable scale before computing an exponent from runtime configuration.
  if (Math.abs(digits) > 1000) return null;
  const units = BigInt(whole + fraction);
  if (sign === '-' && units !== 0n) return null;
  return digits >= 0
    ? { units, scale: 10n ** BigInt(digits) }
    : { units: units * (10n ** BigInt(-digits)), scale: 1n };
}

export function display({ units, scale }: Decimal, places = 0) {
  const digits = scale.toString().length - 1;
  const fraction = digits ? (units % scale).toString().padStart(digits, '0').replace(/0+$/, '') : '';
  return String(units / scale) + (fraction || places ? '.' + fraction.padEnd(places, '0') : '');
}

export function compare(a: Decimal, b: Decimal) {
  const difference = a.units * b.scale - b.units * a.scale;
  return difference < 0n ? -1 : difference > 0n ? 1 : 0;
}
