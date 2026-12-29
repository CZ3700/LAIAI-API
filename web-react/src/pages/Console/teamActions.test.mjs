import test from 'node:test';
import assert from 'node:assert/strict';
import { teamActions, joinSettingsPayload, balanceAlertPayload, balanceAlertChanged, canManageOrganization } from './teamActions.ts';

test('a second submit of the same team operation cannot repeat the request, and failures remain retryable', async () => {
  const errors = [];
  let busy = new Set();
  const run = teamActions(keys => { busy = keys; }, error => errors.push(error));
  let calls = 0;
  const request = Promise.withResolvers();
  const first = run('invite', async () => { calls++; await request.promise; });
  assert.ok(busy.has('invite'));
  await run('invite', async () => { calls++; });
  assert.equal(calls, 1);
  request.reject(new Error('declined'));
  await first;
  assert.equal(errors[0].message, 'declined');
  assert.equal(busy.size, 0);
  await run('invite', async () => { calls++; });
  assert.equal(calls, 2);
});

test('disabling joins clears public visibility and regenerating codes must be explicit', () => {
  const disabled = joinSettingsPayload({ allow_join: false, join_public: true, join_default_role: 'support' });
  assert.deepEqual(disabled, { allow_join: false, join_public: false, join_default_role: 'support', regenerate_code: false });
  const enabled = joinSettingsPayload({ allow_join: true, join_public: true }, true);
  assert.deepEqual(enabled, { allow_join: true, join_public: true, join_default_role: 'user', regenerate_code: true });
});

test('balance alerts use exact decimal strings, clearing sends zero', () => {
  assert.deepEqual(balanceAlertPayload('10.250001'), { low_balance_alert_usd: '10.250001' });
  assert.deepEqual(balanceAlertPayload(null), { low_balance_alert_usd: '0' });
});

test('saving an unchanged threshold must not reset the 24-hour alert interval', () => {
  assert.equal(balanceAlertChanged('10.000', '10'), false);
  assert.equal(balanceAlertChanged('10', '10.000001'), true);
  assert.equal(balanceAlertChanged('0', null), false);
  assert.equal(balanceAlertChanged('4', null), true);
  assert.equal(balanceAlertChanged(undefined, '10'), false);
  assert.equal(balanceAlertChanged('1', '-3'), false);
});

test('only the current organization owner or admin can edit, explicit server denial takes precedence', () => {
  for (const role of ['owner', 'superadmin', 'admin']) {
    assert.equal(canManageOrganization(role, true), true);
    assert.equal(canManageOrganization(role, false), false);
  }
  for (const role of ['member', 'user', 'support', '', undefined]) assert.equal(canManageOrganization(role, true), false);
});
