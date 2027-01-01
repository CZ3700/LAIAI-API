import assert from 'node:assert/strict';
import test from 'node:test';
import { quote } from './quote.ts';

const tokens = {
  billing_type: 'tokens', billing_rule: 'standard', pricing_type: 'custom',
  prompt_rate: '0.1000', completion_rate: 0.5, pricing_tiers: '[]', extended_config: '{}',
};

test('home and catalogue keep two decimal places, micro-rates and localized separators', async () => {
  const { modelRateNumber } = await import('../../utils/modelRateNumber.ts');
  const price = modelRateNumber('zh-CN');
  assert.equal(price(14.5), '14.50');
  assert.equal(price(29), '29.00');
  assert.equal(price(0.00000008), '0.00000008');
  assert.equal(price(0.4 * 0.8), '0.32');
  assert.equal(price(12345.12345678), '12,345.12345678');
  assert.equal(modelRateNumber('pt-BR')(7.25 * 4), '29,00');
  for (const lang of ['zh-CN', 'en', 'pt-BR', 'es', 'vi', 'ko', 'th', 'ja', 'zh-TW']) {
    const input = 0.4 * 0.8;
    assert.equal(quote({ billing: { ...tokens, prompt_rate: input } }, lang).input, modelRateNumber(lang)(input));
  }
});

test('Base rates use the selected variant and exclude discounts and group multipliers', () => {
  const variant = {
    billing: tokens, global_discount_enabled: 1, global_discount: 0.8,
    site_discount_enabled: 1, site_discount: 0.9, groups: ['vip'],
  };
  assert.deepEqual(quote(variant), { unit: 'tokens', input: '0.10', output: '0.50' });
  assert.equal(quote({ ...variant, variants: [variant, variant] }), null);
  assert.equal(quote({ ...variant, variant_count: 2 }), null);
});

test('a standard rule saved by the editor with disabled optional pricing is still quotable', () => {
  const defaults = {
    web_search_rate: 0, enable_time_multipliers: false,
    invert_time_multipliers: false, time_multipliers: [],
  };
  const price = extended_config => quote({ billing: {
    ...tokens, prompt_rate: '2', completion_rate: '4', extended_config,
  }});
  for (const config of [defaults, JSON.stringify(defaults)]) {
    assert.deepEqual(price(config), { unit: 'tokens', input: '2.00', output: '4.00' });
  }
  for (const patch of [
    { web_search_rate: 1 }, { enable_time_multipliers: true }, { invert_time_multipliers: true },
    { time_multipliers: [{}] }, { time_multipliers: null }, { unknown: 0 },
  ]) assert.equal(price(JSON.stringify({ ...defaults, ...patch })), null);
  for (const bad of ['null', '[]', '{"web_search_rate":"bad"}', null, [], true]) assert.equal(price(bad), null);
});

test('An embedding billed for input only does not advertise free output', () => {
  const billing = { ...tokens, prompt_rate: 0.13, completion_rate: '0' };
  assert.deepEqual(quote({ billing }), { unit: 'tokens', input: '0.13', output: null });
});

test('Standard requests, returned images and seconds use distinct units and preserve small prices', () => {
  for (const billing_rule of ['standard', 'fixed']) {
    const billing = { billing_type: 'requests', billing_rule, fixed_rate: '0.000007' };
    assert.deepEqual(quote({ billing }), { unit: 'request', price: '0.000007' });
  }
  const image = { billing_type: 'requests', billing_rule: 'per_image', fixed_rate: 0.042 };
  assert.deepEqual(quote({ billing: image }), { unit: 'image', price: '0.042' });
  for (const billing_rule of ['standard', 'fixed', 'per_second']) {
    const billing = { billing_type: 'duration', billing_rule, duration_rate: 0.4 };
    assert.deepEqual(quote({ billing }), { unit: 'second', price: '0.40' });
  }
});

test('Tiered, extended and nonstandard rules require the billing detail', () => {
  for (const config of [
    { pricing_tiers: '[{"rate":1}]' }, { pricing_tiers: [{ rate: 1 }] },
    { extended_config: '{"duration_unit":"minute"}' }, { extended_config: { price_table: {} } },
    { pricing_tiers: 'broken' }, { extended_config: '[bad]' }, { billing_rule: 'seedance2.0' },
    { billing_type: 'requests', billing_rule: 'characters', fixed_rate: 2.8 },
    { billing_type: 'duration', billing_rule: 'volc_audio_gen', duration_rate: 6 },
  ]) assert.equal(quote({ billing: { ...tokens, ...config } }), null);
});

test('Missing, invalid and zero-only rates are never advertised as free', () => {
  assert.equal(quote({}), null);
  assert.equal(quote({ billing: null }), null);
  assert.equal(quote({ billing: tokens, billing_invalid: true }), null);
  assert.equal(quote({ billing: { ...tokens, prompt_rate: 0, completion_rate: 0 } }), null);
  for (const prompt_rate of [null, undefined, '', 'NaN', '0xA', true, -1, Infinity]) {
    assert.equal(quote({ billing: { ...tokens, prompt_rate } }), null);
  }
});

test('Localized quotes retain sub-cent precision', () => {
  const billing = { ...tokens, completion_rate: 0.0000125 };
  assert.deepEqual(quote({ billing }, 'pt'), { unit: 'tokens', input: '0,10', output: '0,0000125' });
});

test('public rates are in site currency even when the wallet uses a separate conversion', async () => {
  const { currencyFormatter } = await import('../Console/displayCurrency.ts');
  const cny = currencyFormatter('CNY', '7.25');
  const model = { billing: tokens };
  assert.deepEqual(quote(model, 'zh', cny.convert), { unit: 'tokens', input: '0.10', output: '0.50' });
  assert.equal(quote({ billing: { billing_type: 'requests', billing_rule: 'per_image', fixed_rate: '0.00000001' } }, 'en', cny.convert).price, '0.00000001');
  assert.equal(quote({ billing: { billing_type: 'requests', billing_rule: 'per_image', fixed_rate: '0.13' } }, 'zh').price, '0.13');
});
