import assert from 'node:assert/strict';
import test from 'node:test';
import { readBonusTiers, estimateCredit, checkoutCredit } from './topupBonus.ts';
import { paymentCatalog, topupPayload } from './walletRecords.ts';

const configured = readBonusTiers('[{"min_usd":"200","rate":"0.1"},{"min_usd":"50","rate":"0.05"}]');

test('GET /payment/methods keeps the configured thresholds alongside real provider and amount choices', () => {
  const response = {
    pay_enabled: true, methods: [{ provider: 'ch-01', label: 'Pay', currency: 'USD' }],
    amount_options: [10, 20, 20, 0, 50], bonus_tiers: '[{"min_usd":"50","rate":"0.05"}]',
  };
  const catalog = paymentCatalog(response);
  assert.deepEqual(catalog.methods, [{ value: 'ch-01', label: 'Pay · USD' }]);
  assert.deepEqual(catalog.amounts, [10, 20, 50]);
  assert.equal(catalog.tiers[0].percent, '5');
  assert.deepEqual(paymentCatalog({ ...response, pay_enabled: false }),
    { enabled: false, methods: [], amounts: [], tiers: [] });
});

test('the wallet matches payment_bonus_test.go for unsorted thresholds and inclusive boundaries', () => {
  assert.deepEqual(configured.map(tier => [tier.minUsd, tier.percent]), [['50', '5'], ['200', '10']]);
  for (const [amount, bonus] of [
    ['20', '0.00'], ['49.99', '0.00'], ['50', '2.50'], ['100', '5.00'],
    ['199', '9.95'], ['200', '20.00'], ['500', '50.00'],
  ]) assert.equal(estimateCredit(amount, configured).bonus, bonus);
  const thirds = readBonusTiers('[{"min_usd":"10","rate":"0.333"}]');
  assert.equal(estimateCredit('33', thirds).bonus, '10.99');
  assert.equal(thirds[0].percent, '33.3');
});

test('rounds the bonus only, half up to a cent without binary floating point', () => {
  const tiers = readBonusTiers('[{"min_usd":"0","rate":"5e-2"}]');
  assert.deepEqual(estimateCredit('20.10', tiers), { amount: '20.10', bonus: '1.01', total: '21.11', threshold: '0' });
  assert.equal(estimateCredit('20.099', tiers).total, '21.099');
  assert.equal(estimateCredit('0.1', tiers).bonus, '0.01');
  assert.equal(estimateCredit('49.9999999999999999', configured).bonus, '0.00');
  assert.equal(estimateCredit('', tiers), null);
  assert.equal(estimateCredit('0', tiers), null);
});

test('first duplicate threshold wins, later zero-rate thresholds stop lower bonuses', () => {
  const tiers = readBonusTiers(JSON.stringify([
    { min_usd: '10.00', rate: '0.03' }, { min_usd: '10', rate: '0.05' },
    { min_usd: '19', rate: '-1' }, { min_usd: '-1', rate: '5' }, { min_usd: 'bad', rate: '5' },
    { min_usd: '25', rate: '0' },
  ]));
  assert.deepEqual(tiers.map(tier => tier.percent), ['3', '0']);
  assert.equal(estimateCredit('20', tiers).bonus, '0.60');
  assert.equal(estimateCredit('25', tiers).bonus, '0.00');
});

test('invalid JSON or incompatible field types suppress tiers as in Go without blocking top-ups', () => {
  for (const raw of [null, '', 'invalid', '{}', 'null', '[]', '[null]', '[{"min_usd":"0","rate":"0.1"},{"min_usd":1,"rate":"0.2"}]']) {
    assert.deepEqual(readBonusTiers(raw), []);
    assert.equal(estimateCredit('10', readBonusTiers(raw)).total, '10.00');
  }
});

test('after creation, only the server bonus is used and no estimates enter the payment API payload', () => {
  assert.deepEqual(checkoutCredit('50', '1.23'), { amount: '50.00', bonus: '1.23', total: '51.23' });
  assert.equal(checkoutCredit('50', undefined).bonus, '0.00');
  assert.equal(checkoutCredit('50', 'malformed'), null);
  assert.deepEqual(topupPayload({ provider: 'ch-01', amount_usd: '50', bonus_usd: '2.5', total: '52.5' }),
    { provider: 'ch-01', amount_usd: '50' });
});
