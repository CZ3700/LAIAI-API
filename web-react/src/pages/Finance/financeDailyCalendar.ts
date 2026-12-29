import dayjs, { type Dayjs } from 'dayjs';
import utc from 'dayjs/plugin/utc.js';
import timezone from 'dayjs/plugin/timezone.js';

dayjs.extend(utc);
dayjs.extend(timezone);

// Mirrors Server.SiteLocation, including its fallback. Finance reports always
// use the site calendar, even when the signed-in user's display zone differs.
const defaultTimeZone = 'Asia/Shanghai';

export function financeDailyCalendar(configured?: string, instant = Date.now()) {
  let timeZone = configured?.trim() || defaultTimeZone;
  let now: Dayjs;
  try {
    now = dayjs(instant).tz(timeZone);
  } catch {
    timeZone = defaultTimeZone;
    now = dayjs(instant).tz(timeZone);
  }

  // The picker holds calendar labels, not instants. Stripping the offset
  // prevents the browser's local timezone from shifting selected dates.
  const today = dayjs(now.format('YYYY-MM-DD'));
  const dates: [Dayjs, Dayjs] = [today.subtract(29, 'day'), today];
  const month: [Dayjs, Dayjs] = [today.startOf('month'), today.endOf('month')];
  return { timeZone, dates, month, nextMidnight: now.add(1, 'day').startOf('day').valueOf() };
}
