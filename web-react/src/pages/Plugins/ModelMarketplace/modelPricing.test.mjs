import test from 'node:test';
import assert from 'node:assert/strict';
import {
  billingSchedule, billingTimeZone, durationUnitKey, falReferenceRates, getEffectiveMarketplaceDiscount, kling4Rates,
  klingMultipliers, modelGroupRatio, requestUnitKey, tableRates, usesPricingTiers, videoSecondPrices,
} from './modelPricing.ts';

test('Relay and task billing periods use UTC+8 even on a site showing another time zone', () => {
  assert.equal(billingTimeZone(true, 'Europe/London'), 'Asia/Shanghai');
  assert.equal(billingTimeZone(false, 'Europe/London'), 'Europe/London');
  assert.equal(billingTimeZone(false, undefined), 'Asia/Shanghai');
});

test('The published schedule covers every minute once and keeps actual billing windows across midnight', () => {
  const time_multipliers = [{ start: '23:00', end: '01:00', multiplier: 0, days: [7] }];
  assert.deepEqual(billingSchedule({ time_multipliers }), []);
  assert.deepEqual(billingSchedule({ enable_time_multipliers: true, discount_schedule: 'promo' }), []);
  const rows = billingSchedule({ enable_time_multipliers: true, time_multipliers });
  for (let day = 1; day <= 7; day++) {
    const shown = rows.filter(row => row.days.includes(day));
    for (let minute = 0; minute < 1440; minute++) {
      const expected = day === 1 && minute < 60 || day === 7 && minute >= 1380 ? 0 : 1;
      const active = shown.filter(row => row.startMin <= minute && minute < row.endMin);
      assert.equal(active.length, 1);
      assert.equal(active[0].rate, expected);
    }
  }
});

test('An inverted window with a Monday all-day rate must not advertise Tuesday prices on other days', () => {
  const ext = {
    enable_time_multipliers: true, invert_time_multipliers: true,
    time_multipliers: [
      { start: '08:00', end: '10:00', multiplier: 2, days: [1, 2] },
      { all_day: true, multiplier: 0.9, days: [1] },
    ],
  };
  const rate = (day, hour, config = ext) => billingSchedule(config)
    .find(row => row.days.includes(day) && row.startMin <= hour * 60 && hour * 60 < row.endMin).rate;
  assert.equal(rate(1, 9), 2);
  assert.equal(rate(1, 11), 0.9);
  assert.equal(rate(2, 9), 1);
  assert.equal(rate(2, 11), 0.5);
  assert.equal(rate(3, 9), 1);
  assert.equal(rate(2, 11, { ...ext, invert_remainder_multiplier: '0.8' }), 0.8);
});

test('An explicit public group uses the selected variant’s combined ratio once', () => {
  const model = { groups: ['vip'], effective_group_ratios: { vip: 0.4 } };
  const vip = { name: 'vip', ratio_num: 0.8 };
  assert.equal(modelGroupRatio(model, vip), 0.4);
  assert.equal(modelGroupRatio({ groups: ['vip'] }, vip), 0.8);
  assert.equal(modelGroupRatio({ groups: ['vip'], effective_group_ratios: { vip: 0 } }, vip), 0.8);
  assert.equal(modelGroupRatio(model, { name: 'other', ratio_num: 0.5 }), 1);
  assert.equal(modelGroupRatio(model, undefined), 1);
});

test('fal reference pricing preserves explicit zeroes and the duration calculator defaults', () => {
  assert.deepEqual(falReferenceRates({}), { free: 4096, rate: 0.02 });
  assert.deepEqual(falReferenceRates({ free_ref_tokens: '2000', ref_token_rate_per_1k: '0.032' }),
    { free: 2000, rate: 0.032 });
  assert.deepEqual(falReferenceRates({ free_ref_tokens: 0, ref_token_rate_per_1k: '0' }), { free: 0, rate: 0 });
});

test('Use the billing engine factor without applying the legacy discount floor or promotion again', () => {
  const fields = { site_discount_enabled: 1, site_discount: 0.8, global_discount_enabled: 1, global_discount: 0.5 };
  assert.equal(getEffectiveMarketplaceDiscount({ ...fields, binding_discount: 0.72 }), 0.72);
  assert.equal(getEffectiveMarketplaceDiscount({ ...fields, binding_discount: 1 }), null);
  assert.equal(getEffectiveMarketplaceDiscount({ ...fields, binding_discount: 0 }), null);
  assert.equal(getEffectiveMarketplaceDiscount({ binding_discount: 1.25 }), 1.25);
  assert.equal(getEffectiveMarketplaceDiscount(fields), 0.8);
  assert.equal(getEffectiveMarketplaceDiscount({ global_discount_enabled: true, global_discount: 0.7 }), 0.7);
  assert.equal(getEffectiveMarketplaceDiscount({ site_discount_enabled: 1, site_discount: 0.8 }), null);
});

