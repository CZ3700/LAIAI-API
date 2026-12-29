import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { extraImagePrice } from './modelPricing.ts';
import { tokenPricing } from './tokenPricing.ts';

function quote(rule, rates = {}, ext = {}, tiers = []) {
  return tokenPricing({ billing_type: 'tokens', billing_rule: rule, prompt_rate: 0, completion_rate: 0, ...rates }, ext, tiers);
}
const prices = result => Object.fromEntries(result.sections[0].rows.map(row => [row.label, row.price]));

test('A zero entry tier does not make the entire model free, including unordered legacy tiers', () => {
  const tiers = [
    { max_prompt_tokens: '0', prompt_rate: '2', completion_rate: 0 },
    { max_prompt_tokens: '1', prompt_rate: 0, completion_rate: 0 },
  ];
  for (const rule of ['tiered', 'doubao_chat']) {
    const result = quote(rule, {}, {}, tiers);
    assert.equal(result.free, false);
    assert.deepEqual(result.summary, [{ label: 'input', min: 0, max: 2 }]);
    assert.deepEqual(result.sections.map(section => section.limit.input), [1, 0]);
    assert.equal(result.sections[0].rows[0].price, 0);
    assert.equal(quote(rule, {}, {}, [tiers[1]]).free, true);
  }
  assert.equal(tiers[0].max_prompt_tokens, '0');
});

test('Every chargeable tier field can be the only cost, even fast audio or cache without fast text', () => {
  for (const [rule, fields] of [
    ['tiered', ['cached_rate', 'cache_write_rate', 'cache_write_1h_rate']],
    ['doubao_chat', ['cached_rate', 'audio_prompt_rate', 'audio_cached_rate', 'fast_prompt_rate',
      'fast_completion_rate', 'fast_cached_rate', 'fast_audio_prompt_rate', 'fast_audio_cached_rate']],
  ]) {
    for (const field of fields) {
      const result = quote(rule, {}, {}, [{ prompt_rate: 0, [field]: '0.8' }]);
      assert.equal(result.free, false, field);
      assert.ok(result.summary.some(row => row.max === 0.8), field);
      assert.ok(result.sections[0].rows.some(row => row.price === 0.8), field);
    }
  }
  assert.equal(quote('tiered', {}, {}, [{ prompt_rate: 0, fast_prompt_rate: 9 }]).free, true);
  assert.equal(quote('doubao_chat', {}, {}, [{ prompt_rate: 0, cache_write_rate: 9 }]).free, true);
});

test('Web search is charged once per 1,000 queries only for the token rules that apply it', () => {
  for (const rule of ['standard', 'tiered', 'doubao_chat', 'claude', 'kimi_chat', 'multimodal', 'seedance2.0']) {
    const result = quote(rule, {}, { web_search_rate: '5' }, [{ prompt_rate: 0 }, { prompt_rate: 0 }]);
    assert.equal(result.free, false, rule);
    assert.equal(result.searchRate, 5);
  }
  for (const rule of ['glm_5_3', 'gpt_billing']) {
    assert.equal(quote(rule, {}, { web_search_rate: '5' }).searchRate, 0);
  }
  for (const rate of [0, '0', '-1', '', false, null]) assert.equal(quote('standard', {}, { web_search_rate: rate }).searchRate, 0);
  assert.equal(quote('standard').free, true);
  assert.equal(tokenPricing({ billing_type: 'tokens', billing_rule: 'standard' }, {}, []).free, false);
});

test('Kimi uses the effective five-minute write rate, including zero override fallback and rounding', () => {
  for (const override of [undefined, 0, '0']) {
    const rates = prices(quote('kimi_chat', { prompt_rate: 1, cached_rate: 0 },
      { cache_write_rate: 3, cache_write_1h_rate: override }));
    assert.equal(rates.cache_read_short, 0.1);
    assert.equal(rates.cache_write_5m_short, 3);
    assert.equal(rates.cache_write_1h_short, 6);
  }
  const rates = prices(quote('kimi_chat', { prompt_rate: '0.12345678' }, { cache_write_rate: '0' }));
  assert.equal(rates.cache_read_short, 0.012346);
  assert.equal(rates.cache_write_1h_short, 0.246914);
});

