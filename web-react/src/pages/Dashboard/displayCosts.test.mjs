import test from 'node:test';
import assert from 'node:assert/strict';
import { displayStats, displayTrend } from './displayCosts.ts';
import { currencyFormatter } from '../Console/displayCurrency.ts';

const cny = currencyFormatter('CNY', '7.25');
const usd = currencyFormatter('USD', '7.25');
const model = { model: 'example', total_cost: '0.4', count: 3, last_three_days: [{total_cost: 0.1, count: 2}] };
const stats = {
  total_cost: 10, yesterday_cost: 0.5, today_cost: 0.25, total_tokens: 892,
  daily_trends: [{cost: 1, requests: 4}], recent_logs: [{cost: 0.125, id: 2}], model_stats:[model],
};
test('user overview, model list and recent activity use the same display currency without modifying USD data', () => {
  const shown = displayStats(stats, cny);
  assert.deepEqual([shown.total_cost, shown.yesterday_cost, shown.today_cost], [72.5, 3.625, 1.8125]);
  assert.equal(shown.total_tokens, stats.total_tokens);
  assert.deepEqual(shown.daily_trends, [{cost: 7.25, requests: 4}]);
  assert.deepEqual(shown.recent_logs, [{cost: 0.90625, id: 2}]);
  assert.equal(shown.model_stats[0].total_cost, 2.9);
  assert.equal(shown.model_stats[0].last_three_days[0].total_cost, 0.725);
  assert.equal(displayStats(stats, usd), stats);
  assert.equal(model.last_three_days[0].total_cost, 0.1);
  assert.equal(displayStats(null, cny), null);
});
test('usage and distribution charts scale only costs and tolerate empty series', () => {
  const data = { top_models:[model], daily_data:[{total_cost:0.02,count:1,total_tokens:90}] };
  assert.equal(displayTrend(data, cny).top_models[0].total_cost, 2.9);
  assert.deepEqual(displayTrend(data, cny).daily_data, [{total_cost:0.145,count:1,total_tokens:90}]);
  assert.equal(displayTrend(data, usd), data);
  assert.equal(displayTrend(null, cny), null);
  assert.deepEqual(displayTrend({ top_models: null, daily_data:null }, cny), {top_models: [], daily_data:[]});
});
