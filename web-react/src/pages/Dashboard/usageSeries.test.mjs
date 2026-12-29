import assert from 'node:assert/strict';
import test from 'node:test';
import { buildUsageArea, usageBreakdown } from './usageSeries.ts';

const dates = ['2026-08-30', '2026-08-31', '2026-09-01'];
const usage = (model, total_cost, date = dates[0]) => ({ model, date, total_cost });

test('Groups the full model tail into one Other series and preserves each date total', () => {
  const daily_data = Array.from({ length: 12 }, (_, i) => usage('m' + i, i + 1));
  daily_data.push(usage('__other__', 2), usage('m11', 9), usage('m11', 7, dates[2]));
  const { rows, series } = buildUsageArea({ daily_data }, dates, '其他');
  assert.equal(series.length, 11);
  assert.equal(series.at(-1).label, '其他');
  assert.equal(rows[0][series.at(-1).key], 5);
  assert.equal(series[0].label, 'm11');
  assert.deepEqual(rows.map(row => series.reduce((sum, item) => sum + row[item.key], 0)), [89, 0, 7]);
});

test('Detail selection includes models with no samples and excludes other models and dates', () => {
  const daily_data = [usage('b', 4), usage('c', 1), usage('b', 10, '2026-08-29')];
  const { rows, series } = buildUsageArea({ daily_data }, dates, 'Other', ['a', 'b']);
  assert.deepEqual(series.map(item => item.label), ['b', 'a']);
  assert.deepEqual(rows.map(row => row.m0), [4, 0, 0]);
  assert.deepEqual(rows.map(row => row.m1), [0, 0, 0]);
});

test('An empty response stays distinct from genuine zero-cost usage', () => {
  assert.deepEqual(buildUsageArea(null, dates, 'Other').series, []);
  const data = { daily_data: [usage('free', 0)] };
  assert.deepEqual(buildUsageArea(data, dates, 'Other').series.map(item => item.label), ['free']);
});

test('Focusing a legend item keeps the full day total and the model share', () => {
  const daily_data = [usage('a', 1), usage('a', 2), usage('b', 9), usage('b', 5, dates[1])];
  const { rows, series } = buildUsageArea({ daily_data }, dates, 'Other');
  const focused = series.filter(item => item.label === 'a');
  const { total, items } = usageBreakdown(rows[0], focused);
  assert.equal(total, 12);
  assert.equal(items.length, 1);
  assert.equal(items[0].value, 3);
  assert.equal(items[0].share, 25);
  assert.equal(usageBreakdown(rows[1], focused).items[0].share, 0);
  assert.equal(usageBreakdown(rows[2], focused).items[0].share, 0);
});

test('Detail comparison includes hidden model costs in the daily denominator', () => {
  const daily_data = [usage('a', 1), usage('b', 3), usage('c', 4)];
  const { rows, series } = buildUsageArea({ daily_data }, dates, 'Other', ['a', 'b']);
  const { total, items } = usageBreakdown(rows[0], series);
  assert.equal(total, 8);
  assert.deepEqual(items.map(item => item.share), [37.5, 12.5]);
});
