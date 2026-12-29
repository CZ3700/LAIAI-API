import test from 'node:test';
import assert from 'node:assert/strict';
import { couponAction } from './couponRecord.ts';

const line = { source:'balance', code_type:'balance', status:'credited', redemption_id:9, log_id:8 };

test('a coupon action never falls back to whole-code scope', () => {
  for (const id of [undefined, 0, -1, null, '8', 1.8, 2 ** 54]) {
    assert.equal(couponAction({ ...line, log_id:id }), undefined);
    assert.equal(couponAction({ ...line, redemption_id:id }), undefined);
  }
  assert.deepEqual(couponAction(line), {
    kind:'debit', path:'/redemptions/9/refund-balance', body:{ log_id:8 },
  });
  assert.equal(couponAction({ ...line, status:'returned' }), undefined);
});
test('only active model voucher records can be voided without a debit', () => {
  const voucher = { ...line, source:'redeem', code_type:'model_voucher', status:'active', voidable:true };
  assert.deepEqual(couponAction(voucher), {
    kind:'void', path:'/redemptions/9/revoke-voucher', body:{ log_id:8 },
  });
  for (const patch of [{source:'balance'}, {status:'expired'}, {status:'voided'}, {voidable:false}, {log_id:0}]) {
    assert.equal(couponAction({...voucher, ...patch}), undefined);
  }
});
