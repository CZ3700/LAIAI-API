import test from 'node:test';
import assert from 'node:assert/strict';
import {
  adjustmentPreview, buildAdjustment, adjustmentResult, quickAmount,
} from './creditAdjustment.ts';

const draft = { mode: 'add', credit_category: 'gift', amount_usd: '000.00000008', reason: '  QA  ' };

test('a confirmed operation is replayable after a lost response without issuing a second adjustment', () => {
  const payload = buildAdjustment(43, draft, 'one');
  assert.deepEqual(payload, {
    org_id: 43, mode: 'add', credit_category: 'gift', amount_usd: '0.00000008',
    reason: 'QA', idempotency_key: 'ui-43-one',
  });
  assert.deepEqual(buildAdjustment(43, draft, 'one'), payload);
  assert.notEqual(buildAdjustment(43, draft, 'two').idempotency_key, payload.idempotency_key);
  for (const mode of ['subtract', 'override']) {
    assert.equal(buildAdjustment(43, { ...draft, mode }, 'other').credit_category, 'system');
  }
});

test('USD preview and quick amounts preserve all eight ledger places and large integers', () => {
  assert.equal(adjustmentPreview('999999999998.99999999', draft), '999999999999.00000007');
  assert.equal(adjustmentPreview('0.00000009', { ...draft, mode: 'subtract' }), '0.00000001');
  assert.equal(adjustmentPreview('-0.00000012', draft), '-0.00000004');
  assert.equal(adjustmentPreview('57', { ...draft, mode: 'override', amount_usd: '0.00' }), '0');
  assert.equal(adjustmentPreview(undefined, draft), null);
  assert.equal(quickAmount('0.00000001', 10, 'add'), '10.00000001');
  assert.equal(quickAmount('12', 10, 'override'), '10');
  assert.equal(quickAmount('1e2', 10, 'subtract'), null);
  assert.equal(quickAmount('999999999999', 10, 'add'), null);
});

test('refuse an incomplete or invalid request before submission', () => {
  for (const patch of [{ reason: ' ' }, { mode: 'unknown' }, { amount_usd: '' }, { amount_usd: '0' },
    { amount_usd: '0.000000001' }, { amount_usd: '1e-8' }, { amount_usd: '-1' }, { amount_usd: '1000000000000' }]) {
    assert.throws(() => buildAdjustment(43, { ...draft, ...patch }, 'id'));
  }
  assert.throws(() => buildAdjustment(0, draft, 'id'));
  assert.throws(() => buildAdjustment(7, draft, ''));
  assert.equal(buildAdjustment(43, { ...draft, mode: 'override', amount_usd: '0' }, 'id').amount_usd, '0');
});

test('distinguish applied, replayed, unchanged, and unconfirmed server replies', () => {
  const reply = { noop: false, already_applied: false, balance_after: '9.00000001' };
  assert.equal(adjustmentResult(reply), 'applied');
  assert.equal(adjustmentResult({ ...reply, already_applied: true }), 'replayed');
  assert.equal(adjustmentResult({ ...reply, noop: true }), 'unchanged');
  for (const value of [null, {}, { ...reply, balance_after: null }, { ...reply, noop: 'true' }]) {
    assert.equal(adjustmentResult(value), 'unknown');
  }
});
