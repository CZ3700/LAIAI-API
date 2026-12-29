import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import test from 'node:test';
import { STORAGE_PROVIDERS, storageCity } from '../components/Storage/providers.ts';

const locales = ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi'];
const sections = ['Admin', 'Admin/Marketing', 'Channels', 'Logs', 'Models', 'Shared'];
const root = new URL('../', import.meta.url);
const read = name => readFileSync(new URL(name, root), 'utf8');
const load = (section, locale) => JSON.parse(read('pages/' + section + '/locales/' + locale + '.json'));
const args = text => [...text.matchAll(/{{\s*([^{}]+?)\s*}}/g)].map(match => match[1]).sort();

test('all console locales provide the same nonempty messages and interpolation arguments', () => {
  for (const section of sections) {
    const source = load(section, 'en');
    for (const lang of locales) {
      const dict = load(section, lang);
      assert.deepEqual(Object.keys(dict).sort(), Object.keys(source).sort(), section + '/' + lang);
      for (const [key, text] of Object.entries(dict)) {
        const id = [section, lang, key].join('/');
        assert.equal(typeof text, 'string', id);
        assert.ok(text.trim(), id);
        assert.deepEqual(args(text), args(source[key]), id);
      }
    }
  }
});

test('static console messages and object storage regions resolve, including shared dialogs', () => {
  const keys = new Set(sections.flatMap(section => Object.keys(load(section, 'en'))
    .map(key => 'ui_' + section.split('/').at(-1).toLowerCase() + '.' + key)));
  const missing = new Set();
  for (const path of readdirSync(root, { recursive: true })) {
    if (!/\.tsx?$/.test(path)) continue;
    for (const [, key] of read(path).matchAll(/['"](ui_[a-z]+\.[\w.]*[a-zA-Z0-9])['"]/g)) {
      if (!keys.has(key)) missing.add(path + ' ' + key);
    }
  }
  for (const vendor of STORAGE_PROVIDERS) {
    for (const { region } of vendor.allRegions) {
      const key = 'ui_shared.city_' + storageCity(region);
      if (!keys.has(key)) missing.add(key);
    }
  }
  assert.deepEqual([...missing], []);
});
