import assert from 'node:assert/strict';
import test from 'node:test';
import { tokenPayload, tokenEditValues, expirationAllowed, routePolicies } from './tokenForm.ts';

const token = {
  id: 13, name: 'Token', is_active: 1, allowed_models: ['model'], allowed_ips: '192.0.2.1', high_availability: 1,
  rps_limit: 2, rpm_limit: 3, tpm_limit: 50, quota_limit: 1,
  daily_quota_limit: 0, weekly_quota_limit: -1, monthly_quota_limit: -1, group_name: 'team',
  route_policy: 'latency', expires_at: '2026-01-01T01:02:03.123456Z',
};
const editing = { editing: true, modelFilter: true, ipFilter: true };

test('editing keeps runtime limits, model/IP constraints, subscription group and exact expiry', () => {
  const { id, ...expected } = token;
  const values = tokenEditValues(token);
  assert.deepEqual(tokenPayload(values, editing), expected);
});

test('a TPM-only edit preserves the log tag for integer and boolean API responses', () => {
  for (const high_availability of [1, true, 0, false]) {
    const values = tokenEditValues({ ...token, high_availability });
    const data = tokenPayload({ ...values, tpm_limit: 1024 }, editing);
    assert.equal(data.tpm_limit, 1024);
    assert.equal(data.high_availability, Number(high_availability));
  }
});

test('removing an expiry sends an empty string, removing TPM sends zero, leaving periodic caps unset sends -1', () => {
  const fields = { ...tokenEditValues(token), expires_at: null, tpm_limit: undefined };
  const data = tokenPayload(fields, editing);
  assert.equal(data.expires_at, '');
  assert.equal(data.tpm_limit, 0);
  assert.equal(data.daily_quota_limit, 0);
  assert.equal(data.weekly_quota_limit, -1);
  assert.equal(data.monthly_quota_limit, -1);
});

test('new tokens omit edit-only and unsupported flags, trimmed restrictions are sent only when enabled', () => {
  const values = { name: ' new ', allowed_models: [' model '], allowed_ips: '192.0.2.1', high_availability: false };
  const data = tokenPayload(values, { editing: false, modelFilter: true, ipFilter: false });
  assert.equal(data.name, 'new');
  assert.equal('is_active' in data, false);
  assert.equal('only_playground' in data, false);
  assert.equal(data.high_availability, 0);
  assert.equal(data.allowed_ips, '');
  assert.deepEqual(data.allowed_models, ['model']);
  assert.equal(data.route_policy, 'order');
});

test('existing routing preferences survive unrelated edits but no inactive policies are offered', () => {
  assert.deepEqual(routePolicies, ['order', 'latency', 'throughput']);
  for (const route_policy of ['price', 'throughput-v2', 'latency-v2', 'throughput']) {
    const values = tokenEditValues({ ...token, route_policy });
    assert.equal(tokenPayload(values, editing).route_policy, route_policy);
  }
});

test('expired keys can be renewed or cleared without forcing a date change on unrelated edits', () => {
  const now = Date.parse('2026-12-29T16:00:00Z');
  assert.equal(expirationAllowed(token.expires_at, token.expires_at, now), true);
  assert.equal(expirationAllowed(token.expires_at, undefined, now), false);
  assert.equal(expirationAllowed('2027-01-01T01:02:03Z', token.expires_at, now), true);
  assert.equal(expirationAllowed('', token.expires_at, now), true);
  assert.equal(expirationAllowed('invalid', token.expires_at, now), false);
});
