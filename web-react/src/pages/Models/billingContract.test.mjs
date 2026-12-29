import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import {
  BILLING_ZONE, billingClock, billingCopy, billingPayload, billingReceipt, billingRuleError,
  billingRuleKey, billingUnit, decodeConfig, decodeTiers, isValidRate, safeMultiplier,
} from './billingContract.ts';

const record = {
  id: 37, pid: '60180', name: '旧规则', billing_type: 'tokens', billing_rule: 'standard',
  is_active: 0, provider_id: 6, type_id: null, is_system: 1, sort_order: 5,
  pricing_type: 'official', pricing_tiers: '[]', extended_config: '{"vendor_flag":true}',
  prompt_rate: '1.12345678', completion_rate: '0', cached_rate: '0',
};

test('create, edit and preset restore use nested Go rule, never the receipt as field values', () => {
  assert.equal(billingReceipt({ id: 37, pid: '60180', rule: record }), record);
  assert.equal(billingReceipt({ updated: 37, id: 37, rule: record }, 37), record);
  assert.equal(billingReceipt({ message: 'ok', rule: record }, 37), record);
  for (const response of [{}, null, { id: 37 }, { rule: { id: 37 } }, { rule: record, updated: 10 }]) {
    assert.equal(billingReceipt(response, 37), null);
  }
  assert.equal(billingReceipt({ rule: record }, 201), null);
});

test('copy sends only writable fields, preserves inactive status, full config and exact decimal text', () => {
  const copy = billingCopy(record, '  Exact copy  ');
  assert.equal(copy.name, 'Exact copy');
  assert.equal(copy.is_active, 0);
  assert.equal(copy.prompt_rate, '1.12345678');
  assert.equal(copy.pricing_tiers, '[]');
  assert.equal(copy.extended_config, record.extended_config);
  assert.equal(copy.provider_id, 6);
  assert.equal(copy.type_id, null);
  for (const key of ['pid', 'id', 'updated_at', 'is_system']) assert.equal(key in copy, false);
  assert.throws(() => billingCopy({ ...record, extended_config: '{broken' }, 'Broken'));
  assert.throws(() => billingCopy({ ...record, pricing_tiers: '{}' }, 'Broken'));
  assert.throws(() => billingCopy(record, '   '));
});

test('a rename or cleared classification does not rewrite amounts, activation or unknown configuration', () => {
  const draft = { ...record, name: ' Renamed ', is_active: false, provider_id: undefined,
    prompt_rate: 0, extended_config: {}, pricing_tiers: [], ephemeral: 2 };
  assert.deepEqual(billingPayload(draft, record, new Set(['name', 'provider_id'])), {
    name: 'Renamed', provider_id: null,
  });
  assert.deepEqual(billingPayload({ ...draft, is_active: true }, record, new Set(['is_active'])), { is_active: 1 });
  assert.deepEqual(billingPayload({ ...draft, prompt_rate: '0' }, record, new Set(['prompt_rate'])), { prompt_rate: '0' });
  const created = billingPayload({ ...draft, name: 'new', is_active: false, sort_order: null });
  assert.equal(created.sort_order, 0);
  assert.equal(created.is_active, 0);
  assert.equal('pid' in created || 'id' in created || 'ephemeral' in created, false);
});

test('editing a field merges original config and explicit removals, changing strategy drops incompatible pricing', () => {
  const original = { ...record, extended_config: '{"vendor_flag":true,"supported_models":["x"],"web_search_rate":4}' };
  const next = { ...record, extended_config: { web_search_rate: 0 }, pricing_tiers: [] };
  const patch = billingPayload(next, original, new Set(['extended_config', 'supported_models']));
  assert.deepEqual(patch.extended_config, { vendor_flag: true, web_search_rate: 0 });
  const reset = billingPayload({ ...next, billing_type: 'requests', billing_rule: 'fixed', fixed_rate: 1 }, original, new Set(['billing_rule']));
  assert.equal(reset.extended_config.vendor_flag, undefined);
  assert.equal(reset.prompt_rate, 0);
  assert.equal(reset.fixed_rate, 1);
  assert.equal(reset.is_active, 0);
  assert.deepEqual(reset.pricing_tiers, []);
});

