import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { formatChannelAmount, formatLedgerUsd } from './financeDisplay.ts';

test('channel amounts use the order currency, ledger amounts always use USD', () => {
  const order = { pay_amount: 7.2, pay_currency: 'cny', amount: 1 };
  assert.equal(formatChannelAmount(order), 'CNY 7.20');
  assert.equal(formatLedgerUsd(order.amount), 'USD 1.000000');
  assert.equal(formatChannelAmount({ pay_amount: 1.234567, pay_currency: 'USD' }), 'USD 1.234567');
  assert.equal(formatLedgerUsd(0.00000001), 'USD 0.00000001');
  assert.equal(formatLedgerUsd(-0.000001), 'USD -0.000001');
  assert.equal(formatChannelAmount({ pay_amount: 0, pay_currency: 'USD' }), 'USD 0.00');
  assert.equal(formatChannelAmount({ amount: 10 }), '—');
  assert.equal(formatChannelAmount({ pay_amount: 10, pay_currency: '' }), '—');
});

test('order history is read only until real reconciliation is available', () => {
  const src = readFileSync(new URL('./OrderDetails.tsx', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /query-remote|confirm-credit|mark-settled|第三方已支付|已成功确认入账|已支付\) 合计/);
  assert.match(src, /\/finance\/orders/);
});

test('reconciliation filter reports pending orders with a trade ID, not a payment confirmation', async () => {
  const { orderStatusOptions, ledgerFilterTypes } = await import('./financeDisplay.ts');
  const strings = JSON.parse(readFileSync(new URL('../Shared/locales/zh.json', import.meta.url), 'utf8'));
  const options = orderStatusOptions((key) => strings[key.split('.')[1]] ?? key);
  assert.equal(options.find((v) => v.value === 'third_party_paid')?.label, '待支付 · 有交易号');
  assert.deepEqual(ledgerFilterTypes(['admin_add', 'admin_deduct', 'admin_override', 'gift']), ['admin_add', 'admin_deduct', 'gift']);
  assert.deepEqual(ledgerFilterTypes(['admin_override']), ['admin_override']);
});

test('financial reports distinguish an empty list from an incomplete response', async () => {
  const { isFinanceReport } = await import('./financeDisplay.ts');
  assert.equal(isFinanceReport({ data: [], total: 0, total_amount: 0 }), true);
  assert.equal(isFinanceReport({ data: [{}], total: 1, total_amount: -2 }), true);
  for (const report of [{}, { data: [], total: 0 }, { data: [], total: -1, total_amount: 0 }, null]) {
    assert.equal(isFinanceReport(report), false);
  }
});

test('finance charts use reported counts and spending without synthetic series', () => {
  const src = readFileSync(new URL('./FinanceDataAnalysis.tsx', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /daily_gift_recharge|total_users|last_three_days|linear-gradient/);
  assert.match(src, /total_requests/);
  assert.match(src, /total_tokens/);
  assert.match(src, /AbortController/);
  assert.match(src, /financeDailyCalendar/);
  assert.match(src, /default_timezone/);
  assert.doesNotMatch(src, /timedisplayNow|admin_display_timezone/);
});

test('mobile date buttons span both filter columns in orders and ledger reports', () => {
  const css = readFileSync(new URL('./financeRecords.css', import.meta.url), 'utf8');
  assert.match(css, /\.finance-record-filters > \.log-range-trigger[^{}]*\{[^}]*grid-column:\s*1\s*\/\s*-1/);
  for (const page of ['OrderDetails', 'RechargeRecords']) {
    const src = readFileSync(new URL('./' + page + '.tsx', import.meta.url), 'utf8');
    assert.match(src, /className="finance-record-filters"/);
  }
});
