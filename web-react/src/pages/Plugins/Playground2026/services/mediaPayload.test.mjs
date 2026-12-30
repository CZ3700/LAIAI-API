import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildImagePayload, buildVideoPayload, schemeValues, audioMode, modelTool } from './mediaPayload.ts';

test('the studio search selects a compatible tool for every scheme without guessing new types', () => {
  for (const scheme_type of ['image', 'video', 'audio', 'video_enhance', 'chat']) {
    assert.equal(modelTool({ scheme_type }), scheme_type);
  }
  for (const endpoint of ['/v1/images/edits', '/api/v1/tools-sync/enhance-image', '/api/v1/tools-sync/remove-image-background']) {
    assert.equal(modelTool({ scheme_type: 'image', endpoint }), 'image_edit');
  }
  assert.equal(modelTool({ scheme_type: 'future' }), undefined);
});

const scheme = {
  model_id: 'fixture',
  params: [{ key: 'n', options: [1, 2, 4], default: 1 }, { key: 'watermark', type: 'switch', default: false }],
  image_special_params: {
    enabled: true, smart_size: 'auto',
    aspect_ratio: { enabled: true, key: 'ratio', options: ['smart', '3:2'], default: 'smart', in_request: false },
    image_size: { enabled: true, key: 'size', size_map: { '1K': { '3:2': '1536x1024' } } },
  },
};

test('image sizes use the actual model map and ignore unsupported options', () => {
  const value = buildImagePayload(scheme, { prompt: 'test', ratio: '3:2', resolution: '1.5K', quality: 'high', n: 2, watermark: false, image: ['https://example.test/1'] });
  assert.deepEqual(value, { model: 'fixture', prompt: 'test', n: 2, watermark: false, size: '1536x1024', image: 'https://example.test/1' });
  assert.equal(buildImagePayload(scheme, { ratio: 'smart' }).size, 'auto');
  assert.deepEqual(schemeValues(scheme, { n: 10, watermark: true }), { n: 1, watermark: true });
});

test('video roles distinguish frames, references and text-only requests', () => {
  const model = { model_id: 'movie', params: [{ key: 'duration', type: 'slider', min: 4, max: 30, default: 5 }] };
  const input = { mode: 'first_last_frame', images: ['a', 'b'], duration: 55 };
  assert.deepEqual(buildVideoPayload(model, input), { model: 'movie', duration: 30, first_frame_image: 'a', last_frame_image: 'b' });
  assert.deepEqual(buildVideoPayload(model, { ...input, mode: 'text2video', prompt: 'sky' }), { model: 'movie', duration: 30, prompt: 'sky' });
  assert.equal(buildVideoPayload(model, { ...input, mode: 'reference' }).omni_reference_task_type, 'reference');
});

test('audio follows the configured endpoint', () => {
  for (const [endpoint, mode] of [['speech', 'tts'], ['transcriptions', 'transcribe'], ['generations', 'generate']]) {
    assert.equal(audioMode({ endpoint: '/v1/audio/' + endpoint }), mode);
  }
});

test('enhancement uses MediaKit variants and native fps instead of a UI-only switch', async () => {
  const { buildEnhancePayload, enhanceVariant } = await import('./mediaPayload.ts');
  assert.deepEqual(buildEnhancePayload({ model_id: 'vve-pf' }, { video_url: 'source', frame_interpolation: true, resolution: '4K' }),
    { model: 'vve-pf', video_url: 'source', scene: 'aigc', mode: 'professional', fps: 60, resolution: '4k' });
  assert.equal(enhanceVariant({ model_id: 'vve-ft' }), 'fast');
  assert.equal(enhanceVariant({ model_id: 'vve-gt' }), 'generative');
  assert.equal(enhanceVariant({ model_id: 'vve-pf' }), 'default');
});

test('scheme-specific size fields respect custom dimensions and optional omissions', () => {
  const m = {
    ...scheme, image_special_params: {
      enabled: true, required: false,
      image_size: { enabled: true, key: 'pixels', custom: { enabled: true } },
      resolution: { key: 'tier', enabled: true, in_request: false },
      aspect_ratio: { key: 'aspect', enabled: true, in_request: false },
    }
  };
  assert.equal(buildImagePayload(m, { pixels: '1280x768', tier: '1K', aspect: '5:3' }).pixels, '1280x768');
  assert.equal(buildImagePayload(m, { pixels: null, tier: null, aspect: null }).pixels, undefined);
});