test('rate validation accepts zero and the full NUMERIC(20,8) precision, rejects blanks and invalid values', () => {
  for (const value of [0, 0.00000001, '0.12345678', '999999999999.99999999']) assert.equal(isValidRate(value), true);
  for (const value of ['', ' ', undefined, null, -1, '12x', '1.123456789', '1000000000000', NaN, Infinity]) {
    assert.equal(isValidRate(value), false, String(value));
  }
  assert.equal(billingRuleError({ ...record, prompt_rate: null }), 'invalidRate');
  assert.equal(billingRuleError({ ...record, name: '  ' }), 'nameRequired');
  assert.equal(billingRuleError({ ...record, billing_rule: 'fixed' }), 'unsupported');
  assert.equal(billingRuleError(record), null);
});

test('tiers must be complete and nonnegative and at least one enabled price must exist', () => {
  const tiered = { ...record, billing_rule: 'tiered', pricing_tiers: [] };
  assert.equal(billingRuleError(tiered), 'tiersRequired');
  const tier = { max_prompt_tokens: 0, prompt_rate: '0', completion_rate: '1.2' };
  assert.equal(billingRuleError({ ...tiered, pricing_tiers: [tier] }), null);
  assert.equal(billingRuleError({ ...tiered, pricing_tiers: [{ ...tier, completion_rate: -1 }] }), 'invalidRate');
  const img = { ...record, billing_type: 'requests', billing_rule: 'image_resolution' };
  assert.equal(billingRuleError({ ...img, pricing_tiers: [{ resolution: '1k', rate: 1, enabled: false }] }), 'tiersRequired');
  assert.equal(billingRuleError({ ...img, pricing_tiers: [{ resolution: ' ', rate: 1 }] }), 'invalidTier');
  assert.equal(billingRuleError({ ...img, pricing_tiers: [{ resolution: '1k', rate: 1 }, { resolution: '1K ', rate: 2 }] }), 'duplicateTier');
  assert.equal(billingRuleError({ ...record, billing_rule: 'seedance2.0', extended_config: {} }), 'tiersRequired');
  assert.equal(billingRuleError({ ...record, billing_rule: 'gpt_billing', extended_config: { gpt_config: {} } }), 'tiersRequired');
});

test('pricing clock is UTC+8, handles wall times and zero multipliers without falling back to one', () => {
  assert.equal(BILLING_ZONE, 'Asia/Shanghai');
  assert.deepEqual(billingClock('00:00'), [0, 0]);
  assert.deepEqual(billingClock('23:59'), [23, 59]);
  for (const input of ['24:00', '12:60', '', null]) assert.equal(billingClock(input), null);
  assert.equal(safeMultiplier(0), 0);
  assert.equal(safeMultiplier('0'), 0);
  assert.equal(safeMultiplier(null), 1);
  assert.equal(safeMultiplier(-1), 1);
  assert.deepEqual(decodeConfig(''), {});
  assert.deepEqual(decodeTiers(''), []);
});

test('rate labels match Go calculations and aliases', () => {
  assert.equal(billingRuleKey('requests', 'standard'), 'fixed');
  assert.equal(billingRuleKey('duration', 'fixed'), 'standard');
  assert.equal(billingUnit('tokens', 'claude'), 'millionTokens');
  assert.equal(billingUnit('requests', 'characters'), 'tenThousandChars');
  assert.equal(billingUnit('requests', 'image_size_pixel'), 'perImage');
  assert.equal(billingUnit('duration', 'volc_audio_gen', 'minute'), 'perMinute');
  assert.equal(billingUnit('duration', 'volc_audio_gen'), 'perSecond');
  assert.equal(billingUnit('duration', 'fixed'), 'perSecond');
});

