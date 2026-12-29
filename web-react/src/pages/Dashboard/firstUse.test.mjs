import assert from 'node:assert/strict';
import test from 'node:test';
import { amount, needsSetup } from './firstUse.ts';

const stats = {
  recent_logs: [], model_stats: [], total_requests: 0, today_requests: 0, yesterday_requests: 0,
  total_cost: 0, total_tokens: 0, total_api_tokens: 0, today_active_tokens: 0,
};
const wallet = { total_consumed: '0.000', total_recharged: 0, held: '0', balance: '0' };

test('Initial setup is available before and after key creation, before the first call', () => {
  assert.ok(needsSetup(stats, wallet));
  assert.ok(needsSetup({ ...stats, total_api_tokens: 1 }, wallet));
});

test('No setup on a quiet day with previous calls, credit transactions or pending holds', () => {
  for (const change of [{ recent_logs: [{ cost: 0 }] }, { yesterday_requests: 1 }, { total_requests: 1 }, { today_active_tokens: 1 }])
    assert.equal(needsSetup({ ...stats, ...change }, wallet), false);
  for (const key of ['held', 'total_consumed', 'total_recharged'])
    assert.equal(needsSetup(stats, { ...wallet, [key]: '0.000001' }), false);
});

test('Incomplete statistics or invalid money fields do not become fabricated zeroes', () => {
  assert.equal(needsSetup(null, wallet), false);
  assert.equal(needsSetup(stats, null), false);
  assert.equal(needsSetup({ ...stats, recent_logs: undefined }, wallet), false);
  for (const bad of [null, undefined, NaN, '', ' ', 'abc', false]) {
    assert.equal(amount(bad), undefined);
    assert.equal(needsSetup(stats, { ...wallet, total_consumed: bad }), false);
  }
});
