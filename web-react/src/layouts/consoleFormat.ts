import { toDisplayLocale } from '../utils/language';
import { formatApiDateTime } from '../utils/timedisplay';

// Calendar keys already belong to the requested reporting day. Format them as
// UTC dates to avoid shifting them when the browser uses another timezone.
function createFormat(locale: string) {
  const options = { timeZone: 'UTC', calendar: 'gregory', month: '2-digit', day: '2-digit' } as const;
  const full = new Intl.DateTimeFormat(locale, { ...options, year: 'numeric' });
  const short = new Intl.DateTimeFormat(locale, options);
  const counts = new Intl.NumberFormat(locale, { maximumFractionDigits: 6 });
  const precision = new Map<number, Intl.NumberFormat>();

  function date(key: string, includeYear = false) {
    const instant = Date.parse(key);
    if (!Number.isFinite(instant)) return key;
    return (includeYear ? full : short).format(instant);
  }

  function timestamp(value: string, seconds = true) {
    const wall = formatApiDateTime(value, seconds ? 'YYYY-MM-DD HH:mm:ss' : 'YYYY-MM-DD HH:mm');
    if (wall === '-') return wall;
    return date(wall.slice(0, 10), true) + wall.slice(10);
  }

  function fixed(value: number, digits: number) {
    let formatter = precision.get(digits);
    if (!formatter) {
      formatter = new Intl.NumberFormat(locale, { minimumFractionDigits: digits, maximumFractionDigits: digits });
      precision.set(digits, formatter);
    }
    return formatter.format(value);
  }

  function axis(value: number, symbol = '', digits = 0) {
    if (Math.abs(value) >= 1_000_000) return symbol + fixed(value / 1_000_000, 1) + 'M';
    if (Math.abs(value) >= 10_000) return symbol + fixed(value / 1_000, 1) + 'K';
    return symbol + fixed(value, digits);
  }

  return { date, timestamp, fixed, axis, number: counts.format };
}

// Share the small set of formatters across table rows, chart ticks and tooltips.
const formats = new Map<string, ReturnType<typeof createFormat>>();
export function consoleFormat(language: string) {
  const locale = toDisplayLocale(language);
  let format = formats.get(locale);
  if (!format) {
    format = createFormat(locale);
    formats.set(locale, format);
  }
  return format;
}
