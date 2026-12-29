// Model rates can be far below a cent. Keep currency-style trailing zeroes
// without displaying binary rounding noise from discounts and group ratios.
const rateFormats = new Map<string, (value: number) => string>();

export function modelRateNumber(locale: string) {
  let format = rateFormats.get(locale);
  if (!format) {
    const number = new Intl.NumberFormat(locale, {
      minimumFractionDigits: 2, maximumFractionDigits: 20,
    });
    format = value => number.format(Number(value.toPrecision(15)));
    rateFormats.set(locale, format);
  }
  return format;
}