test('Campaign display values never become the price of a request, even on legacy snapshots', () => {
  const campaign = {
    global_discount_enabled: 1, global_discount: 0.25, site_discount_enabled: 1, site_discount: 0.2,
  };
  for (const fields of [
    { discount_schedule: '{"enabled":true,"slots":[{"global_discount":0.25}]}' },
    { discount_schedule: '{"limited":{"enabled":true,"discount":0.25}}' },
    { resolution_discounts: { '720p': 0.25, '1080p': 0.6 } },
  ]) {
    const model = { ...campaign, ...fields };
    assert.equal(getEffectiveMarketplaceDiscount(model), null);
    assert.equal(getEffectiveMarketplaceDiscount({ ...model, base_site_discount: 1, base_global_discount: 1 }), null);
    assert.equal(getEffectiveMarketplaceDiscount({ ...model, base_global_discount: 0.9, base_site_discount: 0.5 }), 0.45);
    assert.equal(getEffectiveMarketplaceDiscount({ ...model, binding_discount: 1 }), null);
    assert.equal(getEffectiveMarketplaceDiscount({ ...model, binding_discount: 0.72 }), 0.72);
  }
  assert.equal(getEffectiveMarketplaceDiscount({ global_discount_enabled: 1, global_discount: 0 }), null);
});

test('Kling 4 defaults to 720p and fills missing input rates from the duration calculator', () => {
  assert.deepEqual(kling4Rates({}), [{ resolution: '720p', withInput: 0.6, noInput: 1 }]);
  assert.deepEqual(kling4Rates({ resolution_rates: { '1080p': { no_input: '2.75' }, '720p': { with_input: 0.55 } } }), [
    { resolution: '1080p', withInput: 0.6, noInput: 2.75 },
    { resolution: '720p', withInput: 0.55, noInput: 1 },
  ]);
});

test('The billing rule alone determines the unit of a request', () => {
  for (const rule of ['fixed', 'standard']) assert.equal(requestUnitKey(rule), 'unit_per_request');
  for (const rule of ['per_image', 'image_resolution', 'image_resolution_io', 'image_size_pixel', 'vidu_image', 'volc_seedream_pro']) {
    assert.equal(requestUnitKey(rule), 'unit_per_image');
  }
  assert.equal(requestUnitKey('characters'), 'unit_per_10k_chars');
});

test('Saved tiers do not replace a fixed rate after switching billing rules', () => {
  for (const rule of ['standard', 'fixed', 'per_image', 'characters', 'kling4_video']) assert.equal(usesPricingTiers(rule), false);
  for (const rule of ['tiered', 'image_size_pixel', 'video_resolution', 'video_seconds_io']) assert.equal(usesPricingTiers(rule), true);
});

test('Only reference-aware video tiers can advertise reference rates', () => {
  const tier = { rate: '2', input_rate: 1, rate_no_ref: '1.5', rate_ref: 1.2, input_rate_ref: '0.15' };
  const base = [['video_input', 1], ['video_generation', 2]];
  assert.deepEqual(videoSecondPrices(tier, 'video_seconds_io', {}), base);
  assert.deepEqual(videoSecondPrices(tier, 'video_seconds_ref', { enable_video_ref: false }), base);
  assert.deepEqual(videoSecondPrices(tier, 'video_seconds_ref', {}), [
    ['no_ref_generation', 1.5], ['with_ref_input', 0.15], ['with_ref_generation', 1.2],
  ]);
});

test('Only the minute setting on the duration audio rule converts seconds to minutes', () => {
  for (const unit of ['minute', ' MINUTE ']) assert.equal(durationUnitKey('volc_audio_gen', unit), 'unit_per_minute');
  for (const unit of [undefined, null, 'second']) assert.equal(durationUnitKey('volc_audio_gen', unit), 'unit_per_second');
  assert.equal(durationUnitKey('video_resolution', 'minute'), 'unit_per_second');
});

test('Price tables accept decimal strings and exclude disabled keys case insensitively', () => {
  const ext = { price_table: { text: '0.45', extra: 0.7, REF_VIDEO: 0.1, bad: false, missing: null, invalid: '', unspecified: {} },
    price_table_disabled: ['ref_video'] };
  assert.deepEqual(tableRates(ext, 'volc_audio_gen'), [['text', 0.45], ['extra', 0.7]]);
  assert.deepEqual(tableRates({}, 'vidu_image'), []);
  assert.deepEqual(tableRates(ext, 'fixed'), []);
  assert.deepEqual(tableRates(ext, 'kling4_video'), []);
});

test('Kling only displays enabled mode and sound multipliers actually used by pricing', () => {
  assert.deepEqual(klingMultipliers({}), []);
  assert.deepEqual(klingMultipliers({
    enable_mode: false, mode_multipliers: { std: 1.05, pro: 1.25 },
    sound_multipliers: { on: '1.12' }, video_ref_multipliers: { yes: 1.5 },
  }), [['standard_mode_multiplier', 1.05], ['sound_on_multiplier', 1.12]]);
  assert.deepEqual(klingMultipliers({ enable_sound: false, sound_multipliers: { on: 1.2 } }), []);
});

test('Kling excludes price table rows that its active feature switches cannot select', () => {
  const price_table = { 'std|off|no': 2, 'std|off|yes': 0.6, 'pro|off|no': 1.5, 'std|on|no': 1 };
  assert.deepEqual(tableRates({ price_table, enable_mode: false, enable_sound: false }, 'kling_video'), [['std|off|no', 2]]);
  assert.equal(tableRates({ price_table, enable_video_ref: true }, 'kling_video').length, 4);
});
