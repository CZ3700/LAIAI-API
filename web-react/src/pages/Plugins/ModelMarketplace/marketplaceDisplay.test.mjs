import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { catalogueSymbol, marketplaceAmount } from '../../../utils/catalogueCurrency.ts';
import { tokenCardPrices, tokenPricing, tokenDetailLabel } from './tokenPricing.ts';
import { billingSchedule, displaySchedule, getEffectiveMarketplaceDiscount, modelGroupRatio } from './modelPricing.ts';

test('catalogue values are already denominated in site currency, with only an explicit auxiliary rate', () => {
  const site = { currency_symbol: '¥', default_currency: 'CNY', cny_per_usd: 7.3 };
  const symbol = catalogueSymbol(site);
  assert.equal(symbol, '¥');
  assert.equal(catalogueSymbol({ currency_symbol: '$' }), '$');
  assert.equal(catalogueSymbol(), '¥');
  assert.equal(marketplaceAmount(19, symbol, 4), '¥19');
  assert.equal(marketplaceAmount(28 * .85, symbol, 4), '¥23.8');
  assert.equal(marketplaceAmount(.1617 * .6, symbol, 4), '¥0.097');
  assert.equal(marketplaceAmount(.1617 * .6, symbol, 6), '¥0.09702');
  assert.equal(marketplaceAmount(19 * .85, symbol, 6, { symbol: '€', exchange_rate: .2 }), '€3.23');
  assert.equal(marketplaceAmount(19, symbol, 6, { symbol: '$', exchange_rate: 0 }), '¥19');
  assert.notEqual(marketplaceAmount(.000001, symbol, 4), '¥0');
  assert.equal(marketplaceAmount(NaN, symbol, 4), '—');
});

test('Seedance compact price uses the lowest positive video option and detail retains ordered pairs', () => {
  const ext = { resolution_rates: {
    '1080p': { with_video: 46, without_video: 77 }, '480p': { with_video: '42', without_video: '70' },
    '4k': { without_video: 31, with_video: 19 }, '720p': { with_video: 42, without_video: 70 },
  } };
  const data = tokenPricing({ billing_type: 'tokens', billing_rule: 'seedance2.0' }, ext, []);
  const model = { binding_discount: .85, groups: ['a'], effective_group_ratios: { a: .95 } };
  const rows = tokenCardPrices(data);
  assert.deepEqual(rows, [{ label: 'starts_at', price: 19 }]);
  const price = rows[0].price * getEffectiveMarketplaceDiscount(model);
  assert.equal(marketplaceAmount(price, '¥', 4), '¥16.15');
  assert.equal(marketplaceAmount(price * modelGroupRatio(model, { name: 'a', ratio_num: 1 }), '¥', 4), '¥15.3425');
  const details = data.sections[0].rows;
  assert.deepEqual(details.map(row=>[row.resolution, tokenDetailLabel(row, false), row.price]),
    Object.entries(ext.resolution_rates).flatMap(([res, pair]) =>
      [[res, 'with_video_short', +pair.with_video], [res, 'without_video_short', +pair.without_video]]));
  const partial = tokenPricing({ billing_rule: 'seedance2.0' }, {
    resolution_rates: { a: { with_video: 0, without_video: 8 }, b: { with_video: 12 } },
  }, []);
  assert.deepEqual(tokenCardPrices(partial), [{label:'starts_at',price:8}]);
  assert.equal(partial.sections[0].rows[0].price, 0);
  assert.equal(partial.sections[0].rows.length, 3);
});

test('tier cards show first-tier input and output, leaving cache prices and later tiers in details', () => {
  const data = tokenPricing({ billing_type: 'tokens', billing_rule: 'tiered' }, {}, [
    { max_prompt_tokens: 32, prompt_rate: .2, completion_rate: .8, cached_rate: .04 },
    { max_prompt_tokens: 2000, prompt_rate: 1.2, completion_rate: 4.8, cached_rate: .24 },
  ]);
  assert.deepEqual(tokenCardPrices(data), [{ label: 'input', price: .2 }, { label: 'output', price: .8 }]);
  assert.equal(tokenDetailLabel(data.sections[0].rows[2], true), 'cache_read');
  assert.equal(data.sections[1].rows[2].price, .24);
  assert.equal(tokenCardPrices(tokenPricing({ billing_rule: 'tiered' }, {}, [
    { max_prompt_tokens: 1, prompt_rate: 0 }, { max_prompt_tokens: 2, prompt_rate: 2 },
  ]))[0].price, 2);
  const paid = tokenPricing({ billing_rule: 'tiered' }, {}, [
    { max_prompt_tokens: 10, prompt_rate: 0, completion_rate: 0 },
    { max_prompt_tokens: 100, prompt_rate: 2, completion_rate: 5 },
    { max_prompt_tokens: 0, prompt_rate: 6, completion_rate: 12 },
  ]);
  assert.deepEqual(tokenCardPrices(paid), [{ label: 'input', price: 2 }, { label: 'output', price: 5 }]);
  assert.equal(paid.sections[0].rows[0].price, 0);
});

test('pricing labels remain available in the nine public languages', () => {
  for (const lang of ['zh','zh-TW','en','es','pt','ja','ko','th','vi']) {
    const dict = JSON.parse(readFileSync(new URL('./locales/' + lang + '.json', import.meta.url)));
    for (const key of ['with_video_short','without_video_short','starts_at','free_images_then_extra',
      'pricing_count','pricing_plan','provider_col','billing_type_col','price_details_col','cache_read',
      'live_timezone_note_prefix','unplanned_period','offpeak_discount']) assert.ok(dict[key], lang + '/' + key);
  }
});

test('weekday windows and weekend rate precede the shared standard period without altering the schedule', () => {
  const config = { enable_time_multipliers: true, invert_time_multipliers: true, invert_remainder_multiplier: .5,
    time_multipliers: [
      { start:'09:00', end:'12:00', days:[1,2,3,4,5], multiplier:1 },
      { start:'14:00', end:'18:00', days:[1,2,3,4,5], multiplier:1 },
      { all_day:true, days:[6,7], multiplier:.5 },
    ] };
  const rows = displaySchedule(config);
  assert.deepEqual(rows.map(row=>[row.standard,row.rate,row.windows.length]), [
    [false,1,1],[false,1,1],[false,.5,1],[true,.5,3],
  ]);
  for (const item of [config, { ...config, time_multipliers:[{ start:'23:00', end:'01:00', days:[7], multiplier:.35 }] }]) {
    assert.deepEqual(displaySchedule(item).flatMap(row=>row.windows).sort((a,b)=>a.days[0]-b.days[0] || a.startMin-b.startMin),
      billingSchedule(item).sort((a,b)=>a.days[0]-b.days[0] || a.startMin-b.startMin));
  }
});