test('editor uses real receipts, validates save and keeps searchable nullable classification fields', () => {
  const src = readFileSync(new URL('./BillingRules.tsx', import.meta.url), 'utf8');
  assert.match(src, /billingReceipt\(/);
  assert.match(src, /billingPayload\(/);
  assert.match(src, /billingRuleError\(/);
  assert.match(src, /showSearch/);
  assert.match(src, /allowClear/);
  assert.doesNotMatch(src, /is_active: 1,|hydrateBillingEditor\(resp\)|dayjs\(i\.(?:start|end), 'HH:mm'\)/);
});

test('All administrative labels exist in all nine supported locales without fallback Chinese', async () => {
  const { billingLabels } = await import('./billingI18n.ts');
  const en = billingLabels('en');
  for (const lang of ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi']) {
    const labels = billingLabels(lang);
    assert.deepEqual(Object.keys(labels), Object.keys(en));
    for (const [key, text] of Object.entries(labels)) {
      assert.ok(text?.length, lang + ' ' + key);
      if (!['zh', 'zh-TW', 'ja'].includes(lang)) assert.doesNotMatch(text, /[一-鿿]/);
    }
    assert.ok(labels.unconfirmed && labels.invalidTier && labels.scheduleScope);
  }
  assert.equal(billingLabels('zhTW').nameRequired, billingLabels('zh-TW').nameRequired);
  assert.equal(billingLabels('pt-BR').nameRequired, billingLabels('pt').nameRequired);
});

test('Kimi and Claude cache fallback prices follow pricing/tokens.go, including 1h custom rates', async () => {
  const { cachePrices } = await import('./billingContract.ts');
  const base = { prompt_rate: 2, cached_rate: 0, billing_rule: 'kimi_chat' };
  assert.deepEqual(cachePrices(base, { cache_write_rate: 3, cache_write_1h_rate: 0 }), { readRate: 0.2, write5m: 3, write1h: 6 });
  assert.equal(cachePrices({ ...base, prompt_rate: 0.12345678 }, {}).readRate, 0.012346);
  assert.deepEqual(cachePrices({ ...base, billing_rule: 'claude', claude_cache_creation_rate: 6 }, {}), { readRate: 0, write5m: 6, write1h: 9 });
  assert.equal(cachePrices({ ...base, billing_rule: 'claude' }, { claude_cache_creation_1h_rate: 8 }).write1h, 0);
  assert.equal(cachePrices({ ...base, billing_rule: 'claude', claude_cache_creation_rate: 6 }, { claude_cache_creation_1h_rate: 8 }).write1h, 8);
});

test('Editing one time setting or web rate leaves untouched fields as stored', () => {
  const source = { ...record, extended_config: JSON.stringify({ vendor: 2, time_input_tz: 'admin_display',
    enable_time_multipliers: true, invert_remainder_multiplier: 0, time_multipliers: [{ start: '11:15', end: '14:30' }] }) };
  const draft = { ...record, extended_config: { enable_time_multipliers: false, time_multipliers: [], web_search_rate: 0 } };
  assert.deepEqual(billingPayload(draft, source, new Set(['web_search_rate'])).extended_config,
    { ...JSON.parse(source.extended_config), web_search_rate: 0 });
  assert.deepEqual(billingPayload(draft, source, new Set(['time_multipliers'])).extended_config,
    { vendor: 2, enable_time_multipliers: false, time_multipliers: [] });
});

test('Blank tier names, repeated resolutions, invalid enabled rates and blank cells never turn into free rows', async () => {
  const { billingDraftError } = await import('./billingContract.ts');
  const sd = { enabled: true, resolution: '720p', with_video: 1, without_video: 1 };
  assert.equal(billingDraftError({ billing_rule: 'seedance2.0', sd2_resolutions: [sd, { ...sd, resolution: '720P ' }] }), 'duplicateTier');
  assert.equal(billingDraftError({ billing_rule: 'seedance2.0', sd2_resolutions: [{ ...sd, resolution: '' }] }), 'invalidTier');
  assert.equal(billingDraftError({ billing_rule: 'seedance2.0', sd2_resolutions: [{ ...sd, with_video: null }] }), 'invalidRate');
  assert.equal(billingDraftError({ billing_rule: 'gpt_billing', gpt_input_text_enabled: true, gpt_input_text_rate: null }), 'invalidRate');
  assert.equal(billingDraftError({ billing_rule: 'gpt_billing', gpt_input_text_enabled: true, gpt_input_text_rate: 0 }), null);
});

test('Go bundled presets round-trip through copy validation without writing to a site', () => {
  const presets = JSON.parse(readFileSync(new URL('../../../../core/internal/server/v1compat/preset_billing_rules.json', import.meta.url), 'utf8'));
  assert.ok(presets.length);
  for (const preset of presets) {
    const copy = billingCopy(preset, preset.name);
    assert.equal(billingRuleError(copy), null, preset.billing_rule);
    assert.deepEqual(decodeConfig(copy.extended_config), decodeConfig(preset.extended_config));
    assert.deepEqual(decodeTiers(copy.pricing_tiers), decodeTiers(preset.pricing_tiers));
  }
});

test('Small non-zero multipliers stay visible in the preview', async () => {
  const { formatBillingMultiplier } = await import('./billingContract.ts');
  assert.equal(formatBillingMultiplier(0), '0.00');
  assert.equal(formatBillingMultiplier(1), '1.00');
  assert.equal(formatBillingMultiplier(0.00000001), '0.00000001');
  assert.equal(formatBillingMultiplier(0.6075), '0.6075');
});

test('Disabled prices stay stored, use case-insensitive matching and do not count toward usable entries', async () => {
  const { enabledPrices } = await import('./billingContract.ts');
  const config = { price_table: { 'text|720p': '0', 'ref|720p': 3 }, price_table_disabled: ['REF|720P'] };
  assert.deepEqual(enabledPrices(config, 'vidu_video'), [0]);
  assert.equal(config.price_table['ref|720p'], 3);
  const kling = { price_table: { 'std|off|yes': 2, 'pro|on|no': 4 }, enable_mode: false, enable_video_ref: false };
  assert.deepEqual(enabledPrices(kling, 'kling_video'), []);
  assert.equal(billingRuleError({ ...record, billing_type: 'duration', billing_rule: 'kling_video', extended_config: kling }), 'tiersRequired');
  assert.equal(billingRuleError({ ...record, billing_type: 'duration', billing_rule: 'vidu_video', extended_config: { price_table: { text: Number.NaN } } }), 'invalidRate');
});

test('Unsupported Kling reference multipliers are absent, zero prompt multipliers remain valid', () => {
  const src = readFileSync(new URL('./BillingRules.tsx', import.meta.url), 'utf8');
  const display = readFileSync(new URL('./RateDisplay.tsx', import.meta.url), 'utf8');
  assert.equal(/kling_video_ref_(yes|no)|video_ref_multipliers/.test(src + display), false);
  assert.equal(/prompt_extend_multiplier \|\| 1/.test(src), false);
  assert.equal(billingRuleError({ ...record, billing_type: 'duration', billing_rule: 'kling_video', extended_config: { mode_multipliers: { pro: -1 } } }), 'invalidMultiplier');
});

test('Standard tokens with legacy Claude fields remain unchanged during metadata edits', () => {
  const old = { ...record, claude_cache_creation_rate: '2' };
  const payload = billingPayload({ ...old, name: 'New', billing_rule: 'claude' }, old, new Set(['name']));
  assert.deepEqual(payload, { name: 'New' });
});

test('Displayed USD keeps the original decimal without scientific notation or conversion unless selected', async () => {
  const { billingAmount } = await import('./billingContract.ts');
  assert.equal(billingAmount(0.00000001), '$0.00000001');
  assert.equal(billingAmount('999999999999.99999999'), '$999999999999.99999999');
  assert.equal(billingAmount('0'), '$0');
  assert.equal(billingAmount(null), '-');
  assert.equal(billingAmount('2', { symbol: '¥', exchange_rate: 7.14 }), '¥14.28');
  assert.equal(billingAmount('2', { symbol: '¥', exchange_rate: 0 }), '$2');
});

test('Show web search fees only for strategies using applyWebSearch, and reject ineffective Claude 1h rates', async () => {
  const { supportsWebSearch, billingDraftError } = await import('./billingContract.ts');
  assert.equal(supportsWebSearch('tokens', 'claude'), true);
  assert.equal(supportsWebSearch('tokens', 'seedance2.0'), true);
  assert.equal(supportsWebSearch('tokens', 'gpt_billing'), false);
  assert.equal(supportsWebSearch('tokens', 'glm_5_3'), false);
  assert.equal(supportsWebSearch('requests', 'standard'), false);
  assert.equal(billingDraftError({ billing_rule: 'claude', claude_cache_creation_1h_rate: 2, claude_cache_creation_rate: 0 }), 'cacheFive');
  assert.equal(billingDraftError({ billing_rule: 'claude', claude_cache_creation_1h_rate: 2, claude_cache_creation_rate: '1' }), null);
});

test('Image quality tables do not require the hidden single-price field', () => {
  const img = { ...record, billing_type: 'requests', billing_rule: 'image_size_pixel' };
  const row = { size: '1024x1024', quality_pricing: true, rate_low: 0, rate_medium: 1, rate_high: 2 };
  assert.equal(billingRuleError({ ...img, pricing_tiers: [row] }), null);
  assert.equal(billingRuleError({ ...img, pricing_tiers: [{ ...row, rate_medium: null }] }), 'invalidRate');
});

test('Switching strategies isolates rate fields, retains each tier draft and restores explicit zero allowances', async () => {
  const { switchBillingDraft } = await import('./billingContract.ts');
  const drafts = new Map();
  const old = { prompt_rate: 7, duration_rate: '0.251', free_image_count: 0, pricing_tiers: [{resolution: '1k',rate: 1}], name: 'A' };
  const next = switchBillingDraft(drafts, old, 'duration:minimax_h3', 'tokens:standard', 5);
  assert.equal(next.prompt_rate, 0);
  assert.deepEqual(next.pricing_tiers, []);
  assert.equal('name' in next, false);
  const restored = switchBillingDraft(drafts, { prompt_rate: 23 }, 'tokens:standard', 'duration:minimax_h3', 5);
  assert.equal(restored.free_image_count, 0);
  assert.equal(restored.duration_rate, '0.251');
  assert.equal(restored.prompt_rate, 7);
  assert.deepEqual(restored.pricing_tiers, old.pricing_tiers);
});

test('Legacy hour strings accepted by Go are hydrated without dropping slots', () => {
  assert.deepEqual(billingClock(' 9:05 '), [9, 5]);
});

test('Switching back never submits the temporary strategy’s changed fields', async () => {
  const { switchBillingChanges } = await import('./billingContract.ts');
  const changes = new Map();
  const standard = new Set(['name', 'prompt_rate', 'time_multipliers']);
  const video = switchBillingChanges(changes, standard, 'tokens:standard', 'duration:kling_video');
  assert.deepEqual([...video].sort(), ['name', 'time_multipliers']);
  video.add('duration_rate');
  video.add('price_table');
  video.add('is_active');
  const restored = switchBillingChanges(changes, video, 'duration:kling_video', 'tokens:standard');
  assert.deepEqual([...restored].sort(), ['is_active', 'name', 'prompt_rate', 'time_multipliers']);
});

test('A cleared web search price is not treated as a free rate', async () => {
  const { billingDraftError } = await import('./billingContract.ts');
  const draft = { billing_rule: 'standard', billing_type: 'tokens' };
  assert.equal(billingDraftError({ ...draft, extended_config: { web_search_rate: null } }), 'invalidRate');
  assert.equal(billingDraftError({ ...draft, extended_config: { web_search_rate: 0 } }), null);
});
