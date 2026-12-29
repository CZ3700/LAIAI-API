import assert from 'node:assert/strict';
import test from 'node:test';
import { policyDraft, policyPatch, policyConflict, validUsd, validPercent, formatPolicyValue } from './policySettings.ts';

const labels = { enabled: 'Activado', disabled: 'Desactivado', noBonus: 'Sin bonificación' };

test('pending policy changes describe switches and empty tiers in the active locale', () => {
  assert.equal(formatPolicyValue('require_stepup_for_keys', 'true', labels), labels.enabled);
  assert.equal(formatPolicyValue('require_stepup_for_keys', 'false', labels), labels.disabled);
  assert.equal(formatPolicyValue('recharge_bonus_tiers', '[]', labels), labels.noBonus);
});

const loaded = {
  require_stepup_for_keys: 'false', new_user_grant_usd: '0', invite_grant_usd: '2.00',
  recharge_bonus_tiers: '[{"min_usd":"200","rate":"0.1"}, {"min_usd":"50.00","rate":"0.05"}]',
};

test('unchanged grants and original tier JSON stay untouched when changing key verification', () => {
  const draft = policyDraft(loaded);
  assert.deepEqual(policyPatch(loaded, draft), {});
  assert.deepEqual(policyPatch(loaded, { ...draft, require_stepup_for_keys: true }), { require_stepup_for_keys: 'true' });
  assert.deepEqual(policyPatch(loaded, { ...draft, invite_grant_usd: '2', new_user_grant_usd: '0.00000001' }),
    { new_user_grant_usd: '0.00000001' });
});

test('Go rate strings are displayed as percentages, serialized without floating point and cleared explicitly', () => {
  const draft = policyDraft(loaded);
  assert.deepEqual(draft.tiers, [{ min_usd: '50', percent: '5' }, { min_usd: '200', percent: '10' }]);
  const tiers = [{ min_usd: '100', percent: '0.000001' }, { min_usd: '0', percent: '33.3' }];
  const patch = policyPatch(loaded, { ...draft, tiers });
  assert.deepEqual(JSON.parse(patch.recharge_bonus_tiers), [
    { min_usd: '0', rate: '0.333' }, { min_usd: '100', rate: '0.00000001' },
  ]);
  assert.deepEqual(policyPatch(loaded, { ...draft, tiers: [] }), { recharge_bonus_tiers: '' });
  assert.equal(formatPolicyValue('invite_grant_usd', '2.00', labels), 'USD 2');
  assert.equal(formatPolicyValue('recharge_bonus_tiers', patch.recharge_bonus_tiers, labels), '≥ USD 0 → 33.3%\n≥ USD 100 → 0.000001%');
});

test('policy validation rejects malformed values, duplicate thresholds and overflows before a write', () => {
  for (const input of ['-1', '+1', 'abc', '', ' ', 'NaN', '1.000000001', '1e6', '1000000000000']) assert.equal(validUsd(input), false);
  for (const input of ['0', '10', '99.00', '999999999999.99999999']) assert.equal(validUsd(input), true);
  for (const value of ['-1', '1e-4', '2%', '']) assert.equal(validPercent(value), false);
  const draft = policyDraft(loaded);
  assert.throws(() => policyPatch(loaded, { ...draft, tiers: [{ min_usd: '2.00', percent: '3' }, { min_usd: '2', percent: '4' }] }));
  assert.throws(() => policyPatch(loaded, { ...draft, new_user_grant_usd: '999999999999.99999999' }));
  assert.throws(() => policyDraft({ ...loaded, require_stepup_for_keys: 'yes' }));
  for (const raw of ['malformed', '{}', '[{"min_usd":1,"rate":0.05}]', '[{"min_usd":"2","rate":"-1"}]']) {
    assert.throws(() => policyDraft({ ...loaded, recharge_bonus_tiers: raw }));
  }
});

test('review refuses a changed backend value rather than overwriting it', () => {
  const changes = { invite_grant_usd: '3' };
  assert.equal(policyConflict(loaded, { ...loaded, invite_grant_usd: '1' }, changes), true);
  assert.equal(policyConflict(loaded, { ...loaded, new_user_grant_usd: '20' }, changes), true);
  assert.equal(policyConflict(loaded, { ...loaded, require_stepup_for_keys: 'true' }, changes), false);
});

test('an above-principal bonus requires an explicit warning in the review, not a silent clamp', async () => {
  const { bonusExceedsPrincipal } = await import('./policySettings.ts');
  const draft = policyDraft(loaded);
  const high = policyPatch(loaded, { ...draft, tiers: [{ min_usd: '0', percent: '101' }] });
  assert.equal(bonusExceedsPrincipal(high), true);
  assert.equal(bonusExceedsPrincipal({ recharge_bonus_tiers: '[{"min_usd":"1","rate":"1.00"}]' }), false);
  assert.equal(bonusExceedsPrincipal({}), false);
});

test('verification and bonuses are isolated from the ordinary full-settings form', async () => {
  const { readFileSync } = await import('node:fs');
  const panel = readFileSync(new URL('./PolicySettingsPanel.tsx', import.meta.url), 'utf8');
  const site = readFileSync(new URL('./Settings.tsx', import.meta.url), 'utf8');
  assert.match(site, /activePanel === 'policies' && canEdit && <PolicySettingsPanel/);
  assert.doesNotMatch(site, /require_stepup_for_keys|new_user_grant_usd|invite_grant_usd|recharge_bonus_tiers/);
  assert.match(panel, /isSuperAdminUser/);
  assert.match(panel, /policyConflict\(original, current, review\)/);
  assert.match(panel, /'\/admin\/settings', review\)/);
  assert.match(panel, /bonusExceedsPrincipal\(review\)/);
  assert.doesNotMatch(panel, /request\.post|\/settings\/full|\/payment\/create/);
});
