import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import test from 'node:test';
import { createInstance } from 'i18next';
import ts from 'typescript';
import { normalizeLanguage, resolveContentLang, uiLanguages } from '../../utils/language.ts';

const read = name => readFileSync(new URL(name, import.meta.url), 'utf8');
const dictionaries = Object.fromEntries(uiLanguages.map(lang => [lang, {
  translation: JSON.parse(read('../../locales/' + lang + '.json')),
  console: {
    ui_admin: JSON.parse(read('./locales/' + lang + '.json')),
    ui_shared: JSON.parse(read('../Shared/locales/' + lang + '.json')),
  },
}]));
const pages = readdirSync(new URL('./', import.meta.url))
  .filter(name => name.endsWith('.tsx') || name.endsWith('.ts'))
  .map(file => ts.createSourceFile(file, read('./' + file), ts.ScriptTarget.Latest, true));
const slots = text => [...text.matchAll(/\{\{(\w+)\}\}/g)].map(match => match[1]).sort();
const original = dictionaries.zh.console.ui_admin;

test('all admin locales contain the same keys, values, interpolation fields and inline code markers', () => {
  for (const lang of uiLanguages) {
    const translations = dictionaries[lang].console.ui_admin;
    assert.deepEqual(Object.keys(translations).sort(), Object.keys(original).sort(), lang);
    for (const [key, value] of Object.entries(translations)) {
      const item = lang + ': ' + key;
      assert.ok(typeof value === 'string' && value.trim(), item);
      assert.deepEqual(slots(value), slots(original[key]), item);
      assert.deepEqual(value.match(/<\/?cmd>/g), original[key].match(/<\/?cmd>/g), item);
      if (!['zh', 'zh-TW', 'ja'].includes(lang)) assert.doesNotMatch(value, /\p{Script=Han}/u, item);
    }
  }
});

test('translations resolve via the console namespace on every language switch, including the Volc namespace label', async () => {
  const i18n = createInstance();
  await i18n.init({
    lng: 'zh', resources: { ...dictionaries, zhTW: dictionaries['zh-TW'] }, fallbackLng: false,
    defaultNS: 'translation', ns: ['translation', 'console'], fallbackNS: 'console',
    interpolation: { escapeValue: false },
  });
  for (const lang of uiLanguages) {
    await i18n.changeLanguage(normalizeLanguage(lang));
    for (const [key, value] of Object.entries(dictionaries[lang].console.ui_admin)) {
      const params = Object.fromEntries(slots(value).map(slot => [slot, '[' + slot + ']']));
      assert.equal(i18n.t('ui_admin.' + key, params), value.replace(/\{\{(\w+)\}\}/g, '[$1]'), lang + '/' + key);
    }
    const ns = 'asset_manager_intl';
    assert.equal(i18n.t('volc_assets.config_saved', { replace: { ns } }),
      dictionaries[lang].translation.volc_assets.config_saved.replace('{{ns}}', ns));
  }
});

