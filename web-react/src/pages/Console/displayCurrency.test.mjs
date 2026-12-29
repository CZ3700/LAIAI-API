import assert from 'node:assert/strict';
import test from 'node:test';
import { currencyOffer, currencyFormatter, currencyScope, walletPlaces } from './displayCurrency.ts';
import { currencyCopy } from './currencyCopy.ts';

test('USD wallet figures preserve ledger precision without adding unnecessary trailing zeroes', () => {
  const usd = currencyFormatter('USD', null);
  for (const [raw, expected] of [
    ['1.20000000', '$1.20'], ['-0.00000008', '−$0.00000008'], [8e-8, '$0.00000008'],
    ['123456789123.00000112', '$123456789123.00000112'], ['0', '$0.00'], [null, '—'],
  ]) assert.equal(usd.format(raw, walletPlaces(raw)), expected);
});

test('all languages identify spendable credit and non-transfer entries', () => {
  const labels = new Set();
  for (const lang of ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi']) {
    const copy = currencyCopy(lang);
    for (const key of ['available', 'capture', 'grant', 'expire']) assert.ok(copy[key]?.trim());
    labels.add(copy.available);
  }
  assert.equal(labels.size, 9);
});
import { createCurrencyStore } from './currencyStore.ts';

const config = { currency_display_enabled: true, cny_per_usd: '7.3' };
const me = { user_id: 3, org_id: 4, currency_display_available: true, display_currency: 'CNY' };
const scope = { userId: '3', orgId: '4' };

test('a disabled component, missing session or incomplete account never requests preferences', () => {
  assert.equal(currencyScope(false, true, 3, 4), null);
  assert.equal(currencyScope(true, false, 3, 4), null);
  assert.equal(currencyScope(true, true, null, 4), null);
  assert.equal(currencyScope(true, true, 3, undefined), null);
  assert.deepEqual(currencyScope(true, true, 3, 4), scope);
});

test('currency selection requires both rollout flags, matching user/org and the authoritative decimal rate', () => {
  const active = currencyOffer(config, me, scope);
  assert.deepEqual(active, { currency: 'CNY', available: true, cnyPerUsd: '7.3' });
  for (const [site, account] of [[{}, me], [config, { ...me, currency_display_available: false }]]) {
    assert.deepEqual(currencyOffer(site, account, scope), { currency: 'USD', available: false, cnyPerUsd: null });
  }
  assert.throws(() => currencyOffer(config, { ...me, user_id: 1 }, scope));
  assert.throws(() => currencyOffer(config, { ...me, org_id: 8 }, scope));
  for (const rate of ['-1', '0', '0.001', '1.000000001', '100.01', '7,5', 7.3, null]) {
    assert.throws(() => currencyOffer({ ...config, cny_per_usd: rate }, me, scope));
  }
});

test('USD preserves the original decimal string, CNY converts the value before applying the symbol', () => {
  const dollars = currencyFormatter('USD', '7.3');
  assert.equal(dollars.convert('003.120000'), '003.120000');
  assert.equal(dollars.convert(1e-8), '1e-8');
  assert.equal(dollars.format('1.005', 2), '$1.01');
  const yuan = currencyFormatter('CNY', '7.3');
  assert.equal(yuan.symbol, '¥');
  assert.equal(yuan.convert('12.50'), '91.25');
  assert.equal(yuan.convert('123456789012345678.010000'), '901234559790123449.473');
  assert.equal(yuan.convert(-1e-7), '-0.00000073');
  assert.equal(yuan.format('-0.15', 2), '−¥1.10');
  assert.equal(yuan.format('20', 2, true), '+¥146.00');
  assert.equal(yuan.format('0.00000001', 6), '<¥0.000001');
  assert.equal(yuan.format(null), '—');
  assert.equal(yuan.convert('bad'), null);
  assert.equal(currencyFormatter('CNY', null).format('1.2'), '$1.20');
});

test('unavailable sessions and disabled rollout do not issue preference writes', async () => {
  let reads = 0;
  const store = createCurrencyStore({
    read: async () => { reads++; return { config: {}, me }; },
    update: () => assert.fail(),
  });
  await store.load(null);
  assert.equal(reads, 0);
  await store.load(scope);
  assert.equal(await store.save(scope, 'CNY'), false);
  assert.equal(reads, 1);
  assert.equal(store.snapshot().available, false);
});

test('subscriptions share the same request and change only after the exact PUT response', async () => {
  let reads = 0;
  const writes = [];
  const update = Promise.withResolvers();
  const store = createCurrencyStore({
    read: async () => { reads++; return { config, me }; },
    update: async data => { writes.push(data); return update.promise; },
  });
  const published = [];
  const unsubscribe = store.subscribe(() => published.push(store.snapshot().currency));
  await Promise.all([store.load(scope), store.load(scope), store.load(scope)]);
  await store.load(scope);
  assert.equal(reads, 1);
  assert.equal(store.snapshot().currency, 'CNY');
  const first = store.save(scope, 'USD');
  assert.equal(await store.save(scope, 'USD'), false);
  assert.deepEqual(writes, [{ display_currency: 'USD' }]);
  assert.equal(store.snapshot().currency, 'CNY');
  update.resolve({ currency_display_available: true, display_currency: 'USD' });
  assert.equal(await first, true);
  assert.equal(published.at(-1), 'USD');
  unsubscribe();
});

test('invalid saves keep the last confirmed preference, late results cannot cross organizations', async () => {
  const request = Promise.withResolvers();
  let attempt = 0;
  const store = createCurrencyStore({
    read: async () => ({ config, me }),
    update: async () => ++attempt === 1 ? {} : request.promise,
  });
  await store.load(scope);
  assert.equal(await store.save(scope, 'USD'), false);
  assert.equal(store.snapshot().currency, 'CNY');
  const pending = store.save(scope, 'USD');
  store.reset();
  request.resolve({ display_currency: 'USD', currency_display_available: true });
  assert.equal(await pending, false);
  assert.equal(store.snapshot().available, false);
  assert.equal(store.snapshot().cnyPerUsd, null);
});

test('a late organization read cannot replace the current USD fallback and transient failures can be retried', async () => {
  const stale = Promise.withResolvers();
  const team = { userId: '3', orgId: '7' };
  const account = { ...me, org_id: 7, display_currency: 'USD' };
  let reads = 0;
  let firstSignal;
  const store = createCurrencyStore({
    read: async signal => {
      reads++;
      if (reads === 1) { firstSignal = signal; return stale.promise; }
      if (reads === 2) throw new Error('interrupted');
      return { config, me: account };
    },
    update: () => assert.fail(),
  });
  const first = store.load(scope);
  await store.load(team);
  assert.ok(firstSignal.aborted);
  stale.resolve({ config, me });
  await first;
  assert.equal(store.snapshot().currency, 'USD');
  assert.equal(store.snapshot().failed, true);
  await store.load(team);
  assert.equal(store.snapshot().available, true);
  assert.equal(store.snapshot().failed, false);
  assert.equal(store.snapshot().currency, 'USD');
  assert.equal(reads, 3);
});

test('a rollout change reported on save disables the selector and clears the exchange rate', async () => {
  const store = createCurrencyStore({
    read: async () => ({ config, me }),
    update: async () => ({ display_currency: 'USD', currency_display_available: false }),
  });
  await store.load(scope);
  assert.equal(await store.save(scope, 'USD'), false);
  assert.equal(store.snapshot().available, false);
  assert.equal(store.snapshot().currency, 'USD');
  assert.equal(store.snapshot().cnyPerUsd, null);
});
