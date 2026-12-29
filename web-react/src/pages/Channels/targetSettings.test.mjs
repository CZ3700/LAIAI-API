import assert from 'node:assert/strict';
import test from 'node:test';
import { channelSource, canRetainDirect, targetChanges, updateTargetStatus, selectedTargetIds } from './targetSettings.ts';

const base = { status: 1, rpm_limit: 0, model_mapping: {} };
const config = {
  sub_channels: ['10', 3, 10, 5, 7],
  upstream_overrides: { 10: { priority: 0, weight: 3, status: 0, rpm_limit: 9 }, 5: { weight: 7 } },
  ha_model_mapping: { tidal: { 10: 'tidal-preview', 7: 'tidal-7' }, abyss: { 10: 'abyss-v2' } },
};

test('HA groups keep more than three selections and never submit a detached upstream', () => {
  assert.deepEqual(selectedTargetIds(config), [10, 3, 5, 7]);
  const changes = targetChanges({}, config);
  assert.deepEqual(changes.map(c => c.config_id), [10, 5, 7]);
  assert.deepEqual(changes[0], {
    config_id: 10, before: base, after: {
      status: 0, priority: 0, weight: 3, rpm_limit: 9, model_mapping: { tidal: 'tidal-preview', abyss: 'abyss-v2' },
    },
  });
  assert.deepEqual(targetChanges(config, { sub_channels: [3] }), []);
});

test('an explicit reset clears all overrides, including the last alias', () => {
  assert.deepEqual(targetChanges(config, { sub_channels: [10], upstream_overrides: null, ha_model_mapping: null }), [
    { config_id: 10, before: targetChanges({}, config)[0].after, after: base },
  ]);
});

test('switching one upstream never overwrites another setting or mutates a draft', () => {
  const draft = updateTargetStatus(config, 10, true);
  assert.equal(config.upstream_overrides[10].status, 0);
  const [edit] = targetChanges(config, draft);
  assert.deepEqual(edit.after, { ...edit.before, status: 1 });
  assert.deepEqual(targetChanges(config, updateTargetStatus(draft, 10, false)), []);
  assert.deepEqual(targetChanges(config, { ...config, ha_model_mapping: { abyss: config.ha_model_mapping.abyss, tidal: config.ha_model_mapping.tidal } }), []);
  assert.deepEqual(updateTargetStatus({ upstream_overrides: { 3: { status: 0 } } }, 3, true).upstream_overrides, {});
});

test('only an unchanged legacy direct channel can retain its original upstream', () => {
  const url = 'https://example.invalid';
  const saved = { provider_type: 'openai', base_url: url };
  assert.equal(canRetainDirect(saved, 'openai', null, url), true);
  for (const channel of [null, { ...saved, preset_id: 1 }, { ...saved, base_url: '' }]) {
    assert.equal(canRetainDirect(channel, 'openai', null, url), false);
  }
  assert.equal(canRetainDirect(saved, 'openai', 1, url), false);
  assert.equal(canRetainDirect(saved, 'openai', null, url + '/new'), false);
  assert.equal(canRetainDirect(saved, 'custom', null, url), false);
  for (const type of ['high_availability_group', 'volcengine', 'comfyui']) {
    assert.equal(canRetainDirect({ ...saved, provider_type: type }, type, null, url), false);
  }
});

test('source badges and filters distinguish direct connections from preset and empty channels', () => {
  const direct = { provider_type: 'openai', base_url: 'https://example.invalid' };
  assert.equal(channelSource(direct), 'direct');
  assert.equal(channelSource({ ...direct, base_url: '' }), 'unbound');
  assert.equal(channelSource({ ...direct, preset_id: 9 }), 'preset');
  assert.equal(channelSource({ ...direct, provider_type: 'high_availability_group', preset_id: 9 }), 'ha');
  assert.equal(channelSource({ ...direct, provider_type: 'volcengine' }), 'volcengine');
  assert.equal(channelSource({ ...direct, provider_type: 'comfyui' }), 'comfyui');
  assert.equal(channelSource({ ...direct, provider_type: 'volcengine', preset_id: 9 }), 'preset');
});
