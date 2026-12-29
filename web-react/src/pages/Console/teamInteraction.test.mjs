import test from 'node:test';
import assert from 'node:assert/strict';
import { uiLanguages } from '../../utils/language.ts';
import { teamCopy, teamErrorText } from './teamCopy.ts';
import {
  teamScope, switchConfirmed, currentTeamMatches, canInviteRole, canRemoveMember, byokFieldsToClear,
  joinSettingsRequest, joinChangeConfirmed, webhookFieldChange, managementDenied,
  acceptTeamStatus, readTeamResult, removalConfirmed, channelChangeConfirmed,
} from './teamInteraction.ts';

test('a team view is tied to both user and organization, not just the organization', () => {
  assert.equal(teamScope({ id: 1, org_id: 2 }), teamScope({ id: '1', org_id: 2 }));
  assert.notEqual(teamScope({ id: 1, org_id: 2 }), teamScope({ id: 3, org_id: 2 }));
  assert.notEqual(teamScope({ id: 1, org_id: 2 }), teamScope({ id: 1, org_id: 3 }));
});

test('a late bootstrap for a different user or organization cannot change this session', () => {
  const user = { id: '11', org_id: 3 };
  assert.equal(switchConfirmed(user, 4, { id: 11, org_id: 4 }), true);
  assert.equal(switchConfirmed(user, 4, { id: 12, org_id: 4 }), false);
  assert.equal(switchConfirmed(user, 4, { id: 11, org_id: 5 }), false);
  assert.equal(switchConfirmed(null, 4, { id: 11, org_id: 4 }), false);
  assert.equal(currentTeamMatches(3, 3, 3), true);
  assert.equal(currentTeamMatches(3, 3, 4), false);
  assert.equal(currentTeamMatches(3, 4, 3), false);
  assert.equal(currentTeamMatches(undefined, undefined, undefined), false);
});

test('regenerating a join code cannot publish another pending form change', () => {
  const saved = { org_id: 2, can_manage: true, allow_join: true, join_public: false, join_default_role: 'user', join_code: 'previous' };
  const draft = { allow_join: true, join_public: true, join_default_role: 'support' };
  const reset = joinSettingsRequest(saved, draft, true);
  assert.deepEqual(reset, { allow_join: true, join_public: false, join_default_role: 'user', regenerate_code: true });
  assert.deepEqual(joinSettingsRequest(saved, draft, false), { ...draft, regenerate_code: false });
  const updated = { ...saved, join_code: 'changed' };
  assert.equal(joinChangeConfirmed(saved, reset, updated), true);
  for (const wrong of [saved, { ...updated, join_public: true }, { ...updated, org_id: 3 }, { ...updated, can_manage: false }]) {
    assert.equal(joinChangeConfirmed(saved, reset, wrong), false);
  }
});

test('editing a webhook destination drops any pending secret for the previous URL', () => {
  const draft = { webhook_url: 'https://old.example.test', webhook_secret: 'unsaved' };
  assert.deepEqual(webhookFieldChange(draft, 'https://new.example.test'), { webhook_url: 'https://new.example.test', webhook_secret: '' });
  assert.equal(webhookFieldChange(draft, ' https://old.example.test ').webhook_secret, 'unsaved');
  assert.equal(webhookFieldChange(draft, '').webhook_secret, '');
});

test('only loss of team management access refreshes the membership context on failure', () => {
  for (const reason of ['requires superadmin or admin role', 'superadmin or admin role required', 'not a member of this organization']) {
    assert.equal(managementDenied(reason), true);
  }
  for (const reason of ['only a superadmin can grant the admin role', 'byok channel limit reached (10)', 'already a member']) {
    assert.equal(managementDenied(reason), false);
  }
});

test('permissions prevent stale selections from assigning an admin or removing peers', () => {
  for (const actor of ['owner', 'superadmin']) {
    assert.equal(canInviteRole(actor, 'admin'), true);
    assert.equal(canRemoveMember(actor, 'admin'), true);
    assert.equal(canInviteRole(actor, 'superadmin'), false);
    assert.equal(canRemoveMember(actor, 'owner'), false);
  }
  assert.equal(canInviteRole('admin', 'admin'), false);
  assert.equal(canRemoveMember('admin', 'admin'), false);
  for (const role of ['support', 'user']) {
    assert.equal(canInviteRole('admin', role), true);
    assert.equal(canRemoveMember('admin', role), true);
    assert.equal(canInviteRole(role, 'user'), false);
    assert.equal(canRemoveMember(role, 'user'), false);
  }
});

test('switching BYOK provider drops previous credentials, endpoint, models and label only on provider change', () => {
  assert.deepEqual(byokFieldsToClear({ provider: 'azure' }), ['name', 'api_key', 'base_url', 'models']);
  assert.deepEqual(byokFieldsToClear({ models: 'alpha' }), []);
});

test('ordinary business errors are localized, while expired auth and throttling still use shared handling', () => {
  for (const code of [200, 201, 400, 403, 404, 409]) assert.equal(acceptTeamStatus(code), true);
  for (const code of [401, 429, 500]) assert.equal(acceptTeamStatus(code), false);
  const controller = new AbortController();
  assert.deepEqual(readTeamResult({ invitation_id: 10 }, controller.signal), { invitation_id: 10 });
  const error = { error: 'no account with this email' };
  assert.throws(() => readTeamResult(error, controller.signal), /no account with this email/);
  assert.notEqual(teamErrorText('zh', error.error, 'fallback'), 'fallback');
  assert.equal(teamErrorText('zh', 'internal error', 'fallback'), 'fallback');
  controller.abort();
  assert.throws(() => readTeamResult({ invitation_id: 10 }, controller.signal), { name: 'AbortError' });
});

test('server confirmations must identify the exact invitation, member or channel changed', () => {
  assert.equal(removalConfirmed('members', 3, { removed: 3 }), true);
  assert.equal(removalConfirmed('invitations', 3, { revoked: 3 }), true);
  assert.equal(removalConfirmed('byok-channels', 3, { deleted: 3 }), true);
  assert.equal(removalConfirmed('invitations', 3, { revoked: 2 }), false);
  assert.equal(removalConfirmed('members', 3, { deleted: 3 }), false);
  assert.equal(channelChangeConfirmed(7, true, { id: 7, status: 1 }), true);
  assert.equal(channelChangeConfirmed(7, true, { id: 7, status: 0 }), false);
  assert.equal(channelChangeConfirmed(7, false, { id: 1, status: 0 }), false);
});

test('compact labels and actionable errors are complete across the nine console languages', () => {
  assert.equal(new Set(uiLanguages.map(teamCopy)).size, uiLanguages.length);
  for (const lang of uiLanguages) {
    const messages = teamCopy(lang);
    assert.deepEqual(Object.keys(messages).sort(), Object.keys(teamCopy('en')).sort());
    for (const value of Object.values(messages)) assert.ok(value.trim());
    for (const key of ['members', 'alerts', 'invite', 'create', 'join']) {
      assert.ok(Array.from(messages[key]).length <= 12, lang + ' ' + key);
    }
  }
});
