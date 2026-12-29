import assert from 'node:assert/strict';
import test from 'node:test';
import { normalizeAssetConfig, savedAssetConfig } from './adminAssets.ts';

const ns = 'asset_manager_intl';
const data = {
  ns, volc_access_key: 'public-id', volc_secret_mask: '***', volc_group_id: 'group',
  volc_project_name: 'default', volc_region: 'ap-southeast-1',
};

test('only the requested namespace may populate the asset configuration form', () => {
  assert.equal(normalizeAssetConfig('asset_manager', data), null);
  assert.equal(normalizeAssetConfig(ns, { ns }), null);
  assert.equal(normalizeAssetConfig(ns, null), null);
  const normalized = normalizeAssetConfig(ns, data);
  assert.equal(normalized.hasSecret, true);
  assert.equal(normalized.fields.volc_secret_key, '');
  assert.equal(normalized.fields.volc_region, data.volc_region);
  assert.equal(normalizeAssetConfig(ns, { ...data, volc_secret_mask: '' }).hasSecret, false);
});

test('a save must be acknowledged by the correct namespace and match the public readback', () => {
  const ack = { ns, ok: true };
  const loaded = normalizeAssetConfig(ns, data);
  const fields = { ...loaded.fields, volc_project_name: '', volc_group_id: ' group ' };
  assert.equal(savedAssetConfig(ns, ack, fields, loaded), true);
  assert.equal(savedAssetConfig(ns, { ...ack, ok: false }, fields, loaded), false);
  assert.equal(savedAssetConfig(ns, { ...ack, ns: 'asset_manager' }, fields, loaded), false);
  assert.equal(savedAssetConfig(ns, ack, fields, null), false);
  assert.equal(savedAssetConfig(ns, ack, { ...fields, volc_group_id: 'changed' }, loaded), false);
  assert.equal(savedAssetConfig(ns, ack, fields, { ...loaded, hasSecret: false }), false);
});
