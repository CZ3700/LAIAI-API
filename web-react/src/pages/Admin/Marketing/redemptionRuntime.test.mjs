import assert from 'node:assert/strict';
import test from 'node:test';
import { redemptionPayload, redemptionReversal, voucherRecordDeadline } from './redemptionRuntime.ts';

test('new vouchers keep legacy fields neutral while preserving amount, dates and eligibility', () => {
  const form = {
    name: ' 春季活动 ', remark: '渠道 B & A', prefix: 'LAIAI', count: 4, code_type: 'model_voucher',
    quota: 1.25, worth_quota: 3, voucher_discount: 0.5, valid_days: 9, allowed_models: ['legacy-model'],
    starts_at: '2030-03-01T00:00:00+08:00', expires_at: '2030-04-01T00:00:00+08:00',
    max_uses_limit: { count: 8, unlimited: true }, per_user_limit_ctl: { count: 2, unlimited: false },
    eligibility_enabled: true, condition_match: 1, cond_min_balance_on: true, cond_min_balance: 6,
    cond_month_spend_on: false, cond_month_spend: 12,
  };
  assert.deepEqual(redemptionPayload(form), {
    name: '春季活动', remark: form.remark, prefix: 'LAIAI', count: 4, code_type: 'model_voucher',
    quota: 1.25, worth_quota: 3, voucher_discount: 1, valid_days: 0, allowed_models: [],
    starts_at: '2030-02-28T16:00:00.000Z', expires_at: '2030-03-31T16:00:00.000Z',
    max_uses: 0, per_user_limit: 2, condition_match: 1, cond_min_balance: 6,
    cond_month_spend: 0, cond_total_spend: 0, cond_month_recharge: 0, cond_total_recharge: 0,
  });
  const balance = redemptionPayload({
    ...form, code_type: 'balance', effective_immediately: true, permanent: true, eligibility_enabled: false,
  });
  assert.equal(balance.worth_quota, 0);
  assert.equal(balance.cond_min_balance, 0);
  assert.equal(balance.starts_at, '');
  assert.equal(balance.expires_at, '');
});

test('voucher history uses days after redemption first, then the code deadline, then no expiry', () => {
  const redeemed = new Date('2026-03-08T05:30:00Z');
  const deadline = new Date('2026-03-08T08:00:00Z');
  assert.equal(voucherRecordDeadline(2, redeemed, deadline).toISOString(), '2026-03-10T05:30:00.000Z');
  assert.equal(redeemed.toISOString(), '2026-03-08T05:30:00.000Z');
  assert.equal(voucherRecordDeadline(0, redeemed, deadline), deadline);
  assert.equal(voucherRecordDeadline(undefined, redeemed, null), null);
});

test('voiding vouchers never uses the balance endpoint and the whole-code scope must be explicit', () => {
  for (const [code_type, endpoint] of [['model_voucher', 'revoke-voucher'], ['balance', 'refund-balance']]) {
    const item = { id: 95, code_type };
    const url = '/redemptions/95/' + endpoint;
    assert.deepEqual(redemptionReversal(item, { log_id: 28 }), { url, body: { log_id: 28 } });
    assert.deepEqual(redemptionReversal(item, { user_id: 51 }), { url, body: { user_id: 51 } });
    assert.deepEqual(redemptionReversal(item, 'code'), { url, body: {} });
    assert.equal(redemptionReversal({ id: 0, code_type }, 'code'), null);
    assert.equal(redemptionReversal({ id: 95, code_type: 'unknown' }, 'code'), null);
    for (const target of [undefined, {}, { user_id: 0 }, { log_id: null }, { log_id: NaN }]) {
      assert.equal(redemptionReversal(item, target), null);
    }
  }
});
