import test from 'node:test';
import assert from 'node:assert/strict';
import { modelLinkParams, modelLogsHref, resolveModelLink } from './modelLinks.ts';

const first = { id: 1, mid: 'm-1', model_id: 'chat/one', original_id: 'Alpha', name: 'Plus' };
const second = { id: 2, mid: 'm-2', model_id: 'chat/two + #2', original_id: 'Alpha', name: 'Max' };
const family = { ...first, variants: [first, second] };

test('model logs start on all modalities and preserve literal separators', () => {
  assert.equal(modelLogsHref(), '/logs');
  const url = new URL(modelLogsHref(second.model_id), 'https://example.org');
  assert.equal(url.pathname, '/logs/all');
  assert.deepEqual(Array.from(url.searchParams), [['model', second.model_id]]);
});

test('Case-sensitive model IDs win over earlier names, aliases, and case-only matches', () => {
  const models = [family, { model_id: 'plus' }, { model_id: 'Plus' }, { model_id: 'Alpha' }, { model_id: 'm-2' }];
  for (const model of models.slice(1)) {
    assert.equal(resolveModelLink(model.model_id, models, []).model.model_id, model.model_id);
  }
  const flatOnly = { model_id: 'Max' };
  assert.equal(resolveModelLink('Max', [family], [flatOnly]).model, flatOnly);
});

test('A variant link puts its own plan first without mutating the catalog', () => {
  const result = resolveModelLink(second.model_id, [family], [first, second]);
  assert.equal(result.selectedVariantId, second.model_id);
  assert.equal(result.model.model_id, second.model_id);
  assert.deepEqual(result.model.variants, [second, first]);
  assert.deepEqual(family.variants, [first, second]);
  assert.equal(resolveModelLink(first.model_id, [family], []).selectedVariantId, first.model_id);
});

test('Legacy links resolve grouped models, numeric IDs, MIDs, names and mixed case', () => {
  for (const query of ['2', 'M-2', ' max ', 'CHAT/TWO + #2']) {
    assert.equal(resolveModelLink(query, [family], []).selectedVariantId, second.model_id);
  }
  const shared = resolveModelLink('alpha', [family], []);
  assert.equal(shared.model, family);
  assert.equal(shared.selectedVariantId, undefined);
  assert.equal(resolveModelLink('m-1', [], [first]).model, first);
  for (const query of [null, '', '  ', 'missing']) assert.equal(resolveModelLink(query, [family], []), null);
});

test('Opening and closing a plan preserves filters and round-trips punctuation once', () => {
  const filters = new URLSearchParams('tab=models&provider=2&type=1&group=g&discount=special&q=chat');
  const opened = modelLinkParams(filters, second);
  const id = new URLSearchParams(opened.toString()).get('model');
  assert.equal(id, second.model_id);
  assert.equal(resolveModelLink(id, [family], []).selectedVariantId, id);
  assert.equal(filters.has('model'), false);
  assert.equal(modelLinkParams(opened, null).toString(), filters.toString());
  assert.equal(modelLinkParams(filters, { original_id: 'legacy' }).get('model'), 'legacy');
});
