import test from 'node:test';
import assert from 'node:assert/strict';
import { setupDetails, recoveryCodes } from './profileVerification.ts';

test('authenticator setup uses otpauth_uri and supports manual entry', () => {
  assert.deepEqual(setupDetails({ secret: 'example', otpauth_uri: 'otpauth://totp/example' }), {
    secret: 'example', uri: 'otpauth://totp/example',
  });
  assert.equal(setupDetails({ secret: 'example' }).secret, 'example');
  assert.throws(() => setupDetails({}));
});

test('both enable and renewal require usable, single-use recovery codes', () => {
  const backup_codes = ['sample-one', 'sample-two'];
  assert.deepEqual(recoveryCodes({ enabled: true, backup_codes }), backup_codes);
  assert.deepEqual(recoveryCodes({ backup_codes }), backup_codes);
  assert.throws(() => recoveryCodes({ enabled: true }));
  assert.throws(() => recoveryCodes({ backup_codes: [''] }));
});
