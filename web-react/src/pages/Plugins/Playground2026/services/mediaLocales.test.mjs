import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';

const files = ['Images', 'Videos', 'Audios', 'Chats', 'ImageEditor', 'VideoEnhance'].map(name => 'views/' + name + 'View.tsx');
const root = new URL('../', import.meta.url);
const read = name => readFileSync(new URL(name, root), 'utf8');
for (const item of readdirSync(new URL('media/', root))) {
  if (/\.tsx?$/.test(item)) files.push('media/' + item);
}
const dictionary = lang => JSON.parse(read('media/locales/' + lang + '.json'));

test('studio media controls use translated labels, including dynamic choices', () => {
  const keys = new Set(('work session upload favorites stage gallery text2video image2video first_last_frame reference edit extend ' +
    'tts generate transcribe score rain guitar electronic podcast system assistant user low medium high off ' +
    'billingError insufficientQuota rateLimit networkError permissionDenied cannotCancel move prompt mark fill erase crop_expand upscale interactive split_layers remove_bg').split(' '));
  for (const name of files) {
    const source = read(name);
    for (const [, key] of source.matchAll(/['"](?:studio:)?media\.(\w+)['"]/g)) keys.add(key);
    assert.doesNotMatch(source, />\s*[\p{Script=Han}]+/u, name + ' has an untranslated label');
  }
  const en = dictionary('en');
  for (const key of keys) assert.ok(en[key], key);
});

test('all media dictionaries have matching interpolation names and no empty labels', () => {
  const en = dictionary('en');
  const slots = value => value.match(/{{[^}]+}}/g)?.sort();
  for (const lang of ['zh', 'zh-TW', 'es', 'pt', 'ja', 'ko', 'th', 'vi']) {
    const actual = dictionary(lang);
    assert.deepEqual(Object.keys(actual).sort(), Object.keys(en).sort(), lang);
    for (const [key, value] of Object.entries(en)) {
      assert.ok(actual[key].trim(), lang + '.' + key);
      assert.deepEqual(slots(actual[key]), slots(value), lang + '.' + key);
    }
  }
});
