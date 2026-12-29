import test from 'node:test';
import assert from 'node:assert/strict';
import { needsVerification, verifyAndCreate } from './tokenVerification.ts';

test('only VERIFICATION_REQUIRED starts a creation challenge', () => {
  const response = { status: 403, data: { code: 'VERIFICATION_REQUIRED' } };
  assert.equal(needsVerification({ response }), true);
  assert.equal(needsVerification({ response: { ...response, status: 401 } }), false);
  assert.equal(needsVerification({ response: { status: 403, data: { error: 'api key limit reached' } } }), false);
});

test('verification submits one proof and creates once, preserving password whitespace and leading TOTP zeros', async () => {
  for (const [proof,expected] of [
    [{ method: 'password', value: ' space ' }, { password: ' space ' }],
    [{ method: 'totp', value: ' 001234 ' }, { totp_code: '001234' }],
  ]) {
    const calls = [];
    const result = await verifyAndCreate(proof, async body => {
      calls.push(body);
      return { token: 'verified' };
    }, async headers => {
      calls.push(headers);
      return { id: 88 };
    });
    assert.deepEqual(calls, [expected, { 'X-Secure-Verify': 'verified' }]);
    assert.deepEqual(result, { id: 88 });
  }
});

test('failed or interrupted verification never creates a key, and create failures never auto-retry', async () => {
  const proof = { method: 'password', value: 'value' };
  let calls = 0;
  const create = async () => { calls++; throw new Error('interrupted'); };
  await assert.rejects(verifyAndCreate(proof, async () => ({}), create));
  await assert.rejects(verifyAndCreate(proof, async () => { throw new Error('invalid'); }, create));
  assert.equal(calls, 0);
  await assert.rejects(verifyAndCreate(proof, async () => ({ token: 'verified' }), create));
  assert.equal(calls, 1);
});
