import test from 'node:test';
import assert from 'node:assert/strict';
import { STORAGE_PROVIDERS, getStorageProvider, tosOptionIdFromSaved, storagePayload, storageCity } from './providers.ts';

test('both stores require every backend credential and storage target', () => {
  for (const vendor of STORAGE_PROVIDERS) {
    const { keyId, keySecret, region, endpoint, bucket } = vendor.fieldKeys;
    const required = [keyId, keySecret, region, endpoint, bucket];
    const values = Object.fromEntries(required.map(name => [name, 'value']));
    assert.equal(vendor.isConfigured(values), true);
    for (const field of required) assert.equal(vendor.isConfigured({ ...values, [field]: '   ' }), false, field);
    assert.equal(vendor.isConfigured({ ...values, [keySecret]: '' }, { [keySecret]: '****' }), true);
    assert.equal(vendor.isConfigured({ ...values, [keySecret]: '****' }), false);
  }
});

test('testing one provider only sends its fields and never sends a masked secret', () => {
  const values = {
    default_provider: 'cos', tos_access_key: ' demo ', tos_secret_key: '••••',
    cos_secret_id: 'other', cos_secret_key: 'different', tos_region: 'bp-cn-beijing',
    tos_endpoint: 'https://tos-cn-beijing.bytepluses.com.cn', tos_bucket: 'b',
  };
  assert.deepEqual(storagePayload(getStorageProvider('tos'), values), {
    provider: 'tos', tos_access_key: 'demo', tos_region: 'cn-beijing',
    tos_endpoint: values.tos_endpoint, tos_bucket: 'b',
  });
  assert.equal(values.tos_region,'bp-cn-beijing');
});

test('the selected network and geographic region round-trip for both TOS domains and COS', () => {
  for (const provider of STORAGE_PROVIDERS) {
    for (const item of provider.allRegions) {
      assert.ok(storageCity(item.region));
      for (const net of ['external','internal']) {
        const endpoint = provider.resolveEndpoint(item.id ?? item.region,net);
        assert.equal(endpoint, net === 'external' ? item.endpointExternal : item.endpointInternal);
        assert.equal(provider.detectNetworkType(endpoint), net);
        if (provider.key === 'tos') assert.equal(tosOptionIdFromSaved(item.region,endpoint),item.id ?? item.region);
      }
    }
  }
});
