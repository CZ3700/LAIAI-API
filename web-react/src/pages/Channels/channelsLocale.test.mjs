import { readFileSync, readdirSync } from 'node:fs';
import assert from 'node:assert/strict';
import test from 'node:test';
import i18next from 'i18next';
import ts from 'typescript';
import { toDisplayLocale, uiLanguages } from '../../utils/language.ts';
import { activateWithKeyboard, localizedQuotaError, matchesProviderName, quotaOrder } from './channelLabels.ts';
import { circuitAction, circuitObservation, resetBody } from './channelCircuits.ts';
import { localizedBalanceCheck, localizedBillingFormula, localizedDiscountIdentity, traceRate } from './components/billingTraceLabels.ts';

const read = file => readFileSync(new URL(file, import.meta.url), 'utf8');
const labels = lang => JSON.parse(read('./locales/' + lang + '.json'));
const fields = value => [...value.matchAll(/\{\{(\w+)\}\}/g)].map(match => match[1]).sort();
const pages = ['./', './components/'].flatMap(dir => readdirSync(new URL(dir, import.meta.url))
  .filter(file => /\.tsx?$/.test(file)).map(file => dir + file));
const sources = pages.map(file => ts.createSourceFile(file, read(file), ts.ScriptTarget.Latest, true));
const resources = Object.fromEntries(uiLanguages.map(language => [language, {
  translation: JSON.parse(read('../../locales/' + language + '.json')),
  model_marketplace: JSON.parse(read('../Plugins/ModelMarketplace/locales/' + language + '.json')),
  console: { ui_channels: labels(language) },
}]));
const at = node => {
  const source = node.getSourceFile();
  return source.fileName + ':' + (source.getLineAndCharacterOfPosition(node.getStart()).line + 1);
};

test('Channel dictionaries keep all labels and interpolation parameters in every UI language', () => {
  const zh = labels('zh');
  for (const language of uiLanguages) {
    const local = labels(language);
    assert.deepEqual(Object.keys(local).sort(), Object.keys(zh).sort(), language);
    for (const [key, value] of Object.entries(local)) {
      const description = language + '/' + key;
      assert.ok(typeof value === 'string' && value.trim(), description);
      assert.deepEqual(fields(value), fields(zh[key]), description);
      if (!['zh', 'zh-TW', 'ja'].includes(language)) assert.doesNotMatch(value, /\p{Script=Han}/u, description);
    }
  }
});

test('Channel screens translate visible labels, excluding wire values and example payloads', () => {
  const issues = [];
  for (const source of sources) {
    function visit(node) {
      const parent = node.parent;
      if (ts.isCallExpression(node) && node.expression.getText() === 't') return;
      if ((ts.isStringLiteralLike(node) || ts.isJsxText(node) || ts.isTemplateExpression(node)) &&
        /\p{Script=Han}/u.test(node.text ?? node.head?.text ?? '')) {
        const visible = ts.isJsxText(node) || ts.isJsxAttribute(parent) ||
          (ts.isPropertyAssignment(parent) && ['label', 'message', 'title', 'description'].includes(parent.name.getText())) ||
          (ts.isCallExpression(parent) && parent.expression.getText().startsWith('message.'));
        if (visible) issues.push(at(node));
      }
      ts.forEachChild(node, visit);
    }
    visit(source);
  }
  assert.deepEqual(issues.slice(0, 10), [], issues.length + ' untranslated labels');
});

test('Static translation calls resolve in every language and supply the required parameters', () => {
  const dictionaries = Object.values(resources).map(pack => ({
    ...pack.translation, ...pack.console, model_marketplace: pack.model_marketplace,
  }));
  function visit(node) {
    if (ts.isCallExpression(node) && ['t', 'i18n.t'].includes(node.expression.getText()) &&
        node.arguments[0] && ts.isStringLiteralLike(node.arguments[0])) {
      const [key, options] = node.arguments;
      const values = dictionaries.map(dict => key.text.split(/[.:]/).reduce((value, part) => value?.[part], dict));
      assert.ok(values.every(value => typeof value === 'string'), at(key) + ' missing ' + key.text);
      const params = options && ts.isObjectLiteralExpression(options) ? options.properties.map(p => p.name?.getText()) : [];
      for (const name of fields(values[0])) assert.ok(params.includes(name), at(key) + ' missing ' + name);
    }
    ts.forEachChild(node, visit);
  }
  for (const source of sources) visit(source);
});

test('Switching language resolves shared and channel-specific labels without replacing interpolation data', async () => {
  const i18n = i18next.createInstance();
  await i18n.init({ lng: 'zh', resources, fallbackLng: false, fallbackNS: 'console', interpolation: { escapeValue: false } });
  const t = i18n.getFixedT(null);
  const parent = { source: 'local', config_id: 8, revision: 17, is_melted: false, observed_at: '2026-01-05T12:34:56Z' };
  const sub = { ...parent, config_id: 26, revision: 4, is_melted: true };
  const row = { channel_id: 12, channel_meltdown: parent, sub_channels: [sub] };
  for (const language of [...uiLanguages, 'zh']) {
    await i18n.changeLanguage(language);
    const local = resources[language].console.ui_channels;
    assert.equal(t('ui_channels.enter_config_name'), local.enter_config_name);
    assert.equal(t('common.save'), resources[language].translation.common.save);
    assert.equal(matchesProviderName('火山引擎', t('models.sys_names.volcengine'), language, t), true);
    assert.equal(matchesProviderName('火山引擎', '火山', language, t), true);
    assert.equal(matchesProviderName('兼容', local.compatible, language, t), true, language);
    assert.equal(matchesProviderName('官方', local.official, language, t), true, language);
    assert.equal(matchesProviderName('官方服务 A&B', 'A&B', language, t), true);
    assert.equal(matchesProviderName('Custom A&B', 'custom', language, t), true);
    assert.equal(matchesProviderName('Custom A&B', 'volcengine', language, t), false);
    assert.ok(t('ui_channels.model_linked', { channel: '客户分组 A&B' }).includes('客户分组 A&B'));
    assert.equal(localizedQuotaError(t, '日额度不能大于周额度'), quotaOrder(t, 'day', 'week'));
    assert.ok(quotaOrder(t, 'day', 'week').includes(local.quota_day));
    assert.ok(quotaOrder(t, 'day', 'week').includes(local.quota_week));
    assert.equal(localizedQuotaError(t, '月额度不能小于 -1'), local.invalid_quota);
    assert.equal(localizedQuotaError(t, 'Custom error 42'), 'Custom error 42');
    assert.equal(circuitAction(t), local.refresh_circuit);
    assert.equal(circuitAction(t, row), local.reset_open);
    assert.equal(circuitObservation(t), local.circuit_unknown);
    assert.ok(circuitObservation(t, row, toDisplayLocale(language)).startsWith(local.local_node + ' · '));
    assert.deepEqual(resetBody(row, parent), { config_id: 0, expected_revision: 17 });
    assert.deepEqual(resetBody(row, sub), { config_id: 26, expected_revision: 4 });
  }
});

