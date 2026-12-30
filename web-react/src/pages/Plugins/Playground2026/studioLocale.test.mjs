import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync, readdirSync } from 'node:fs';
import ts from 'typescript';
import i18next from 'i18next';
import { uiLanguages } from '../../../utils/language.ts';
import * as duration from '../components/scheme/duration.ts';

const read = name => readFileSync(new URL(name, import.meta.url), 'utf8');
const sections = ['shell', 'admin', 'composer', 'ideas', 'library', 'media', 'params', 'presets'];
const dictionary = lang => Object.fromEntries(sections.map(name =>
  [name, JSON.parse(read(name + '/locales/' + lang + '.json'))]));
const dictionaries = Object.fromEntries(uiLanguages.map(lang => [lang, dictionary(lang)]));
const schemes = read('../../../../../core/internal/playground/schemes.go');

test('all studio sections load nine complete dictionaries with the same placeholders', () => {
  const params = text => text.match(/\{\{[^{}]+\}\}/g)?.sort() || [];
  for (const [lang, dict] of Object.entries(dictionaries)) {
    for (const section of sections) {
      const base = dictionaries.zh[section];
      const data = dict[section];
      assert.deepEqual(Object.keys(data).sort(), Object.keys(base).sort(), lang + '.' + section);
      for (const [key, value] of Object.entries(base)) {
        const label = [lang, section, key].join('.');
        assert.ok(data[key].trim(), label);
        assert.deepEqual(params(data[key]), params(value), label);
      }
    }
  }
  for (const file of readdirSync(new URL('./', import.meta.url), { recursive: true })) {
    if (!/\.tsx?$/.test(file)) continue;
    for (const [, section, key] of read(file).matchAll(/['"](?:studio:)?(shell|admin|composer|ideas|media|library|params)\.(\w+)['"]/g)) {
      assert.ok(dictionaries.zh[section][key], file + ' ' + section + '.' + key);
    }
  }
});

test('default inspiration cards are matched on the exact id, label and prompt from Go', () => {
  const originals = {};
  for (const [, id, label, prompt] of schemes.matchAll(/\{ID: "(p\d+)", Label: "([^"]+)", Modality: "\w+", Prompt: "([^"]+)"\}/g)) {
    originals[id] = label;
    originals[id + 'Text'] = prompt;
  }
  assert.ok(Object.keys(originals).length > 0);
  assert.deepEqual(dictionaries.zh.ideas, originals);
});

test('the localized preset names cover every official Go scheme and match only its original label', () => {
  const defaults = schemes.split('func OfficialSchemes17()')[1].split('func BuiltinSchemes()')[0];
  const entries = Array.from(defaults.matchAll(/ID:\s*"([^"]+)",\s*Name:\s*"([^"]+)"/g),
    ([, id, title]) => [id.replaceAll('.', '_'), title]);
  assert.ok(entries.length >= 24);
  assert.deepEqual(dictionaries.zh.presets, Object.fromEntries(entries));
});

test('scheme options and hints track the active language without altering custom labels', async () => {
  const i18n = i18next.createInstance();
  const resources = Object.fromEntries(uiLanguages.map(lang => [lang, { studio: dictionaries[lang] }]));
  await i18n.init({ lng: 'zh', resources, fallbackLng: false, interpolation: { escapeValue: false } });
  const utils = {};
  const { outputText } = ts.transpileModule(read('../components/scheme/schemeParamUtils.ts'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  });
  new Function('exports', 'require', outputText)(utils, path => path === './duration' ? duration : { __esModule: true, default: i18n });
  const defaults = schemes.split('\n').filter(line => line.includes('{Key: ') && line.includes('Label: '));
  assert.ok(defaults.length > 10);
  for (const lang of uiLanguages) {
    await i18n.changeLanguage(lang);
    const params = dictionaries[lang].params;
    for (const line of defaults) {
      const key = line.match(/Key: "([^"]+)"/)?.[1];
      const label = line.match(/Label: "([^"]+)"/)?.[1];
      const hint = line.match(/Hint: "([^"]+)"/)?.[1];
      const spec = { key, label, hint };
      if (lang !== 'zh') {
        assert.ok(Object.values(params).includes(utils.formatParamLabel(spec)), lang + ' ' + label);
        if (hint) assert.ok(Object.values(params).includes(utils.formatParamHint(spec)), lang + ' ' + hint);
      }
    }
    const custom = { key: 'quality', label: 'Studio A', hint: 'Custom A' };
    assert.equal(utils.formatParamLabel(custom), custom.label);
    assert.equal(utils.formatParamHint(custom), custom.hint);
    assert.equal(utils.formatChoiceLabel({ key: 'n' }, 2), params.count_image_plural.replace('{{count}}', '2'));
    assert.equal(utils.formatChoiceLabel({ key: 'duration' }, -1), params.opt_auto);
  }
});
