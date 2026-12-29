import assert from 'node:assert/strict';
import test from 'node:test';
import { uiLanguages } from '../../utils/language.ts';
import { currencyCopy } from './currencyCopy.ts';
import { notificationCopy } from './notificationCopy.ts';

test('notification and currency labels are available in every console language', () => {
  for (const lookup of [notificationCopy, currencyCopy]) {
    const keys = Object.keys(lookup('en')).sort();
    assert.equal(new Set(uiLanguages.map(lookup)).size, uiLanguages.length);
    for (const lang of uiLanguages) {
      const copy = lookup(lang);
      assert.deepEqual(Object.keys(copy).sort(), keys);
      for (const message of Object.values(copy)) assert.ok(message.trim(), lang);
    }
  }
});