test('Intl receives language tags rather than internal i18next aliases', () => {
  for (const lang of uiLanguages) {
    assert.doesNotThrow(() => new Intl.NumberFormat(resolveContentLang(normalizeLanguage(lang))));
  }
  for (const source of pages) {
    assert.doesNotMatch(source.text, /toLocaleString\((?:adminI18n|i18n)\.(?:resolvedLanguage|language)/, source.fileName);
  }
});

test('admin pages use translatable labels and defer localized text until render or interaction', () => {
  const issues = [];
  const referenced = new Set();
  const sharedKeys = new Set();
  for (const source of pages) {
    function visit(node, inFunction = false) {
      const issue = reason => issues.push(source.fileName + ':' +
        (source.getLineAndCharacterOfPosition(node.getStart(source)).line + 1) + ' ' + reason);
      if (ts.isCallExpression(node) && /^(?:adminI18n\.)?t$/.test(node.expression.getText(source))) {
        if (!inFunction) issue('translation at import time');
        const first = node.arguments[0];
        if (ts.isStringLiteralLike(first) && !first.text.startsWith('ui_admin.')) sharedKeys.add(first.text);
        // Existing i18next fallbacks can contain source-language copy.
        visit(first, inFunction);
        for (const argument of node.arguments.slice(1)) {
          if (ts.isStringLiteralLike(argument)) continue;
          if (ts.isObjectLiteralExpression(argument)) {
            for (const property of argument.properties) {
              if (property.name?.getText(source) !== 'defaultValue') visit(property, inFunction);
            }
          } else {
            visit(argument, inFunction);
          }
        }
        return;
      }
      if (ts.isStringLiteralLike(node) && node.text.startsWith('ui_admin.')) {
        const key = node.text.slice('ui_admin.'.length);
        if (!Object.hasOwn(original, key)) issue('missing ' + key);
        referenced.add(key);
      }
      if ((ts.isStringLiteralLike(node) || ts.isJsxText(node) || ts.isTemplateLiteralToken(node))
        && /\p{Script=Han}/u.test(node.getText(source))) issue('untranslated text');
      if (ts.isJsxSelfClosingElement(node) && node.tagName.getText(source) === 'Button') {
        const names = node.attributes.properties.filter(ts.isJsxAttribute).map(attr => attr.name.getText(source));
        if (names.includes('icon') && !names.includes('aria-label')) issue('unnamed icon button');
      }
      ts.forEachChild(node, child => visit(child, inFunction || ts.isFunctionLike(node)));
    }
    visit(source);
  }
  for (const lang of uiLanguages) {
    for (const key of sharedKeys) {
      const lookup = pack => key.split('.').reduce((current, part) => current?.[part], pack);
      const label = lookup(dictionaries[lang].translation) ?? lookup(dictionaries[lang].console);
      if (typeof label !== 'string' || !label.trim()) issues.push(lang + ' missing shared key ' + key);
    }
  }
  assert.deepEqual(issues, []);
  assert.deepEqual(Object.keys(original).filter(key => !referenced.has(key)), []);
});

test('editing a policy or credentials survives language changes without reloading server settings', () => {
  for (const name of ['PolicySettingsPanel', 'RuntimeSettingsForm', 'Settings', 'VolcAssetPage']) {
    const source = read('./' + name + '.tsx');
    assert.match(source, /useAdminFormLanguage\(/);
    assert.doesNotMatch(source, /\}, \[[^\]]*\b(?:t|zh|language|i18n)\b[^\]]*\]\);/);
  }
  assert.match(read('./VolcAssetPage.tsx'), /t\('volc_assets.config_saved', \{ replace: \{ ns: assetNS \} \}\)/);
});

test('user editor ignores superseded requests and keeps validated tab fields mounted', () => {
  const source = read('./UsersOrgsPage.tsx');
  const editor = source.slice(source.indexOf('const openEditUser ='), source.indexOf('const handleSaveForm ='));
  assert.ok(editor.includes('editQuery.current.begin()'), 'each user must have a fresh detail query');
  assert.ok(editor.includes('if (signal.aborted) return;'), 'ignore a late response after closing or switching users');
  assert.ok(editor.includes('editQuery.current.dispose()'), 'returning to the list cancels the pending request');
  for (const tab of ['basicTab', 'bindTab', 'paymentTab']) {
    const config = source.slice(source.indexOf('const ' + tab + ' ='));
    assert.match(config.slice(0, config.indexOf('children:')), /forceRender: true/, tab);
  }
});

test('a long UID can shrink without compressing the localized copy button', () => {
  const page = read('./UsersOrgsPage.tsx');
  const uid = page.match(/<Space\.Compact className="admin-uid-copy"[^]*?<\/Space\.Compact>/)?.[0] || '';
  assert.match(uid, /<Input .*readOnly/);
  assert.match(uid, /aria-label=\{t\('common.copy'\).*t\('users.uid'\)/);
  assert.match(uid, /await copyToClipboard/);
  assert.match(uid, /t\('tokens.copy_failed'\)/);
  const css = read('./adminForms.css');
  assert.match(css, /\.admin-uid-copy > \.ant-input\s*\{[^}]*min-width:\s*0/);
  assert.match(css, /\.admin-uid-copy > \.ant-btn[^{]*\{[^}]*flex:\s*0 0 auto;[^}]*white-space:\s*nowrap/);
});

test('the Ark balance refusal matches the server message exactly and leaves session errors global', () => {
  const page = read('./ArkMonitorPage.tsx');
  assert.equal(original.runtime_balance_required, '组织钱包可用余额必须大于 0 才允许启用接入点');
  assert.match(page, /reason === source\?\.default\.runtime_balance_required/);
  assert.match(page, /if \(response\.status === 401\) return/);
  assert.doesNotMatch(page, /skipErrorHandler/);
});
