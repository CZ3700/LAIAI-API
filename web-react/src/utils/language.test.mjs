import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  availableLanguages, isTextModelType, localizeClassificationName, localizeGroupName, normalizeLanguage, preferredLanguage,
  resolveContentLang, uiLanguages,
} from './language.ts';

const locales = ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi'];

test('Old Chat labels and new text model types share one localized category across views', () => {
  const names = ['文本', '文本', 'LLM', 'Texto', 'Texto', 'テキスト', '텍스트', 'ข้อความ', 'Văn bản'];
  for (const [index, locale] of locales.entries()) {
    const data = JSON.parse(readFileSync(new URL('../locales/' + locale + '.json', import.meta.url)));
    const t = key => key.split('.').reduce((obj, part) => obj[part], data);
    for (const name of ['对话', '聊天', '對話', 'Chat', 'LLM', '文本', 'Text']) {
      assert.equal(localizeClassificationName({ name, name_en: 'Chat' }, locale, t), names[index]);
      assert.equal(localizeClassificationName({ name }, locale, t), names[index]);
    }
    assert.equal(localizeClassificationName({ name_en: 'Chat' }, locale, t), names[index]);
    for (const key of ['logs.type_chat', 'task_logs.chat', 'channels.simulator.chat']) {
      assert.equal(t(key), names[index]);
    }
  }
  for (const name of ['文本向量', 'text-to-video', 'Text Embedding', 'ChatGPT', '图片', '']) {
    assert.equal(isTextModelType(name), false);
  }
});

test('Explicit language choice wins across routes, while site restrictions still apply', () => {
  assert.deepEqual(uiLanguages, locales);
  assert.deepEqual(availableLanguages({}), locales);
  for (const lang of locales) {
    const target = preferredLanguage({ default_language: 'zh' }, lang);
    assert.equal(resolveContentLang(target), lang);
  }
  const limited = { supported_languages: ['zhTW', 'pt-BR', 'pt', 'invalid'], default_language: 'pt' };
  assert.deepEqual(availableLanguages(limited), ['zh-TW', 'pt']);
  assert.equal(preferredLanguage(limited, 'zh-Hant-TW'), 'zhTW');
  assert.equal(preferredLanguage(limited, 'en'), 'pt');
  assert.equal(preferredLanguage({ ...limited, enable_multilingual: false }, 'zhTW'), 'pt');
  assert.equal(normalizeLanguage('ES_mx'), 'es');
  assert.equal(normalizeLanguage('ko-KR'), 'ko');
  assert.equal(normalizeLanguage('xx'), 'zh');
});

function manifest(dictionary, path = '', out = {}) {
  for (const [name, value] of Object.entries(dictionary)) {
    if (typeof value === 'object') manifest(value, path + name + '.', out);
    else {
      assert.equal(typeof value, 'string');
      out[path + name] = [
        value.trim().length > 0,
        ...(value.match(/{{[^}]+}}|\$\{[^}]+\}|%[sd]/g) || []).sort(),
      ];
    }
  }
  return out;
}

for (const folder of ['locales', 'pages/Plugins/ModelMarketplace/locales', 'pages/Plugins/DocsApi/locales']) {
  test(folder + ' provides each key and variable in every new language', () => {
    const read = lang => manifest(JSON.parse(readFileSync(new URL('../' + folder + '/' + lang + '.json', import.meta.url))));
    const base = read('en');
    for (const lang of locales.slice(3)) {
      const pack = read(lang);
      for (const [name, shape] of Object.entries(base)) {
        assert.deepEqual(pack[name], shape, lang + ' ' + name);
      }
    }
  });
}

test('Default routing labels follow the UI, custom group IDs remain usable', () => {
  const group = { name: 'alpha', display_name: '测试', display_name_en: 'Testing' };
  assert.equal(localizeGroupName(group, 'zh', '默认分组'), '测试');
  assert.equal(localizeGroupName(group, 'ko', '기본 그룹'), 'Testing');
  assert.equal(localizeGroupName({ ...group, is_default: true }, 'ko', '기본 그룹'), '기본 그룹');
  assert.equal(localizeGroupName({ ...group, display_name_en: '' }, 'ja', '既定'), 'alpha');
});