test('Icon actions, switches and option groups have names, and interactive tags support the keyboard', () => {
  const missing = [];
  for (const source of sources) {
    function visit(node) {
      if (ts.isJsxSelfClosingElement(node) || ts.isJsxOpeningElement(node)) {
        const attrs = node.attributes.properties.map(attr => attr.name?.getText());
        const tag = node.tagName.getText();
        const iconOnly = tag === 'Button' && ts.isJsxSelfClosingElement(node) && attrs.includes('icon');
        const emptyButton = tag === 'button' && ts.isJsxSelfClosingElement(node);
        const role = node.attributes.properties.find(attr => attr.name?.getText() === 'role');
        if ((iconOnly || emptyButton || tag === 'Switch' || tag === 'Segmented') && !attrs.includes('aria-label')) missing.push(at(node));
        if (tag === 'ChannelOptions' && !attrs.includes('label')) missing.push(at(node));
        if (role?.initializer?.text === 'button' && !(attrs.includes('tabIndex') && attrs.includes('onKeyDown'))) missing.push(at(node));
      }
      ts.forEachChild(node, visit);
    }
    visit(source);
  }
  assert.deepEqual(missing.slice(0, 10), [], missing.length + ' inaccessible actions');
});

test('Keyboard activation respects nested controls, handled events and repeated keys', () => {
  let clicks = 0;
  let prevented = 0;
  const target = { click: () => { clicks += 1; } };
  const event = { key: 'Enter', target, currentTarget: target, preventDefault: () => { prevented += 1; } };
  activateWithKeyboard(event);
  activateWithKeyboard({ ...event, key: ' ' });
  activateWithKeyboard({ ...event, target: {} });
  activateWithKeyboard({ ...event, repeat: true });
  activateWithKeyboard({ ...event, defaultPrevented: true });
  activateWithKeyboard({ ...event, key: 'Escape' });
  assert.equal(clicks, 2);
  assert.equal(prevented, 2);
});

test('Billing trace labels preserve names, unknown server text and every reported decimal place', async () => {
  const i18n = i18next.createInstance();
  await i18n.init({ resources, fallbackNS: 'console', fallbackLng: false, interpolation: { escapeValue: false } });
  for (const language of uiLanguages) {
    const t = i18n.getFixedT(language);
    const balance = { balance: '$1.0000', hold: '$2.000000' };
    const insufficient = t('ui_channels.balance_below_hold', balance);
    assert.equal(localizedBalanceCheck(t, '钱包余额 ($1.0000) 低于预扣冻结 ($2.000000)，线上将被余额不足拦截。'), insufficient);
    assert.equal(localizedBalanceCheck(t, '余额 $1.0000 低于预扣冻结 $2.000000，线上将触发余额不足拦截。'), insufficient);
    assert.equal(localizedBalanceCheck(t, '余额 $1.0000 覆盖预扣冻结 $0.050000，放行进入上游转发。'),
      t('ui_channels.balance_covers_hold', { ...balance, hold: '$0.050000' }));
    assert.equal(localizedDiscountIdentity(t, '真实用户 Demo 甲 (分组: A&B, 折扣: 0.8575x)'),
      t('ui_channels.trace_user', { name: 'Demo 甲', group: 'A&B', rate: '0.8575' }));
    assert.equal(localizedDiscountIdentity(t, '用户等级: VIP A (折扣: 1x) [手动折率: 0.25x]'),
      t('ui_channels.trace_user_level', { level: 'VIP A', rate: '1' }) + ' · ' + t('ui_channels.trace_manual_rate', { rate: '0.25' }));
    assert.equal(localizedDiscountIdentity(t, '默认标准用户 (1.0x)'), t('ui_channels.trace_standard_user', { rate: '1.0' }));
    assert.ok(localizedBillingFormula(t, '预扣冻结: 2.000000 USD').includes('2.000000 USD'));
    assert.ok(localizedBillingFormula(t, '有效折扣率 = 0.8575x').includes('0.8575x'));
    for (const localize of [localizedBalanceCheck, localizedBillingFormula, localizedDiscountIdentity]) {
      assert.equal(localize(t, '系统返回的自定义信息'), '系统返回的自定义信息');
    }
  }
  assert.equal(traceRate('最终折扣倍率 = 0.8575x', 0.8575), '0.8575');
  assert.equal(traceRate('时段倍率 = 1.0000x', 1), '1.0000');
  assert.equal(traceRate('', 1.06789), '1.06789');
});
