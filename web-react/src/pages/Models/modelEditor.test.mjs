import assert from 'node:assert/strict';
import test from 'node:test';
import {
  copyModelId, preDeduction, readForwardIds, toggleForwardId, parseForwardConfig, keepUnchangedRules,
} from './modelEditor.ts';

test('explicit zero USD is retained in a model edit, empty and negative are rejected', () => {
  for (const value of [0, '0', '0.000000']) assert.equal(preDeduction(value), 0);
  for (const value of [undefined, null, '', ' ', true, -1, 'NaN', Infinity]) assert.equal(preDeduction(value), null);
  assert.equal(preDeduction('0.000007'), 0.000007);
});

test('a copied model needs a distinct callable ID, independent of its display name', () => {
  assert.equal(copyModelId('platform/sea-1', ['platform/sea-1-copy']), 'platform/sea-1-copy-2');
  assert.equal(copyModelId('sea-1', []), 'sea-1-copy');
});

test('preserve rule order and existing inactive IDs across unrelated edits', () => {
  const fields = readForwardIds('[41,12,3,12]');
  assert.deepEqual(fields, [41, 12, 3]);
  assert.deepEqual(readForwardIds([2, 1]), [2, 1]);
  assert.deepEqual(readForwardIds('bad'), []);
  const next = toggleForwardId(fields, 12);
  assert.deepEqual(next, [41, 3]);
  assert.deepEqual(toggleForwardId(next, 12), [41, 3, 12]);
  const record = { billing_rule_id: 8, forward_rule_ids: '[41,12,3]' };
  const unchanged = { billing_rule_id: 8, forward_rule_ids: fields, name: 'Updated' };
  assert.deepEqual(keepUnchangedRules(unchanged, record), { name: 'Updated' });
  const changed = { ...unchanged, forward_rule_ids: [3, 41], billing_rule_id: 9 };
  assert.deepEqual(keepUnchangedRules(changed, record), changed);
  assert.deepEqual(keepUnchangedRules(unchanged, null), { ...unchanged, create_only: true });
});

test('forwarding config requires an object, never an array or JavaScript primitive', () => {
  for (const raw of ['bad', 'null', '[]', '42', '"abc"', '', 'true']) assert.equal(parseForwardConfig(raw), null);
  assert.deepEqual(parseForwardConfig('{"path_accept":["/v1/chat/completions"]}'), { path_accept: ['/v1/chat/completions'] });
});

test('writes preserve the original model ID and MID even with slashes or URL punctuation', async () => {
  const { modelWritePath } = await import('./modelEditor.ts');
  for (const action of ['', 'copy', 'unlist', 'relist']) {
    const model = { id: 42, model_id: 'x/文本+1&q#%', mid: 'm-1' };
    const url = new URL(modelWritePath(model, action), 'https://test.invalid');
    assert.equal(url.pathname, action ? '/models/42/' + action : '/models/42');
    assert.equal(url.searchParams.get('expected_model_id'), model.model_id);
    assert.equal(url.searchParams.get('expected_mid'), model.mid);
  }
  assert.throws(() => modelWritePath({ id: 2, model_id: '' }));
});

test('a partial failure cannot refresh the model list before sibling writes finish', async () => {
  const { finishModelWrites } = await import('./modelEditor.ts');
  const events = [];
  const slow = new Promise(resolve => setImmediate(() => { events.push('last write'); resolve(); }));
  await finishModelWrites([Promise.reject(new Error('changed')), slow]).catch(err => events.push(err.message));
  assert.deepEqual(events, ['last write', 'changed']);
});

test('enabled binding multipliers match Go EffectiveDiscount without a floor or schedule', async () => {
  const { modelMultiplier, validMultiplier, changedSurcharge } = await import('./modelEditor.ts');
  const both = { site_discount_enabled: true, site_discount: '0.8', global_discount_enabled: 1, global_discount: 0.5 };
  assert.equal(modelMultiplier(both), 0.4);
  assert.equal(modelMultiplier({ ...both, discount_schedule: '{"enabled":true}' }), 0.4);
  assert.equal(modelMultiplier({ ...both, global_discount_enabled: 0 }), 0.8);
  assert.equal(modelMultiplier({ ...both, site_discount: 0 }), 0.5);
  assert.equal(modelMultiplier({ ...both, site_discount: 0.000001, global_discount: 0.000001 }), 1e-12);
  assert.equal(modelMultiplier({ ...both, global_discount: 1.1 }), 0.88);
  for (const invalid of [0, -1, '0.0000001', 1000000, '', null, undefined, NaN, Infinity]) assert.equal(validMultiplier(invalid), false);
  for (const valid of ['1', '0.000001', 0.123456, 999999.999999]) assert.equal(validMultiplier(valid), true);
  const raised = { ...both, site_discount: 3 };
  assert.equal(changedSurcharge(raised, both), true);
  assert.equal(changedSurcharge(raised, raised), false);
  assert.equal(changedSurcharge({ ...raised, global_discount_enabled: false }, raised), true);
  assert.equal(changedSurcharge(both), false);
});

test('pre-deduction amounts must fit numeric(20,8) without rounding', () => {
  for (const value of ['0.00000001', '1e-8', 0.000004, '0.123456780', 999999999999]) {
    assert.equal(preDeduction(value), Number(value));
  }
  for (const value of [0.000000001, '1e-9', 1e12, '0x0F', '1.000000001', '1e-500']) {
    assert.equal(preDeduction(value), null);
  }
});

test('the legacy warning is for stored configuration, not empty defaults', async () => {
  const { hasLegacySchedule } = await import('./modelEditor.ts');
  const blank = { enabled: false, edit_tz: 'operation', end_at: '', slots: [],
    limited: { enabled: false, resolution_discounts: {}, end_at: '', edit_tz: 'operation' } };
  for (const value of [undefined, '', '{}', ' { } ', 'null', JSON.stringify(blank)]) {
    assert.equal(hasLegacySchedule(value), false);
  }
  for (const value of [{ ...blank, enabled: true }, { slots: [{}] }, { limited: { enabled: true } },
    { limited: { resolution_discounts: { '720p': 0.7 } } }, { custom: true }]) {
    assert.equal(hasLegacySchedule(JSON.stringify(value)), true);
  }
  assert.equal(hasLegacySchedule('invalid'), true);
});
