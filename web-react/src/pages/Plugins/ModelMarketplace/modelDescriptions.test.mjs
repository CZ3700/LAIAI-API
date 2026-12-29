import test from 'node:test';
import assert from 'node:assert/strict';
import { descriptionFor } from './modelDescriptions.ts';

const sample = {
  description: '将多语言文本编码成向量，适合语义检索。',
  description_en: 'Multilingual embeddings for semantic search.',
};

test('the same catalog text is localized across the nine supported languages', () => {
  const languages = ['zh', 'zh-TW', 'en', 'es', 'pt', 'ja', 'ko', 'th', 'vi'];
  const descriptions = languages.map(lang => descriptionFor(sample, lang));
  assert.ok(descriptions.every(Boolean));
  assert.equal(new Set(descriptions).size, languages.length);
  assert.match(descriptionFor(sample, 'pt'), /busca semântica/);
  assert.equal(descriptionFor({ model_description: sample.description }, 'pt'), descriptions[4]);
  assert.equal(descriptionFor({ description_en: sample.description_en }, 'ja'), descriptions[5]);
});

test('custom or missing descriptions never acquire stock copy from a model ID', () => {
  const model = { ...sample, model_id: 'text-embedding-3-large' };
  assert.equal(descriptionFor({ ...model, description_en: 'Project notes' }, 'es'), 'Project notes');
  assert.equal(descriptionFor({ ...model, description: '用于项目笔记。' }, 'zh'), '用于项目笔记。');
  assert.equal(descriptionFor({ ...model, description: '用于项目笔记。' }, 'ko'), sample.description_en);
  assert.equal(descriptionFor({ model_id: model.model_id }, 'pt'), '');
});
