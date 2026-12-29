import assert from 'node:assert/strict';
import test from 'node:test';
import { addMatches, filterOptions } from './selection.ts';

const models = [
  { mid: 'a1', model_id: 'alpha', provider_id: 12 },
  { mid: 'a2', model_id: 'alpha', provider_id: 12 },
  { mid: 'b', model_id: 'beta', provider_id: 0 },
  { mid: 'c', model_id: 'gamma' },
];
const categories = [{ id: 12, name: 'Test' }, { id: 15, name: 'No matches' }];

test('only relevant filters appear, including uncategorized models if they can narrow results', () => {
  const facet = (scope, base, selected = null) => filterOptions('provider_id', categories, scope, base, selected);
  assert.deepEqual(facet(models, [models[0], models[2], models[3]]).map(x => [x.id, x.count]), [[12, 1], [0, 2]]);
  assert.deepEqual(facet(models.slice(0, 2), []), []);
  assert.deepEqual(facet([], []), []);
  // After switching source tabs the user must still be able to clear a previous choice.
  assert.equal(facet([], [], 12)[0].count, 0);
  assert.equal(facet([], [], 0)[0].id, 0);
});

test('select all preserves hidden selections, ignores duplicates and respects channel model_id uniqueness', () => {
  const previous = ['a2', 'outside'];
  assert.deepEqual(addMatches(previous, ['alpha', 'outside'], models, false), ['a2', 'outside', 'b', 'c']);
  assert.deepEqual(addMatches(previous, ['alpha', 'outside'], models, true), ['a2', 'outside', 'a1', 'b', 'c']);
  assert.deepEqual(previous, ['a2', 'outside']);
});
