import assert from 'node:assert/strict';
import test from 'node:test';
import { registrationIssue, registrationPayload, registrationPrefill, referralDetails, passwordPayload, loginStep, oauthProviders, oauthReturn, accountError } from './accountApi.ts';
import { accountCopy } from './accountCopy.ts';
import { tokenCopy } from '../Tokens/tokenCopy.ts';
import { uiLanguages } from '../../utils/language.ts';

test('new account, wallet and token messages cover every enabled UI language', () => {
  for (const translation of [accountCopy, tokenCopy]) {
    const keys = Object.keys(translation('en')).sort();
    assert.equal(new Set(uiLanguages.map(translation)).size, uiLanguages.length);
    for (const lang of uiLanguages) {
      const messages = translation(lang);
      assert.deepEqual(Object.keys(messages).sort(), keys);
      for (const value of Object.values(messages)) assert.ok(value.trim(), lang);
    }
  }
});

test('registration sends verification_code and preserves the password and team invitation', () => {
  const body = registrationPayload({ email: ' member@example.test ', password: ' pass word ', code: ' 012345 ', team_join_code: ' team ' });
  assert.deepEqual(JSON.parse(JSON.stringify(body)), {
    email: 'member@example.test', password: ' pass word ', verification_code: '012345', team_join_code: 'team',
  });
  assert.equal(registrationPayload({ email: 'member@example.test', password: 'p' }).verification_code, undefined);
});

test('registration links keep ref independent from team_code and do not imply rewards', () => {
  const invitation = referralDetails({ aff_code: 'abcd1234', invited: 7 });
  assert.deepEqual(invitation, { code: 'abcd1234', invited: 7, path: '/register?ref=abcd1234' });
  const url = new URL(invitation.path, 'https://example.test');
  url.searchParams.set('team_code', 'TM-ABCDE');
  const values = registrationPrefill(url.search);
  assert.deepEqual(values, { inviter_code: 'abcd1234', team_join_code: 'TM-ABCDE' });
  const data = registrationPayload({ ...values, email: 'me@example.test', password: 'pass' });
  assert.equal(data.inviter_code, 'abcd1234');
  assert.equal(data.team_join_code, 'TM-ABCDE');
  assert.equal(data.team_org_id, undefined);
  assert.equal(registrationPayload({ ...data, team_org_id: 5 }).team_org_id, undefined);
  assert.equal(registrationPayload({ ...data, team_join_code: '', team_org_id: 5 }).team_org_id, 5);
  assert.equal(registrationPayload({ email: 'me@example.test', password: 'pass', inviter_code: ' ' }).inviter_code, undefined);
  assert.equal(referralDetails({ aff_code: '', invited: 0 }).path, '');
  assert.throws(() => referralDetails({ invited: -1 }));
});

test('password changes use old_password without trimming either credential', () => {
  assert.deepEqual(passwordPayload({ old_password: ' previous ', new_password: ' next ' }), {
    old_password: ' previous ', new_password: ' next ',
  });
});

test('normal and admin sign-in wait for the second factor before requesting identity', async () => {
  for (const admin of [true, false]) {
    const pending = await loginStep({ requires_2fa: true, token: 'challenge' }, () => assert.fail(), admin);
    assert.deepEqual(pending, { kind: 'challenge', token: 'challenge' });
    const user = { id: 1, org_id: 23, plat_role: 'support', role: 'user' };
    const result = await loginStep({ token: 'session', org_id: 23 }, async token => {
      assert.equal(token, 'session');
      return user;
    }, admin);
    assert.deepEqual(result, { kind: 'session', user, token: 'session' });
  }
});

test('direct login includes user, admin access checks platform role even after two-factor login', async () => {
  const user = { id: 7, org_id: 1, plat_role: 'user', role: 'user' };
  assert.equal((await loginStep({ user, token: 'session' }, () => assert.fail(), false)).kind, 'session');
  assert.equal((await loginStep({ token: 'session' }, async () => user, true)).kind, 'denied');
  assert.equal((await loginStep({ token: 'session', user: { ...user, plat_role: 'admin' } }, () => assert.fail(), true)).kind, 'session');
});

test('malformed challenges, missing identity and switches to an unexpected organization do not establish a session', async () => {
  await assert.rejects(loginStep({ requires_2fa: true }, () => assert.fail()));
  await assert.rejects(loginStep({ token: 'session' }, async () => null));
  await assert.rejects(loginStep({ token: 'session', org_id: 18 }, async () => ({ id: 2, org_id: 5 })));
  await assert.rejects(loginStep({ token: 'session' }, async () => { throw new Error('interrupted'); }));
});

test('only configured OAuth redirect providers are offered', () => {
  assert.deepEqual(oauthProviders({ providers: ['github', 'unknown', 'oidc', 'github'], telegram_bot: 'other' }), ['github', 'oidc']);
  assert.deepEqual(oauthProviders({}), []);
});

test('Telegram widget configuration alone never enables a redirect login button', () => {
  // The legacy Vue widget loads an external script and frame, both outside
  // infra/Caddyfile's current default-src. Its /api/auth/telegram handler
  // uses a separate login flow, without a requires_2fa challenge.
  assert.deepEqual(oauthProviders({ telegram_bot: 'configured' }), []);
  assert.deepEqual(oauthProviders({ providers: ['telegram'], telegram_bot: 'configured' }), []);
  assert.deepEqual(oauthProviders({ providers: ['google', 'discord'] }), ['google', 'discord']);
});

test('OAuth returns keep the requested console path and login choice within the originating tab', () => {
  const from = '/wallet?order_no=T01&status=success#orders';
  assert.deepEqual(oauthReturn(JSON.stringify({ from, remember: true })), { target: from, sessionOnly: false });
  assert.deepEqual(oauthReturn(JSON.stringify({ from, remember: false })), { target: from, sessionOnly: true });
  for (const raw of [null, 'bad', '{}', '{"from":"//example.test"}', '{"from":"https://example.test"}']) {
    assert.deepEqual(oauthReturn(raw), { target: '/dashboard', sessionOnly: true });
  }
});

test('API errors accept the plain Go error format and nested messages', () => {
  assert.equal(accountError({ response: { data: { error: 'message' } } }, 'fallback'), 'message');
  assert.equal(accountError({ response: { data: { error: { message: 'message' } } } }, 'fallback'), 'message');
  assert.equal(accountError(null, 'fallback'), 'fallback');
});

test('registration errors name the failing step instead of exposing server details', () => {
  const failure = (status, message) => ({ response: { status, data: { error: { message } } } });
  assert.equal(registrationIssue(failure(502, 'could not send verification email, please retry'), 'send'), 'auth.delivery_failed');
  assert.equal(registrationIssue(failure(409, 'email already registered'), 'register'), 'auth.email_taken');
  assert.equal(registrationIssue(failure(400, 'invalid or expired verification code'), 'register'), 'auth.code_expired');
  assert.equal(registrationIssue(failure(400, 'invalid or disabled team join code'), 'register'), 'auth.team_rejected');
  assert.equal(registrationIssue(failure(403, 'email domain is not in the allowed list'), 'send'), 'auth.email_blocked');
  assert.equal(registrationIssue(failure(429, 'rate limited'), 'send'), 'auth.wait_to_retry');
  assert.equal(registrationIssue(failure(500, 'internal details'), 'register'), 'common.action_failed');
  assert.equal(registrationIssue(new Error('offline'), 'register'), 'common.network_error');
});
