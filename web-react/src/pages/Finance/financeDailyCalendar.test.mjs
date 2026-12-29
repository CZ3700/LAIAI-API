import assert from 'node:assert/strict';
import test from 'node:test';
import { uiLanguages } from '../../utils/language.ts';
import { financeDailyCalendar } from './financeDailyCalendar.ts';
import { financeDailyCopy } from './financeDailyCopy.ts';

const labels = dates => dates.map(date => date.format('YYYY-MM-DD'));

test('30-day dates and model month follow the site across a UTC month boundary', () => {
  const instant = Date.parse('2026-03-31T18:00:00Z');
  const shanghai = financeDailyCalendar('Asia/Shanghai', instant);
  const utc = financeDailyCalendar('UTC', instant);
  assert.deepEqual(labels(shanghai.dates), ['2026-03-03', '2026-04-01']);
  assert.deepEqual(labels(shanghai.month), ['2026-04-01', '2026-04-30']);
  assert.deepEqual(labels(utc.dates), ['2026-03-02', '2026-03-31']);
  assert.deepEqual(labels(utc.month), ['2026-03-01', '2026-03-31']);
  assert.equal(shanghai.nextMidnight, Date.parse('2026-04-01T16:00:00Z'));
  assert.equal(utc.nextMidnight, Date.parse('2026-04-01T00:00:00Z'));
});

test('site midnight follows both DST transitions and keeps each range at 30 calendar dates', () => {
  for (const [instant, hours, dates] of [
    ['2026-03-08T05:00:00Z', 23, ['2026-02-07', '2026-03-08']],
    ['2026-11-01T04:00:00Z', 25, ['2026-10-03', '2026-11-01']],
  ]) {
    const start = Date.parse(instant);
    const calendar = financeDailyCalendar('America/New_York', start);
    assert.equal(calendar.nextMidnight - start, hours * 3600_000);
    assert.deepEqual(labels(calendar.dates), dates);
  }
});

test('calendar uses the same missing or invalid timezone fallback as Server.SiteLocation', () => {
  for (const value of [undefined, '  ', 'Invalid/Zone']) {
    const calendar = financeDailyCalendar(value, Date.parse('2026-12-31T19:00:00Z'));
    assert.equal(calendar.timeZone, 'Asia/Shanghai');
    assert.deepEqual(labels(calendar.month), ['2027-01-01', '2027-01-31']);
  }
});

test('all nine report locales have a timezone label and the same chart and ranking labels', () => {
  assert.equal(new Set(uiLanguages.map(financeDailyCopy)).size, uiLanguages.length);
  for (const language of uiLanguages) {
    const copy = financeDailyCopy(language);
    assert.deepEqual(Object.keys(copy).sort(), Object.keys(financeDailyCopy('en')).sort());
    assert.ok(copy.timeZone.trim());
    for (const value of Object.values(copy)) assert.ok(value.trim());
  }
});
