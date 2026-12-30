import test from 'node:test';
import assert from 'node:assert/strict';
import {
  applyModelChange, changedSettings, compileScheme, createSchemeDraft, isConfig, promptOptions, promptSelection, readScheme,
  advancedChanges, validQuota, refreshBindings,
} from './settings.ts';

const scheme = {
  id: 'video', name: 'Studio', type: 'video', is_system: true,
  params: [{ key: 'duration', type: 'number', min: 2, max: 6, label: 'Duration', default: 4 }],
  endpoint: '/v1/video/generations', poll_endpoint: '/v1/tasks/{id}', max_reference_images: 4,
  image_special_params: { size: { enabled: false } }, voice_library: { enabled: true, allowlist: ['sample'] },
};
const row = { mid: 'm', model: 'gpt-video', display_name: 'Video', scheme_id: 'video', enabled: true, is_default: false, sort_order: 1 };
const config = {
  models: [row], model_overrides: { 'gpt-video': { feature_keys: ['video'] }, hidden: { enabled: false } },
  schemes: [scheme], user_nav_modules: [], space_grants: [], error_mappings: [],
  prompt_optimize: { enabled: true, model_id: '', system_prompt: 'Keep' }, default_quota_mb: 100,
};

test('renaming a scheme preserves advanced fields and the PUT identity', () => {
  const draft = createSchemeDraft(scheme);
  assert.deepEqual(compileScheme({ ...draft, name: ' New ' }, [scheme], scheme), {
    scheme: { ...scheme, name: 'New' },
  });
  assert.equal(compileScheme(draft, [scheme]).error, 'duplicateId');
  assert.equal(compileScheme({ ...draft, id: 'override' }, [scheme], scheme).error, 'invalidId');
  assert.equal(compileScheme({ ...draft, params: '{' }, [], scheme).error, 'invalidParams');
  assert.equal(compileScheme({ ...draft, params: '[{}]' }, [], scheme).error, 'invalidParams');
  assert.equal(compileScheme({ ...draft, params: JSON.stringify([...scheme.params, ...scheme.params]) }, [], scheme).error, 'invalidParams');
  assert.equal(compileScheme({ ...draft, endpoint: '/v1/chat/completions' }, [], scheme).error, 'invalidEndpoint');
});

test('an edit keeps legacy overrides, unlisted models and unsaved changes in other sections', () => {
  assert.equal(isConfig(config), true);
  assert.equal(isConfig({ ...config, model_overrides: null }), false);
  assert.equal(isConfig({ ...config, models: null }), false);
  assert.equal(isConfig({ ...config, schemes: [null] }), false);
  assert.equal(isConfig({ ...config, default_quota_mb: 0 }), false);
  const next = applyModelChange({ ...config, default_quota_mb: 240 }, row, { sort_order: 0 });
  assert.equal(config.models[0].sort_order, 1);
  assert.equal(next.models[0].sort_order, 0);
  assert.deepEqual(changedSettings(config, next), {
    default_quota_mb: 240,
    model_overrides: { ...config.model_overrides, m: { feature_keys: ['video'], sort_order: 0 } },
  });
  assert.deepEqual(changedSettings(config, { ...config, schemes: [], space_grants: [] }), {});
  assert.deepEqual(readScheme(next, next.models[0]), scheme);
});

test('per-model changes preserve other overrides, clear inherited fields and respect voice restrictions', () => {
  const old = { feature_keys: ['video'], prompt_optimize_enabled: false, image_special_params: { enabled: true } };
  const scoped = { ...config, model_overrides: { m: old } };
  const params = { enabled: true, catalog: 'doubao_tts_2', allowlist: ['v1'], default: 'v1' };
  assert.deepEqual(advancedChanges([' edit ', 'edit', '', 'extend'], undefined, params), {
    feature_keys: ['edit', 'extend'], image_special_params: undefined, voice_library: params,
  });
  const patch = advancedChanges([], undefined, { ...params, allowlist: ['v2'] });
  const next = applyModelChange(scoped, row, patch);
  assert.deepEqual(next.model_overrides.m, { prompt_optimize_enabled: false,
    voice_library: { enabled: true, catalog: 'doubao_tts_2', allowlist: ['v2'] } });
  assert.equal(old.image_special_params.enabled, true);
  assert.equal(params.default, 'v1');
});

test('quota in MiB cannot overflow the signed byte limit in either settings form', () => {
  for (const bad of [0, -1, 0.1, null, undefined, 2 ** 43]) assert.equal(validQuota(bad), false);
  for (const value of [1, 512, 2 ** 43 - 1]) assert.equal(validQuota(value), true);
});

test('prompt optimization only accepts a visible text model with a supported endpoint', () => {
  const chat = { ...scheme, id: 'chat', type: 'chat', endpoint: '/v1/chat/completions' };
  const llm = {...row, scheme_id: 'chat', model: 'my-text', display_name: 'LLM', mid: 'text'};
  const disabled = { ...llm, model: 'gpt-disabled', mid: 'hidden', enabled: false };
  const other = { ...llm, mid: 'other', model: 'gpt-other', scheme_id: 'other' };
  const items = promptOptions({ ...config, models: [row, disabled, llm, other],
    schemes: [scheme, chat, { ...chat, id: 'other', endpoint: '/v1/embeddings' }] });
  assert.deepEqual(items.map(o => o.value), ['my-text']);
});

test('an explicit optimizer must still point to an active text model, including old mid references', () => {
  const input = { ...config, prompt_optimize: { enabled: true, model_id: 'm' },
    schemes: [{ ...scheme, type: 'chat', endpoint: '/v1/chat/completions' }] };
  assert.equal(promptSelection(input).missing, false);
  assert.equal(promptSelection(applyModelChange(input, row, { enabled: false })).missing, true);
  assert.equal(promptSelection({ ...input, prompt_optimize: { enabled: false, model_id: 'missing' } }).missing, false);
  assert.equal(promptSelection(config).missing, false);
});

test('applying unmodified options does not create a redundant model override', () => {
  assert.equal(applyModelChange(config, row, advancedChanges(['video'])), config);
  const empty = { ...config, model_overrides: {} };
  assert.equal(applyModelChange(empty, row, advancedChanges([])), empty);
});

test('restoring official schemes reveals new matches without dropping edits in progress', () => {
  const asr = { ...row, mid: 'asr', model: 'whisper', scheme_id: 'audio_transcription' };
  const fresh = { ...config, models: [{ ...row, scheme_id: 'new' }, asr] };
  const draft = applyModelChange({ ...config, default_quota_mb: 250 }, row, { enabled: false });
  const next = refreshBindings(draft, fresh);
  assert.deepEqual(next.models, [{ ...row, scheme_id: 'new', enabled: false }, asr]);
  assert.deepEqual(changedSettings(config, next), changedSettings(config, draft));
  assert.equal(refreshBindings(fresh, fresh).models.length, 2);
});