test('Claude and historical standard rules require a positive creation rate for the one-hour charge', () => {
  for (const rule of ['claude', 'standard']) {
    const fields = { claude_cache_creation_rate: '4', claude_cache_read_rate: '0.25' };
    const rates = prices(quote(rule, fields));
    assert.equal(rates.cache_write_5m_short, 4);
    assert.equal(rates.cache_write_1h_short, 6);
    assert.equal(rates.cache_read_short, 0.25);
    assert.equal(prices(quote(rule, fields, { claude_cache_creation_1h_rate: '7' })).cache_write_1h_short, 7);
    assert.equal(quote(rule, {}, { claude_cache_creation_1h_rate: '7' }).free, true);
  }
});

test('Standard and tiered cache writes use their own rates and the one-hour TTL priority', () => {
  const standard = quote('standard', {}, { cache_write_rate: 3 });
  assert.equal(standard.free, false);
  assert.equal(prices(standard).cache_write_1h_short, 6);
  const ext = { cache_write_rate: 9, cache_write_1h_rate: 5 };
  assert.equal(prices(quote('tiered', {}, ext, [{ cache_write_rate: 2 }])).cache_write_1h_short, 5);
  assert.equal(prices(quote('tiered', {}, ext, [{ cache_write_1h_rate: 7 }])).cache_write_1h_short, 7);
});

test('Multimodal image rates inherit absent text rates and respect explicit zeroes', () => {
  const rates = prices(quote('multimodal', { prompt_rate: 2, completion_rate: 4 }, { image_prompt_rate: 0 }));
  assert.equal(rates.image_input, 0);
  assert.equal(rates.image_output, 4);
});

test('Partial Seedance overrides do not hide chargeable fallback branches on legacy rules', () => {
  const base = { prompt_rate: 2, completion_rate: 4 };
  for (const [rule, ext, branch, expected] of [
    ['seedance1.0', { online_rate: 0 }, 'offline', 1],
    ['seedance1.0', { online_rate: 0, offline_discount: 0.7 }, 'offline', 1.4],
    ['seedance1.0', { offline_rate: 0 }, 'online', 2],
    ['seedance1.5pro', { audio_rate: 0 }, 'without_audio', 2],
    ['seedance2.0', { resolution_rates: { '720p': { with_video: 0 } } }, 'without_input_video', 2],
  ]) {
    const result = quote(rule, base, ext);
    assert.equal(result.free, false, rule);
    assert.equal(result.sections[0].rows.find(row => row.when === branch && row.label === 'input')?.price, expected);
  }
  assert.equal(quote('seedance1.0', base, { online_rate: 0, offline_rate: 0 }).free, true);
  // Missing resolutions fall back to the highest price for the same video choice.
  const split = { '720p': { with_video: 0 }, '1080p': { without_video: 0 } };
  assert.equal(quote('seedance2.0', base, { resolution_rates: split }).free, true);
});

test('Only video and image strategies counting additional input images expose that fee', () => {
  for (const [type, rule, start] of [
    ['requests', 'volc_seedream_pro', 2], ['duration', 'minimax_h3', 6],
    ['duration', 'video_seconds_io', 6], ['duration', 'video_seconds_ref', 6],
  ]) {
    const billing = { billing_type: type, billing_rule: rule, prompt_rate: '0.25' };
    assert.deepEqual(extraImagePrice(billing, {}), { price: 0.25, start });
    assert.deepEqual(extraImagePrice(billing, { free_image_count: 0 }), { price: 0.25, start: 1 });
  }
  assert.equal(extraImagePrice({ billing_type: 'duration', billing_rule: 'standard', prompt_rate: 3 }, {}), null);
});

test('Every marketplace language can label the actual rates and search units', () => {
  for (const lang of ['zh', 'zh-TW', 'en', 'ja', 'ko', 'th', 'vi', 'pt', 'es']) {
    const read = file => JSON.parse(readFileSync(new URL(file + lang + '.json', import.meta.url)));
    const local = read('./locales/');
    const common = read('../../../locales/').rate_display;
    for (const key of ['web_search', 'per_1k_queries']) assert.ok(common[key], lang + '/' + key);
    for (const key of ['input', 'output', 'tier', 'billing_tiered', 'text_input', 'text_output', 'audio_input',
      'audio_cache', 'low_latency_audio_cache', 'low_latency_audio_prompt', 'low_latency_cache',
      'cache_read_short', 'cache_write_5m_short', 'cache_write_1h_short', 'extra_input_image_from_n',
      'with_input_video', 'without_input_video', 'online', 'offline', 'with_audio', 'without_audio',
      'kimi_chat_rates', 'claude_rates', 'unit_per_million_tokens', 'unlimited']) assert.ok(local[key], lang + '/' + key);
  }
});
