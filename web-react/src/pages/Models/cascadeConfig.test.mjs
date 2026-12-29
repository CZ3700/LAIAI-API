import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  canonicalRatio, cascadeIssue, cascadeSettings, cascadeEnabled, changeTier, toggleCascade, updateConfig,
} from './cascadeConfig.ts';

test('a new cascade uses the typed v2 settings, the relay defaults and a single scene', () => {
  const base = { poll_path: '/task/{task_id}', custom: { a: 2 } };
  const config = toggleCascade(base, true);
  assert.equal(config.cascade_version, 2);
  assert.equal(cascadeEnabled(config), true);
  assert.equal(cascadeIssue(config), undefined);
  const tiers = ['480p', '720p', '1080p', '2k', '4k'].map(res => cascadeSettings(config, res));
  assert.deepEqual(tiers.map(t => t.base), ['480p', '480p', '720p', '1080p', '1080p']);
  assert.deepEqual(tiers.map(t => t.multiplier), [1.5, 2.15, 2.25, 2.5, 4]);
  assert.deepEqual(tiers.map(t => t.enhance), [false, true, true, true, true]);
  assert.deepEqual(tiers.map(t => t.pixels), [480, 720, 1080, 1440, 2160]);
  assert.equal(cascadeIssue({ ...config, res_scene: { '720p': 'ugc' } }), 'res_scene');
  const custom = updateConfig(changeTier(config, '720p', 'res_short_edge_px', 820), 'res_scene', 'ugc');
  assert.equal(custom.res_scene, 'ugc');
  assert.equal(custom.res_short_edge_px['720p'], 820);
  assert.equal(cascadeIssue(custom), undefined);
  assert.equal(config.res_scene, undefined);
  assert.deepEqual(toggleCascade(custom, false), base);
});

test('editing a v1 limit never silently migrates legacy concurrency to a pixel cap', () => {
  const legacy = { is_cascade: '1', res_limit: { '720p': 2 }, res_limit_fallback: '480p', res_scene: 'common' };
  assert.equal(cascadeEnabled(legacy), true);
  assert.equal(cascadeEnabled({is_cascade:'false'}), false);
  assert.equal(cascadeSettings(legacy, '720p').concurrency, 2);
  assert.equal(cascadeSettings(legacy, '720p').pixels, 720);
  assert.equal(cascadeIssue({ ...legacy, cascade_version: 2 }), 'res_limit');
  assert.equal(cascadeIssue({ ...legacy, res_short_edge_px: { '720p': 720 } }), 'cascade_version');
  const changed = changeTier(legacy, '720p', 'res_limit', 4);
  assert.equal(changed.res_limit['720p'], 4);
  assert.equal(changed.cascade_version, undefined);
  assert.equal(changed.res_scene, 'common');
  assert.equal(cascadeIssue(changed), undefined);
});

test('aspect overrides share canonical ratios without affecting other tiers', () => {
  assert.equal(canonicalRatio('32:18'), '16:9');
  for (const value of ['0:4', '5:0', '1/2', '1:2:3', '65536:2', '9.5:7']) {
    assert.equal(canonicalRatio(value), '');
  }
  const original = { is_cascade:true, cascade_version:2, res_mul: { '720p': 2, '720P@32:18': 1.2 },
    res_concurrency: { '720p': 2 }, res_base_default:'720p', res_enhance: { '2k':'vve-pf' } };
  assert.equal(cascadeSettings(original, '720p@16:9').multiplier, 1.2);
  assert.equal(cascadeSettings(original, '720p@16:9').concurrency, 2);
  assert.equal(cascadeSettings(original, '4k').base, '720p');
  assert.equal(cascadeSettings(original, '2k').mode, 'pro');
  const changed = changeTier(original, '720p@16:9', 'res_mul', 3);
  assert.equal(cascadeIssue(changed), undefined);
  assert.equal(cascadeSettings(changed, '720p').multiplier, 2);
  assert.equal(cascadeSettings(changed, '720p@16:9').multiplier, 3);
  assert.equal(cascadeSettings(original, '720p@16:9').multiplier, 1.2);
  const reset = changeTier(changed, '720p@16:9', 'res_mul', undefined);
  assert.equal(cascadeSettings(reset, '720p@16:9').multiplier, 2);
  assert.equal(cascadeIssue({ ...original, res_mul: { ...original.res_mul, '720p@16:9': 9 } }), 'res_mul');
});

test('server range, engine and map constraints are surfaced in the editor', () => {
  const base = { is_cascade:true, cascade_version:2 };
  for (const [key, val] of [['s2_timeout_mins',10081],['res_mul',{'4k':0}],['res_mul', { '540p': 1 }],
    ['res_concurrency',{'2k': 1.1}],['res_enhance',{'4k':'other'}],['res_short_edge_px',{'4k':16385}],
    ['cascade_engine','tencent'],['res_base',{'2k':'4.1k'}],['res_base_default','540p'],['res_enhance_enabled',{'720p':'maybe'}]]) {
    assert.equal(cascadeIssue({ ...base, [key]: val }), key);
  }
  assert.equal(cascadeIssue({ ...base, res_mul:{'4k':2}, s2_timeout_mins:10080, res_short_edge_px:{'1080p':16384} }),undefined);
});
