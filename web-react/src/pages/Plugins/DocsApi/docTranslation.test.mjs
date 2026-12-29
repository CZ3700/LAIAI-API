import assert from 'node:assert/strict';
import test from 'node:test';
import { mergeDocumentTranslations, translateDocument } from './docTranslation.ts';

const source = {
  id: 42, is_dir: 0, title: '入门', content: '正文',
  translations: { ja: { title: '既存', content: '既存の内容' }, fr: { title: 'Autre' } },
};

test('all visible languages use the server translation contract, excluding the source', async () => {
  const calls = [];
  const translations = await translateDocument(source, async (text, lang) => {
    calls.push([text, lang]);
    return lang + text;
  });
  assert.deepEqual(Object.keys(translations), ['zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi']);
  assert.equal(calls.length, 16);
  assert.deepEqual(translations.th, { title: 'th入门', content: 'th正文' });
  assert.equal(source.translations.ja.title, '既存');
});

test('folder translations never send stale body text or clear existing localized bodies', async () => {
  const directory = { ...source, is_dir: 1 };
  const translations = await translateDocument(directory, async text => {
    assert.equal(text, '入门');
    return 'translated';
  });
  assert.deepEqual(mergeDocumentTranslations(directory, directory, translations).translations.ja,
    { title: 'translated', content: '既存の内容' });
});

test('manual changes during translation win per field, including a newly added locale', () => {
  const editing = { ...source, translations: {
    ...source.translations, ja: { ...source.translations.ja, title: '編集中' }, es: { title: 'Manual' },
  } };
  const update = { ja: { title: '生成', content: '更新済み' }, es: { title: 'Inicio', content: 'Texto' } };
  const result = mergeDocumentTranslations(source, editing, update);
  assert.deepEqual(result.translations.ja, { title: '編集中', content: '更新済み' });
  assert.deepEqual(result.translations.es, { title: 'Manual', content: 'Texto' });
  assert.deepEqual(result.translations.fr, { title: 'Autre' });
  assert.equal(editing.translations.ja.content, '既存の内容');
});

test('switching article, changing source or closing the editor discards stale translations', () => {
  for (const next of [null, { ...source, id: 1 }, { ...source, content: '修改' }, { ...source, title: '修改' }]) {
    assert.equal(mergeDocumentTranslations(source, next, { en: { title: 'Old' } }), next);
  }
});

test('leaving the editor stops the remaining translation requests', async () => {
  const controller = new AbortController();
  let calls = 0;
  await assert.rejects(translateDocument(source, async () => {
    calls++;
    controller.abort();
    return 'ok';
  }, controller.signal), { name: 'AbortError' });
  assert.equal(calls, 1);
});

test('empty upstream replies are never announced as successful translations', async () => {
  for (const reply of [undefined, ' ', null, 42]) {
    await assert.rejects(translateDocument(source, async () => reply));
  }
});
