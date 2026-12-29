import assert from 'node:assert/strict';
import test from 'node:test';
import { orderStatus, readLedgerPage, readOrderPage, walletTime, topupPayload, paymentOptions, paymentAction, walletReturnPath, paymentAmount } from './walletRecords.ts';

const old = { id: 1, status: 1, order_no: 'first', provider: 'old', created_at: 1704067200 };
const paid = { id: 2, status: 'paid', order_no: 'second', provider: 'new', created_at: 1704153600 };
const pending = { ...paid, id: 3, status: 0, order_no: 'pending' };
const day = raw => new Date(walletTime(raw)).toISOString().slice(0, 10);

test('the wallet keeps server filters, count and a returned order outside this page separate', () => {
  const data = {data: [old], page: 11, page_size: 10, total: 101,
    providers: ['new', 'old'], statuses: [0, 1], focused: pending };
  const page = readOrderPage(data, { page: 11, status: 'paid', focus_order: 'pending' }, day);
  assert.deepEqual(page.rows, [old]);
  assert.deepEqual(page.providers, ['new', 'old']);
  assert.deepEqual(page.statuses, ['pending', 'paid']);
  assert.equal(page.focused.order_no, 'pending');
  assert.deepEqual(page.pagination, {current: 11, pageSize: 10, total: 101});
  assert.equal(readOrderPage(data, { page: 11, focus_order: 'other' }, day).focused, undefined);
  assert.throws(() => readOrderPage({ ...data, total: -1 }, {page:11}, day));
  assert.throws(() => readOrderPage({ ...data, page: 12 }, {page:11}, day));
  assert.throws(() => readOrderPage({ data: null }, {page:1}, day));
});

test('a legacy server still gets local filtering without dropping the payment return or implying complete history', () => {
  const source = [old, paid, pending];
  const page = readOrderPage({ data: source, total: source.length }, {
    page: 1, status: 'paid', provider: 'new', start_date: '2024-01-02', end_date: '2024-01-02', focus_order:'first',
  }, day);
  assert.deepEqual(page.rows, [paid]);
  assert.deepEqual(page.providers, ['old', 'new']);
  assert.deepEqual(page.statuses, ['paid', 'pending']);
  assert.equal(page.focused.order_no, 'first');
  assert.equal(page.pagination, undefined);
  assert.equal(page.limited, false);
  assert.equal(readOrderPage({data:Array(100).fill(old)}, {page:1}, day).limited,true);
});

test('ledger preserves server totals, kind, reason and decimal strings on later pages', () => {
  const items = [{ id: 44, kind: 'capture', reason: 'usage', delta: '-0.000003', balance_after: '1.010001' }];
  assert.deepEqual(readLedgerPage({ page: 3, page_size: 20, total: 41, items }), {
    rows: items, pagination: { current: 3, pageSize: 20, total: 41 },
  });
  assert.equal(readLedgerPage({ page: 1, page_size: 20, total: 0, items: [] }).pagination.total, 0);
});

test('older lists keep client pagination and invalid responses stay distinguishable from empty lists', () => {
  const rows = [{ entry_type: 'credit', description: 'deposit' }];
  assert.deepEqual(readLedgerPage({ entries: rows }), { rows });
  assert.deepEqual(readLedgerPage(rows), { rows });
  assert.throws(() => readLedgerPage({}));
});

test('order timestamps accept Unix seconds and preserve milliseconds and ISO', () => {
  for (const value of [1704067200, '1704067200', 1704067200000, '1704067200000']) {
    assert.equal(walletTime(value), 1704067200000);
  }
  assert.equal(walletTime('2024-01-01T00:00:00Z'), '2024-01-01T00:00:00Z');
});

test('order payment uses only the server amount and its native currency, independent of display preference', () => {
  assert.equal(paymentAmount({ amount_usd: '10', pay_amount: '74.80', pay_currency: 'CNY' }), 'CNY 74.80');
  assert.equal(paymentAmount({ amount_usd: '10', pay_amount: '10', pay_currency: 'USD' }), 'USD 10');
  assert.equal(paymentAmount({ amount_usd: '10', pay_currency: 'CNY' }), '—');
  assert.equal(paymentAmount({ amount_usd: '10', pay_amount: '74.80' }), '—');
});

test('top-up status values use server constants and retain unknown values', () => {
  assert.deepEqual([0, 1, 2, 4, 'paid', 3].map(orderStatus), ['pending', 'paid', 'failed', 'expired', 'paid', '3']);
});

test('payment creation sends the server decimal string even for the default amount', () => {
  assert.deepEqual(topupPayload({ provider: 'stripe', amount_usd: 10 }), { provider: 'stripe', amount_usd: '10' });
  assert.equal(topupPayload({ provider: 'epay', amount_usd: '9.50' }).amount_usd, '9.50');
});

test('payment channel identifiers are distinct from labels, empty and disabled lists stay unavailable', () => {
  const methods = [{ provider: 'ch-01', label: 'Channel A', currency: 'CNY' }];
  assert.deepEqual(paymentOptions({ methods }), [{ value: 'ch-01', label: 'Channel A · CNY' }]);
  assert.deepEqual(paymentOptions({ methods, pay_enabled: false }), []);
  assert.deepEqual(paymentOptions({ methods: [] }), []);
  assert.throws(() => paymentOptions({}));
});

test('a pending order needs a payment URL or wallet requirements and never implies a credit', () => {
  assert.deepEqual(paymentAction({ order_no: 'T01', pay_url: 'https://example.test/pay' }), {
    order: 'T01', url: 'https://example.test/pay',
  });
  const requirements = JSON.stringify({ x402Version: 1, accepts: [{}] });
  assert.deepEqual(paymentAction({ order_no: 'T02', pay_url: '', requirements }), { order: 'T02', requirements });
  assert.deepEqual(paymentAction({ order_no: 'T03' }), { order: 'T03' });
  assert.deepEqual(paymentAction({ order_no: 'T04', pay_url: 'invalid' }), { order: 'T04' });
  assert.throws(() => paymentAction({}));
});

test('payment returns keep the order context but never forward gateway credentials into the wallet', () => {
  assert.equal(walletReturnPath('?status=success&order_no=T01&token=opaque&PayerID=123'), '/wallet?order_no=T01&status=success');
  assert.equal(walletReturnPath('?status=cancel', 'T02'), '/wallet?order_no=T02&status=cancel');
  assert.equal(walletReturnPath('?out_trade_no=T03&sign=omitted&money=123'), '/wallet?order_no=T03');
  assert.equal(walletReturnPath('', 'T04'), '/wallet?order_no=T04');
  assert.equal(walletReturnPath('?unknown=data'), '/wallet');
});