test('a home handoff waits for the exact model preset and cannot fire after switching tools', async () => {
  const { handoffAction } = await import('./mediaPayload.ts');
  const incoming = { modelMid: 'video', homeMode: 'video', autoSubmit: true };
  const selection = { model: { mid: 'video' }, mode: 'video', ready: false };
  assert.equal(handoffAction(incoming, selection), 'wait');
  const ready = { ...selection, ready: true };
  assert.equal(handoffAction(incoming, ready), 'submit');
  assert.equal(handoffAction(incoming, { ...ready, failed: true }), 'skip');
  assert.equal(handoffAction(incoming, { ...ready, model: { mid: 'other' } }), 'skip');
  assert.equal(handoffAction(incoming, { ...ready, mode: 'video_extend' }), 'skip');
  assert.equal(handoffAction(incoming, { ...ready, overridden: true }), 'skip');
  assert.equal(handoffAction({ ...incoming, autoSubmit: false }, ready), 'skip');
  assert.equal(handoffAction({ ...incoming, homeMode: 'edit_image' }, { ...ready, mode: 'image' }), 'submit');
});

test('duration selection and submission use the same supported values', () => {
  const model = { model_id: 'movie', params: [{ key: 'duration', type: 'select', options: [-1, 5, 10, 12], default: 5 }] };
  const value = duration => buildVideoPayload(model, { mode: 'text2video', duration }).duration;
  assert.equal(value(9), 10);
  assert.equal(value(-1), -1);
  assert.equal(value(12), 12);
});

test('Seedance 2 follows the uploaded frame, even with stale preferences or a workflow preset', () => {
  const model = { model_id: 'local-video', scheme_id: 'seedance2.0', params: [
    { key: 'ratio', options: ['16:9', 'adaptive'], default: '16:9', required: false },
    { key: 'duration', type: 'slider', min: 4, max: 30, default: 5 },
    { key: 'web_search', type: 'switch', default: false },
  ] };
  const input = { ratio: '16:9', web_search: true, duration: 10 };
  const payload = (mode, values = {}) => buildVideoPayload(model, { ...input, mode, ...values });
  assert.equal(payload('text2video').web_search, true);
  assert.equal(payload('reference').ratio, '16:9');
  assert.equal(payload('reference').web_search, undefined);
  for (const mode of ['image2video', 'first_last_frame', 'extend', 'edit']) {
    assert.equal(payload(mode).ratio, 'adaptive');
    assert.equal(payload(mode, { ratio: null }).ratio, 'adaptive');
    assert.equal(payload(mode).web_search, undefined);
  }
  assert.equal(payload('edit').duration, undefined);
  assert.equal(payload('extend').duration, 10);
  assert.equal(buildVideoPayload({ ...model, scheme_id: 'other' }, { ...input, mode: 'image2video' }).ratio, '16:9');
  assert.equal(input.ratio, '16:9');
});

test('only the intended navigation can consume a creation request, exactly once per session', async () => {
  const { createHandoff } = await import('../context/handoff.ts');
  const pending = createHandoff();
  const videos = { pathname: '/videos', search: '' };
  const old = pending.prepare('/images', { prompt: 'old' });
  const payload = { modelMid: 'm', prompt: 'private input', autoSubmit: true };
  const state = pending.prepare('/videos', payload);
  assert.deepEqual(Object.keys(state), ['studioNonce']);
  assert.equal(pending.consume(videos, old.studioNonce), null);
  assert.equal(pending.consume({ pathname: '/images', search: '' }, state.studioNonce), null);
  assert.equal(createHandoff().consume(videos, state.studioNonce), null);
  assert.deepEqual(pending.consume(videos, state.studioNonce), { ...payload, nonce: state.studioNonce });
  assert.equal(pending.consume(videos, state.studioNonce), null);
});

test('image generation and the image editor share a pathname but never share a request', async () => {
  const { createHandoff } = await import('../context/handoff.ts');
  const pending = createHandoff();
  const pathname = '/playground-2026/images';
  const state = pending.prepare(pathname + '?view=edit', { modelMid: 'remove_bg' });
  assert.equal(pending.consume({ pathname, search: '' }, state.studioNonce), null);
  const next = pending.consume({ pathname, search: '?view=edit' }, state.studioNonce);
  assert.equal(next?.modelMid, 'remove_bg');
});
